package web

import (
	"encoding/json"
	"fmt"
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

func watchTestServer(t *testing.T) (*store.Store, http.Handler, []*http.Cookie) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "watch.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub := &ds.Hub{}
	now := time.Date(2026, 12, 10, 19, 0, 0, 0, ds.Shanghai)
	runner := job.NewRunner(st, hub, market.CN, now)
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	s := New(Options{PasswordHash: string(hash)}, st, hub, runner)
	s.now = func() time.Time { return now }
	t.Cleanup(s.Close)
	h := s.Handler()
	cookies := do(h, http.MethodPost, "/api/auth/login", `{"password":"correct-horse"}`, nil, "").Result().Cookies()
	return st, h, cookies
}

func TestSecurityFundamentalsLatestFirst(t *testing.T) {
	st, h, cookies := watchTestServer(t)
	ctx := t.Context()
	var items []ds.Fundamental
	for i := range 10 { // 10 期，接口只给最近 8 期，从新到旧
		roe := float64(10 + i)
		items = append(items, ds.Fundamental{Code: "600519", ReportDate: fmt.Sprintf("%d-12-31", 2015+i), Published: fmt.Sprintf("%d-03-30", 2016+i), ROE: &roe})
	}
	if err := st.SaveFundamentals(ctx, items, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveCashDividends(ctx, []ds.CashDividend{
		{Code: "600519", ExDate: "2024-06-19", CashPerShare: 30.876}, {Code: "600519", ExDate: "2025-06-26", CashPerShare: 27.673},
	}); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/securities/stock/600519/fundamentals", "", cookies, "")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d %s", w.Code, w.Body)
	}
	var out struct {
		Reports []struct {
			ReportDate string   `json:"reportDate"`
			ROE        *float64 `json:"roe"`
			ProfitYoY  *float64 `json:"profitYoY"`
		} `json:"reports"`
		Dividends []struct {
			ExDate string `json:"exDate"`
		} `json:"dividends"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Reports) != fundamentalRowsMax || out.Reports[0].ReportDate != "2024-12-31" || out.Reports[7].ReportDate != "2017-12-31" {
		t.Fatalf("reports should be the latest 8, newest first: %+v", out.Reports)
	}
	if out.Reports[0].ROE == nil || *out.Reports[0].ROE != 19 || out.Reports[0].ProfitYoY != nil {
		t.Fatalf("values must pass through, missing stays null: %+v", out.Reports[0])
	}
	if len(out.Dividends) != 2 || out.Dividends[0].ExDate != "2025-06-26" {
		t.Fatalf("dividends newest first: %+v", out.Dividends)
	}

	// 没有数据的个股：空数组（不是 null），页面据此给出“怎么补”。
	w = do(h, http.MethodGet, "/api/securities/stock/000001/fundamentals", "", cookies, "")
	if w.Code != http.StatusOK || !json.Valid(w.Body.Bytes()) {
		t.Fatalf("empty stock: %d %s", w.Code, w.Body)
	}
	var empty map[string]json.RawMessage
	_ = json.Unmarshal(w.Body.Bytes(), &empty)
	if string(empty["reports"]) != "[]" || string(empty["dividends"]) != "[]" {
		t.Fatalf("empty stock must return empty arrays: %s", w.Body)
	}

	for _, path := range []string{"/api/securities/fund/510300/fundamentals", "/api/securities/stock/60051/fundamentals"} {
		if w := do(h, http.MethodGet, path, "", cookies, ""); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: want 400, got %d", path, w.Code)
		}
	}
}

func TestSecuritySeriesCarriesFloatMarketValue(t *testing.T) {
	st, h, cookies := watchTestServer(t)
	ctx := t.Context()
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600519": {
		{Date: "2026-12-09", Close: 1500, Mult: 1}, {Date: "2026-12-10", Close: 1520, Mult: 1},
	}}); err != nil {
		t.Fatal(err)
	}
	total, float := 1.9e12, 1.85e12
	if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{"600519": {
		{Date: "2026-12-10", Open: 1505, High: 1525, Low: 1500, Volume: 3e6, Amount: 4.5e9, TotalMV: &total, FloatMV: &float},
	}}); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/securities/stock/600519/series?local=1", "", cookies, "")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d %s", w.Code, w.Body)
	}
	var out struct {
		Dates   []string   `json:"dates"`
		TotalMv []*float64 `json:"totalMv"`
		FloatMv []*float64 `json:"floatMv"`
		Amount  []*float64 `json:"amount"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.FloatMv) != len(out.Dates) || len(out.Dates) != 2 {
		t.Fatalf("floatMv must align with dates: %s", w.Body)
	}
	if out.FloatMv[0] != nil || out.FloatMv[1] == nil || *out.FloatMv[1] != 18500 || out.TotalMv[1] == nil || *out.TotalMv[1] != 19000 {
		t.Fatalf("floatMv / totalMv in 亿元, null where ext is missing: %s", w.Body)
	}
	// v7 K1：成交额（元）按日期对齐，没有扩展数据的日子为 null（K 线悬停信息框不显示，不估算）。
	if len(out.Amount) != 2 || out.Amount[0] != nil || out.Amount[1] == nil || *out.Amount[1] != 4.5e9 {
		t.Fatalf("amount must align with dates in 元, null where ext is missing: %s", w.Body)
	}
}

func TestSecuritySeriesValuationBeforeBarAlignment(t *testing.T) {
	st, h, cookies := watchTestServer(t)
	ctx := t.Context()
	// 估值扩展行比 K 线多，按 K 线对齐以后将凑不齐 60 个样本。
	var ext []ds.StockExt
	for i := range 60 {
		d := time.Date(2025, 1, i+1, 0, 0, 0, 0, time.UTC)
		ext = append(ext, ds.StockExt{Date: d.Format(time.DateOnly), PETTM: new(10.0)})
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600519": {{Date: ext[59].Date, Close: 100, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{"600519": ext}); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/securities/stock/600519/series?local=1", "", cookies, "")
	var out struct {
		Valuation map[string]store.ValuationWindow `json:"valuation"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if pe := out.Valuation["5y"].PE; pe == nil || pe.Pct != 100 || pe.From != ext[0].Date {
		t.Fatalf("missing five-year valuation: %+v", pe)
	}
}
