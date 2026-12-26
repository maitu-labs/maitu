package web

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func TestListedFundRejectStock(t *testing.T) {
	h := newTestServer(t)
	w := do(h, http.MethodGet, "/api/funds/600000/close-gap", "", testAdminCookies(t, h), "")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非场内基金不能查场内差值: %d", w.Code)
	}
}

func TestListedFundGap(t *testing.T) {
	_, st := newTestServerStore(t)
	ctx := t.Context()
	const code = "159655"
	const date = "2026-12-24"
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, ds.Shanghai)
	s := &Server{store: st, now: func() time.Time { return now }}
	c := listedCache{ListedUnit: ds.ListedUnit{Date: date, NAV: 1.8087}}
	save := func(mult, vol float64) {
		bars := []ds.StockBar{{Date: date, Close: 1.987, Mult: mult}, {Date: "2026-12-25", Close: 1.994, Mult: 1}}
		ext := []ds.StockExt{{Date: date, Open: 1.989, High: 1.989, Low: 1.958, Volume: vol}, {Date: "2026-12-25", Volume: 300}}
		if err := st.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"tdx": {code: bars}}, map[string][]ds.StockExt{code: ext}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want bool) {
		t.Helper()
		got, err := s.listedComparison(ctx, code, c)
		if err != nil || got.Date != date || (got.Gap != nil) != want {
			t.Fatalf("want %v, got %+v, %v", want, got, err)
		}
		if want && (got.Close != 1.987 || got.NAV != 1.8087 || math.Abs(*got.Gap-(1.987/1.8087-1)) > 1e-9) {
			t.Fatal(got)
		}
		if !want && (got.Close != 0 || got.NAV != 0) {
			t.Fatalf("过旧或未对齐时只留日期 %+v", got)
		}
	}
	check(false)
	save(2, 100)
	check(false)
	save(1, 0)
	check(false)
	save(1, 100)
	check(true) // 周六，24 日仅落后一个交易日。不能拼 25 日的 1.994。
	now = time.Date(2026, 12, 28, 10, 0, 0, 0, ds.Shanghai)
	check(true)
	now = now.Add(6 * time.Hour)
	check(false)
	now = now.AddDate(0, 0, -3)
	c.NAV = 0.18087
	check(false)
}

func TestListedFundCache(t *testing.T) {
	_, st := newTestServerStore(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, ds.Shanghai)
	s := &Server{store: st, now: func() time.Time { return now }}
	var calls atomic.Int32
	fetch := func(_ context.Context, code string) (ds.ListedUnit, error) {
		calls.Add(1)
		if code == "161226" {
			return ds.ListedUnit{}, errors.New("断网")
		}
		return ds.ListedUnit{Date: "2026-12-24", NAV: 1.8087}, nil
	}
	first := now.Format(time.RFC3339)
	same := func() {
		c, err := s.listedUnit(t.Context(), "159655", fetch)
		if err != nil || c.FirstSeen != first || c.NAV != 1.8087 {
			t.Errorf("%+v %v", c, err)
		}
	}
	var group sync.WaitGroup
	for range 8 {
		group.Go(same)
	}
	group.Wait()
	s = &Server{store: st, now: s.now}
	same()
	if calls.Load() != 1 {
		t.Fatal("重复获取", calls.Load())
	}
	now = now.AddDate(0, 0, 1)
	same()
	for range 2 {
		c, err := s.listedUnit(t.Context(), "161226", fetch)
		if err != nil || !c.Failed || c.NAV != 0 {
			t.Fatalf("串代码 %+v %v", c, err)
		}
	}
	if calls.Load() != 3 {
		t.Fatal("应按日更新并缓存失败", calls.Load())
	}
	if watched, err := st.WatchedFunds(t.Context()); err != nil || len(watched) != 0 {
		t.Fatal(watched, err)
	}
}

func TestFundNoticeEndpoint(t *testing.T) {
	var calls int
	s := &Server{now: time.Now}
	s.opt.FundNotice = func(_ context.Context, code string, _ time.Time) ds.FundNotice {
		calls++
		return ds.FundNotice{Code: "159655", Title: "二级市场交易价格溢价风险提示及停复牌公告"}
	}
	for _, code := range []string{"513100", "161226", "159655"} {
		req := httptest.NewRequest("GET", "/", nil)
		req.SetPathValue("code", code)
		w := httptest.NewRecorder()
		s.fundNotice(w, req)
		if w.Code != 200 || strings.Contains(w.Body.String(), "停复牌") != (code == "159655") {
			t.Errorf("%s %s", code, w.Body)
		}
	}
	if calls != 2 {
		t.Fatalf("沪市不应外查，实际请求 %d", calls)
	}
}
