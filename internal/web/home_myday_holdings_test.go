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

// 固定在元旦后的首个交易日，最近三根日线分别用于下单、成交和核对昨收。
func holdingDays() []string { return []string{"2026-12-29", "2026-12-30", "2026-12-31"} }

type holdingsFixture struct {
	srv     *Server
	st      *store.Store
	account int64
	quotes  map[string]LiveQuote // 代码 → 报价；不在表里的视为取不到
}

func newHoldingsFixture(t *testing.T) *holdingsFixture {
	return holdingsWithStock(t, 1000, 10.2)
}

func holdingsWithStock(t *testing.T, qty, closePrice float64) *holdingsFixture {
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
	days := holdingDays()
	now := liveClock(10, 0)
	srv := New(Options{PasswordHash: string(hash)}, st, hub, job.NewRunner(st, hub, market.CN, now))
	srv.now = func() time.Time { return now }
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
	installHoldingMonth(t, st, now, 1, 3)
	var bench []ds.Point
	for i, d := range days {
		bench = append(bench, ds.Point{Date: d, Value: 4000 + float64(i)})
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", bench, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{
		"600000": {{Date: days[0], Close: 10, Mult: 1}, {Date: days[1], Close: 10, Mult: 1}, {Date: days[2], Close: closePrice, Mult: 1}},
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
		{Code: "600000", Kind: ds.KindStock, Side: sim.Buy, Qty: qty, PlacedDate: days[0], Source: "manual"},
		{Code: "510300", Kind: ds.KindFund, Side: sim.Buy, Qty: 10000, PlacedDate: days[0], Source: "manual"},
	}, now); err != nil {
		t.Fatal(err)
	}
	return f
}

// 整月日历走真实写入接口，包含内置休市表没有的临时休市。
func installHoldingMonth(t *testing.T, st *store.Store, now time.Time, first, last int) {
	t.Helper()
	var month []store.CalendarDay
	for d := now.AddDate(0, 0, 1-now.Day()); d.Month() == now.Month(); d = d.AddDate(0, 0, 1) {
		open := d.Weekday() != time.Saturday && d.Weekday() != time.Sunday && (d.Day() < first || d.Day() > last)
		month = append(month, store.CalendarDay{Date: d.Format(time.DateOnly), Open: open})
	}
	if _, err := st.ApplyOfficialCalendar(t.Context(), month, store.CalendarSourceOfficial, now); err != nil {
		t.Fatal(err)
	}
}

// cash 是回放后的可用现金（费用按账户参数算，不在测试里手算）。
func (f *holdingsFixture) cash(t *testing.T) float64 {
	t.Helper()
	v, err := job.PreviewSim(t.Context(), f.st, f.srv.hub, market.CN, f.account, f.srv.now())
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

func (f *holdingsFixture) marketOpen() time.Time {
	now := liveClock(10, 0)
	f.srv.now = func() time.Time { return now }
	return now
}

func TestMyDayHoldingsAllQuoted(t *testing.T) {
	f := newHoldingsFixture(t)
	now := f.marketOpen()
	cash := f.cash(t)
	f.quotes["600000"] = LiveQuote{Price: 10.5, PreClose: 10.2, Time: now.Format(time.DateTime), Date: now.Format(time.DateOnly), Trading: true}
	f.quotes["510300"] = LiveQuote{Price: 4.1, PreClose: 4.05, Time: now.Format(time.DateTime), Date: now.Format(time.DateOnly), Trading: true}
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
	if etf["quoteTime"] != now.Format(time.DateTime) {
		t.Fatalf("510300 quoteTime = %v", etf["quoteTime"])
	}
}

// 报价待核：这一行不显示现价与涨跌，市值按本地收盘估，日盈亏和涨跌幅只算有报价的持仓。
func TestMyDayHoldingsSuspectCountsAtClose(t *testing.T) {
	f := newHoldingsFixture(t)
	now := f.marketOpen()
	cash := f.cash(t)
	f.quotes["600000"] = LiveQuote{Price: 10.5, PreClose: 10.2, Time: now.Format(time.DateTime), Date: now.Format(time.DateOnly), Trading: true}
	f.quotes["510300"] = LiveQuote{PreClose: 4.05, Time: now.Format(time.DateTime), Date: now.Format(time.DateOnly), Trading: true, Suspect: true}
	resp := f.myDay(t)
	h := resp["holdings"].(map[string]any)
	if h["available"] != true {
		t.Fatalf("holdings = %v", h)
	}
	value, pnl, prev := 1000*10.5+10000*4.05, 1000*(10.5-10.2), 1000*10.2
	wantNum(t, "value", h["value"], value)
	wantNum(t, "dayPnL", h["dayPnL"], pnl)
	wantNum(t, "dayPnLPct", h["dayPnLPct"], pnl/prev)
	wantNum(t, "equity", h["equity"], cash+value)
	etf := mydayRowsByCode(resp)["510300"]
	if etf["quoteNote"] != "报价待核" || etf["price"] != nil || etf["pct"] != nil || etf["preClose"] != nil {
		t.Fatalf("suspect row = %v", etf)
	}
	wantNum(t, "510300 value", etf["value"], 40500)
	if etf["dayPnL"] != nil {
		t.Fatalf("待核不计日盈亏：%v", etf)
	}
}

// 缺报持仓按回放收盘估市值，日盈亏合计等所有报价到齐。
func TestMyDayHoldingsMissingQuoteHidesTotals(t *testing.T) {
	f := newHoldingsFixture(t)
	now := f.marketOpen()
	f.quotes["600000"] = LiveQuote{Price: 10.5, PreClose: 10.2, Time: now.Format(time.DateTime), Date: now.Format(time.DateOnly), Trading: true}
	resp := f.myDay(t)
	h := resp["holdings"].(map[string]any)
	for _, totals := range []map[string]any{h, f.live(t)} {
		if totals["dayPnL"] != nil || totals["dayPnLPct"] != nil || totals["waiting"] != float64(1) {
			t.Fatalf("holdings = %v", totals)
		}
		wantNum(t, "持仓市值", totals["value"], 51000)
	}
	rows := mydayRowsByCode(resp)
	if etf := rows["510300"]; etf["price"] != nil || etf["value"] != float64(40500) || etf["waiting"] != true || etf["dayPnL"] != nil {
		t.Fatalf("unquoted row = %v", etf)
	}
	wantNum(t, "600000 value", rows["600000"]["value"], 10500)
}

// v7 W6 护栏：行情源给出 10 倍的价（昨收也是 10 倍）时，估值按报价待核处理——和引擎标出的待核一样按本地收盘估，不计今日盈亏。
func TestMyDayHoldingsTenfoldPriceIsSuspect(t *testing.T) {
	f := newHoldingsFixture(t)
	now := f.marketOpen()
	cash := f.cash(t)
	f.quotes["600000"] = LiveQuote{Price: 10.5, PreClose: 10.2, Time: now.Format(time.DateTime), Date: now.Format(time.DateOnly), Trading: true}
	f.quotes["510300"] = LiveQuote{Price: 41, PreClose: 40.5, Time: now.Format(time.DateTime), Date: now.Format(time.DateOnly), Trading: true}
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

func (f *holdingsFixture) stockPush(t *testing.T) map[string]any {
	t.Helper()
	for _, item := range f.srv.mydayQuotes(t.Context()) {
		if item["code"] == "600000" {
			return item
		}
	}
	t.Fatal("缺少持仓推送")
	return nil
}

func TestMyDayHoldsPreviousDate(t *testing.T) {
	f := newHoldingsFixture(t)
	now := f.marketOpen().Add(-2 * time.Hour)
	f.srv.now = func() time.Time { return now }
	day, err := f.st.PrevTradingDay(t.Context(), now.Format(time.DateOnly))
	if err != nil {
		t.Fatal(err)
	}
	stamp := day + " 15:00:00"
	f.quotes["600000"] = LiveQuote{Price: 10.2, PreClose: 10, Time: stamp}
	f.quotes["510300"] = LiveQuote{Price: 4.05, PreClose: 4, Date: day, Time: stamp}
	before := f.myDay(t)
	wantNum(t, "上一交易日", before["holdings"].(map[string]any)["dayPnL"], 700)
	if f.live(t)["dayPnL"] != nil || f.stockPush(t)["time"] != stamp || f.stockPush(t)["waiting"] != false {
		t.Fatal("盘前持仓页按收盘显示，今日页和推送保留上个交易日")
	}
	now = now.Add(2 * time.Hour)
	open := f.myDay(t)
	if f.live(t)["waiting"] != float64(2) || f.stockPush(t)["waiting"] != true {
		t.Fatal("开盘后尚无当日报价")
	}
	if h := open["holdings"].(map[string]any); h["dayPnL"] != nil || h["waiting"] != float64(2) || mydayRowsByCode(open)["600000"]["quoteTime"] != stamp {
		t.Fatalf("开盘后保留原日期并等待本日报价：%v", open)
	}
}

func TestMyDaySameValuation(t *testing.T) {
	f := holdingsWithStock(t, 100, 10)
	days := holdingDays()
	now := liveClock(10, 0)
	f.srv.now = func() time.Time { return now }
	day := now.Format(time.DateOnly)
	q := LiveQuote{Price: 10.1, PreClose: 9.8, Time: now.Format(time.DateTime), Date: day}
	f.quotes["510300"] = LiveQuote{Price: 4.1, PreClose: 4.05, Time: q.Time, Date: day}
	for _, tc := range []struct {
		note, reason string
		quote        LiveQuote
	}{
		{"今日除权", "exrights", q},
		{"停牌", "halted", LiveQuote{Price: 10, PreClose: 9.9, Time: q.Time, Date: day, Halted: true}},
		{"待报价", "stale", LiveQuote{Price: 10, PreClose: 9.5, Time: days[2] + " 15:00:00", Date: days[2]}},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			f.quotes["600000"] = tc.quote
			resp, live := f.myDay(t), f.live(t)
			row, lr := mydayRowsByCode(resp)["600000"], liveRowsByCode(live)["600000"]
			if row["quoteNote"] != tc.note || lr["reason"] != tc.reason || row["price"] != nil || row["dayPnL"] != nil {
				t.Errorf("today=%v live=%v", row, lr)
			}
			wantNum(t, "value", row["value"], 1000)
			h := resp["holdings"].(map[string]any)
			for _, total := range []map[string]any{h, live} {
				if tc.reason == "stale" {
					if total["waiting"] != float64(1) || total["dayPnL"] != nil || total["dayPnLPct"] != nil {
						t.Errorf("mixed dates: %v", total)
					}
				} else {
					wantNum(t, "pnl", total["dayPnL"], 500)
					wantNum(t, "pct", total["dayPnLPct"], 500.0/40500)
				}
			}
			item := f.stockPush(t)
			if item["quoteNote"] != tc.note || item["close"] != 10.0 || item["waiting"] != (tc.reason == "stale") {
				t.Errorf("push: %v", item)
			}
		})
	}
}
