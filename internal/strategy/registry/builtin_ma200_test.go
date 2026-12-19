package registry

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/engine"
)

// syntheticIndex 生成 2010 年起的确定性工作日行情：带周期性趋势的随机游走，均线会反复上穿下穿。
// 2014 年之前有 4 年预热，200 日均线在统计起点前已经算好（与真实指数一样）。
func syntheticIndex() ([]engine.Day, []backtest.CustomSeriesPoint) {
	rng := rand.New(rand.NewPCG(20140101, 6))
	nan := math.NaN()
	var days []engine.Day
	var pts []backtest.CustomSeriesPoint
	price := 3000.0
	k := 0
	for d := time.Date(2010, 1, 4, 0, 0, 0, 0, time.UTC); d.Year() < 2025; d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		drift := 0.0009 * math.Sin(2*math.Pi*float64(k)/430)
		price *= 1 + drift + 0.012*rng.NormFloat64()
		date := d.Format(time.DateOnly)
		days = append(days, engine.Day{Date: date, Close: price, V: nan, ERP: nan, TS: nan, T: [4]float64{nan, nan, nan, nan}})
		pts = append(pts, backtest.CustomSeriesPoint{Date: date, Open: price, Close: price, High: price, Low: price,
			ThermoTS: nan, ThermoV: nan, PE: nan, PB: nan})
		k++
	}
	return days, pts
}

// TestBuiltinMA200MatchesLegacyLine 是方案 4.2 的对照测试：builtin:ma200 走条件择时引擎，
// 与 backtest.Run 里旧的 ma200 线在同样的成交延迟（下一交易日收盘）与成本（单边万 5）下，2014 年以来的年化差不超过 0.3 个百分点。
// 已知的口径差：旧线在统计首日按当日信号直接建仓且不计成本，条件择时引擎从第二个交易日起按信号成交并计成本；
// 收盘价恰好等于均线时旧线空仓、条件择时维持原仓位。这几处只影响个别交易日。
func TestBuiltinMA200MatchesLegacyLine(t *testing.T) {
	days, pts := syntheticIndex()
	b, ok := LookupBuiltin("builtin:ma200")
	if !ok {
		t.Fatal("缺 builtin:ma200")
	}
	spec := *b.Custom
	if err := backtest.ValidateCustomSpec(&spec); err != nil {
		t.Fatal(err)
	}
	if spec.ExecLag != 1 || spec.CostBps != 5 || spec.From != "2014-01-01" {
		t.Fatalf("builtin:ma200 的口径应为下一交易日收盘、单边万 5、2014 年起：%+v", spec)
	}
	custom := backtest.RunCustom(pts, spec)

	cfg := backtest.DefaultConfig()
	cfg.From, cfg.CostBps, cfg.ExecLag = spec.From, spec.CostBps, spec.ExecLag
	legacy := backtest.Run(days, nil, cfg)
	var line *backtest.Strategy
	for i := range legacy.Strategies {
		if legacy.Strategies[i].Name == "ma200" {
			line = &legacy.Strategies[i]
		}
	}
	if line == nil {
		t.Fatal("backtest.Run 没有 ma200 线")
	}
	if custom.From != legacy.From || custom.To != legacy.To || custom.Days != legacy.Days {
		t.Fatalf("区间不一致：custom %s–%s(%d) legacy %s–%s(%d)", custom.From, custom.To, custom.Days, legacy.From, legacy.To, legacy.Days)
	}
	if line.Switches < 20 || custom.Summary.Trades < 10 {
		t.Fatalf("合成行情应有足够多的均线穿越：旧线 %d 次换手，新线 %d 笔交易", line.Switches, custom.Summary.Trades)
	}
	diff := math.Abs(custom.Summary.CAGR - line.CAGR)
	t.Logf("builtin:ma200 年化 %.4f，旧 ma200 线年化 %.4f，差 %.4f（%d 笔交易 / %d 次换手）", custom.Summary.CAGR, line.CAGR, diff, custom.Summary.Trades, line.Switches)
	if diff > 0.003 {
		t.Fatalf("年化差 %.4f 超过 0.3 个百分点", diff)
	}
	// 持仓方向逐日一致（允许统计首日与收盘价恰好等于均线的个别交易日不同）。
	mismatch := 0
	for i := range custom.Position {
		if (custom.Position[i] > 0.5) != (line.Position[i] > 0.5) {
			mismatch++
		}
	}
	if mismatch > 3 {
		t.Fatalf("持仓方向有 %d 个交易日不一致", mismatch)
	}
}
