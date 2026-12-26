package web

import (
	"net/http"
	"testing"

	"market-thermometer/internal/quote"
)

func TestIntradayAndIndexRouteValidation(t *testing.T) {
	h := newTestServer(t)
	cookies := testAdminCookies(t, h)
	for _, path := range []string{
		"/api/securities/ofund/110022/quote", "/api/securities/stock/60051x/quote",
		"/api/securities/stock/600519/intraday?interval=1w", "/api/securities/ofund/110022/intraday",
		"/api/indices/history?codes=abc", "/api/indices/history?from=2026-13-01",
	} {
		if w := do(h, "GET", path, "", cookies, ""); w.Code != http.StatusBadRequest {
			t.Errorf("GET %s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := do(h, "GET", "/api/indices/history", "", cookies, ""); w.Code != http.StatusOK {
		t.Fatalf("index catalog: %d %s", w.Code, w.Body)
	}
	if w := do(h, "GET", "/api/securities/stock/600519/quote", "", nil, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("quote authentication: %d %s", w.Code, w.Body)
	}
}

// 五日图的三页 1 分钟线和各周期分钟 K 必须与当日分时请求同一市场。
func TestIntradayMarketMatchesMinute(t *testing.T) {
	for _, tc := range []struct {
		code string
		want uint8
	}{
		{"920008", quote.MarketBJ},
		{"430047", quote.MarketBJ},
		{"830799", quote.MarketBJ},
		{"600519", quote.MarketSH},
		{"510300", quote.MarketSH},
		{"000001", quote.MarketSZ},
		{"159915", quote.MarketSZ},
	} {
		key := quote.Key{Kind: quote.KindStock, Code: tc.code}
		if got := tdxMarket(tc.code); got != tc.want || got != key.Market() {
			t.Errorf("%s 分钟 K 市场=%d，分时市场=%d，期望 %d", tc.code, got, key.Market(), tc.want)
		}
	}
}
