package binance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// v5 W5：交易对清单只收 TRADING、允许现货、计价币可同步的交易对；主站 451 时改用下一个地址。
func TestSpotSymbolsAndTickersWithMirrorFallback(t *testing.T) {
	var blocked atomic.Int32
	main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blocked.Add(1)
		w.WriteHeader(http.StatusUnavailableForLegalReasons)
	}))
	defer main.Close()
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/exchangeInfo":
			w.Write([]byte(`{"symbols":[
				{"symbol":"BTCUSDT","status":"TRADING","baseAsset":"BTC","quoteAsset":"USDT","isSpotTradingAllowed":true},
				{"symbol":"DOGEUSDT","status":"TRADING","baseAsset":"DOGE","quoteAsset":"USDT","isSpotTradingAllowed":true},
				{"symbol":"ETHBTC","status":"TRADING","baseAsset":"ETH","quoteAsset":"BTC","isSpotTradingAllowed":true},
				{"symbol":"LUNAUSDT","status":"BREAK","baseAsset":"LUNA","quoteAsset":"USDT","isSpotTradingAllowed":true},
				{"symbol":"BTCEUR","status":"TRADING","baseAsset":"BTC","quoteAsset":"EUR","isSpotTradingAllowed":true},
				{"symbol":"XUSDT","status":"TRADING","baseAsset":"X","quoteAsset":"USDT","isSpotTradingAllowed":false}]}`))
		case "/api/v3/ticker/24hr":
			if r.URL.Query().Get("type") != "MINI" {
				t.Errorf("type=%q", r.URL.Query().Get("type"))
			}
			w.Write([]byte(`[
				{"symbol":"BTCUSDT","openPrice":"90000.00","highPrice":"92000.00","lowPrice":"89000.00","lastPrice":"91000.00","volume":"10","quoteVolume":"910000.5"},
				{"symbol":"DOGEUSDT","openPrice":"0.25","highPrice":"0.31","lowPrice":"0.24","lastPrice":"0.30","volume":"1000","quoteVolume":"0"}]`))
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	}))
	defer mirror.Close()
	ctx, bases := context.Background(), []string{main.URL, mirror.URL}
	syms, err := SpotSymbols(ctx, mirror.Client(), bases)
	if err != nil || len(syms) != 3 || syms[0].Symbol != "BTCUSDT" || syms[2].Base != "ETH" || syms[2].Quote != "BTC" {
		t.Fatalf("symbols %+v %v", syms, err)
	}
	tickers, err := SpotTickers24h(ctx, mirror.Client(), bases)
	if err != nil || len(tickers) != 2 {
		t.Fatalf("tickers %+v %v", tickers, err)
	}
	if btc := tickers["BTCUSDT"]; btc.QuoteVolume == nil || *btc.QuoteVolume != 910000.5 || btc.Low == nil || *btc.Low != 89000 {
		t.Fatalf("btc %+v", btc)
	}
	if tickers["DOGEUSDT"].QuoteVolume != nil {
		t.Fatal("zero quote volume must stay missing")
	}
	if blocked.Load() != 2 {
		t.Fatalf("main base should be tried once per call, got %d", blocked.Load())
	}
}

func TestSpotSymbolsOtherErrorStops(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	if _, err := SpotSymbols(context.Background(), srv.Client(), []string{srv.URL, srv.URL}); err == nil || calls.Load() != 1 {
		t.Fatalf("429 must stop at the first base: err=%v calls=%d", err, calls.Load())
	}
}
