package job

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/config"
)

// X3：新旧主题解析；旧 crypto:SYM 等价 auto/spot。
func TestParseCryptoTopic(t *testing.T) {
	venue, market, sym, ok := parseCryptoTopic("crypto:BTCUSDT")
	if !ok || venue != "auto" || market != "spot" || sym != "BTCUSDT" {
		t.Fatalf("旧主题解析：%s %s %s %v", venue, market, sym, ok)
	}
	venue, market, sym, ok = parseCryptoTopic("crypto:okx:perp:BTCUSDT")
	if !ok || venue != "okx" || market != "perp" || sym != "BTCUSDT" {
		t.Fatalf("新主题解析：%s %s %s %v", venue, market, sym, ok)
	}
	for _, bad := range []string{"crypto:bybit:spot:BTCUSDT", "crypto:okx:swap:BTCUSDT", "crypto:", "crypto:okx:perp:", "quote:stock:600519", "news"} {
		if _, _, _, ok := parseCryptoTopic(bad); ok {
			t.Fatalf("应拒绝 %q", bad)
		}
	}
}

// X3：永续未启用不构建任何永续订阅；启用时 OKX 用 -SWAP tickers、币安用 fstream /market/ws/<sym>@ticker。
func TestBuildCryptoFeedsPerp(t *testing.T) {
	syms := []string{"BTCUSDT"}
	for _, f := range buildCryptoFeeds([]string{"okx", "binance"}, syms, config.CryptoPerp{}, nil) {
		if f.market == "perp" {
			t.Fatalf("永续未启用不应有永续订阅：%+v", f)
		}
	}
	feeds := buildCryptoFeeds(nil, nil, config.CryptoPerp{Enabled: true, Venues: []string{"okx", "binance"}, Symbols: syms}, nil)
	var okxPerp, binPerp int
	for _, f := range feeds {
		if f.market != "perp" {
			t.Fatalf("启用后应只有永续订阅：%+v", f)
		}
		switch f.source {
		case "okx":
			okxPerp++
			args, _ := json.Marshal(f.args)
			if !strings.Contains(string(args), "BTC-USDT-SWAP") || !strings.Contains(f.urls[0], "/ws/v5/public") {
				t.Fatalf("OKX 永续订阅：%+v", f)
			}
			// X4：现有永续连接同时订阅全 SWAP 强平。
			if !strings.Contains(string(args), "liquidation-orders") {
				t.Fatalf("OKX 永续应订阅 liquidation-orders：%+v", f)
			}
		case "binance":
			binPerp++
			// X4：币安永续新增 @forceOrder 强平 feed（liq=true），与 @ticker 各一条连接。
			switch f.urls[0] {
			case "wss://fstream.binance.com/market/ws/btcusdt@ticker":
				if f.liq {
					t.Fatalf("ticker feed 不应标记 liq：%+v", f)
				}
			case "wss://fstream.binance.com/market/ws/btcusdt@forceOrder":
				if !f.liq {
					t.Fatalf("forceOrder feed 应标记 liq：%+v", f)
				}
			default:
				t.Fatalf("币安永续地址：%+v", f.urls)
			}
		}
	}
	if okxPerp != 1 || binPerp != 2 {
		t.Fatalf("永续订阅数 okx=%d binance=%d", okxPerp, binPerp)
	}
}

// X3：事件带 venue/market；规范主题与旧主题别名路由；primary 非 auto 时旧主题只收首选交易所现货。
func TestPublishCryptoVenueMarketAndLegacyAlias(t *testing.T) {
	h := NewLiveQuoteHub(nil, nil, func() bool { return true })
	t.Cleanup(h.Close)
	perpCh, stopPerp := h.Subscribe("crypto:okx:perp:BTCUSDT")
	defer stopPerp()
	legacyCh, stopLegacy := h.Subscribe("crypto:BTCUSDT")
	defer stopLegacy()
	binCh, stopBin := h.Subscribe("crypto:binance:spot:BTCUSDT")
	defer stopBin()

	h.publishCrypto("okx", "perp", "BTCUSDT", LiveEvent{"crypto_tick", CryptoTick{Symbol: "BTCUSDT", Price: 1, Source: "okx"}})
	select {
	case ev := <-perpCh:
		tick, ok := ev.Data.(CryptoTick)
		if !ok || tick.Venue != "okx" || tick.Market != "perp" {
			t.Fatalf("永续事件应带 venue/market：%+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing perp tick")
	}
	select {
	case ev := <-legacyCh:
		t.Fatalf("永续不应进入旧主题：%+v", ev)
	case <-time.After(30 * time.Millisecond):
	}

	// primary=auto：okx 现货事件进入旧主题。
	h.publishCrypto("okx", "spot", "BTCUSDT", LiveEvent{"crypto_tick", CryptoTick{Symbol: "BTCUSDT", Price: 2, Source: "okx", Venue: "okx", Market: "spot"}})
	select {
	case ev := <-legacyCh:
		if tick, ok := ev.Data.(CryptoTick); !ok || tick.Market != "spot" || tick.Venue != "okx" {
			t.Fatalf("旧主题现货事件：%+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing legacy spot tick")
	}

	// primary=okx：binance 现货事件只到规范主题，不进旧主题。
	h.mu.Lock()
	h.primary = "okx"
	h.mu.Unlock()
	h.publishCrypto("binance", "spot", "BTCUSDT", LiveEvent{"crypto_tick", CryptoTick{Symbol: "BTCUSDT", Price: 3, Source: "binance", Venue: "binance", Market: "spot"}})
	select {
	case <-binCh:
	case <-time.After(time.Second):
		t.Fatal("missing binance canonical tick")
	}
	select {
	case ev := <-legacyCh:
		t.Fatalf("primary=okx 时旧主题不应收 binance：%+v", ev)
	case <-time.After(30 * time.Millisecond):
	}
}

// X3：连接失败/短路推送不可用事件（带 venue/market），10 秒内同主题节流。
func TestPublishUnavailableThrottle(t *testing.T) {
	h := NewLiveQuoteHub(nil, nil, func() bool { return true })
	t.Cleanup(h.Close)
	ch, stop := h.Subscribe("crypto:binance:perp:BTCUSDT")
	defer stop()
	h.publishUnavailable(exchangeFeed{source: "binance", market: "perp", symbols: []string{"BTCUSDT"}}, "451/403 短路")
	select {
	case ev := <-ch:
		data, ok := ev.Data.(CryptoUnavailable)
		if ev.Type != "crypto_unavailable" || !ok || data.Venue != "binance" || data.Market != "perp" || data.Symbol != "BTCUSDT" || data.Reason == "" {
			t.Fatalf("不可用事件：%+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("missing unavailable event")
	}
	h.publishUnavailable(exchangeFeed{source: "binance", market: "perp", symbols: []string{"BTCUSDT"}}, "451/403 短路")
	select {
	case ev := <-ch:
		t.Fatalf("10 秒内应节流：%+v", ev)
	case <-time.After(30 * time.Millisecond):
	}
}

// X3：WS 解码事件经 annotateCryptoVenue 标注 venue/market。
func TestAnnotateCryptoVenue(t *testing.T) {
	_, ev := decodeBinanceLive([]byte(`{"e":"24hrTicker","E":1796043000000,"s":"BTCUSDT","c":"96250.1","P":"1.5"}`))
	ev = annotateCryptoVenue(ev, "binance", "perp")
	tick, ok := ev.Data.(CryptoTick)
	if !ok || tick.Venue != "binance" || tick.Market != "perp" {
		t.Fatalf("annotate：%+v", ev)
	}
	_, ev = decodeOKXLive([]byte(`{"arg":{"channel":"candle1m","instId":"BTC-USDT"},"data":[["1796043000000","10","12","8","11","4","4","40","1"]]}`), map[string]string{"BTC-USDT": "BTCUSDT"}, nil)
	ev = annotateCryptoVenue(ev, "okx", "spot")
	bar, ok := ev.Data.(CryptoBar)
	if !ok || bar.Venue != "okx" || bar.Market != "spot" {
		t.Fatalf("annotate bar：%+v", ev)
	}
}

func TestUnavailableByFeed(t *testing.T) {
	h := NewLiveQuoteHub(nil, nil, func() bool { return true })
	defer h.Close()
	symbols := []string{"BTCUSDT"}
	spot, stop := h.Subscribe("crypto:okx:spot:BTCUSDT")
	defer stop()
	quote, stop := h.Subscribe("crypto:binance:perp:BTCUSDT")
	defer stop()
	liq, stop := h.Subscribe("crypto:liq:binance:BTCUSDT")
	defer stop()
	check := func(ch <-chan LiveEvent, purpose string) {
		t.Helper()
		select {
		case ev := <-ch:
			if u, ok := ev.Data.(CryptoUnavailable); !ok || u.Purpose != purpose {
				t.Fatalf("want %s, got %+v", purpose, ev)
			}
		default:
			t.Fatalf("missing %s", purpose)
		}
	}
	okx := cryptoFeeds("okx", symbols)
	h.publishUnavailable(okx[1], "分钟线故障")
	h.publishUnavailable(okx[0], "报价故障")
	check(spot, "bar")
	check(spot, "quote")
	bin := cryptoPerpFeeds("binance", symbols, nil)
	h.publishUnavailable(bin[1], "强平故障")
	check(liq, "liquidation")
	if len(quote) != 0 {
		t.Fatal("强平故障不应发送到报价主题")
	}
	h.publishCrypto("binance", "perp", symbols[0], LiveEvent{"crypto_tick", CryptoTick{Symbol: symbols[0], Price: 100}})
	if len(quote) != 1 || (<-quote).Type != "crypto_tick" {
		t.Fatal("未收到报价")
	}
	h.publishUnavailable(bin[0], "报价故障")
	check(quote, "quote")
	replay, closeReplay := h.Subscribe("crypto:binance:perp:BTCUSDT")
	defer closeReplay()
	check(replay, "quote")
	if len(replay) != 0 {
		t.Fatal("不能重放故障前的报价")
	}
}
