package web

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// v7 W6：今日页“我的今天”的持仓合计（市值、今日盈亏、总资产、仓位）在抽成共享函数前后逐字段不变。
// 这组用例先在未改动的代码上跑绿，再做抽取（方案 5.1 第 1 条）。

// holdingsFixture 建一个模拟盘账户：今天之前倒数第 3 个工作日提交买入 600000 1000 股、510300 10000 份，下一个工作日收盘成交；
// 本地最近收盘（今天之前最后一个工作日）分别是 10.2 与 4.05。日期取最近几天，好让估值护栏拿本地收盘核对（超过 15 天不核对）。
// 报价由 quotes 决定（可在用例里替换）。
type holdingsFixture struct {
	srv     *Server
	st      *store.Store
	account int64
	quotes  map[string]LiveQuote // 代码 → 报价；不在表里的视为取不到
}

func newHoldingsFixture(t *testing.T) *holdingsFixture {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "holdings.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	srv := New(Options{PasswordHash: string(hash)}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	// 全市场扫描不启动（快照为空），涨跌只来自注入的报价
	srv.home.market.SetNewClient(func() tdx.MarketScanClient { return fakeHomeScan{} })
	srv.home.market.Start(func(func(context.Context)) bool { return true })
	f := &holdingsFixture{srv: srv, st: st, quotes: map[string]LiveQuote{}}
	srv.home.quotes = func(ctx context.Context, items []keyedQuote, now time.Time) (map[string]LiveQuote, error) {
		out := map[string]LiveQuote{}
		for _, it := range items {
			if q, ok := f.quotes[it.Code]; ok {
				q.Kind, q.Code = it.Kind, it.Code
				out[it.Key] = q
			}
		}
		return out, nil
	}
	ctx := t.Context()
	now := time.Now()
	days := recentWeekdays(time.Now(), 3)
	var bench []ds.Point
	for i, d := range days {
		bench = append(bench, ds.Point{Date: d, Value: 4000 + float64(i)})
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", bench, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{
		"600000": {{Date: days[0], Close: 10, Mult: 1}, {Date: days[1], Close: 10, Mult: 1}, {Date: days[2], Close: 10.2, Mult: 1}},
		"510300": {{Date: days[0], Close: 4, Mult: 1}, {Date: days[1], Close: 4, Mult: 1}, {Date: days[2], Close: 4.05, Mult: 1}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveNames(ctx, map[string]string{"600000": "浦发银行", "510300": "沪深300ETF"}, now); err != nil {
		t.Fatal(err)
	}
	f.account, err = st.CreateSimAccount(ctx, store.SimAccount{Name: "W6", Cash: 1e6, Start: days[0], Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertSimOrders(ctx, f.account, []sim.Order{
		{Code: "600000", Kind: ds.KindStock, Side: sim.Buy, Qty: 1000, PlacedDate: days[0], Source: "manual"},
		{Code: "510300", Kind: ds.KindFund, Side: sim.Buy, Qty: 10000, PlacedDate: days[0], Source: "manual"},
	}, now); err != nil {
		t.Fatal(err)
	}
	return f
}

// recentWeekdays 返回今天（北京时间）之前最近 n 个工作日，升序。交易日历取自沪深300 的日期，所以节假日不影响回放。
func recentWeekdays(now time.Time, n int) []string {
	var out []string
	d := now.In(ds.Shanghai)
	for len(out) < n {
		d = d.AddDate(0, 0, -1)
		if wd := d.Weekday(); wd != time.Saturday && wd != time.Sunday {
			out = append([]string{d.Format(time.DateOnly)}, out...)
		}
	}
	return out
}

// cash 是回放后的可用现金（费用按账户参数算，不在测试里手算）。
func (f *holdingsFixture) cash(t *testing.T) float64 {
	t.Helper()
	v, err := job.PreviewSim(t.Context(), f.st, f.srv.hub, market.CN, f.account, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(v.State.Positions) != 2 {
		t.Fatalf("fixture positions = %+v", v.State.Positions)
	}
	return v.State.Cash
}

func (f *holdingsFixture) myDay(t *testing.T) map[string]any {
	t.Helper()
	f.srv.home.myday.invalidate()
	h := f.srv.Handler()
	return getJSON(t, h, testAdminCookies(t, h), "/api/home/my-day").(map[string]any)
}

func mydayRowsByCode(resp map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, r := range listAt("rows")(resp) {
		out[r["code"].(string)] = r
	}
	return out
}

func wantNum(t *testing.T, label string, got any, want float64) {
	t.Helper()
	x, ok := got.(float64)
	if !ok || math.Abs(x-want) > 1e-6 {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}

func TestMyDayHoldingsAllQuoted(t *testing.T) {
	f := newHoldingsFixture(t)
	cash := f.cash(t)
	f.quotes["600000"] = LiveQuote{Price: 10.5, PreClose: 10.2, Time: "2026-12-21 10:00:00", Date: "2026-12-21", Trading: true}
	f.quotes["510300"] = LiveQuote{Price: 4.1, PreClose: 4.05, Time: "2026-12-21 10:00:00", Date: "2026-12-21", Trading: true}
	resp := f.myDay(t)
	h := resp["holdings"].(map[string]any)
	if h["available"] != true || h["count"] != float64(2) || h["accounts"] != float64(1) || h["note"] != nil {
		t.Fatalf("holdings = %v", h)
	}
	value, pnl, prev := 1000*10.5+10000*4.1, 1000*(10.5-10.2)+10000*(4.1-4.05), 1000*10.2+10000*4.05
	wantNum(t, "value", h["value"], value)
	wantNum(t, "dayPnL", h["dayPnL"], pnl)
	wantNum(t, "dayPnLPct", h["dayPnLPct"], pnl/prev)
	wantNum(t, "equity", h["equity"], cash+value)
	wantNum(t, "stockWeight", h["stockWeight"], value/(cash+value))
	rows := mydayRowsByCode(resp)
	mt := rows["600000"]
	if mt == nil || mt["group"] != "hold" || mt["quoteNote"] != nil {
		t.Fatalf("600000 row = %v", mt)
	}
	wantNum(t, "600000 price", mt["price"], 10.5)
	wantNum(t, "600000 preClose", mt["preClose"], 10.2)
	wantNum(t, "600000 pct", mt["pct"], 10.5/10.2-1)
	wantNum(t, "600000 qty", mt["qty"], 1000)
	wantNum(t, "600000 value", mt["value"], 10500)
	wantNum(t, "600000 dayPnL", mt["dayPnL"], 1000*(10.5-10.2))
	etf := rows["510300"]
	wantNum(t, "510300 value", etf["value"], 41000)
	wantNum(t, "510300 dayPnL", etf["dayPnL"], 10000*(4.1-4.05))
	if etf["quoteTime"] != "2026-12-21 10:00:00" {
		t.Fatalf("510300 quoteTime = %v", etf["quoteTime"])
	}
}

// 报价待核：这一行不显示现价与涨跌，市值按本地收盘估、今日盈亏记 0，合计照常出数。
func TestMyDayHoldingsSuspectCountsAtClose(t *testing.T) {
	f := newHoldingsFixture(t)
	cash := f.cash(t)
	f.quotes["600000"] = LiveQuote{Price: 10.5, PreClose: 10.2, Time: "2026-12-21 10:00:00", Date: "2026-12-21", Trading: true}
	f.quotes["510300"] = LiveQuote{PreClose: 4.05, Time: "2026-12-21 10:00:00", Date: "2026-12-21", Trading: true, Suspect: true}
	resp := f.myDay(t)
	h := resp["holdings"].(map[string]any)
	if h["available"] != true {
		t.Fatalf("holdings = %v", h)
	}
	value, pnl, prev := 1000*10.5+10000*4.05, 1000*(10.5-10.2), 1000*10.2+10000*4.05
	wantNum(t, "value", h["value"], value)
	wantNum(t, "dayPnL", h["dayPnL"], pnl)
	wantNum(t, "dayPnLPct", h["dayPnLPct"], pnl/prev)
	wantNum(t, "equity", h["equity"], cash+value)
	etf := mydayRowsByCode(resp)["510300"]
	if etf["quoteNote"] != "报价待核" || etf["price"] != nil || etf["pct"] != nil || etf["preClose"] != nil {
		t.Fatalf("suspect row = %v", etf)
	}
	wantNum(t, "510300 value", etf["value"], 40500)
	wantNum(t, "510300 dayPnL", etf["dayPnL"], 0)
}

// 有一只持仓取不到报价：今日页整组不出数（与持仓页的“只含取到的部分”不同，今日页保持原样）。
func TestMyDayHoldingsMissingQuoteHidesTotals(t *testing.T) {
	f := newHoldingsFixture(t)
	f.quotes["600000"] = LiveQuote{Price: 10.5, PreClose: 10.2, Time: "2026-12-21 10:00:00", Date: "2026-12-21", Trading: true}
	resp := f.myDay(t)
	h := resp["holdings"].(map[string]any)
	if h["available"] != false || h["value"] != nil || h["dayPnL"] != nil || h["equity"] != nil || h["count"] != float64(2) ||
		h["note"] != "部分持仓暂时取不到报价，持仓盈亏稍后再算" {
		t.Fatalf("holdings = %v", h)
	}
	rows := mydayRowsByCode(resp)
	if etf := rows["510300"]; etf["price"] != nil || etf["value"] != nil || etf["dayPnL"] != nil {
		t.Fatalf("unquoted row = %v", etf)
	}
	wantNum(t, "600000 value", rows["600000"]["value"], 10500)
}

// v7 W6 护栏：行情源给出 10 倍的价（昨收也是 10 倍）时，估值按报价待核处理——和引擎标出的待核一样按本地收盘估，今日盈亏 0。
func TestMyDayHoldingsTenfoldPriceIsSuspect(t *testing.T) {
	f := newHoldingsFixture(t)
	cash := f.cash(t)
	f.quotes["600000"] = LiveQuote{Price: 10.5, PreClose: 10.2, Time: "2026-12-21 10:00:00", Date: "2026-12-21", Trading: true}
	f.quotes["510300"] = LiveQuote{Price: 41, PreClose: 40.5, Time: "2026-12-21 10:00:00", Date: "2026-12-21", Trading: true}
	resp := f.myDay(t)
	h := resp["holdings"].(map[string]any)
	value := 1000*10.5 + 10000*4.05
	wantNum(t, "value", h["value"], value)
	wantNum(t, "dayPnL", h["dayPnL"], 1000*(10.5-10.2))
	wantNum(t, "equity", h["equity"], cash+value)
	etf := mydayRowsByCode(resp)["510300"]
	if etf["quoteNote"] != "报价待核" || etf["price"] != nil || etf["pct"] != nil {
		t.Fatalf("tenfold row = %v", etf)
	}
	wantNum(t, "510300 value", etf["value"], 40500)
}
