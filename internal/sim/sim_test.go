package sim

import (
	"math"
	"strings"
	"testing"

	ds "market-thermometer/internal/datasource"
)

var cal = []string{"2026-01-05", "2026-01-06", "2026-01-07", "2026-01-08", "2026-01-09", "2026-01-12", "2026-01-13", "2026-01-14"}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func flat(price float64, skip ...string) []ds.StockBar {
	var out []ds.StockBar
	for _, d := range cal {
		if !strings.Contains(strings.Join(skip, ","), d) {
			out = append(out, ds.StockBar{Date: d, Close: price, Mult: 1})
		}
	}
	return out
}

func noSlip() Params {
	p := DefaultParams()
	p.SlippageBps = 0
	p.CheckPriceLimit = false
	return p
}

func TestBuyFeesAndTPlus1(t *testing.T) {
	in := Input{Start: "2026-01-05", Cash: 100000, Params: DefaultParams(), Calendar: cal,
		Bars: map[string][]ds.StockBar{"600000": flat(10)},
		Orders: []Order{
			{ID: 1, Code: "600000", Kind: "stock", Side: Buy, Qty: 1000, PlacedDate: "2026-01-05", Status: StatusPending},
			{ID: 2, Code: "600000", Kind: "stock", Side: Sell, Qty: 1000, PlacedDate: "2026-01-05", Status: StatusPending}, // 同日成交：T+1 不可卖
			{ID: 3, Code: "600000", Kind: "stock", Side: Sell, Qty: 500, PlacedDate: "2026-01-06", Status: StatusPending},
		}}
	orders, st := Replay(in)
	b, s1, s2 := orders[0], orders[1], orders[2]
	// 买入：01-06 收盘 10 × (1+5bp) = 10.005，金额 10005，佣金 max(2.50, 5) = 5
	if b.Status != StatusFilled || b.FillDate != "2026-01-06" || !near(b.FillPrice, 10.005) || !near(b.Fee, 5) {
		t.Fatalf("buy: %+v", b)
	}
	if s1.Status != StatusRejected || !strings.Contains(s1.Reason, "可卖数量不足") {
		t.Fatalf("T+1 sell: %+v", s1)
	}
	// 卖出：01-07 9.995 × 500 = 4997.5，佣金 5 + 印花税 2.49875 → 7.50
	if s2.Status != StatusFilled || s2.FillDate != "2026-01-07" || !near(s2.Fee, 7.5) {
		t.Fatalf("sell: %+v", s2)
	}
	if len(st.Positions) != 1 || st.Positions[0].Qty != 500 {
		t.Fatalf("positions: %+v", st.Positions)
	}
	wantCash := 100000 - 10005 - 5 + 4997.5 - 7.5
	if !near(st.Cash, wantCash) || !near(st.Equity, wantCash+500*10) {
		t.Fatalf("cash %v equity %v", st.Cash, st.Equity)
	}
	// 已实现：卖出所得 4990 − 一半成本 5005 = −15
	if !near(st.Realized, 4997.5-7.5-5005) {
		t.Fatalf("realized %v", st.Realized)
	}
	if len(st.Curve) != len(cal) || st.AsOf != "2026-01-14" {
		t.Fatalf("curve %d %s", len(st.Curve), st.AsOf)
	}
}

func TestSuspensionExpireAndReject(t *testing.T) {
	p := noSlip()
	p.ExpireDays = 3
	in := Input{Start: "2026-01-05", Cash: 10000, Params: p, Calendar: cal,
		Bars: map[string][]ds.StockBar{
			"600001": flat(10, "2026-01-06", "2026-01-07"),                             // 停牌两天后复牌：顺延成交
			"600002": flat(10, "2026-01-06", "2026-01-07", "2026-01-08", "2026-01-09"), // 停牌超过 3 天：过期
			"600003": flat(10),
		},
		Orders: []Order{
			{ID: 1, Code: "600001", Kind: "stock", Side: Buy, Qty: 100, PlacedDate: "2026-01-05", Status: StatusPending},
			{ID: 2, Code: "600002", Kind: "stock", Side: Buy, Qty: 100, PlacedDate: "2026-01-05", Status: StatusPending},
			{ID: 3, Code: "600003", Kind: "stock", Side: Buy, Qty: 1000, PlacedDate: "2026-01-05", Status: StatusPending}, // 资金不足
			{ID: 4, Code: "600003", Kind: "stock", Side: Buy, Qty: 150, PlacedDate: "2026-01-05", Status: StatusPending},  // 非整手
		}}
	orders, _ := Replay(in)
	if orders[0].Status != StatusFilled || orders[0].FillDate != "2026-01-08" {
		t.Fatalf("suspended then filled: %+v", orders[0])
	}
	if orders[1].Status != StatusExpired {
		t.Fatalf("expired: %+v", orders[1])
	}
	if orders[2].Status != StatusRejected || !strings.Contains(orders[2].Reason, "资金不足") {
		t.Fatalf("no cash: %+v", orders[2])
	}
	if orders[3].Status != StatusRejected || !strings.Contains(orders[3].Reason, "整数倍") {
		t.Fatalf("odd lot: %+v", orders[3])
	}
}

func TestExRightsAndFrozenFills(t *testing.T) {
	bars := flat(10)
	bars[3] = ds.StockBar{Date: "2026-01-08", Close: 5, Mult: 2} // 10 送 10：持股翻倍，价格减半
	for i := 4; i < len(bars); i++ {
		bars[i].Close = 5
	}
	in := Input{Start: "2026-01-05", Cash: 10000, Params: noSlip(), Calendar: cal, Bars: map[string][]ds.StockBar{"600000": bars},
		Orders: []Order{
			{ID: 1, Code: "600000", Kind: "stock", Side: Buy, Qty: 500, PlacedDate: "2026-01-05", Status: StatusPending},
			{ID: 2, Code: "600000", Kind: "stock", Side: Sell, Qty: 1000, PlacedDate: "2026-01-12", Status: StatusPending}, // 送转后全部卖出
		}}
	orders, st := Replay(in)
	if orders[1].Status != StatusFilled || len(st.Positions) != 0 {
		t.Fatalf("sell after split: %+v %+v", orders[1], st.Positions)
	}
	// 除权前后净值连续：01-07 与 01-08 的权益相同（价格没变动，只有费用）
	if !near(st.Curve[2].Equity, st.Curve[3].Equity) {
		t.Fatalf("equity jump on ex-date: %v → %v", st.Curve[2].Equity, st.Curve[3].Equity)
	}
	// 已成交的委托：数据事后修正不改变成交价
	in.Orders = orders
	in.Bars["600000"][1].Close = 99
	again, _ := Replay(in)
	if again[0].FillPrice != orders[0].FillPrice {
		t.Fatalf("filled order re-priced: %v → %v", orders[0].FillPrice, again[0].FillPrice)
	}
}

func TestRebalanceAndChecks(t *testing.T) {
	p := noSlip()
	st := State{Cash: 50000, Equity: 100000, Positions: []Position{
		{Code: "600000", Kind: "stock", Qty: 3000, Price: 10, Value: 30000},
		{Code: "600001", Kind: "stock", Qty: 2050, Price: 10, Value: 20500},
	}}
	prices := map[string]float64{"600000": 10, "600001": 10, "510300": 4}
	orders, err := Rebalance(st, []Target{{Code: "600000", Kind: "stock", Weight: 0.1}, {Code: "510300", Kind: "fund", Weight: 0.5}}, prices, p, Scope{})
	if err != nil {
		t.Fatal(err)
	}
	// 先卖：600001 全部（含零股）、600000 卖到约 10%；再买 510300
	if len(orders) != 3 || orders[0].Side != Sell || orders[1].Side != Sell || orders[2].Code != "510300" {
		t.Fatalf("orders: %+v", orders)
	}
	if orders[1].Code != "600001" || orders[1].Qty != 2050 || orders[0].Qty != 2000 || orders[2].Qty != 12400 {
		t.Fatalf("qty: %+v", orders)
	}
	if _, err := Rebalance(st, []Target{{Code: "600000", Weight: 0.7}, {Code: "510300", Weight: 0.5}}, prices, p, Scope{}); err == nil {
		t.Fatal("weights over 100% accepted")
	}

	pending := []Order{{Code: "600000", Side: Sell, Qty: 2500}, {Code: "510300", Side: Buy, Qty: 10000}}
	cases := []struct {
		o    Order
		want string
	}{
		{Order{Code: "600000", Side: Sell, Qty: 600}, "可卖数量不足"}, // 3000 − 待卖 2500 = 500
		{Order{Code: "600000", Side: Sell, Qty: 500}, ""},       // 卖出全部可卖（不是整手倍数也行）
		{Order{Code: "600001", Side: Sell, Qty: 150}, "整数倍"},    // 部分卖出须整手
		{Order{Code: "600000", Side: Buy, Qty: 1100}, "可用资金不足"}, // 50000 − 待买 40000 = 10000
		{Order{Code: "600000", Side: Buy, Qty: 900}, ""},
		{Order{Code: "600009", Side: Buy, Qty: 100}, "没有该证券的日线"},
		{Order{Code: "600000", Side: "x", Qty: 100}, "方向"},
	}
	for _, c := range cases {
		err := CheckAll(NewCheckInput(c.o, st, pending, nil, prices, p), p)
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%+v: want %q, got %v", c.o, c.want, err)
		}
	}
	p.MaxOrderAmount = 5000
	if err := CheckAll(NewCheckInput(Order{Code: "600000", Side: Buy, Qty: 600}, st, nil, nil, prices, p), p); err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("max amount: %v", err)
	}
}

func TestSameBatchSellCanFundRebalanceBuy(t *testing.T) {
	p := DefaultParams()
	st := State{Cash: 500, Equity: 10500, Positions: []Position{{Code: "510300", Kind: "fund", Qty: 1000}}}
	sell := Order{Code: "510300", Kind: "fund", Side: Sell, Qty: 1000}
	buy := Order{Code: "510500", Kind: "fund", Side: Buy, Qty: 1000}
	prices := map[string]float64{"510300": 10, "510500": 10}
	if err := CheckAll(NewCheckInput(buy, st, nil, []Order{sell}, prices, p), p); err != nil {
		t.Fatalf("rebalance buy should pass after same-batch sale: %v", err)
	}
	if err := CheckAll(NewCheckInput(buy, st, []Order{sell}, nil, prices, p), p); err == nil {
		t.Fatal("buy spent proceeds from a different batch")
	}
	dates := []string{"2026-11-25", "2026-11-26", "2026-11-27"}
	initial := Order{ID: 1, Code: "510300", Kind: "fund", Side: Buy, Qty: 1000, Status: StatusFilled, FillDate: dates[0], Amount: 10000, FillPrice: 10}
	sell.ID, buy.ID = 2, 3
	sell.PlacedDate, buy.PlacedDate = dates[1], dates[1]
	sell.Status, buy.Status = StatusPending, StatusPending
	input := Input{Start: dates[0], Cash: 10500, Params: p, Calendar: dates, Orders: []Order{initial, sell, buy}, Bars: map[string][]ds.StockBar{
		"510300": {{Date: dates[0], Close: 10, Mult: 1}, {Date: dates[2], Close: 10, Mult: 1}},
		"510500": {{Date: dates[2], Close: 10, Mult: 1}},
	}}
	orders, _ := Replay(input)
	if orders[1].Status != StatusFilled || orders[2].Status != StatusFilled {
		t.Fatalf("rebalance did not fill: %+v", orders)
	}
	input.Bars["510300"] = input.Bars["510300"][:1]
	orders, state := Replay(input)
	if orders[2].Status != StatusRejected || state.Cash != 500 {
		t.Fatalf("actual buying power ignored after missing sale: %+v, cash=%v", orders, state.Cash)
	}
}

func TestSimulationUsesBoardLimitsAndRoundedPrice(t *testing.T) {
	if !DefaultParams().CheckPriceLimit {
		t.Error("new accounts must check price limits by default")
	}
	for _, tt := range []struct {
		code, name  string
		prev, close float64
		want        string
		before      bool // 主板 ST 放宽之前
	}{
		{code: "600000", prev: 10, close: 10.99, want: StatusFilled},
		{code: "600000", prev: .31, close: .34, want: StatusExpired},
		{code: "300001", prev: 10, close: 11.99, want: StatusFilled},
		{code: "688001", prev: 10, close: 12, want: StatusExpired},
		{code: "920001", prev: 10, close: 12.50, want: StatusFilled},
		{code: "830001", prev: 10, close: 13, want: StatusExpired},
		{code: "600000", name: "*ST 测试", prev: 10, close: 10.5, want: StatusExpired, before: true},
		{code: "600000", name: "ST 测试", prev: 10, close: 10.49, want: StatusFilled, before: true},
		{code: "600000", name: "*ST 测试", prev: 10, close: 10.5, want: StatusFilled},
		{code: "600000", name: "ST 测试", prev: 10, close: 11, want: StatusExpired},
	} {
		p := noSlip()
		p.CheckPriceLimit, p.ExpireDays = true, 1
		dates := []string{"2026-11-26", "2026-11-27"}
		if tt.before { // 主板 ST 放宽之前
			dates = []string{"2026-07-02", "2026-07-03"}
		}
		result, _ := Replay(Input{Start: dates[0], Cash: 10000, Params: p, Calendar: dates,
			Names:  map[string]string{tt.code: tt.name},
			Bars:   map[string][]ds.StockBar{tt.code: {{Date: dates[0], Close: tt.prev, Mult: 1}, {Date: dates[1], Close: tt.close, Mult: 1}}},
			Orders: []Order{{ID: 1, Code: tt.code, Kind: "stock", Side: Buy, Qty: 100, PlacedDate: dates[0], Status: StatusPending}}})
		if result[0].Status != tt.want {
			t.Errorf("%s %.2f -> %.2f got %s, want %s", tt.code, tt.prev, tt.close, result[0].Status, tt.want)
		}
	}
	if !AtPriceLimit("600000", "ST 测试", "2026-07-03", Sell, 10, 4.75, 2) || AtPriceLimit("600000", "ST 测试", "2026-07-03", Sell, 10, 4.76, 2) {
		t.Fatal("incorrect split-adjusted ST down-limit price")
	}
}

func TestAtPriceLimitUsesIntegerCentRounding(t *testing.T) {
	if !AtPriceLimit("600000", "", "2026-11-27", Buy, 1.15, 1.27, 1) || AtPriceLimit("600000", "", "2026-11-27", Buy, 1.15, 1.26, 1) {
		t.Fatal("1.15 * 1.10 must round to a 1.27 limit-up price")
	}
	for prevUnits := int64(100); prevUnits <= 20000; prevUnits++ {
		up := (prevUnits*110 + 50) / 100
		down := (prevUnits*90 + 50) / 100
		if AtPriceLimit("600000", "", "2026-11-27", Buy, float64(prevUnits)/100, float64(up-1)/100, 1) || !AtPriceLimit("600000", "", "2026-11-27", Buy, float64(prevUnits)/100, float64(up)/100, 1) {
			t.Fatalf("buy limit mismatch at %.2f -> %d", float64(prevUnits)/100, up)
		}
		if AtPriceLimit("600000", "", "2026-11-27", Sell, float64(prevUnits)/100, float64(down+1)/100, 1) || !AtPriceLimit("600000", "", "2026-11-27", Sell, float64(prevUnits)/100, float64(down)/100, 1) {
			t.Fatalf("sell limit mismatch at %.2f -> %d", float64(prevUnits)/100, down)
		}
	}
}

func TestSTBoardLimitUsesBoardBeforeSTRate(t *testing.T) {
	if AtPriceLimit("300001", "ST 创业板", "2026-11-27", Buy, 10, 10.8, 1) {
		t.Fatal("ST创业板 should not use the 5% main-board limit")
	}
	if !AtPriceLimit("300001", "ST 创业板", "2026-11-27", Buy, 10, 12, 1) {
		t.Fatal("ST创业板 should use the 20% board limit")
	}
}

func TestSTBeijingBoardKeepsThirtyPercentLimit(t *testing.T) {
	if AtPriceLimit("830001", "ST 北交所", "2026-11-27", Buy, 10, 10.5, 1) {
		t.Fatal("ST北交所 should not use the main-board 5% limit")
	}
	if !AtPriceLimit("830001", "ST 北交所", "2026-11-27", Buy, 10, 13, 1) {
		t.Fatal("ST北交所 should retain the 30% board limit")
	}
}

func TestPriceLimitRateOnHistory(t *testing.T) {
	for _, c := range []struct {
		code, name, date string
		want             float64
	}{
		{"300750", "宁德时代", "2020-08-21", 0.10},
		{"300750", "宁德时代", "2020-08-24", 0.20},
		{"300001", "*ST 某某", "2019-01-02", 0.05},
		{"300001", "*ST 某某", "2024-01-02", 0.20},
		{"600519", "贵州茅台", "2010-01-04", 0.10},
		{"688981", "中芯国际", "2021-01-04", 0.20},
		{"600000", "ST 某某", "2015-01-05", 0.05},
		// 主板 ST、*ST：2026-07-06 起 10%
		{"600000", "ST 某某", "2026-07-03", 0.05},
		{"600000", "ST 某某", "2026-07-06", 0.10},
		{"002514", "*ST宝馨", "2026-07-03", 0.05},
		{"002514", "*ST宝馨", "2026-07-06", 0.10},
		{"000001", "平安银行", "2026-07-03", 0.10},
		{"600000", "ST 某某", "", 0.10}, // 现行规则
		// 创业板、科创板、北交所的 ST 前后都按板块幅度
		{"300001", "ST 某某", "2026-07-03", 0.20},
		{"300001", "ST 某某", "2026-07-06", 0.20},
		{"688001", "*ST 某某", "2026-07-03", 0.20},
		{"688001", "*ST 某某", "2026-07-06", 0.20},
		{"920001", "ST 某某", "2026-07-03", 0.30},
		{"920001", "ST 某某", "2026-07-06", 0.30},
		// 场内基金：只跟踪创业板、科创板股票的是 20%，2020-08-24 之前是 10%
		{"159915", "创业板ETF易方达", "2026-12-24", 0.20},
		{"159915", "创业板ETF易方达", "2020-08-21", 0.10},
		{"159915", "创业板ETF易方达", "2020-08-24", 0.20},
		{"588000", "科创50ETF华夏", "2026-12-24", 0.20},
		{"589000", "", "2026-12-24", 0.20}, // 沪市按号段，没有名称也认得
		{"506000", "科创板基金", "2026-12-24", 0.20},
		{"159781", "科创创业ETF易方达", "", 0.20},
		{"159782", "双创50ETF银华", "", 0.20},
		{"159370", "创50ETF工银", "", 0.20},
		{"159804", "创中盘88ETF国寿", "", 0.20},
		{"160223", "创业板LOF", "", 0.20},
		{"166027", "中欧创业定开", "", 0.20},
		// 名称相近、实际是 10% 的
		{"510300", "沪深300ETF华泰柏瑞", "2026-12-24", 0.10},
		{"501080", "科创主题投资基金LOF", "2026-12-24", 0.10},
		{"551000", "科创债ETF博时", "2026-12-24", 0.10},
		{"159110", "科创债ETF万家", "2026-12-24", 0.10},
		{"159335", "央企科创ETF融通", "2026-12-24", 0.10},
		{"159992", "创新药ETF银华", "2026-12-24", 0.10},
		{"159537", "信创ETF国泰", "2026-12-24", 0.10},
		{"159918", "中创400ETF嘉实", "2026-12-24", 0.10},
		{"159915", "", "2026-12-24", 0.10}, // 深市没有名称时认不出
	} {
		if got := PriceLimitRateOn(c.code, c.name, c.date); got != c.want {
			t.Fatalf("PriceLimitRateOn(%s,%s,%s) = %v, want %v", c.code, c.name, c.date, got, c.want)
		}
	}
}

// 主板 ST 跌 5%–10%：2026-07-06 起没到跌停，能卖出；之前是跌停，卖不出去。
func TestReplaySellsMainBoardSTBelowOldLimit(t *testing.T) {
	for _, tt := range []struct {
		days  [3]string
		close float64
		want  string
	}{
		{[3]string{"2026-07-06", "2026-07-07", "2026-07-08"}, 9.30, StatusFilled},
		{[3]string{"2026-07-06", "2026-07-07", "2026-07-08"}, 9.00, StatusExpired},
		{[3]string{"2026-07-01", "2026-07-02", "2026-07-03"}, 9.50, StatusExpired},
	} {
		p := noSlip()
		p.CheckPriceLimit, p.ExpireDays = true, 1
		d := tt.days
		orders, _ := Replay(Input{Start: d[0], Cash: 10000, Params: p, Calendar: d[:],
			Names: map[string]string{"600000": "*ST 测试"},
			Bars:  map[string][]ds.StockBar{"600000": {{Date: d[0], Close: 10, Mult: 1}, {Date: d[1], Close: 10, Mult: 1}, {Date: d[2], Close: tt.close, Mult: 1}}},
			Orders: []Order{
				{ID: 1, Code: "600000", Kind: "stock", Side: Buy, Qty: 100, PlacedDate: d[0], Status: StatusPending},
				{ID: 2, Code: "600000", Kind: "stock", Side: Sell, Qty: 100, PlacedDate: d[1], Status: StatusPending},
			}})
		if orders[0].Status != StatusFilled || orders[1].Status != tt.want {
			t.Errorf("%s 收 %.2f：买 %s，卖 %s（应为 %s）%s", d[2], tt.close, orders[0].Status, orders[1].Status, tt.want, orders[1].Reason)
		}
	}
}

// 创业板 ETF 涨 10% 不是涨停，涨到 20% 才是；价格按 3 位小数。数字取自 2026-12-24 的实际涨跌停价。
func TestAtPriceLimitWideFund(t *testing.T) {
	for _, c := range []struct {
		code, name, side string
		prev, close      float64
		want             bool
	}{
		{"159915", "创业板ETF易方达", Buy, 2.243, 2.467, false},
		{"159915", "创业板ETF易方达", Buy, 2.243, 2.692, true},
		{"159915", "创业板ETF易方达", Sell, 2.243, 1.794, true},
		{"588000", "科创50ETF华夏", Buy, 1.317, 1.449, false},
		{"588000", "科创50ETF华夏", Buy, 1.317, 1.580, true},
		{"510300", "沪深300ETF华泰柏瑞", Buy, 4.003, 4.403, true},
	} {
		if got := AtPriceLimit(c.code, c.name, "2026-12-24", c.side, c.prev, c.close, 1); got != c.want {
			t.Fatalf("%+v: got %v", c, got)
		}
	}
}

func TestSellAllAfterRepeatedDistributions(t *testing.T) {
	for _, mult := range []float64{1.023456, 1.023451} {
		bars := flat(10)
		bars[2].Mult, bars[3].Mult = mult, mult
		in := Input{Cash: 10000, Params: noSlip(), Calendar: cal[:4], Bars: map[string][]ds.StockBar{"600000": bars},
			Orders: []Order{{ID: 1, Code: "600000", Kind: "stock", Side: Buy, Qty: 100, PlacedDate: cal[0], Status: StatusPending, StrategyKey: "a"}}}
		filled, st := Replay(in)
		qty := st.Positions[0].Qty
		sell := Order{ID: 2, Code: "600000", Kind: "stock", Side: Sell, Qty: qty, PlacedDate: cal[3], Status: StatusPending, StrategyKey: "a"}
		if err := CheckAll(CheckInput{Order: sell, State: st, Price: 10}, in.Params); err != nil {
			t.Fatal(err)
		}
		in.Calendar = cal[:5]
		in.Orders = append(filled, sell)
		got, closed := Replay(in)
		if got[1].Status != StatusFilled || len(closed.Positions) != 0 || !near(closed.Realized, closed.Cash-in.Cash) || len(StrategyHoldings(in, got)) != 0 {
			t.Errorf("mult=%g sale=%+v state=%+v", mult, got[1], closed)
		}
		in.Orders = got
		again, replayed := Replay(in)
		if again[1] != got[1] || !near(replayed.Realized, closed.Realized) {
			t.Fatal("saved fill changed")
		}
		// 两个策略共持时，不能用全卖规则卖掉一个策略的零股。
		second := filled[0]
		second.ID, second.StrategyKey = 3, "b"
		in.Orders = append(in.Orders[:1], sell, second)
		got, shared := Replay(in)
		if got[1].Status != StatusRejected || len(StrategyHoldings(in, got)) != 2 || !near(shared.Positions[0].Qty, round(200*mult*mult, 4)) {
			t.Fatalf("shared: %+v", got)
		}
	}
}

func TestSimMarkAtCloseOnEntryAndReentry(t *testing.T) {
	in := Input{Cash: 10000, Params: DefaultParams(), Calendar: cal[:5], Bars: map[string][]ds.StockBar{"600000": flat(10, cal[4])}}
	for i, side := range []string{Buy, Sell, Buy} {
		in.Orders = append(in.Orders, Order{ID: int64(i + 1), Code: "600000", Kind: "stock", Side: side, Qty: 100, PlacedDate: cal[i], Status: StatusPending})
	}
	orders, st := Replay(in)
	if !near(st.Curve[1].Equity, 9994.5) || !near(st.Curve[3].Equity, st.Curve[2].Cash-5.5) || st.Positions[0].Price != 10 || !near(st.Equity, st.Curve[3].Equity) {
		t.Fatalf("state=%+v", st)
	}
	in.Orders = orders
	saved, replayed := Replay(in)
	if saved[0] != orders[0] || saved[0].FillPrice != 10.005 || !near(replayed.Curve[1].Equity, 9994.5) {
		t.Fatalf("orders=%+v replay=%+v", saved, replayed)
	}
}
