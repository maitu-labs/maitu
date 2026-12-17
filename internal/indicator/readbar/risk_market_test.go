package readbar_test

import (
	"testing"

	"market-thermometer/internal/indicator/readbar"
	"market-thermometer/internal/market"
)

func usRules(entry float64) readbar.MarketRules {
	m := &market.USMeta
	return readbar.MarketRules{LotSize: m.LotSize, Digits: m.PriceDigits(m.Kind, entry)} // 美股没有涨跌停：LimitRate 为 0
}

// 美股风险地图：1 股起买、没有涨跌停价与提示、最小价位按价格分档。
func TestBuildRiskForUS(t *testing.T) {
	m := readbar.BuildRiskFor(187.5, 3, usRules(187.5), readbar.RiskSettings{})
	if m == nil {
		t.Fatal("nil risk map")
	}
	// 止损 187.5 − 1.5×3 = 183；R = 4.5；目标 194.25 / 201。10 万 × 1% ÷ 4.5 = 222.2 → 222 股（1 股为单位，不按 100 股取整）。
	if m.Stop != 183 || m.Risk != 4.5 || m.Target1 != 194.25 || m.Target2 != 201 || m.Shares != 222 || m.CappedByCash {
		t.Fatalf("美股价位或仓位错：%+v", m)
	}
	if m.LimitUp != 0 || m.LimitDown != 0 || m.StopBelowLimit || m.Target1AboveLimit || m.Target2AboveLimit {
		t.Fatalf("美股不应有涨跌停价与提示：%+v", m)
	}
	// 同样参数按 A 股规则（一手 100 股）只能买 200 股：规则确实按市场取。
	if cn := readbar.BuildRisk(187.5, 3, 0, 2, readbar.RiskSettings{}); cn.Shares != 200 {
		t.Fatalf("A 股规则应为 200 股：%+v", cn)
	}

	// 账户小、股价高：A 股不够一手为 0，美股仍能买 3 股。
	small := readbar.RiskSettings{Account: 10000, RiskPct: 1}
	if us := readbar.BuildRiskFor(900, 20, usRules(900), small); us.Shares != 3 || us.Risk != 30 {
		t.Fatalf("美股 1 股起买应为 3 股：%+v", us)
	}
	if cn := readbar.BuildRisk(900, 20, 0.1, 2, small); cn.Shares != 0 {
		t.Fatalf("A 股不够一手应为 0：%+v", cn)
	}

	// 1 美元以下按 0.0001 取整。
	p := readbar.BuildRiskFor(0.5123, 0.02, usRules(0.5123), readbar.RiskSettings{})
	if p.Stop != 0.4823 || p.Risk != 0.03 || p.Target1 != 0.5573 || p.Shares != 33333 {
		t.Fatalf("低价股价位错：%+v", p)
	}

	// LotSize ≤ 0 按 1 股处理，不除零。
	if z := readbar.BuildRiskFor(187.5, 3, readbar.MarketRules{Digits: 2}, readbar.RiskSettings{}); z.Shares != 222 {
		t.Fatalf("LotSize 缺省应按 1 股：%+v", z)
	}
}

// A 股入口逐位不变：BuildRisk 与 BuildRiskFor(CNRules) 完全一致，且 CNRules 用市场元数据的一手股数。
func TestBuildRiskCNRulesIdentical(t *testing.T) {
	if readbar.CNRules(0.1, 2).LotSize != market.CNMeta.LotSize {
		t.Fatal("A 股一手股数应与市场元数据一致")
	}
	for _, c := range []struct{ entry, atr, rate float64 }{{10, 0.4, 0.1}, {100, 0.2, 0.1}, {1500, 80, 0.1}, {10, 1, 0.1}, {20, 1, 0.2}, {3.456, 0.12, 0.05}} {
		a := readbar.BuildRisk(c.entry, c.atr, c.rate, 2, readbar.RiskSettings{})
		b := readbar.BuildRiskFor(c.entry, c.atr, readbar.CNRules(c.rate, 2), readbar.RiskSettings{})
		if *a != *b {
			t.Fatalf("%+v：BuildRisk=%+v BuildRiskFor=%+v", c, a, b)
		}
	}
}
