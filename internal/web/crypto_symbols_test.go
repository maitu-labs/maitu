package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
)

func cryptoSymbolTestF(v float64) *float64 { return &v }

// cryptoSymbolStub 是一家交易所的固定数据；down 为 true 时两个请求都失败。
type cryptoSymbolStub struct {
	symbols    []ds.CryptoSymbol
	tickers    map[string]ds.CryptoTicker24h
	down       atomic.Bool
	tickerDown atomic.Bool
	symCalls   atomic.Int32
	tickCalls  atomic.Int32
}

func (st *cryptoSymbolStub) fetcher() cryptoSymbolFetcher {
	return cryptoSymbolFetcher{
		symbols: func(context.Context, *http.Client) ([]ds.CryptoSymbol, error) {
			st.symCalls.Add(1)
			if st.down.Load() {
				return nil, errors.New("down")
			}
			return st.symbols, nil
		},
		tickers: func(context.Context, *http.Client) (map[string]ds.CryptoTicker24h, error) {
			st.tickCalls.Add(1)
			if st.down.Load() || st.tickerDown.Load() {
				return nil, errors.New("down")
			}
			return st.tickers, nil
		},
	}
}

func cryptoSymbolsTestServer(t *testing.T, now *time.Time, fetchers map[string]cryptoSymbolFetcher, followed []string) *Server {
	t.Helper()
	s := &Server{now: func() time.Time { return *now }}
	s.opt.Crypto = job.NewCryptoSyncer(nil, nil, followed, nil, time.Minute)
	cryptoSymbolCatalogs.Store(s, newCryptoSymbolCatalog(fetchers))
	t.Cleanup(func() { cryptoSymbolCatalogs.Delete(s) })
	return s
}

func getCryptoSymbols(t *testing.T, s *Server, query string) (int, cryptoSymbolsResponse) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.cryptoSymbols(rec, httptest.NewRequest(http.MethodGet, "/api/crypto/symbols?"+query, nil))
	var resp cryptoSymbolsResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode %s: %v", rec.Body, err)
		}
	}
	return rec.Code, resp
}

func binanceSymbolStub() *cryptoSymbolStub {
	return &cryptoSymbolStub{
		symbols: []ds.CryptoSymbol{
			{Symbol: "BTCUSDT", Base: "BTC", Quote: "USDT"}, {Symbol: "DOGEUSDT", Base: "DOGE", Quote: "USDT"},
			{Symbol: "ETHUSDT", Base: "ETH", Quote: "USDT"}, {Symbol: "ETHBTC", Base: "ETH", Quote: "BTC"},
			{Symbol: "DOGEBTC", Base: "DOGE", Quote: "BTC"}, {Symbol: "NEWUSDT", Base: "NEW", Quote: "USDT"},
		},
		tickers: map[string]ds.CryptoTicker24h{
			"BTCUSDT":  {Last: cryptoSymbolTestF(91000), Open: cryptoSymbolTestF(91000 / 1.01), High: cryptoSymbolTestF(92000), Low: cryptoSymbolTestF(89000), QuoteVolume: cryptoSymbolTestF(9e9)},
			"ETHUSDT":  {Last: cryptoSymbolTestF(3000), QuoteVolume: cryptoSymbolTestF(5e9)},
			"DOGEUSDT": {Last: cryptoSymbolTestF(0.3), Open: cryptoSymbolTestF(0.25), QuoteVolume: cryptoSymbolTestF(1e9)},
			"ETHBTC":   {Last: cryptoSymbolTestF(0.033), QuoteVolume: cryptoSymbolTestF(800)},
			"DOGEBTC":  {Last: cryptoSymbolTestF(0.000003), QuoteVolume: cryptoSymbolTestF(2)},
		},
	}
}

// 按 24h 成交额排序、q 模糊搜索、quote 过滤、symbols 精确取、已关注标记，以及 24 小时 / 2 分钟两档缓存。
func TestCryptoSymbolsSortSearchAndCache(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	bn := binanceSymbolStub()
	s := cryptoSymbolsTestServer(t, &now, map[string]cryptoSymbolFetcher{"binance": bn.fetcher()}, []string{"BTCUSDT", "ETHUSDT"})

	code, resp := getCryptoSymbols(t, s, "venue=binance&limit=3")
	if code != http.StatusOK || resp.Venue != "binance" || resp.Total != 6 || len(resp.Items) != 3 || resp.Stale {
		t.Fatalf("code=%d resp=%+v", code, resp)
	}
	if got := [3]string{resp.Items[0].Symbol, resp.Items[1].Symbol, resp.Items[2].Symbol}; got != [3]string{"BTCUSDT", "ETHUSDT", "DOGEUSDT"} {
		t.Fatalf("turnover order %v", got)
	}
	btc := resp.Items[0]
	if !btc.Followed || btc.Pct24h == nil || *btc.Pct24h < 0.999 || *btc.Pct24h > 1.001 || btc.High == nil || *btc.High != 92000 {
		t.Fatalf("btc %+v", btc)
	}
	if eth := resp.Items[1]; !eth.Followed || eth.Pct24h != nil {
		t.Fatalf("pct24h needs open24h: %+v", eth)
	}
	if resp.SymbolsAt != now.UnixMilli() || resp.TickersAt != now.UnixMilli() {
		t.Fatalf("timestamps %+v", resp)
	}

	// q：基础币一致排在包含之前；大小写与分隔符不敏感。没有成交额的 NEWUSDT 排在有成交额的后面。
	_, resp = getCryptoSymbols(t, s, "venue=binance&q=doge")
	if len(resp.Items) != 2 || resp.Items[0].Symbol != "DOGEUSDT" || resp.Items[1].Symbol != "DOGEBTC" || resp.Items[0].Followed {
		t.Fatalf("q=doge %+v", resp.Items)
	}
	_, resp = getCryptoSymbols(t, s, "venue=binance&q=Doge-BTC")
	if len(resp.Items) != 1 || resp.Items[0].Symbol != "DOGEBTC" {
		t.Fatalf("q=Doge-BTC %+v", resp.Items)
	}
	_, resp = getCryptoSymbols(t, s, "venue=binance&q=USDT")
	if len(resp.Items) != 4 || resp.Items[3].Symbol != "NEWUSDT" {
		t.Fatalf("missing turnover sorts last %+v", resp.Items)
	}
	_, resp = getCryptoSymbols(t, s, "venue=binance&quote=other")
	if len(resp.Items) != 2 || resp.Items[0].Quote != "BTC" {
		t.Fatalf("quote=other %+v", resp.Items)
	}
	_, resp = getCryptoSymbols(t, s, "venue=binance&symbols=ETHUSDT,btcusdt,NOPE,ETHUSDT")
	if len(resp.Items) != 2 || resp.Items[0].Symbol != "ETHUSDT" || resp.Items[1].Symbol != "BTCUSDT" {
		t.Fatalf("symbols keeps request order %+v", resp.Items)
	}
	if bn.symCalls.Load() != 1 || bn.tickCalls.Load() != 1 {
		t.Fatalf("cache hit: symbols=%d tickers=%d", bn.symCalls.Load(), bn.tickCalls.Load())
	}

	// 3 分钟后 24h 行情过期、清单不过期；25 小时后清单也刷新。
	now = now.Add(3 * time.Minute)
	getCryptoSymbols(t, s, "venue=binance")
	if bn.symCalls.Load() != 1 || bn.tickCalls.Load() != 2 {
		t.Fatalf("ticker refresh: symbols=%d tickers=%d", bn.symCalls.Load(), bn.tickCalls.Load())
	}
	now = now.Add(25 * time.Hour)
	getCryptoSymbols(t, s, "venue=binance")
	if bn.symCalls.Load() != 2 || bn.tickCalls.Load() != 3 {
		t.Fatalf("list refresh: symbols=%d tickers=%d", bn.symCalls.Load(), bn.tickCalls.Load())
	}

	for _, bad := range []string{"venue=ftx", "limit=0", "limit=x"} {
		if code, _ := getCryptoSymbols(t, s, bad); code != http.StatusBadRequest {
			t.Errorf("%s → %d", bad, code)
		}
	}
	if code, resp := getCryptoSymbols(t, s, "venue=binance&limit=9999"); code != http.StatusOK || len(resp.Items) != 6 {
		t.Fatalf("limit is capped, not rejected: %d %d", code, len(resp.Items))
	}
}

// 刷新失败时用旧数据（stale）且 5 分钟内不重复请求；auto 时一家不可用就换下一家；全都取不到返回 502。
func TestCryptoSymbolsOutageFallbackAndStale(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	bn := binanceSymbolStub()
	ok := &cryptoSymbolStub{symbols: []ds.CryptoSymbol{{Symbol: "BTCUSDT", Base: "BTC", Quote: "USDT"}}, tickers: map[string]ds.CryptoTicker24h{}}
	s := cryptoSymbolsTestServer(t, &now, map[string]cryptoSymbolFetcher{"binance": bn.fetcher(), "okx": ok.fetcher()}, []string{"BTCUSDT"})

	if _, resp := getCryptoSymbols(t, s, ""); resp.Venue != "binance" {
		t.Fatalf("auto starts with binance: %+v", resp)
	}
	// 24h 行情刷新失败：继续用旧行情，标 stale。
	now = now.Add(3 * time.Minute)
	bn.tickerDown.Store(true)
	code, resp := getCryptoSymbols(t, s, "venue=binance")
	if code != http.StatusOK || !resp.Stale || resp.Items[0].Symbol != "BTCUSDT" || resp.TickersAt != now.Add(-3*time.Minute).UnixMilli() {
		t.Fatalf("stale tickers: %d %+v", code, resp)
	}
	calls := bn.tickCalls.Load()
	getCryptoSymbols(t, s, "venue=binance")
	if bn.tickCalls.Load() != calls {
		t.Fatal("failed venue must cool down before retrying")
	}

	// 币安整个不可用且没有缓存（新目录）：auto 换 OKX；指定币安返回 502。
	fresh := binanceSymbolStub()
	fresh.down.Store(true)
	s2 := cryptoSymbolsTestServer(t, &now, map[string]cryptoSymbolFetcher{"binance": fresh.fetcher(), "okx": ok.fetcher()}, nil)
	if code, resp := getCryptoSymbols(t, s2, "venue=auto"); code != http.StatusOK || resp.Venue != "okx" || len(resp.Items) != 1 || resp.Items[0].Followed {
		t.Fatalf("auto fallback: %d %+v", code, resp)
	}
	if code, _ := getCryptoSymbols(t, s2, "venue=binance"); code != http.StatusBadGateway {
		t.Fatalf("explicit venue outage → %d", code)
	}
	// 5 分钟冷却过后恢复。
	fresh.down.Store(false)
	now = now.Add(time.Minute)
	if code, _ := getCryptoSymbols(t, s2, "venue=binance"); code != http.StatusBadGateway {
		t.Fatalf("still cooling after 1 minute → %d", code)
	}
	now = now.Add(5 * time.Minute)
	if code, resp := getCryptoSymbols(t, s2, "venue=binance"); code != http.StatusOK || resp.Total != 6 {
		t.Fatalf("recovered: %d %+v", code, resp)
	}

	// 两家都取不到、也没有缓存：502，前端退回只显示已关注列表。
	b3, o3 := binanceSymbolStub(), &cryptoSymbolStub{}
	b3.down.Store(true)
	o3.down.Store(true)
	s3 := cryptoSymbolsTestServer(t, &now, map[string]cryptoSymbolFetcher{"binance": b3.fetcher(), "okx": o3.fetcher()}, nil)
	if code, _ := getCryptoSymbols(t, s3, ""); code != http.StatusBadGateway || b3.symCalls.Load() != 1 || o3.symCalls.Load() != 1 {
		t.Fatalf("all venues down → %d (calls %d/%d)", code, b3.symCalls.Load(), o3.symCalls.Load())
	}
}

func TestCryptoSymbolVenueOrderAndProxyClient(t *testing.T) {
	for _, c := range []struct {
		primary string
		sources []string
		want    []string
	}{
		{"auto", nil, []string{"binance", "okx"}},
		{"okx", []string{"binance"}, []string{"okx", "binance"}},
		{"auto", []string{"okx", "other", "binance"}, []string{"okx", "binance"}},
	} {
		if got := cryptoSymbolVenueOrder(c.primary, c.sources); len(got) != len(c.want) || got[0] != c.want[0] || got[1] != c.want[1] {
			t.Errorf("%s %v → %v", c.primary, c.sources, got)
		}
	}
	cat := newCryptoSymbolCatalog(nil)
	direct := cat.httpClient("")
	if direct.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("direct mode must ignore environment proxies")
	}
	if cat.httpClient("") != direct {
		t.Fatal("same proxy reuses the client")
	}
	proxied := cat.httpClient("http://127.0.0.1:9999")
	u, err := proxied.Transport.(*http.Transport).Proxy(&http.Request{})
	if err != nil || u == nil || u.Host != "127.0.0.1:9999" {
		t.Fatalf("proxy %v %v", u, err)
	}
	var m fundingMonitor
	m.configure([]string{"okx", "binance"}, "http://127.0.0.1:9999")
	if proxy, venues := m.outbound(); proxy != "http://127.0.0.1:9999" || len(venues) != 2 || venues[0] != "okx" {
		t.Fatalf("outbound %q %v", proxy, venues)
	}
}

func TestNormalizeCryptoQuery(t *testing.T) {
	for in, want := range map[string]string{" doge ": "DOGE", "doge-usdt": "DOGEUSDT", "DOGE/USDT": "DOGEUSDT", "eth_btc": "ETHBTC"} {
		if got := normalizeCryptoQuery(in); got != want {
			t.Errorf("%q → %q", in, got)
		}
	}
}
