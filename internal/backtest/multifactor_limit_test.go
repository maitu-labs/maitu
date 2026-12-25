package backtest

import (
	"slices"
	"strings"
	"testing"
)

// 成交日收盘涨停买不进、跌停卖不出（与自定义回测同口径），单独计数并写入 warnings。
func TestMultiFactorPriceLimitBlocksTrades(t *testing.T) {
	days := mfDays(30)
	f := &fakeMF{cross: map[string][]MFStock{}, bars: map[string][]MFBar{}, delisted: map[string]string{}}
	// 月度调仓：days[0] 建仓（days[1] 成交），days[21] = 2025-01-31 决策（days[22] 成交）
	if days[21] != "2025-01-31" {
		t.Fatalf("fixture calendar: days[21] = %s", days[21])
	}
	f.cross[days[0]] = []MFStock{stock("600001", .3), stock("600002", .2), stock("600003", .1), stock("600004", -.1), stock("600005", -.2), stock("600006", -.3)}
	f.cross[days[21]] = []MFStock{stock("600001", -.3), stock("600002", -.2), stock("600003", -.1), stock("600004", .3), stock("600005", .2), stock("600006", .1)}
	for _, c := range []string{"600003", "600004", "600005", "600006"} {
		f.bars[c] = flatBars(days, nil, 10)
	}
	f.bars["600001"] = flatBars(days, map[int]float64{1: 11}, 10) // 成交日 +10% 涨停
	f.bars["600002"] = flatBars(days, map[int]float64{22: 9}, 10) // 第二次成交日 −10% 跌停
	res, err := RunMultiFactor(t.Context(), f, mfSpec(), days, benchOf(days))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rebalances) < 2 {
		t.Fatalf("rebalances: %+v", res.Rebalances)
	}
	first, second := res.Rebalances[0], res.Rebalances[1]
	if !slices.Equal(first.LimitBuys, []string{"600001"}) || len(first.BlockedBuys) != 0 {
		t.Fatalf("first rebalance limit buys = %v, blocked = %v", first.LimitBuys, first.BlockedBuys)
	}
	if second.Exec != days[22] || !slices.Equal(second.LimitSells, []string{"600002"}) || len(second.BlockedSells) != 0 {
		t.Fatalf("second rebalance exec %s limit sells = %v, blocked = %v", second.Exec, second.LimitSells, second.BlockedSells)
	}
	if res.Summary.LimitBuys != 1 || res.Summary.LimitSells != 1 {
		t.Fatalf("summary limit counts: %+v", res.Summary)
	}
	found := false
	for _, w := range res.Warnings {
		found = found || strings.Contains(w, "受涨跌停影响未成交 2 次")
	}
	if !found {
		t.Fatalf("warnings missing limit note: %v", res.Warnings)
	}
	// 600001 没买进：首个成交日只有 2/3 仓位，涨停的那 1/3 留作现金
	if res.Equity[1] != 1 {
		t.Fatalf("exec-day NAV: %v", res.Equity[1])
	}
	// 跌停卖不出的 600002 顺延持有：跌停当日净值承担其 −10%（仓位约 1/3）
	if res.Equity[22] >= 1 {
		t.Fatalf("600002 should still be held after limit-down: NAV %v", res.Equity[22])
	}
}

func TestMultiFactorBeijingLimit(t *testing.T) {
	days := mfDays(30)
	f := &fakeMF{cross: map[string][]MFStock{}, bars: map[string][]MFBar{}}
	f.cross[days[0]] = []MFStock{stock("920001", .3), stock("920002", .2), stock("600001", .1)}
	f.bars["920001"] = flatBars(days, map[int]float64{1: 13}, 10)
	f.bars["920002"] = flatBars(days, map[int]float64{1: 11}, 10)
	f.bars["600001"] = flatBars(days, nil, 10)
	res, err := RunMultiFactor(t.Context(), f, mfSpec(), days, benchOf(days))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rebalances) == 0 || !slices.Equal(res.Rebalances[0].LimitBuys, []string{"920001"}) {
		t.Fatalf("rebalances: %+v", res.Rebalances)
	}
}
