package okx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// v5 W5：现货交易对清单只收 live、可同步计价币、统一写法与 InstID 互逆的交易对；24h 成交额取 volCcy24h（计价币）。
func TestSpotSymbolsAndTickers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("instType") != "SPOT" {
			t.Errorf("instType=%q", r.URL.Query().Get("instType"))
		}
		switch r.URL.Path {
		case "/api/v5/public/instruments":
			w.Write([]byte(`{"code":"0","msg":"","data":[
				{"instId":"BTC-USDT","baseCcy":"BTC","quoteCcy":"USDT","state":"live"},
				{"instId":"DOGE-USDT","baseCcy":"DOGE","quoteCcy":"USDT","state":"live"},
				{"instId":"ETH-BTC","baseCcy":"ETH","quoteCcy":"BTC","state":"live"},
				{"instId":"OLD-USDT","baseCcy":"OLD","quoteCcy":"USDT","state":"suspend"},
				{"instId":"BTC-EUR","baseCcy":"BTC","quoteCcy":"EUR","state":"live"},
				{"instId":"BTC-TRY","baseCcy":"BTC","quoteCcy":"TRY","state":"live"}]}`))
		case "/api/v5/market/tickers":
			w.Write([]byte(`{"code":"0","msg":"","data":[
				{"instId":"BTC-USDT","last":"91000","open24h":"90000","high24h":"92000","low24h":"89000","vol24h":"10","volCcy24h":"910000"},
				{"instId":"DOGE-USDT","last":"0.3","open24h":"0.25","high24h":"0.31","low24h":"0.24","vol24h":"1000","volCcy24h":""}]}`))
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	syms, err := SpotSymbols(ctx, srv.Client(), srv.URL)
	if err != nil || len(syms) != 3 || syms[0].Symbol != "BTCUSDT" || syms[1].Symbol != "DOGEUSDT" || syms[2].Symbol != "ETHBTC" || syms[2].Quote != "BTC" {
		t.Fatalf("symbols %+v %v", syms, err)
	}
	for _, s := range syms {
		if InstID(s.Symbol) != s.Base+"-"+s.Quote {
			t.Errorf("InstID round-trip %s → %s", s.Symbol, InstID(s.Symbol))
		}
	}
	tickers, err := SpotTickers24h(ctx, srv.Client(), srv.URL)
	if err != nil || len(tickers) != 2 {
		t.Fatalf("tickers %+v %v", tickers, err)
	}
	btc := tickers["BTCUSDT"]
	if btc.Last == nil || *btc.Last != 91000 || btc.High == nil || *btc.High != 92000 || btc.QuoteVolume == nil || *btc.QuoteVolume != 910000 {
		t.Fatalf("btc %+v", btc)
	}
	if tickers["DOGEUSDT"].QuoteVolume != nil {
		t.Fatal("empty volCcy24h must stay missing, not 0")
	}
}

func TestSpotSymbolsErrorCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"code":"50011","msg":"Too Many Requests","data":[]}`))
	}))
	defer srv.Close()
	if _, err := SpotSymbols(context.Background(), srv.Client(), srv.URL); err == nil {
		t.Fatal("non-zero code must be an error")
	}
}
