package sim

import (
	"strings"
	"testing"
)

func riskCheck(t *testing.T, rules RiskRules, o Order, st State, history, accepted []Order, names map[string]string) error {
	t.Helper()
	p := noSlip()
	prices := map[string]float64{"600000": 10, "600001": 10, "000002": 10, "510300": 4}
	in := NewCheckInput(o, st, nil, accepted, prices, p)
	in.Risk = NewRiskContext(rules, o, st, history, accepted, "2026-01-06", prices, names)
	return CheckAll(in, p)
}

func TestRiskRulesPassAndBlockEachRule(t *testing.T) {
	st := State{Cash: 80000, Equity: 100000, Positions: []Position{{Code: "600000", Kind: "stock", Qty: 1000, Price: 10, Value: 10000}}}
	buy := func(code string, qty float64, source string) Order {
		return Order{Code: code, Kind: "stock", Side: Buy, Qty: qty, Source: source}
	}
	sell := Order{Code: "600000", Kind: "stock", Side: Sell, Qty: 1000, Source: "manual"}
	today := func(o Order, status string) Order {
		o.PlacedDate, o.Status = "2026-01-06", status
		return o
	}
	cases := []struct {
		name     string
		rules    RiskRules
		o        Order
		history  []Order
		accepted []Order
		names    map[string]string
		want     string
	}{
		{name: "零值规则不限制", o: buy("600001", 5000, "manual")},
		{name: "熔断拒绝人工买入", rules: RiskRules{Halted: true, HaltReason: "测试"}, o: buy("600001", 100, "manual"), want: "全局熔断"},
		{name: "熔断拒绝跟单卖出", rules: RiskRules{Halted: true}, o: Order{Code: "600000", Kind: "stock", Side: Sell, Qty: 1000, Source: "strategy"}, want: "自动跟单"},
		{name: "熔断允许人工卖出降仓", rules: RiskRules{Halted: true}, o: sell},
		{name: "熔断允许人工确认的调仓卖出", rules: RiskRules{Halted: true}, o: Order{Code: "600000", Kind: "stock", Side: Sell, Qty: 1000, Source: "rebalance"}},
		{name: "单日买入金额未超", rules: RiskRules{MaxDailyBuy: 20000}, o: buy("600001", 1000, "manual"),
			history: []Order{today(buy("600001", 900, "manual"), StatusPending), today(buy("600001", 5000, "manual"), StatusCanceled)}},
		{name: "单日买入金额超限", rules: RiskRules{MaxDailyBuy: 20000}, o: buy("600001", 1200, "manual"),
			history: []Order{today(buy("600001", 900, "manual"), StatusPending)}, want: "单日上限"},
		{name: "单日买入金额含同批次", rules: RiskRules{MaxDailyBuy: 20000}, o: buy("600001", 1100, "manual"),
			accepted: []Order{buy("000002", 1000, "manual")}, want: "单日上限"},
		{name: "前一日委托不计入当日", rules: RiskRules{MaxDailyBuy: 20000, MaxDailyOrders: 1}, o: buy("600001", 1000, "manual"),
			history: []Order{{Code: "600001", Side: Buy, Qty: 5000, PlacedDate: "2026-01-05", Status: StatusFilled, Amount: 50000}}},
		{name: "单日笔数未超", rules: RiskRules{MaxDailyOrders: 2}, o: sell, history: []Order{today(buy("600001", 100, "manual"), StatusCanceled)}},
		{name: "单日笔数超限（已撤单也计数）", rules: RiskRules{MaxDailyOrders: 2}, o: sell,
			history: []Order{today(buy("600001", 100, "manual"), StatusCanceled)}, accepted: []Order{buy("000002", 100, "manual")}, want: "单日上限 2 笔"},
		{name: "持仓占比未超", rules: RiskRules{MaxPositionPct: 20}, o: buy("600000", 1000, "manual")},
		{name: "持仓占比超限（含已有持仓）", rules: RiskRules{MaxPositionPct: 20}, o: buy("600000", 1100, "manual"), want: "单标的上限"},
		{name: "持仓占比含待成交买单", rules: RiskRules{MaxPositionPct: 20}, o: buy("600000", 500, "manual"),
			history: []Order{{Code: "600000", Side: Buy, Qty: 600, PlacedDate: "2026-01-05", Status: StatusPending}}, want: "单标的上限"},
		{name: "持仓占比扣除同批次卖出", rules: RiskRules{MaxPositionPct: 20}, o: buy("600000", 1500, "manual"), accepted: []Order{{Code: "600000", Side: Sell, Qty: 1000}}},
		{name: "黑名单禁止买入", rules: RiskRules{Blacklist: []string{"600001"}}, o: buy("600001", 100, "manual"), want: "黑名单"},
		{name: "黑名单不限制卖出", rules: RiskRules{Blacklist: []string{"600000"}}, o: sell},
		{name: "白名单外禁止买入", rules: RiskRules{Whitelist: []string{"510300"}}, o: buy("600001", 100, "manual"), want: "白名单"},
		{name: "白名单内允许买入", rules: RiskRules{Whitelist: []string{"510300"}}, o: Order{Code: "510300", Kind: "fund", Side: Buy, Qty: 100, Source: "manual"}},
		{name: "ST 禁止买入", rules: RiskRules{RejectST: true}, o: buy("600001", 100, "manual"), names: map[string]string{"600001": "*ST 某某"}, want: "风险警示"},
		{name: "退市整理禁止买入", rules: RiskRules{RejectST: true}, o: buy("600001", 100, "manual"), names: map[string]string{"600001": "某某退"}, want: "风险警示"},
		{name: "非 ST 允许买入", rules: RiskRules{RejectST: true}, o: buy("600001", 100, "manual"), names: map[string]string{"600001": "浦发银行"}},
		{name: "未开启 ST 限制时允许", o: buy("600001", 100, "manual"), names: map[string]string{"600001": "ST 某某"}},
	}
	for _, c := range cases {
		err := riskCheck(t, c.rules, c.o, st, c.history, c.accepted, c.names)
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: want %q, got %v", c.name, c.want, err)
		}
	}
}

func TestRiskRulesValidateAndNormalize(t *testing.T) {
	r := RiskRules{Whitelist: []string{" 600000", "600000", "", "000001"}, HaltReason: "  x "}.Normalize()
	if strings.Join(r.Whitelist, ",") != "000001,600000" || r.Blacklist == nil || r.HaltReason != "x" {
		t.Fatalf("normalize: %+v", r)
	}
	for _, bad := range []RiskRules{{MaxDailyBuy: -1}, {MaxPositionPct: 101}, {MaxDailyOrders: -1}, {Blacklist: []string{"60000A"}}} {
		if bad.Validate() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if err := (RiskRules{MaxPositionPct: 30, MaxDailyBuy: 1e6, MaxDailyOrders: 20, Whitelist: []string{"600000"}}).Validate(); err != nil {
		t.Fatal(err)
	}
}

// v7 终审 P2-5：拦截原因里名称在前、代码在后，金额带千分位；取不到名称时只写代码。
func TestRiskRejectText(t *testing.T) {
	st := State{Cash: 1e6, Equity: 1e6}
	o := Order{Code: "600001", Kind: "stock", Side: Buy, Qty: 10000, Source: "manual"}
	for _, c := range []struct {
		rules RiskRules
		names map[string]string
		want  string
	}{
		{RiskRules{MaxDailyBuy: 50000}, nil, "当日累计买入约 0 元，加上本笔 100,000 元超过单日上限 50,000 元"},
		{RiskRules{Blacklist: []string{"600001"}}, map[string]string{"600001": "邯郸钢铁"}, "邯郸钢铁 600001 在风控黑名单中，禁止买入"},
		{RiskRules{Blacklist: []string{"600001"}}, nil, "600001 在风控黑名单中，禁止买入"},
		{RiskRules{RejectST: true}, map[string]string{"600001": "*ST 某某"}, "*ST 某某 600001 为风险警示或退市整理股，风控禁止买入"},
	} {
		if err := riskCheck(t, c.rules, o, st, nil, nil, c.names); err == nil || err.Error() != c.want {
			t.Errorf("got %v, want %q", err, c.want)
		}
	}
	p := DefaultParams()
	p.MaxOrderAmount = 50000
	in := CheckInput{Order: o, State: st, Price: 15.0093}
	if err := (BasicChecker{}).Check(in, p); err == nil || err.Error() != "单笔金额约 150,093 元，超过上限 50,000 元" {
		t.Errorf("got %v", err)
	}
	if got := PriceLimitRate("302132", "中航成飞"); got != .20 {
		t.Errorf("302 号段按创业板 20%%，得到 %v", got)
	}
}
