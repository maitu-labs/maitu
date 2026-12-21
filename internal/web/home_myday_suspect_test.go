package web

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

// v7 H1：行情引擎判定报价待核（各源价格都偏离本地收盘过大）时，“我的今天”这一行不显示现价与涨跌，写明“报价待核”。
func TestMyDaySuspectQuoteSaysPending(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "home.db"))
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
	if err := st.SaveNames(ctx, map[string]string{"600519": "贵州茅台", "510300": "沪深300ETF"}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.WatchStock(ctx, store.SecStock, "600519", now); err != nil {
		t.Fatal(err)
	}
	if err := st.WatchStock(ctx, store.SecFund, "510300", now); err != nil {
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
	if mt := seen["600519"]; mt == nil || mt["price"] != float64(1530) || mt["quoteNote"] != nil {
		t.Fatalf("normal row unchanged: %v", mt)
	}
}
