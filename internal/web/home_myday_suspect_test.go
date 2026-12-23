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
	"market-thermometer/internal/quote"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// v7 H1：行情引擎判定报价待核（各源价格都偏离本地收盘过大）时，“我的今天”这一行不显示现价与涨跌，写明“报价待核”。
func TestMyDaySuspectQuoteSaysPending(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "home.db"), store.Open)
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
	srv.home.market.SetNewClient(func() tdx.MarketScanClient { return fakeHomeScan{} })
	srv.home.market.Start(func(func(context.Context)) bool { return true })
	srv.home.quotes = func(ctx context.Context, items []keyedQuote, now time.Time) (map[string]LiveQuote, error) {
		out := map[string]LiveQuote{}
		for _, it := range items {
			if it.Code == "603360" { // 停牌：报价是昨收、日期是今天
				out[it.Key] = LiveQuote{Kind: it.Kind, Code: it.Code, Price: 13.13, PreClose: 13.13, Time: "2026-12-21 10:00:00", Date: "2026-12-21", Trading: true, Halted: true}
				continue
			}
			if it.Code == "510300" {
				out[it.Key] = LiveQuote{Kind: it.Kind, Code: it.Code, PreClose: 4.078, Time: "2026-12-21 10:00:00", Date: "2026-12-21", Trading: true, Suspect: true}
				continue
			}
			out[it.Key] = LiveQuote{Kind: it.Kind, Code: it.Code, Price: 1530, PreClose: 1500, Time: "2026-12-21 10:00:00", Date: "2026-12-21", Trading: true}
		}
		return out, nil
	}
	ctx := t.Context()
	now := time.Now()
	if err := st.SaveNames(ctx, map[string]string{"600519": "贵州茅台", "510300": "沪深300ETF", "603360": "百傲化学"}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.WatchStock(ctx, store.SecStock, "600519", now); err != nil {
		t.Fatal(err)
	}
	if err := st.WatchStock(ctx, store.SecFund, "510300", now); err != nil {
		t.Fatal(err)
	}
	if err := st.WatchStock(ctx, store.SecStock, "603360", now); err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	cookies := testAdminCookies(t, h)
	resp := getJSON(t, h, cookies, "/api/home/my-day").(map[string]any)
	rows := listAt("rows")(resp)
	seen := map[string]map[string]any{}
	for _, r := range rows {
		seen[r["code"].(string)] = r
	}
	etf, ok := seen["510300"]
	if !ok {
		t.Fatalf("510300 row missing: %v", rows)
	}
	if etf["quoteNote"] != "报价待核" || etf["price"] != nil || etf["pct"] != nil {
		t.Fatalf("suspect row must hide price and say 报价待核: %v", etf)
	}
	if ba := seen["603360"]; ba == nil || ba["quoteNote"] != "停牌" || ba["price"] != nil || ba["pct"] != nil {
		t.Fatalf("停牌的行写“停牌”，不写昨收和 0.00%%：%v", ba)
	}
	if mt := seen["600519"]; mt == nil || mt["price"] != float64(1530) || mt["quoteNote"] != nil {
		t.Fatalf("normal row unchanged: %v", mt)
	}
}

// v7 H1 跟进：持仓的报价待核时，持仓市值按本地收盘估、今日盈亏记 0，仓位不被错价带偏（以前只测了自选行）。
func TestMyDaySuspectHoldingValuedAtLocalClose(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "home.db"), store.Open)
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
	srv.home.market.SetNewClient(func() tdx.MarketScanClient { return fakeHomeScan{} })
	srv.home.market.Start(func(func(context.Context)) bool { return true })
	ctx := t.Context()
	days := []string{"2026-12-14", "2026-12-15", "2026-12-16", "2026-12-17", "2026-12-18"}
	var bench []ds.Point
	var bars []ds.StockBar
	for i, d := range days {
		bench = append(bench, ds.Point{Date: d, Value: 4000 + float64(i)})
		bars = append(bars, ds.StockBar{Date: d, Close: 4.074 + float64(i)/1000, Mult: 1})
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "csindex", bench, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "x", map[string][]ds.StockBar{"510300": bars}); err != nil {
		t.Fatal(err)
	}
	id, err := st.CreateSimAccount(ctx, store.SimAccount{Name: "a", Cash: 300000, Start: "2026-12-14", Params: sim.DefaultParams()}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertSimOrders(ctx, id, []sim.Order{{Code: "510300", Kind: "fund", Side: sim.Buy, Qty: 30000, PlacedDate: "2026-12-15", Status: sim.StatusPending, Source: "manual"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	srv.now = func() time.Time { return time.Date(2026, 12, 21, 10, 0, 0, 0, ds.Shanghai) }
	const localClose = 4.078
	srv.home.quotes = func(ctx context.Context, items []keyedQuote, now time.Time) (map[string]LiveQuote, error) {
		out := map[string]LiveQuote{}
		for _, it := range items {
			if it.Code == "510300" {
				out[it.Key] = LiveQuote{Kind: it.Kind, Code: it.Code, PreClose: localClose, Time: "2026-12-21 10:00:00", Date: "2026-12-21", Trading: true, Suspect: true}
			}
		}
		return out, nil
	}
	h := srv.Handler()
	cookies := testAdminCookies(t, h)
	resp := getJSON(t, h, cookies, "/api/home/my-day").(map[string]any)
	var etf map[string]any
	for _, r := range listAt("rows")(resp) {
		if r["code"] == "510300" {
			etf = r
		}
	}
	if etf == nil || etf["group"] != "hold" || etf["quoteNote"] != "报价待核" || etf["price"] != nil {
		t.Fatalf("held suspect row: %v", etf)
	}
	value := 30000 * localClose
	if v, _ := etf["value"].(float64); math.Abs(v-value) > 1e-6 || etf["dayPnL"] != float64(0) {
		t.Fatalf("row valued at local close with zero day pnl: %v", etf)
	}
	hold, _ := resp["holdings"].(map[string]any)
	if hold["available"] != true {
		t.Fatalf("holdings must stay available: %v", hold)
	}
	hv, _ := hold["value"].(float64)
	eq, _ := hold["equity"].(float64)
	w, _ := hold["stockWeight"].(float64)
	if math.Abs(hv-value) > 1e-6 || hold["dayPnL"] != float64(0) || !(eq > hv) || math.Abs(w-hv/eq) > 1e-9 || w > 0.5 {
		t.Fatalf("holdings at local close: %v", hold)
	}
}

// scaledSource 是返回放大 10 倍价格的假行情源（模拟 2026-12-21 通达信场内基金单位错）。
type scaledSource struct{ name string }

func (s scaledSource) Name() string  { return s.name }
func (s scaledSource) Label() string { return s.name }
func (s scaledSource) MaxBatch() int { return 80 }
func (s scaledSource) Stamped() bool { return false }
func (s scaledSource) Close()        {}
func (s scaledSource) Quotes(_ context.Context, _ quote.Lane, keys []quote.Key) (map[quote.Key]quote.Quote, error) {
	out := map[quote.Key]quote.Quote{}
	for _, k := range keys {
		out[k] = quote.Quote{Kind: k.Kind, Code: k.Code, Price: 40.76, PreClose: 40.78, Volume: 1000, Source: s.name}
	}
	return out, nil
}

// v7 H1 跟进：引擎里没有 5 秒内快照时，REST /quote 兜底也经引擎取（过价格护栏），不再直连上游把错价交给页面。
func TestSecurityQuoteRESTGoesThroughGuard(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "rt.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	engine := quote.New(quote.Options{
		Sources: []quote.Source{scaledSource{"tdx"}, scaledSource{"tencent"}},
		RefClose: func(context.Context, quote.Key) (float64, string, error) {
			return 4.078, time.Now().AddDate(0, 0, -1).Format(time.DateOnly), nil
		},
	})
	t.Cleanup(engine.Close)
	srv := New(Options{PasswordHash: string(hash), Quote: engine}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	h := srv.Handler()
	cookies := testAdminCookies(t, h)
	q := getJSON(t, h, cookies, "/api/securities/fund/510300/quote").(map[string]any)
	if q["suspect"] != true || q["price"] != float64(0) || q["preClose"] != 4.078 {
		t.Fatalf("REST quote must be the guarded suspect placeholder: %v", q)
	}
}
