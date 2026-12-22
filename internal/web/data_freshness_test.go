package web

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
)

func TestDataFreshnessReportsSixDomainsAndConsidersReleaseLag(t *testing.T) {
	h, st := newTestServerStore(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 18, 0, 0, 0, ds.Shanghai)
	for role, metric := range market.CN.Roles {
		date := "2026-12-01"
		if role == market.RoleFloatMV || role == market.RoleMarginBuy {
			date = "2026-11-30"
		}
		if _, err := st.UpsertPoints(ctx, metric, "fixture", []ds.Point{{Date: date, Value: 100}}, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.UpsertStockList(ctx, []ds.Stock{{Kind: "stock", Code: "600000"}, {Kind: "stock", Code: "600001"}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600000": {{Date: "2026-12-01", Close: 10, Mult: 1}}, "600001": {{Date: "2026-11-30", Close: 10, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveFundamentals(ctx, []ds.Fundamental{{Code: "600000", ReportDate: "2026-09-30", Published: "2026-10-30"}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveCashDividends(ctx, []ds.CashDividend{{Code: "600000", ExDate: "2026-11-05", ReportDate: "2026-06-30", CashPerShare: .1}}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertIndexBars(ctx, "global:NDX", "fixture", []ds.IndexDailyBar{{Date: "2026-11-27", Close: 4500}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveKlines(ctx, "BTCUSDT", "15m", "fixture", []ds.Kline{{T: now.Add(-15 * time.Minute).UnixMilli(), Open: 100, Close: 100, High: 100, Low: 100}}); err != nil {
		t.Fatal(err)
	}
	crypto := job.NewCryptoSyncer(st, []ds.KlineSource{nil}, []string{"BTCUSDT"}, map[string]int{"15m": 10}, 0)
	s := &Server{store: st, opt: Options{Crypto: crypto}, now: func() time.Time { return now }}
	domains, err := s.loadFreshness(ctx, now)
	if err != nil || len(domains) != 6 {
		t.Fatalf("domains: %+v %v", domains, err)
	}
	for i, want := range []struct {
		key, status    string
		current, total int
	}{
		{"core", "fresh", 6, 6}, {"stocks", "partial", 1, 2}, {"fundamentals", "partial", 1, 2},
		{"cn-indices", "partial", 1, 9}, {"global-indices", "lagging", 0, 7}, {"crypto", "fresh", 1, 1},
	} {
		got := domains[i]
		if got.Key != want.key || got.Status != want.status || got.Current != want.current || got.Total != want.total {
			t.Fatalf("domain %d: %+v != %+v", i, got, want)
		}
	}
	cookies := testAdminCookies(t, h)
	var response struct {
		Domains  []freshnessDomain
		Settings freshnessSettings
	}
	w := do(h, http.MethodGet, "/api/data/freshness", "", cookies, "")
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusOK || len(response.Domains) != 6 || !response.Settings.WeeklyFundamentals || response.Settings.FullStocksMode != job.FullStocksDelayed {
		t.Fatalf("freshness API: %d %s (%v)", w.Code, w.Body, err)
	}
	w = do(h, http.MethodPut, "/api/data/freshness/settings", `{"weeklyFundamentals":false,"fullStocksMode":"manual"}`, cookies, "http://mt.local")
	var flags freshnessSettings
	if err := json.Unmarshal(w.Body.Bytes(), &flags); err != nil || w.Code != http.StatusOK || flags.WeeklyFundamentals || !flags.PrewarmIndices || flags.FullStocksMode != job.FullStocksManual {
		t.Fatalf("save flags: %d %s (%v)", w.Code, w.Body, err)
	}
	w = do(h, http.MethodPut, "/api/data/freshness/settings", `{"fullStocksMode":"immediate"}`, cookies, "http://mt.local")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unsupported mode: %d %s", w.Code, w.Body)
	}
}
