package web

import (
	"cmp"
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

type quoteLocalSource struct {
	calls int
	name  string
}

func (s *quoteLocalSource) Name() string { return cmp.Or(s.name, "quote-test") }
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

// 内置数据源没有北交所日线：接口不能再说“要刷新”，也不去问数据源；装了外部个股插件时照旧去取。
func TestBeijingShareDailyDoesNotAskBuiltinSources(t *testing.T) {
	h, cookies, _, s := newChatServer(t, "", nil)
	now := time.Date(2026, 12, 25, 19, 0, 0, 0, ds.Shanghai)
	s.now = func() time.Time { return now }
	source := &quoteLocalSource{name: "tdx"}
	if !ds.BuiltinStock("tdx") {
		t.Fatal("tdx 应是内置源")
	}
	s.runner.SetStocks([]ds.StockSource{source}, 1)
	read := func(path string) map[string]any {
		t.Helper()
		w := do(h, http.MethodGet, path, "", cookies, "")
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s (%v)", path, w.Code, w.Body, err)
		}
		return out
	}
	const bse = "/api/securities/stock/920121/series"
	if out := read(bse + "?local=1"); out["needsRefresh"] == true {
		t.Fatalf("北交所不该再要求刷新：%v", out)
	}
	if out := read(bse); len(out["dates"].([]any)) != 0 || source.calls != 0 {
		t.Fatalf("不该去问内置源（%d 次）：%v", source.calls, out)
	}
	if out := read("/api/securities/stock/600519/series?local=1"); out["needsRefresh"] != true {
		t.Fatalf("沪深股票照旧：%v", out)
	}
	source.name = "some-plugin"
	if out := read(bse + "?local=1"); out["needsRefresh"] != true {
		t.Fatalf("外部插件可能有北交所日线，要照旧去取：%v", out)
	}
	if read(bse); source.calls != 1 {
		t.Fatalf("外部插件应被问一次：%d", source.calls)
	}
}

func TestSecuritySeriesCompleteSessions(t *testing.T) {
	h, cookies, st, s := newChatServer(t, "", nil)
	now := time.Date(2026, 12, 26, 11, 0, 0, 0, ds.Shanghai)
	s.now = func() time.Time { return now }
	read := func() (string, []string) {
		t.Helper()
		rec := do(h, http.MethodGet, "/api/securities/fund/160416/series?local=1", "", cookies, "")
		var out struct {
			SessionWindow struct {
				AsOf, LastComplete string
				TradingDay         bool
				Dates              []string
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("%d %s %v", rec.Code, rec.Body, err)
		}
		window := out.SessionWindow
		if window.AsOf != now.Format(time.DateOnly) || window.TradingDay != (now.Day() == 25) {
			t.Fatalf("日历未对齐到请求日：%+v", window)
		}
		return window.LastComplete, window.Dates
	}
	if last, dates := read(); last != "2026-12-25" || len(dates) != 0 {
		t.Fatalf("空库也应按日历给出最后完整日：%s %v", last, dates)
	}
	var bars []ds.StockBar
	var days []store.CalendarDay
	for d := now.AddDate(0, 0, -30); d.Year() == 2026; d = d.AddDate(0, 0, 1) {
		date := d.Format(time.DateOnly)
		open := d.Weekday() != time.Saturday && d.Weekday() != time.Sunday && date != "2026-12-10"
		if open && d.Before(now) {
			bars = append(bars, ds.StockBar{Date: date, Close: 2.14, Mult: 1})
		}
		if d.Month() == time.December {
			days = append(days, store.CalendarDay{Date: date, Open: open})
		}
	}
	if err := st.SaveStockBars(t.Context(), "fixture", map[string][]ds.StockBar{"160416": bars}); err != nil {
		t.Fatal(err)
	}
	if last, dates := read(); last != "2026-12-25" || len(dates) != 0 {
		t.Fatalf("缺交易日 12 月 10 日却向前凑满：%s %v", last, dates)
	}
	// 同样的日线，只有本地日历明确这天休市才算连续。
	if _, err := st.ApplyOfficialCalendar(t.Context(), days, store.CalendarSourceOfficial, now); err != nil {
		t.Fatal(err)
	}
	if last, dates := read(); last != "2026-12-25" || len(dates) != 20 || dates[0] != "2026-11-27" {
		t.Fatalf("休市日不应算缺口：%s %v", last, dates)
	}
	now = time.Date(2026, 12, 25, 10, 30, 0, 0, ds.Shanghai)
	if last, dates := read(); last != "2026-12-24" || len(dates) != 20 || dates[19] != last {
		t.Fatalf("盘中不能计入当日：%s %v", last, dates)
	}
}

func TestLocalIndexRefreshUsesTradingCalendar(t *testing.T) {
	h, cookies, st, s := newChatServer(t, "", nil)
	now := time.Date(2024, 12, 25, 19, 0, 0, 0, ds.Shanghai)
	s.now = func() time.Time { return now }
	var days []store.CalendarDay
	for d := 1; d <= 31; d++ {
		day := time.Date(2024, 12, d, 0, 0, 0, 0, ds.Shanghai)
		days = append(days, store.CalendarDay{Date: day.Format(time.DateOnly), Open: d != 25 && day.Weekday() != time.Saturday && day.Weekday() != time.Sunday})
	}
	if _, err := st.ApplyOfficialCalendar(t.Context(), days, store.CalendarSourceOfficial, now); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertIndexBars(t.Context(), "399006", "fixture", []ds.IndexDailyBar{{Date: "2024-12-24", Close: 200}}, now); err != nil {
		t.Fatal(err)
	}
	rec := do(h, http.MethodGet, "/api/securities/index/399006/series?local=1", "", cookies, "")
	var out struct {
		NeedsRefresh bool
		Dates        []string
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK || len(out.Dates) != 1 || out.NeedsRefresh {
		t.Fatalf("%d %s %v", rec.Code, rec.Body, err)
	}
}
