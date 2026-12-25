package backtest

import (
	"testing"
	"time"
)

// rawSeries 与 rotationSeries 相同，但带不复权收盘与除权乘数（job.rotationUniverse 对场内基金的口径），启用涨跌停判断。
func rawSeries(closes ...float64) []CustomSeriesPoint {
	out := []CustomSeriesPoint{}
	for i, close := range closes {
		date := time.Date(2026, 1, i+1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
		out = append(out, CustomSeriesPoint{Date: date, Close: close, RawClose: close, Mult: 1})
	}
	return out
}

func rotationLimitSpec() RotationSpec {
	return RotationSpec{Universe: []string{"510300", "159915"}, Lookback: 2, Top: 1, Factor: "roc", Frequency: "days", Every: 1, Weighting: "equal", Filter: "none"}
}

// 连续涨停的标的在轮动调仓日买不进，资金留作现金；不带不复权价（指数口径）时照常成交。
func TestRotationLimitUpBlocksBuy(t *testing.T) {
	up := []float64{100, 110, 121, 133.1, 146.41, 161.051, 177.156}
	down := []float64{100, 99, 98, 97, 96, 95, 94}
	limited := RunRotation(rotationLimitSpec(), map[string][]CustomSeriesPoint{"510300": rawSeries(up...), "159915": rawSeries(down...)})
	if limited.LimitBlocked != 4 {
		t.Fatalf("limit blocked = %d, want 4 (days 3–6)", limited.LimitBlocked)
	}
	for i, w := range limited.Weights["510300"] {
		if w != 0 {
			t.Fatalf("bought 510300 at limit-up on day %d: %v", i, limited.Weights["510300"])
		}
	}
	free := RunRotation(rotationLimitSpec(), map[string][]CustomSeriesPoint{"510300": rotationSeries(up...), "159915": rotationSeries(down...)})
	if free.LimitBlocked != 0 || free.Weights["510300"][3] != 1 {
		t.Fatalf("without raw prices the limit check must not apply: blocked=%d weights=%v", free.LimitBlocked, free.Weights["510300"])
	}
}

// 跌停的持仓在调仓日卖不出、顺延持有，下一个非跌停的调仓日再卖出。
func TestRotationLimitDownBlocksSell(t *testing.T) {
	prices := map[string][]CustomSeriesPoint{
		"510300": rawSeries(100, 105, 110, 99, 89.1, 89.1, 89.1), // day 3 买入；day 4 跌停卖不出
		"159915": rawSeries(100, 100, 100, 100, 100, 101, 102),
	}
	res := RunRotation(rotationLimitSpec(), prices)
	w := res.Weights["510300"]
	if w[3] != 1 || w[4] != 1 || w[5] != 0 || res.Weights["159915"][5] != 1 {
		t.Fatalf("weights 510300=%v 159915=%v", w, res.Weights["159915"])
	}
	if res.LimitBlocked != 1 {
		t.Fatalf("limit blocked = %d, want 1", res.LimitBlocked)
	}
}

// 创业板 ETF 每天涨 10% 不是涨停，照常买进；涨 20% 才买不进。
func TestRotationChiNextFundUsesWideLimit(t *testing.T) {
	named := func(name string, closes ...float64) []CustomSeriesPoint {
		out := rawSeries(closes...)
		for i := range out {
			out[i].Name = name
		}
		return out
	}
	other := rawSeries(100, 99, 98, 97, 96, 95, 94)
	ten := RunRotation(rotationLimitSpec(), map[string][]CustomSeriesPoint{"510300": other, "159915": named("创业板ETF易方达", 100, 110, 121, 133.1, 146.41, 161.051, 177.156)})
	if ten.LimitBlocked != 0 || ten.Weights["159915"][3] != 1 {
		t.Fatalf("+10%%: blocked=%d weights=%v", ten.LimitBlocked, ten.Weights["159915"])
	}
	twenty := RunRotation(rotationLimitSpec(), map[string][]CustomSeriesPoint{"510300": other, "159915": named("创业板ETF易方达", 100, 120, 144, 172.8, 207.36, 248.832, 298.598)})
	if twenty.LimitBlocked != 4 {
		t.Fatalf("+20%%: blocked=%d, want 4", twenty.LimitBlocked)
	}
}

func TestRotationBeijingRawLimit(t *testing.T) {
	a := rotationAsset{code: "920001", prevRaw: 10, points: map[string]CustomSeriesPoint{"2026-12-01": {Close: 13, RawClose: 13, Mult: 1}}}
	if !a.limitBlocked("2026-12-01", "buy") {
		t.Error("北交所涨停应拦截买入")
	}
}
