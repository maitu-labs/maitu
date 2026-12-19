package sim

import (
	"math"
	"reflect"
	"strings"
	"testing"

	ds "market-thermometer/internal/datasource"
)

// s3aState 是审计 S3a 的账户：4 只手工买入的个股（合计 30 万）+ 70 万现金。
func s3aState(extra ...Position) State {
	st := State{Cash: 700000, Positions: []Position{
		{Code: "000333", Kind: "stock", Qty: 1000, Price: 60, Value: 60000},
		{Code: "000651", Kind: "stock", Qty: 1500, Price: 40, Value: 60000},
		{Code: "000858", Kind: "stock", Qty: 600, Price: 150, Value: 90000},
		{Code: "002594", Kind: "stock", Qty: 300, Price: 300, Value: 90000},
	}}
	st.Positions = append(st.Positions, extra...)
	st.Equity = st.Cash
	for _, ps := range st.Positions {
		st.Equity += ps.Value
	}
	return st
}

var s3aPrices = map[string]float64{"000333": 60, "000651": 40, "000858": 150, "002594": 300, "510300": 4, "600000": 10}

func TestRebalanceScope(t *testing.T) {
	p := noSlip()
	etf := []Target{{Code: "510300", Kind: "fund", Weight: 1}}
	type want struct {
		code, side string
		qty        float64
	}
	cases := []struct {
		name    string
		st      State
		targets []Target
		scope   Scope
		want    []want
		check   func(t *testing.T, orders []Order)
	}{
		{
			name: "范围外持仓 0 卖单，买入不超过总资产 × 资金上限", st: s3aState(), targets: etf,
			scope: Scope{Codes: []string{"510300"}, Owned: map[string]float64{}, AllocPct: 0.3},
			// 100 万 × 30% × (1 − 0.5%) / 4 = 74,625 → 74,600 股
			want: []want{{"510300", Buy, 74600}},
			check: func(t *testing.T, orders []Order) {
				if amount := orders[0].Qty * 4; amount > 1e6*0.3 {
					t.Fatalf("买入金额 %.0f 超过资金上限", amount)
				}
			},
		},
		{
			name: "资金上限 × 目标仓位", st: s3aState(), targets: []Target{{Code: "510300", Kind: "fund", Weight: 0.5}},
			scope: Scope{Codes: []string{"510300"}, Owned: map[string]float64{}, AllocPct: 0.3},
			want:  []want{{"510300", Buy, 37300}}, // 100 万 × 30% × 50% × 0.995 / 4 = 37,312
		},
		{
			name:    "同一证券手工 + 策略，转空仓只卖名下",
			st:      s3aState(Position{Code: "510300", Kind: "fund", Qty: 30000, Price: 4, Value: 120000}),
			targets: []Target{{Code: "510300", Kind: "fund", Weight: 0}},
			scope:   Scope{Codes: []string{"510300"}, Owned: map[string]float64{"510300": 20000}, AllocPct: 0.3},
			want:    []want{{"510300", Sell, 20000}},
		},
		{
			name:    "同一证券手工 + 策略，加仓按目标市值 − 名下市值",
			st:      s3aState(Position{Code: "510300", Kind: "fund", Qty: 30000, Price: 4, Value: 120000}),
			targets: etf,
			scope:   Scope{Codes: []string{"510300"}, Owned: map[string]float64{"510300": 20000}, AllocPct: 0.3},
			// 总资产 112 万：112 万 × 30% × 0.995 = 334,320；减名下 8 万 → 254,320 / 4 = 63,580 → 63,500
			want: []want{{"510300", Buy, 63500}},
		},
		{
			name:    "名下数量不超过当前持仓（手工卖掉一部分后取小）",
			st:      s3aState(Position{Code: "510300", Kind: "fund", Qty: 5000, Price: 4, Value: 20000}),
			targets: []Target{{Code: "510300", Kind: "fund", Weight: 0}},
			scope:   Scope{Codes: []string{"510300"}, Owned: map[string]float64{"510300": 20000}, AllocPct: 0.3},
			want:    []want{{"510300", Sell, 5000}},
		},
		{
			name:    "送转后名下是零股：没卖光整个持仓时向下取整手",
			st:      s3aState(Position{Code: "600000", Kind: "stock", Qty: 2330, Price: 10, Value: 23300}),
			targets: []Target{{Code: "600000", Kind: "stock", Weight: 0}},
			scope:   Scope{Codes: []string{"600000"}, Owned: map[string]float64{"600000": 1330}, AllocPct: 0.3},
			want:    []want{{"600000", Sell, 1300}},
			check: func(t *testing.T, orders []Order) {
				if !strings.Contains(orders[0].Note, "剩余 30 股不足一手，未卖出") {
					t.Fatalf("清仓剩零股时应写明：%q", orders[0].Note)
				}
			},
		},
		{
			name:    "送转后名下就是全部持仓：零股一并卖出",
			st:      s3aState(Position{Code: "600000", Kind: "stock", Qty: 1330, Price: 10, Value: 13300}),
			targets: []Target{{Code: "600000", Kind: "stock", Weight: 0}},
			scope:   Scope{Codes: []string{"600000"}, Owned: map[string]float64{"600000": 1330}, AllocPct: 0.3},
			want:    []want{{"600000", Sell, 1330}},
		},
		{
			name: "现金不够时按可用资金买，不卖别的持仓来凑",
			st: func() State {
				st := s3aState()
				st.Cash, st.Equity = 10000, st.Equity-690000
				return st
			}(),
			targets: etf, scope: Scope{Codes: []string{"510300"}, Owned: map[string]float64{}, AllocPct: 0.3},
			want: []want{{"510300", Buy, 2400}}, // 目标约 9.2 万，现金只有 1 万：按可用资金取整手
		},
		{
			name:    "多因子：卖名下不在本期目标的，买本期目标，手工持仓不动",
			st:      s3aState(Position{Code: "600000", Kind: "stock", Qty: 1000, Price: 10, Value: 10000}),
			targets: []Target{{Code: "510300", Kind: "fund", Weight: 0.5}},
			scope:   Scope{Codes: []string{"600000", "510300"}, Owned: map[string]float64{"600000": 1000}, AllocPct: 0.3},
			want:    []want{{"600000", Sell, 1000}, {"510300", Buy, 37600}}, // 101 万 × 30% × 50% × 0.995 / 4 = 37,685
		},
		{
			name:    "目标组合不带确认：范围 = 目标，目标之外不动，持仓全部算它的",
			st:      s3aState(Position{Code: "510300", Kind: "fund", Qty: 100000, Price: 4, Value: 400000}),
			targets: []Target{{Code: "510300", Kind: "fund", Weight: 0.2}},
			scope:   Scope{Codes: []string{"510300"}},
			want:    []want{{"510300", Sell, 30300}}, // 140 万 × 20% × 0.995 = 278,600；持有 40 万 → 卖 121,400 / 4 = 30,350 → 30,300
		},
		{
			name:    "只买不卖（未保存的策略）：不卖，买入按范围内全部持仓算差额",
			st:      s3aState(Position{Code: "510300", Kind: "fund", Qty: 30000, Price: 4, Value: 120000}),
			targets: etf, scope: Scope{Codes: []string{"510300"}, AllocPct: 0.3, BuyOnly: true},
			want: []want{{"510300", Buy, 53500}}, // 334,320 − 120,000 = 214,320 / 4 = 53,580
		},
		{
			name: "只买不卖且目标为 0：没有委托", st: s3aState(Position{Code: "510300", Kind: "fund", Qty: 30000, Price: 4, Value: 120000}),
			targets: []Target{{Code: "510300", Kind: "fund", Weight: 0}}, scope: Scope{Codes: []string{"510300"}, BuyOnly: true},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			orders, err := Rebalance(c.st, c.targets, s3aPrices, p, c.scope)
			if err != nil {
				t.Fatal(err)
			}
			var got []want
			for _, o := range orders {
				got = append(got, want{o.Code, o.Side, o.Qty})
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("orders = %+v, want %+v", got, c.want)
			}
			for _, o := range orders {
				if !c.scope.Contains(o.Code) && !slicesHasTarget(c.targets, o.Code) {
					t.Fatalf("范围外证券出现委托：%+v", o)
				}
			}
			if c.check != nil {
				c.check(t, orders)
			}
			checkBatchAffordable(t, c.st, orders, p)
			// 买入总花费不超过（现金 + 本批卖出所得）×（1 − CashBuffer），给次日收盘价上涨留余地
			avail, spend := c.st.Cash, 0.0
			for _, o := range orders {
				_, amount, fee := orderAmounts(o, s3aPrices[o.Code], p)
				if o.Side == Sell {
					avail += amount - fee
				} else {
					spend += amount + fee
				}
			}
			if spend > avail*(1-CashBuffer)+1e-6 {
				t.Fatalf("买入花费 %.2f 超过可用资金留缓冲后的 %.2f", spend, avail*(1-CashBuffer))
			}
		})
	}
}

func slicesHasTarget(ts []Target, code string) bool {
	for _, t := range ts {
		if t.Code == code {
			return true
		}
	}
	return false
}

// checkBatchAffordable 用提交时的同一套 BasicChecker 逐笔核对：限定范围的调仓不能因为资金或可卖数量被整批拒绝。
func checkBatchAffordable(t *testing.T, st State, orders []Order, p Params) {
	t.Helper()
	var accepted []Order
	for _, o := range orders {
		in := NewCheckInput(o, st, nil, accepted, s3aPrices, p)
		if err := (BasicChecker{}).Check(in, p); err != nil {
			t.Fatalf("委托 %+v 过不了风控：%v", o, err)
		}
		accepted = append(accepted, o)
	}
}

// 范围为空（零值）时与旧行为一致：目标之外的持仓全部卖出。
func TestRebalanceEmptyScopeKeepsLegacyBehavior(t *testing.T) {
	p := noSlip()
	st := s3aState()
	targets := []Target{{Code: "510300", Kind: "fund", Weight: 1}}
	got, err := Rebalance(st, targets, s3aPrices, p, Scope{})
	if err != nil {
		t.Fatal(err)
	}
	legacy, _ := rebalanceAll(st, targets, s3aPrices, p)
	if !reflect.DeepEqual(got, legacy) || len(got) != 5 || got[0].Note != "目标中没有，全部卖出" {
		t.Fatalf("empty scope changed legacy behavior: %+v", got)
	}
	if _, err := Rebalance(st, targets, s3aPrices, p, Scope{Codes: []string{"510300"}, AllocPct: 1.5}); err == nil {
		t.Fatal("资金上限超过 100% 被接受")
	}
}

// 名下数量的压缩是持久的：策略买的被手工卖掉后，手工再买进的不算回策略名下；两条策略按比例压缩。
func TestStrategyHoldingsClampIsSticky(t *testing.T) {
	days := []string{"2026-01-05", "2026-01-06", "2026-01-07", "2026-01-08"}
	in := Input{Start: days[0], Calendar: days, Bars: map[string][]ds.StockBar{"510300": {{Date: days[0], Close: 4, Mult: 1}}}}
	cases := []struct {
		name   string
		orders []Order
		want   map[string]map[string]float64
	}{
		{"策略买入后手工全部卖出、再手工买入：名下为 0", []Order{
			{ID: 1, Code: "510300", Side: Buy, Qty: 20000, Status: StatusFilled, FillDate: days[1], StrategyKey: "cs:1"},
			{ID: 2, Code: "510300", Side: Sell, Qty: 20000, Status: StatusFilled, FillDate: days[2]},
			{ID: 3, Code: "510300", Side: Buy, Qty: 10000, Status: StatusFilled, FillDate: days[3]},
		}, map[string]map[string]float64{}},
		{"手工 + 策略，手工卖掉一部分：名下取小", []Order{
			{ID: 1, Code: "510300", Side: Buy, Qty: 10000, Status: StatusFilled, FillDate: days[1]},
			{ID: 2, Code: "510300", Side: Buy, Qty: 20000, Status: StatusFilled, FillDate: days[1], StrategyKey: "cs:1"},
			{ID: 3, Code: "510300", Side: Sell, Qty: 15000, Status: StatusFilled, FillDate: days[2]},
			{ID: 4, Code: "510300", Side: Buy, Qty: 10000, Status: StatusFilled, FillDate: days[3]},
		}, map[string]map[string]float64{"cs:1": {"510300": 15000}}},
		{"两条策略同一证券，被手工卖掉时按比例压缩", []Order{
			{ID: 1, Code: "510300", Side: Buy, Qty: 3000, Status: StatusFilled, FillDate: days[1], StrategyKey: "cs:1"},
			{ID: 2, Code: "510300", Side: Buy, Qty: 1000, Status: StatusFilled, FillDate: days[1], StrategyKey: "mf:2"},
			{ID: 3, Code: "510300", Side: Sell, Qty: 2000, Status: StatusFilled, FillDate: days[2]},
		}, map[string]map[string]float64{"cs:1": {"510300": 1500}, "mf:2": {"510300": 500}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := StrategyHoldings(in, c.orders); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("holdings = %v, want %v", got, c.want)
			}
		})
	}
}

func TestStrategyHoldingsReplaysFillsAndSplits(t *testing.T) {
	days := []string{"2026-01-05", "2026-01-06", "2026-01-07", "2026-01-08"}
	in := Input{Start: days[0], Calendar: days, Bars: map[string][]ds.StockBar{
		"600000": {{Date: days[0], Close: 10, Mult: 1}, {Date: days[1], Close: 10, Mult: 1}, {Date: days[2], Close: 8, Mult: 1.3}, {Date: days[3], Close: 8, Mult: 1}},
		"510300": {{Date: days[0], Close: 4, Mult: 1}, {Date: days[3], Close: 4, Mult: 1}},
	}}
	orders := []Order{
		{ID: 1, Code: "600000", Side: Buy, Qty: 1000, Status: StatusFilled, FillDate: days[1], StrategyKey: "cs:1"},
		{ID: 2, Code: "600000", Side: Buy, Qty: 1000, Status: StatusFilled, FillDate: days[1]},                        // 手工
		{ID: 3, Code: "600000", Side: Buy, Qty: 500, Status: StatusRejected, FillDate: days[1], StrategyKey: "cs:1"},  // 被拒不算
		{ID: 4, Code: "600000", Side: Buy, Qty: 500, Status: StatusPending, PlacedDate: days[3], StrategyKey: "cs:1"}, // 未成交不算
		{ID: 5, Code: "600000", Side: Sell, Qty: 300, Status: StatusFilled, FillDate: days[3], StrategyKey: "cs:1"},   // 送转后卖出
		{ID: 6, Code: "510300", Side: Buy, Qty: 2000, Status: StatusFilled, FillDate: days[3], StrategyKey: "mf:2"},
		{ID: 7, Code: "159915", Side: Sell, Qty: 500, Status: StatusFilled, FillDate: days[3], StrategyKey: "mf:3"}, // 卖超不出现负数
		{ID: 8, Code: "600000", Side: Buy, Qty: 100, Status: StatusFilled, FillDate: days[2], StrategyKey: "cs:1"},  // 除权当日：先除权再成交
	}
	got := StrategyHoldings(in, orders)
	want := map[string]map[string]float64{
		"cs:1": {"600000": 1000*1.3 + 100 - 300},
		"mf:2": {"510300": 2000},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("holdings = %v, want %v", got, want)
	}
	scope := Scope{Codes: []string{"600000"}, Owned: got["cs:1"]}
	if q := scope.OwnedQty("600000", 900); q != 900 {
		t.Fatalf("名下数量应不超过当前持仓：%v", q)
	}
	if q := scope.OwnedQty("510300", 2000); q != 0 {
		t.Fatalf("范围外证券不算名下：%v", q)
	}
	if q := (Scope{Codes: []string{"600000"}}).OwnedQty("600000", 900); math.Abs(q-900) > 1e-9 {
		t.Fatalf("Owned 为 nil 时范围内持仓全部算它的：%v", q)
	}
}
