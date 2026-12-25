package backtest

import (
	"slices"
	"testing"

	"market-thermometer/internal/sim"
)

// 涨跌停按成交那天的规则：创业板 2020-08-24 前是 10%，主板 ST 2026-07-06 前是 5%。
var limitDateCases = []struct {
	what, code, name string
	prev, day        string
	price            float64 // 前一天收 10
	limited          bool
}{
	{"北交所涨 30%", "920001", "测试", "2026-07-03", "2026-07-06", 13, true},
	{"创业板放宽前涨 10%", "300001", "测试", "2020-08-20", "2020-08-21", 11, true},
	{"创业板放宽后涨 10%", "300001", "测试", "2020-08-21", "2020-08-24", 11, false},
	{"创业板放宽后涨 20%", "300001", "测试", "2020-08-21", "2020-08-24", 12, true},
	{"主板 ST 放宽前涨 5%", "600001", "*ST 测试", "2026-07-02", "2026-07-03", 10.5, true},
	{"主板 ST 放宽后涨 5%", "600001", "*ST 测试", "2026-07-03", "2026-07-06", 10.5, false},
	{"主板 ST 放宽后涨 10%", "600001", "ST 测试", "2026-07-03", "2026-07-06", 11, true},
}

func TestCustomBacktestPriceLimitByDate(t *testing.T) {
	for _, c := range limitDateCases {
		spec := CustomSpec{Target: CustomTarget{Kind: "stock", Code: c.code, Name: c.name}}
		points := []CustomSeriesPoint{{Date: c.prev, Close: 10, High: 10, Low: 10}, {Date: c.day, Close: c.price, High: c.price, Low: c.price}}
		if got := spec.stockOrderBlocked(points, 1, sim.Buy); got != c.limited {
			t.Errorf("%s：买不进 %v，应为 %v", c.what, got, c.limited)
		}
	}
}

func TestMultiFactorPriceLimitByDate(t *testing.T) {
	for _, c := range limitDateCases {
		days := []string{c.prev, c.day, "2026-07-08", "2026-07-09", "2026-07-10"}
		s := stock(c.code, .3)
		s.Name = c.name
		f := &fakeMF{cross: map[string][]MFStock{c.prev: {s, stock("600002", .2), stock("600003", .1)}},
			bars:     map[string][]MFBar{c.code: flatBars(days, map[int]float64{1: c.price}, 10), "600002": flatBars(days, nil, 10), "600003": flatBars(days, nil, 10)},
			delisted: map[string]string{}}
		spec := mfSpec()
		spec.From, spec.To, spec.ExcludeST = c.prev, "", false
		res, err := RunMultiFactor(t.Context(), f, spec, days, benchOf(days))
		if err != nil || len(res.Rebalances) == 0 {
			t.Fatalf("%s：%+v %v", c.what, res.Rebalances, err)
		}
		if got := slices.Contains(res.Rebalances[0].LimitBuys, c.code); got != c.limited {
			t.Errorf("%s：买不进 %v，应为 %v", c.what, got, c.limited)
		}
	}
}
