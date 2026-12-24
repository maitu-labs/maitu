package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestMarketBreadthUsesOnlyFinalLocalDailyBars(t *testing.T) {
	h, st := newTestServerStore(t)
	cookies := testAdminCookies(t, h)
	const path = "/api/market/breadth-detail"
	if w := do(h, http.MethodGet, path, "", nil, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated breadth: %d", w.Code)
	}
	now := time.Date(2025, 11, 28, 17, 0, 0, 0, ds.Shanghai)
	day := now.Format(time.DateOnly)
	yesterday := now.AddDate(0, 0, -1).Format(time.DateOnly)
	latest := func(close float64) []ds.StockBar {
		return []ds.StockBar{{Date: yesterday, Close: 100, Mult: 1}, {Date: day, Close: close, Mult: 1}}
	}
	long := func(close float64) []ds.StockBar {
		bars := make([]ds.StockBar, 0, 200)
		for i := 199; i > 0; i-- {
			bars = append(bars, ds.StockBar{Date: now.AddDate(0, 0, -i).Format(time.DateOnly), Close: 100, Mult: 1})
		}
		return append(bars, ds.StockBar{Date: day, Close: close, Mult: 1})
	}
	bars := map[string][]ds.StockBar{
		"600001": long(110),   // Main board limit up and above all three MAs.
		"600002": latest(107), // More than five percent.
		"600003": latest(105), // Exactly five percent is in the smaller gain bucket.
		"600004": {{Date: yesterday, Close: 100, Mult: 1}, {Date: day, Close: 50, Mult: 2}},
		"600005": latest(95),
		"600006": latest(93),
		"688001": long(80),
		"920001": latest(130), // Beijing 30% threshold.
		"301001": latest(110), // ChiNext +10% is not limit up.
		"600007": {{Date: day, Close: 100, Mult: 1}},
		"600008": {{Date: yesterday, Close: 100, Mult: 1}}, // Suspended on as-of date.
		"510300": append(long(110), ds.StockBar{Date: "2025-12-01", Close: 600, Mult: 1}),
		"518880": latest(90),
	}
	if err := st.SaveStockBars(t.Context(), "fixture", bars); err != nil {
		t.Fatal(err)
	}
	// No data source hub or client is needed to serve a breadth result.
	s := &Server{store: st, now: func() time.Time { return now }}
	resp, err := s.loadMarketBreadth(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if resp.AsOf != day || resp.StockCount != 10 || resp.ComparedCount != 9 {
		t.Fatalf("as-of and local stock coverage: %+v", resp)
	}
	var counts []int
	for _, b := range resp.Distribution {
		counts = append(counts, b.Count)
	}
	if !slices.Equal(counts, []int{2, 2, 1, 1, 1, 1, 1}) {
		t.Fatalf("distribution: %v", counts)
	}
	for _, ma := range resp.MovingAverage {
		if ma.Above != 1 || ma.Coverage != 2 {
			t.Fatalf("MA%d breadth: %+v", ma.Period, ma)
		}
	}
	etf := resp.Themes[0]
	if etf.Code != "510300" || etf.Date != day || *etf.Ret1D != .10 || *etf.Ret5D != .10 || *etf.Ret20D != .10 || *etf.DistMA20 != .0945 {
		t.Fatalf("local ETF heat: %+v", etf)
	}
	w := do(h, http.MethodGet, path, "", cookies, "")
	var decoded store.MarketBreadth
	if err := json.Unmarshal(w.Body.Bytes(), &decoded); err != nil || w.Code != http.StatusOK || len(decoded.Themes) != 14 {
		t.Fatalf("breadth API: %d %s, %v", w.Code, w.Body, err)
	}
}

func TestMarketBreadthExpiresOnNewCloseAndStockUpdate(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "breadth.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 11, 30, 17, 0, 0, 0, ds.Shanghai)
	s := &Server{store: st, now: func() time.Time { return now }}
	get := func(asOf string, stocks int) {
		t.Helper()
		out, err := s.loadMarketBreadth(ctx)
		if err != nil || out.AsOf != asOf || out.StockCount != stocks {
			t.Fatalf("breadth: %s %d, %v (wanted %s %d)", out.AsOf, out.StockCount, err, asOf, stocks)
		}
	}
	get("", 0)
	seed := func(code, date string) {
		t.Helper()
		if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{code: {{Date: date, Close: 100, Mult: 1}}}); err != nil {
			t.Fatal(err)
		}
	}
	seed("600001", "2026-11-30")
	get("", 0)
	s.invalidateMarketBreadth()
	get("2026-11-30", 1)
	seed("600002", "2026-12-01")
	now = now.AddDate(0, 0, 1)
	get("2026-12-01", 1)
}

// 收盘后、同步做完前看过一只股票的 K 线：市场广度仍是上一交易日的完整结果，同步够数了再切到当天。
func TestMarketBreadthKeepsPreviousDayWhileSyncing(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	const before, prev, today = "2026-12-22", "2026-12-23", "2026-12-24"
	srv.now = func() time.Time { return at(today, 16, 0) }
	codes := make([]string, job.HealthStockUniverseMin)
	list := make([]ds.Stock, len(codes))
	for i := range codes {
		codes[i] = fmt.Sprintf("%s%03d", []string{"000", "001", "600", "601"}[i/1000], i%1000)
		list[i] = ds.Stock{Code: codes[i], Kind: ds.KindStock}
	}
	if err := st.UpsertStockList(t.Context(), list, time.Now()); err != nil {
		t.Fatal(err)
	}
	save := func(codes []string, days ...string) {
		t.Helper()
		bars := map[string][]ds.StockBar{}
		for _, c := range codes {
			for _, d := range days {
				bars[c] = append(bars[c], ds.StockBar{Date: d, Close: 10, Mult: 1})
			}
		}
		if err := st.SaveStockBars(t.Context(), "fixture", bars); err != nil {
			t.Fatal(err)
		}
		srv.invalidateMarketBreadth() // 写完日线后 OnStocksUpdated 会调
	}
	check := func(step, asOf string) {
		t.Helper()
		w := do(h, http.MethodGet, "/api/market/breadth-detail", "", cookies, "")
		var out store.MarketBreadth
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%s：%d %s %v", step, w.Code, w.Body, err)
		}
		if out.AsOf != asOf || out.StockCount != len(codes) || !out.Sufficient {
			t.Fatalf("%s：%s %d %v %q，应为 %s", step, out.AsOf, out.StockCount, out.Sufficient, out.Reason, asOf)
		}
	}
	save(codes, before, prev)
	check("同步前", prev)
	save([]string{"000001"}, today)
	check("看过一只", prev)
	save(codes[:2500], today)
	check("同步到一半", prev)
	save(codes, today)
	check("同步做完", today)
}
