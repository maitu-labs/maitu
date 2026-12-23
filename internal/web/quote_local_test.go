package web

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

type quoteLocalSource struct{ calls int }

func (*quoteLocalSource) Name() string { return "quote-test" }
func (*quoteLocalSource) ListStocks(context.Context) ([]ds.Stock, error) {
	return nil, ds.ErrNotSupported
}
func (s *quoteLocalSource) Bars(context.Context, string, string, string) ([]ds.StockBar, error) {
	s.calls++
	return []ds.StockBar{{Date: "2026-12-01", Close: 4.2, Mult: 1}}, nil
}

func TestQuoteLocalHistoryDoesNotWaitForProvider(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "quote.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"510300": {{Date: "2026-11-30", Close: 4.1, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	hub := &ds.Hub{}
	now := time.Date(2026, 12, 1, 19, 0, 0, 0, ds.Shanghai)
	runner := job.NewRunner(st, hub, market.CN, now)
	source := &quoteLocalSource{}
	runner.SetStocks([]ds.StockSource{source}, 1)
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	s := New(Options{PasswordHash: string(hash)}, st, hub, runner)
	s.now = func() time.Time { return now }
	t.Cleanup(s.Close)
	h := s.Handler()
	cookies := do(h, http.MethodPost, "/api/auth/login", `{"password":"correct-horse"}`, nil, "").Result().Cookies()
	read := func(query string) (dates []string, needsRefresh bool) {
		t.Helper()
		w := do(h, http.MethodGet, "/api/securities/fund/510300/series"+query, "", cookies, "")
		var out struct {
			Dates        []string `json:"dates"`
			NeedsRefresh bool     `json:"needsRefresh"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
			t.Fatalf("response: %d %s (%v)", w.Code, w.Body, err)
		}
		return out.Dates, out.NeedsRefresh
	}
	if dates, needed := read("?local=1"); len(dates) != 1 || dates[0] != "2026-11-30" || !needed || source.calls != 0 {
		t.Fatalf("local-first response: dates=%v needsRefresh=%t providerCalls=%d", dates, needed, source.calls)
	}
	if dates, needed := read(""); len(dates) != 2 || dates[1] != "2026-12-01" || needed || source.calls != 1 {
		t.Fatalf("online response: dates=%v needsRefresh=%t providerCalls=%d", dates, needed, source.calls)
	}
}
