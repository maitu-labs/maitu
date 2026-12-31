package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFirstWatchRefreshesMine(t *testing.T) {
	s, _, _ := newTestServerWithStore(t)
	s.now = func() time.Time { return liveClock(10, 0) }
	s.home.quotes = func(context.Context, []keyedQuote, time.Time) (map[string]LiveQuote, error) {
		return nil, nil
	}
	ctx := t.Context()
	check := func(n int) {
		t.Helper()
		got, err := s.loadMyDay(ctx)
		if err != nil || len(got.Rows) != n || got.Counts["mine"] != n {
			t.Fatalf("同一分钟内期望 %d 只，得到 %+v，错误 %v", n, got, err)
		}
	}
	write := func(handler http.HandlerFunc, body string, status int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != status {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
	}
	check(0)
	_, gen := s.home.myday.cached(s.now())
	write(s.stockWatchAdd, `{"kind":"index","code":"000001"}`, http.StatusBadRequest)
	if _, next := s.home.myday.cached(s.now()); next != gen {
		t.Fatal("写入失败不应换代")
	}
	const stock = `{"kind":"stock","code":"000001"}`
	write(s.stockWatchAdd, stock, http.StatusOK)
	check(1)
	if _, next := s.home.myday.cached(s.now()); next == gen {
		t.Fatal("旧请求仍可覆盖新名单")
	}
	write(s.stockWatchAdd, stock, http.StatusOK)
	check(1)
	write(s.stockWatchAddMany, `[`+stock+`,{"kind":"fund","code":"510300"}]`, http.StatusOK)
	check(2)
	r := httptest.NewRequest("DELETE", "/", nil)
	r.SetPathValue("kind", "stock")
	r.SetPathValue("code", "000001")
	s.stockWatchDelete(httptest.NewRecorder(), r)
	check(1)
}
