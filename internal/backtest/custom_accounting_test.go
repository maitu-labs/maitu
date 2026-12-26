package backtest

import (
	"encoding/json"
	"fmt"
	"testing"

	"market-thermometer/internal/engine"
)

func TestCustomExecutionAndMetrics(t *testing.T) {
	// PE 1 买、3 卖、2 观望，成交价可以独立变化。
	rules := CustomSpec{PositionPct: 1,
		BuyRules:  []CustomRule{{Type: "pe", Op: "lt", Value: 2}},
		SellRules: []CustomRule{{Type: "pe", Op: "gt", Value: 2}}}
	points := func(prices, signals []float64) []CustomSeriesPoint {
		pts := rotationSeries(prices...)
		for i := range pts {
			pts[i].PE = signals[i]
		}
		return pts
	}

	t.Run("fund partial sells accumulate before cooldown", func(t *testing.T) {
		s := rules
		s.Target = CustomTarget{Kind: "fund", Code: "510300"}
		s.InitialCash, s.SellStepPct, s.CooldownDays = 400, .5, 3
		pts := points([]float64{4, 4, 4, 4, 4, 4, 4, 4}, []float64{2, 1, 3, 3, 3, 3, 3, 3})
		if r := RunCustom(pts[:3], s); len(r.Marks) != 1 || r.Position[2] != 1 || r.TargetWeight != 1 {
			t.Fatalf("未满一手不应记成交或改变跟随仓位: %+v", r)
		}
		if r := RunCustom(pts[:4], s); len(r.Marks) != 2 || r.Position[3] != 0 || r.Summary.Trades != 1 {
			t.Errorf("两次减半应清仓: %+v", r.Marks)
		}
		s.InitialCash, s.SellStepPct = 800, .25
		r := RunCustom(pts, s)
		if len(r.Marks) != 3 || r.Position[3] != .5 || r.Position[6] != .5 || r.Position[7] != 0 {
			t.Errorf("整手成交后才冷却: %+v, %v", r.Marks, r.Position)
		}
	})

	t.Run("fund blocked fractional sell", func(t *testing.T) {
		s := rules
		s.Target = CustomTarget{Kind: "fund", Code: "510300"}
		s.InitialCash, s.SellStepPct, s.CooldownDays = 400, .5, 3
		pts := points([]float64{4, 4, 3.6, 3.6, 3.6}, []float64{2, 1, 3, 2, 3})
		for _, n := range []int{3, 4} {
			r := RunCustom(pts[:n], s)
			if r.HasPending || r.TargetWeight != 1 || len(r.Marks) != 1 {
				t.Errorf("第 %d 日不足一手不应发布减仓目标: pending=%t weight=%g/%g", n, r.HasPending, r.TargetWeight, r.PendingTargetWeight)
			}
		}
		if r := RunCustom(pts, s); r.Summary.Trades != 1 || r.TargetWeight != 0 {
			t.Errorf("累计两次减半应清仓: %+v", r.Marks)
		}
		s.InitialCash = 800
		if r := RunCustom(pts[:3], s); !r.HasPending || r.PendingTargetWeight != .5 {
			t.Error("已满一手应保留跌停待卖目标")
		}
		if r := RunCustom(pts[:4], s); r.HasPending || r.TargetWeight != .5 || len(r.Marks) != 2 {
			t.Error("整手待卖应在解封日成交")
		}
	})

	t.Run("fund", func(t *testing.T) {
		s := rules
		s.Target = CustomTarget{Kind: "fund", Code: "510300"}
		if err := ValidateCustomSpec(&s); err != nil || s.InitialCash != 0 || s.startingCapital() != defaultStockCapital {
			t.Errorf("基金默认资金 %g, err=%v", s.InitialCash, err)
		}
		for _, target := range []CustomTarget{{Kind: "fund", Code: "600000"}, {Kind: "fund", Code: "51a300"}, {Kind: "other", Code: "510300"}} {
			if ValidateCustomSpec(&CustomSpec{Plugin: "sample", Target: target}) == nil {
				t.Errorf("错误标的未拒绝 %+v", target)
			}
		}
		for _, tc := range []struct {
			name            string
			buy, sell, cash float64
			zero            bool
			marks           int
		}{
			{"涨停", 4.4, 4.4, 800, false, 0}, {"跌停", 4, 3.6, 800, false, 1},
			{"零量", 4, 4, 800, true, 0}, {"不足一手", 4, 4, 399, false, 0}, {"一手", 4, 4, 400, false, 2},
		} {
			pts := points([]float64{4, tc.buy, tc.sell}, []float64{2, 1, 3})
			pts[1].VolumeKnown = tc.zero
			for i := range pts {
				p := &pts[i]
				p.RawClose, p.Mult = p.Close, 1
				p.Close *= 2
				p.High, p.Low = p.Close, p.Close
			}
			s.InitialCash = tc.cash
			target := []TargetPosition{{}, {Weight: 1}, {}}
			for _, r := range []CustomResult{RunCustom(pts, s), RunTargetPositions(pts, target, s)} {
				fills := 0
				for _, mark := range r.Marks {
					if mark.Side != "cancel" {
						fills++
					}
				}
				if fills != tc.marks {
					t.Errorf("%s 成交 %+v", tc.name, r.Marks)
				}
			}
		}
	})

	t.Run("round", func(t *testing.T) {
		s := rules
		s.SellStepPct = .5
		pts := points([]float64{10, 10, 15, 9, 9, 9}, []float64{2, 1, 3, 3, 1, 2})
		r := RunCustom(pts, s)
		if len(r.Trades) != 2 || r.Trades[0].Ret != .2 || r.Trades[1].Ret != 0 || r.Summary.WinRate != 1 {
			t.Errorf("减仓后清仓应赚20%%，下一轮独立 %+v", r.Trades)
		}
		pts[3].PE, pts[4].PE, pts[5].Close = 1, 2, 12
		r = RunCustom(pts, s)
		// 初投 2000，卖出 100 份收 1500，再用 1500 买入，剩余 100+1500/9 份。
		if len(r.Trades) != 1 || !r.Trades[0].Open || r.Trades[0].Ret != round4((1500+(100+1500.0/9)*12)/3500-1) {
			t.Errorf("减仓再买后期末持仓 %+v", r.Trades)
		}
		s.SellStepPct, s.CostBps = 0, 100
		r = RunCustom(points([]float64{10, 10, 10.1}, []float64{2, 1, 3}), s)
		if len(r.Trades) != 1 || r.Trades[0].Ret != round4(r.Equity[2]-1) || r.Summary.WinRate != 0 {
			t.Errorf("双边费用后应亏损 %+v 净值 %v", r.Trades, r.Equity)
		}
	})

	t.Run("split", func(t *testing.T) {
		pts := points([]float64{10, 10, 10, 11, 10, 9}, []float64{2, 1, 2, 3, 1, 2})
		s := rules
		s.Split = pts[3].Date
		for _, price := range []float64{11, 9} {
			pts[3].Close = price
			r := RunCustom(pts, s)
			if r.Summary.Trades != 1 || r.InSample.Trades != 0 || r.InSample.ProfitFactor != 0 || r.OutSample.Trades != 1 || (r.OutSample.WinRate == 1) != (price > 10) {
				t.Errorf("仅按平仓日统计，样本内 %+v 样本外 %+v", r.InSample, r.OutSample)
			}
			if !r.Trades[0].CrossSplit {
				t.Error("未标记跨段交易")
			}
		}
	})

	t.Run("horizon", func(t *testing.T) {
		days := []engine.Day{{Date: "2026-01-01", Close: 10}, {Date: "2026-01-02", Close: 10}, {Date: "2026-01-03", Close: 11}, {Date: "2026-01-04", Close: 8}}
		events := []engine.Event{{Date: days[1].Date, Idx: 1, Type: engine.EvBuyDip, Close: 10}}
		r := Run(days, events, Config{From: days[1].Date, Split: days[3].Date, Horizons: []int{1, 2}, MAEWindow: 2})
		if len(r.Groups) != 2 || r.Groups[0].Horizons[1].N != 1 || r.Groups[0].MAEMedian == nil || r.Groups[1].Horizons[0].N != 1 || r.Groups[1].Horizons[1].N != 0 || r.Groups[1].MAEMedian != nil {
			t.Errorf("跨分界观察值只能出现在全区间 %+v", r.Groups)
		}
	})

	t.Run("fills", func(t *testing.T) {
		s := rules
		s.ExecLag, s.BuyStepPct, s.AddDropPct = 1, .5, 4
		pts := points([]float64{100, 100, 94, 95, 90, 90}, []float64{1, 1, 1, 1, 1, 1})
		r := RunCustom(pts, s)
		if len(r.Marks) != 2 || r.Marks[1].Date != pts[5].Date {
			t.Errorf("补仓应按成交价94判断 %+v", r.Marks)
		}
		s.Target = CustomTarget{Kind: "stock", Code: "600000"}
		s.AddDropPct, s.CooldownDays = 0, 3
		pts = points([]float64{10, 10, 10, 10, 10, 10, 10, 10}, []float64{1, 1, 1, 1, 1, 1, 1, 1})
		pts[2].VolumeKnown, pts[3].VolumeKnown = true, true
		r = RunCustom(pts, s)
		if len(r.Marks) != 2 || r.Marks[0].Date != pts[4].Date || r.Marks[0].SignalDate != pts[1].Date || r.Marks[1].Date != pts[7].Date {
			t.Errorf("顺延后应等待三天再买 %+v", r.Marks)
		}
		s.ExecLag, s.BuyStepPct, s.SellStepPct = 0, 0, .5
		pts[2].PE, pts[3].PE, pts[4].PE, pts[7].PE = 3, 2, 2, 3
		pts[5].PE, pts[6].PE = 3, 3
		r = RunCustom(pts, s)
		if len(r.Marks) != 3 || r.Marks[1].Date != pts[4].Date || r.Marks[2].Date != pts[7].Date {
			t.Errorf("顺延后应等待三天再卖 %+v", r.Marks)
		}
	})

	t.Run("shortFullSample", func(t *testing.T) {
		c, err := CheckCustom(t.Context(), makeSyntheticSeries(25), rules, CheckOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if c.Backtest.CAGR != nil || c.Backtest.BenchCAGR != nil {
			t.Fatal("短区间不应给出年化")
		}
		for _, item := range c.Items {
			if (item.ID == checkItemCost || item.ID == checkItemPerturb) && (item.Status == CheckStatusPass || item.Value != nil) {
				t.Errorf("短区间不应评级通过或显示年化差额 %+v", item)
			}
		}
	})

	for _, days := range []int{2, 25, 26} {
		t.Run(fmt.Sprintf("oos%d", days), func(t *testing.T) {
			pts := makeSyntheticSeries(260 + days)
			s := rules
			s.Split = pts[260].Date
			for i := range pts {
				pts[i].Close = 10
			}
			pts[len(pts)-1].Close = 11
			r := RunCustom(pts, s)
			b, err := json.Marshal(r.OutSample)
			var m struct{ CAGR, BenchCAGR *float64 }
			if err != nil || json.Unmarshal(b, &m) != nil || (m.CAGR != nil) != (days >= 26) || (m.BenchCAGR != nil) != (days >= 26) {
				t.Errorf("年化缺数与真实零收益须区分 %s", b)
			}
			check := func(c CheckResult, err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
				oos := c.Items[1]
				if (oos.Value != nil) != (days >= 26) || (c.Backtest.OOSCAGR != nil) != (days >= 26) || (c.Backtest.OOSBenchCAGR != nil) != (days >= 26) || (days < 26 && oos.Status != CheckStatusFail) {
					t.Errorf("体检样本外 %+v %+v", oos, c.Backtest)
				}
			}
			check(CheckCustom(t.Context(), pts, s, CheckOptions{}))
			mf := MultiFactorResult{Dates: r.Dates, Equity: r.Equity, Bench: r.BenchEquity, Spec: MultiFactorSpec{TopN: 10}}
			// 全段达到样本门槛，单独检验样本外分段的年化边界。
			for i := range MFMinPeriods {
				mf.Rebalances = append(mf.Rebalances, MFRebalance{Exec: r.Dates[i*20], Universe: 20})
			}
			check(CheckMultiFactor(mf, mf, false, s.Split, CheckOptions{}))
			rs := RotationSpec{Universe: []string{"510300", "159915"}, Lookback: 20, Factor: "roc", Frequency: "monthly", Top: 1, Weighting: "equal", Filter: "none", Split: s.Split}
			check(CheckRotation(t.Context(), map[string][]CustomSeriesPoint{"510300": pts, "159915": pts}, rs, CheckOptions{}))
		})
	}
}
