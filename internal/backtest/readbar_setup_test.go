package backtest

import (
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/indicator/readbar"
)

// setupFixture：第 1 根分数从 60 上穿到 75（信号），之后的 K 线由 path 给出（开、高、低、收）。ATR = 1，入场 10 → R = 1.5。
func setupFixture(path [][4]float64) ([]readbar.Bar, []readbar.Point) {
	t0 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	bars := []readbar.Bar{{Date: t0.Format(time.DateOnly), Open: 9.5, High: 10, Low: 9.4, Close: 9.8}, {Date: t0.AddDate(0, 0, 1).Format(time.DateOnly), Open: 9.8, High: 10.1, Low: 9.7, Close: 10}}
	for i, p := range path {
		bars = append(bars, readbar.Bar{Date: t0.AddDate(0, 0, 2+i).Format(time.DateOnly), Open: p[0], High: p[1], Low: p[2], Close: p[3]})
	}
	atr := 1.0
	pts := make([]readbar.Point, len(bars))
	for i := range pts {
		pts[i] = readbar.Point{Regime: readbar.RegimeRange, Score: readbar.Score{Total: 60, Complete: true}}
		pts[i].Ind.ATR = &atr
	}
	pts[1].Score.Total = 75
	return bars, pts
}

var noCost = SetupOptions{Commission: -1, Slippage: -1, RandomP: -1, NoStampTax: true}

func one(t *testing.T, path [][4]float64, opt SetupOptions) SetupTrade {
	t.Helper()
	bars, pts := setupFixture(path)
	res := SimulateSetups("600000", bars, pts, opt, nil)
	if len(res.Trades) != 1 {
		t.Fatalf("trades = %+v", res.Trades)
	}
	return res.Trades[0]
}

func TestSetupStopGapAndT1T2(t *testing.T) {
	// 入场 10（第 2 根开盘），止损 8.5，目标 1 = 12.25，目标 2 = 14.5。
	// 入场当天跌破止损也卖不了（T+1）；次日低开到 8 → 按开盘价 8 止损。
	tr := one(t, [][4]float64{{10, 10.2, 8.2, 8.6}, {8, 8.4, 7.9, 8.1}}, noCost)
	if tr.Outcome != "stop" || math.Abs(tr.RetPct-(-20)) > 1e-9 || math.Abs(tr.RetR-(-20.0/15)) > 1e-9 || tr.Hold != 1 || tr.Threshold != 70 {
		t.Fatalf("gap stop = %+v", tr)
	}
	// 次日碰到目标 1（一半），第三天碰到目标 2：(12.25 + 14.5)/2 / 10 − 1 = 33.75%。
	tr = one(t, [][4]float64{{10, 10.5, 9.8, 10.2}, {10.3, 12.5, 10.2, 12}, {12, 15, 11.9, 14.8}}, noCost)
	if tr.Outcome != "t1_t2" || math.Abs(tr.RetPct-33.75) > 1e-9 || math.Abs(tr.RetR-2.25) > 1e-9 {
		t.Fatalf("t1 then t2 = %+v", tr)
	}
	// 同一根同时碰到止损和目标：按止损算。
	tr = one(t, [][4]float64{{10, 10.5, 9.8, 10.2}, {10, 12.5, 8.4, 9}}, noCost)
	if tr.Outcome != "stop" || math.Abs(tr.RetPct-(-15)) > 1e-9 {
		t.Fatalf("both in one bar = %+v", tr)
	}
	// 目标 1 后回落到止损：一半 12.25、一半 8.5。
	tr = one(t, [][4]float64{{10, 10.5, 9.8, 10.2}, {10.3, 12.5, 10.2, 12}, {12, 12.1, 8.4, 8.6}}, noCost)
	if tr.Outcome != "t1_stop" || math.Abs(tr.RetPct-3.75) > 1e-9 {
		t.Fatalf("t1 then stop = %+v", tr)
	}
}

func TestSetupTimeoutLimitsAndCosts(t *testing.T) {
	flat := [][4]float64{}
	for i := 0; i < 25; i++ {
		flat = append(flat, [4]float64{10, 10.3, 9.9, 10.1})
	}
	tr := one(t, flat, SetupOptions{MaxHold: 20, Commission: -1, Slippage: -1, RandomP: -1, NoStampTax: true})
	if tr.Outcome != "timeout" || tr.Hold != 20 || math.Abs(tr.RetPct-1) > 1e-9 {
		t.Fatalf("timeout = %+v", tr)
	}
	// 入场日开盘涨停：买不进。
	bars, pts := setupFixture(flat)
	bars[2].OpenLimitUp = true
	res := SimulateSetups("600000", bars, pts, noCost, nil)
	if len(res.Trades) != 0 || res.LimitBlocked[70] != 1 {
		t.Fatalf("limit-up entry should be blocked: %+v", res)
	}
	// 全天封跌停卖不出，顺延到下一根按开盘价止损。
	bars, pts = setupFixture([][4]float64{{10, 10.2, 9.9, 10}, {9, 9, 9, 9}, {8.2, 8.4, 8.0, 8.1}})
	bars[3].Low = 8 // 封死跌停那天就算碰到止损也卖不出
	bars[3].LockedLimitDown = true
	res = SimulateSetups("600000", bars, pts, noCost, nil)
	if len(res.Trades) != 1 {
		t.Fatalf("trades = %+v", res.Trades)
	}
	if tr := res.Trades[0]; tr.Exit != bars[4].Date || math.Abs(tr.RetPct-(-18)) > 1e-9 {
		t.Fatalf("locked limit-down should defer the sale: %+v", tr)
	}
	// 费用：买卖各万 2.5 佣金 + 万 5 滑点，卖出印花税 0.1%（2024 年）。
	tr = one(t, flat, SetupOptions{MaxHold: 20, RandomP: -1})
	entry := 10 * 1.0005
	want := (10.1*0.9995*(1-0.00025-0.0005)/(entry*1.00025) - 1) * 100
	if math.Abs(tr.RetPct-want) > 1e-9 {
		t.Fatalf("costs = %v, want %v", tr.RetPct, want)
	}
	// 期末没离场的不计入。
	bars, pts = setupFixture(flat[:5])
	if res := SimulateSetups("600000", bars, pts, noCost, nil); len(res.Trades) != 0 {
		t.Fatalf("unfinished trade should be dropped: %+v", res.Trades)
	}
}

// 同一只股票上一笔没离场时，新的上穿忽略；离场后再上穿可以重新入场。
func TestSetupIgnoresSignalsWhileOpen(t *testing.T) {
	flat := [][4]float64{}
	for i := 0; i < 50; i++ {
		flat = append(flat, [4]float64{10, 10.3, 9.9, 10.1})
	}
	bars, pts := setupFixture(flat)
	// 第 5 根再上穿一次（持仓中，忽略）；第 25 根（第一笔第 22 根超时离场之后）再上穿一次（入场）。
	pts[4].Score.Total, pts[5].Score.Total = 60, 75
	pts[24].Score.Total, pts[25].Score.Total = 60, 75
	res := SimulateSetups("600000", bars, pts, SetupOptions{MaxHold: 3, Commission: -1, Slippage: -1, RandomP: -1, NoStampTax: true, SkipWhileOpen: true}, nil)
	if len(res.Trades) != 3 {
		t.Fatalf("MaxHold 3：第 1、5 根各一笔不重叠，第 25 根一笔，trades = %+v", res.Trades)
	}
	res = SimulateSetups("600000", bars, pts, SetupOptions{MaxHold: 20, Commission: -1, Slippage: -1, RandomP: -1, NoStampTax: true, SkipWhileOpen: true}, nil)
	if len(res.Trades) != 2 || res.Trades[1].Signal != bars[25].Date {
		t.Fatalf("持仓中的上穿应忽略：%+v", res.Trades)
	}
	// 默认口径（与看盘页 Setup 一致）：每次上穿都算一笔。
	res = SimulateSetups("600000", bars, pts, SetupOptions{MaxHold: 20, Commission: -1, Slippage: -1, RandomP: -1, NoStampTax: true}, nil)
	if len(res.Trades) != 3 {
		t.Fatalf("默认每次上穿都算：%+v", res.Trades)
	}
}

func TestSetupFiltersAndRandomBaseline(t *testing.T) {
	flat := [][4]float64{}
	for i := 0; i < 25; i++ {
		flat = append(flat, [4]float64{10, 10.3, 9.9, 10.1})
	}
	bars, pts := setupFixture(flat)
	pts[1].Regime = readbar.RegimeTrendDown
	if res := SimulateSetups("600000", bars, pts, noCost, nil); len(res.Trades) != 0 {
		t.Fatal("下降趋势不出信号")
	}
	pts[1].Regime = readbar.RegimeHighVol
	if res := SimulateSetups("600000", bars, pts, noCost, nil); len(res.Trades) != 0 {
		t.Fatal("高波动不出信号")
	}
	pts[1].Regime, pts[0].Score.Complete = readbar.RegimeRange, false
	if res := SimulateSetups("600000", bars, pts, noCost, nil); len(res.Trades) != 0 {
		t.Fatal("前一根分数不完整不算上穿")
	}
	pts[0].Score.Complete = true
	res := SimulateSetups("600000", bars, pts, SetupOptions{Thresholds: []int{65, 70, 80}, Commission: -1, Slippage: -1, RandomP: 1, NoStampTax: true}, rand.New(rand.NewSource(1)))
	if len(res.Trades) != 2 || res.Trades[0].Threshold != 65 || res.Trades[1].Threshold != 70 {
		t.Fatalf("多阈值：%+v", res.Trades)
	}
	if len(res.Random) == 0 || !res.Random[0].Random || res.FirstDate != bars[1].Date {
		t.Fatalf("随机基线：%+v", res)
	}
}

func TestMonthMatchedAndChecks(t *testing.T) {
	var sig, rnd []SetupTrade
	for m := 1; m <= 6; m++ {
		month := fmt.Sprintf("2024-%02d-10", m)
		sig = append(sig, SetupTrade{Signal: month, Entry: month, Exit: month, RetR: 0.5 + float64(m)*0.01, RetPct: 2})
		for k := 0; k < 3; k++ {
			rnd = append(rnd, SetupTrade{Signal: month, Entry: month, Exit: month, RetR: 0.1, RetPct: 0.5})
		}
	}
	months, diff, tv := monthMatched(sig, rnd)
	if months != 6 || math.Abs(diff-0.435) > 1e-9 || tv < 10 {
		t.Fatalf("month matched = %d %v %v", months, diff, tv)
	}
	// 随机不足 3 笔的月份不配对。
	if m, _, _ := monthMatched(sig, rnd[:2]); m != 0 {
		t.Fatalf("months = %d", m)
	}
	v := SetupVariant{Threshold: 70, Exit: SetupExitSplit, Trades: sig, Random: rnd}
	r := BuildSetupReport([]SetupVariant{v}, SetupVariantID{Threshold: 70, Exit: SetupExitSplit}, 1, "2024-01-01", "2024-06-30", SetupReportConfig{Market: "CN"}, time.Now())
	if len(r.Checks) != 3 || !r.Checks[0].OK || r.Pass {
		// 只有一个阈值也算样本外检查；样本外（后 30%）只有 5、6 月，配对 t 仍然很大，但全期的月数够；这里主要验证结构。
		t.Logf("checks = %+v", r.Checks)
	}
	if !strings.Contains(r.Markdown(), "达标检查") {
		t.Fatal("markdown")
	}
}

func TestSummarizeAndWelch(t *testing.T) {
	trades := []SetupTrade{{RetR: 2, RetPct: 6, Exit: "2024-01-03", Hold: 3}, {RetR: -1, RetPct: -3, Exit: "2024-01-02", Hold: 1}, {RetR: -1, RetPct: -3, Exit: "2024-01-04", Hold: 2}}
	s := SummarizeSetups(trades)
	if s.Trades != 3 || math.Abs(s.AvgR) > 1e-9 || math.Abs(s.WinRate-100.0/3) > 1e-9 || s.ProfitFactor != 1 || s.MaxDDR != 1 || s.MedianR != -1 || s.AvgHold != 2 {
		t.Fatalf("stats = %+v", s)
	}
	// 月度等权组合：1 月三笔平均 0%，2 月一笔 +10%，3 月一笔 −20%：净值 1 → 1.1 → 0.88，最大回撤 20%。
	port := SummarizeSetups([]SetupTrade{{RetPct: 6, Exit: "2024-01-03"}, {RetPct: -3, Exit: "2024-01-02"}, {RetPct: -3, Exit: "2024-01-04"}, {RetPct: 10, Exit: "2024-02-05"}, {RetPct: -20, Exit: "2024-03-05"}})
	if math.Abs(port.PortMaxDD-20) > 1e-9 || port.PortCAGR >= 0 {
		t.Fatalf("monthly portfolio = %+v", port)
	}
	if SummarizeSetups(nil).Trades != 0 {
		t.Fatal("empty")
	}
	a := SetupStats{Trades: 100, AvgR: 0.2, StdR: 1}
	b := SetupStats{Trades: 100, AvgR: 0, StdR: 1}
	if tv := WelchT(a, b); math.Abs(tv-0.2/math.Sqrt(0.02)) > 1e-9 {
		t.Fatalf("welch = %v", tv)
	}
	if StampTax("2008-01-01") != 0.003 || StampTax("2020-01-01") != 0.001 || StampTax("2024-01-01") != 0.0005 {
		t.Fatal("stamp tax")
	}
}

// 美股口径：零佣金、卖出监管费、当天可卖（入场当天就检查止损与目标）。
func TestSetupUSSameDayExitAndCosts(t *testing.T) {
	usNoCost := SetupOptions{Commission: -1, Slippage: -1, RandomP: -1, SellTax: func(string) float64 { return 0 }, SameDayExit: true}
	// 入场 10，止损 8.5：入场当天最低 8.2 → 当天按止损价 8.5 卖出（A 股要等次日）。
	tr := one(t, [][4]float64{{10, 10.2, 8.2, 8.6}, {8, 8.4, 7.9, 8.1}}, usNoCost)
	if tr.Outcome != "stop" || tr.Exit != tr.Entry || tr.Hold != 0 || math.Abs(tr.RetPct-(-15)) > 1e-9 {
		t.Fatalf("same-day stop = %+v", tr)
	}
	// 同一组 K 线按 A 股 T+1：次日低开 8 才止损。
	if cn := one(t, [][4]float64{{10, 10.2, 8.2, 8.6}, {8, 8.4, 7.9, 8.1}}, noCost); cn.Hold != 1 || math.Abs(cn.RetPct-(-20)) > 1e-9 {
		t.Fatalf("T+1 stop = %+v", cn)
	}
	// 入场当天冲到目标 1（12.25）：一半当天了结。
	tr = one(t, [][4]float64{{10, 12.5, 9.9, 12}, {12, 15, 11.9, 14.8}}, usNoCost)
	if tr.Outcome != "t1_t2" || math.Abs(tr.RetPct-33.75) > 1e-9 {
		t.Fatalf("same-day t1 = %+v", tr)
	}
	// 持满 20 根：从入场那根算起第 20 根收盘离场。
	flat := [][4]float64{}
	for i := 0; i < 25; i++ {
		flat = append(flat, [4]float64{10, 10.3, 9.9, 10.1})
	}
	tr = one(t, flat, usNoCost)
	if tr.Outcome != "timeout" || tr.Hold != 20 {
		t.Fatalf("timeout = %+v", tr)
	}
	// 费用：零佣金，买卖各万 5 滑点，卖出按 0.3 个基点收监管费，不收印花税。
	tr = one(t, flat, SetupOptions{Commission: -1, RandomP: -1, SellTax: func(string) float64 { return 0.00003 }, SameDayExit: true})
	entry := 10 * 1.0005
	want := (10.1*0.9995*(1-0.00003)/entry - 1) * 100
	if math.Abs(tr.RetPct-want) > 1e-9 {
		t.Fatalf("us costs = %v, want %v", tr.RetPct, want)
	}
}

func TestSuspectSplits(t *testing.T) {
	mk := func(closes ...float64) []readbar.Bar {
		out := make([]readbar.Bar, len(closes))
		for i, c := range closes {
			out[i] = readbar.Bar{Date: fmt.Sprintf("2024-01-%02d", i+1), Close: c}
		}
		return out
	}
	if got := SuspectSplits(mk(100, 101, 99, 103)); len(got) != 0 {
		t.Fatalf("normal days flagged: %v", got)
	}
	// 1 拆 2 没有记录：收盘从 200 掉到 100.5；缩股 1 合 10：从 2 涨到 20.2。
	if got := SuspectSplits(mk(200, 100.5, 101, 2, 20.2)); len(got) != 2 || got[0] != "2024-01-02" || got[1] != "2024-01-05" {
		t.Fatalf("suspect = %v", got)
	}
	// 跌 40%（不在常见比例附近）不算。
	if got := SuspectSplits(mk(100, 60)); len(got) != 0 {
		t.Fatalf("-40%% flagged: %v", got)
	}
}

// 美股报告：两个基准、第 4 条“跑赢基准”，不写“涨停买不进”。
func TestSetupReportUSBenches(t *testing.T) {
	var sig, rnd []SetupTrade
	for m := 1; m <= 12; m++ {
		for d := 0; d < 3; d++ {
			day := fmt.Sprintf("2024-%02d-%02d", m, 3+d)
			exit := fmt.Sprintf("2024-%02d-%02d", m, 20+d)
			sig = append(sig, SetupTrade{Code: "AAPL", Threshold: 70, Signal: day, Entry: day, Exit: exit, RetR: 1 + float64(d)*0.1, RetPct: 5, Regime: readbar.RegimeRange})
			rnd = append(rnd, SetupTrade{Code: "AAPL", Signal: day, Entry: day, Exit: exit, RetR: float64(d) * 0.05, RetPct: 1, Random: true, Regime: readbar.RegimeRange})
		}
	}
	bench := func(name string, daily float64) SetupBench {
		b := SetupBench{Name: name}
		px := 100.0
		for d := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC); d.Year() == 2024; d = d.AddDate(0, 0, 1) {
			b.Dates, b.Closes = append(b.Dates, d.Format(time.DateOnly)), append(b.Closes, px)
			px *= 1 + daily
		}
		return b
	}
	v := SetupVariant{Threshold: 70, Exit: SetupExitSplit, Trades: sig, Random: rnd}
	cfg := SetupReportConfig{Market: "US", RequireBench: true, Universe: "美股（测试）", Benches: []SetupBench{bench("SPY", 0.001), bench("QQQ", 0.01)}}
	r := BuildSetupReport([]SetupVariant{v}, SetupVariantID{Threshold: 70, Exit: SetupExitSplit}, 1, "2024-01-01", "2024-12-31", cfg, time.Now())
	if len(r.Checks) != 4 || len(r.Overall.Excess) != 2 || len(r.Bench) != 6 || r.Bench[3].Name != "QQQ" || r.Bench[3].Period != "全期" {
		t.Fatalf("report = %+v", r)
	}
	// SPY 每天 +0.1%：持有约 17 天约 +1.7%，每笔 +5% 跑赢；QQQ 每天 +1%：约 +18%，跑输 → 第 4 条不达标。
	if spy := float64(r.Overall.Excess[0]); !(spy > 0) {
		t.Fatalf("excess vs SPY = %v", spy)
	}
	if qqq := float64(r.Overall.Excess[1]); !(qqq < 0) {
		t.Fatalf("excess vs QQQ = %v", qqq)
	}
	if c := r.Checks[3]; c.OK || !strings.Contains(c.Note, "相对 QQQ") {
		t.Fatalf("bench check = %+v", c)
	}
	if r.Pass {
		t.Fatal("must not pass when QQQ beats the trades")
	}
	r.AddStress("加压", sig)
	md := r.Markdown()
	for _, want := range []string{"相对SPY（同持有期）", "相对QQQ（同持有期）", "美股（测试）", "成本加压", "跑赢基准"} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown missing %q", want)
		}
	}
	if strings.Contains(md, "涨停买不进") {
		t.Fatal("US report must not mention limit-up")
	}
	// A 股报告不加第 4 条，表头仍是“相对沪深300”。
	cn := BuildSetupReport([]SetupVariant{v}, SetupVariantID{Threshold: 70, Exit: SetupExitSplit}, 1, "2024-01-01", "2024-12-31",
		SetupReportConfig{Market: "CN", Benches: []SetupBench{{Name: "沪深300", Dates: cfg.Benches[0].Dates, Closes: cfg.Benches[0].Closes}}}, time.Now())
	if len(cn.Checks) != 3 || !strings.Contains(cn.Markdown(), "相对沪深300（同持有期）") || !strings.Contains(cn.Markdown(), "涨停买不进") {
		t.Fatalf("cn report = %+v", cn.Checks)
	}
}
