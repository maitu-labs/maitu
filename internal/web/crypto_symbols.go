package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/binance"
	"market-thermometer/internal/datasource/okx"
)

// v5 W5：GET /api/crypto/symbols —— 交易所现货交易对清单（币安 exchangeInfo、OKX instruments），
// 附交易所给的滚动 24h 行情（成交额排序、加密页左栏与右栏“24h 关键位”）。只读公共接口，不需要账户或 API Key。
//
//   - 清单缓存 24 小时，24h 行情缓存 2 分钟；刷新失败时继续用旧数据（stale=true），5 分钟内不重复请求失败的交易所。
//   - 每家交易所一次刷新最多 12 秒（境内连不上币安时不拖住整个请求），auto 最坏约 24 秒，低于前端 30 秒的超时。
//   - venue=auto（默认）按“默认交易所 → 已启用的加密源 → 币安 → OKX”依次尝试，第一家成功的返回；指定 venue 时只取那一家。
//   - 走加密行情的海外出站代理设置（与资金费率同一份配置：crypto.proxy 打开时经 http_proxy）。
//   - q 模糊搜索（交易对或基础币，大小写与 - / 空格不敏感）、quote 按计价币过滤（USDT 或 other）、
//     symbols 按逗号列表精确取（左栏已关注、右栏关键位用），limit 默认 50、最多 500。

const (
	cryptoSymbolsTTL      = 24 * time.Hour
	cryptoTickersTTL      = 2 * time.Minute
	cryptoSymbolsRetry    = 5 * time.Minute
	cryptoSymbolsTimeout  = 12 * time.Second
	cryptoSymbolsLimit    = 50
	cryptoSymbolsMaxLimit = 500
)

// cryptoSymbolFetcher 是一家交易所的清单与 24h 行情请求（测试里替换成固定数据）。
type cryptoSymbolFetcher struct {
	symbols func(ctx context.Context, client *http.Client) ([]ds.CryptoSymbol, error)
	tickers func(ctx context.Context, client *http.Client) (map[string]ds.CryptoTicker24h, error)
}

var defaultCryptoSymbolFetchers = map[string]cryptoSymbolFetcher{
	"binance": {
		symbols: func(ctx context.Context, c *http.Client) ([]ds.CryptoSymbol, error) {
			return binance.SpotSymbols(ctx, c, binance.DefaultBases)
		},
		tickers: func(ctx context.Context, c *http.Client) (map[string]ds.CryptoTicker24h, error) {
			return binance.SpotTickers24h(ctx, c, binance.DefaultBases)
		},
	},
	"okx": {
		symbols: func(ctx context.Context, c *http.Client) ([]ds.CryptoSymbol, error) {
			return okx.SpotSymbols(ctx, c, okx.DefaultBase)
		},
		tickers: func(ctx context.Context, c *http.Client) (map[string]ds.CryptoTicker24h, error) {
			return okx.SpotTickers24h(ctx, c, okx.DefaultBase)
		},
	},
}

// cryptoVenueCache 是一家交易所的缓存。mu 在请求交易所期间一直持有：同一家同时只发一组请求，其余请求等它的结果。
type cryptoVenueCache struct {
	mu        sync.Mutex
	symbols   []ds.CryptoSymbol
	symbolsAt time.Time
	tickers   map[string]ds.CryptoTicker24h
	tickersAt time.Time
	failedAt  time.Time
}

type cryptoSymbolSnapshot struct {
	venue     string
	symbols   []ds.CryptoSymbol
	symbolsAt time.Time
	tickers   map[string]ds.CryptoTicker24h
	tickersAt time.Time
	stale     bool
}

type cryptoSymbolCatalog struct {
	fetchers map[string]cryptoSymbolFetcher

	mu     sync.Mutex
	proxy  string
	client *http.Client
	venues map[string]*cryptoVenueCache
}

func newCryptoSymbolCatalog(fetchers map[string]cryptoSymbolFetcher) *cryptoSymbolCatalog {
	return &cryptoSymbolCatalog{fetchers: fetchers, venues: map[string]*cryptoVenueCache{}}
}

// cryptoSymbolCatalogs 按 Server 各存一份（server.go 不归本包改，用 sync.Map 挂在 Server 指针上；测试可预先放入桩）。
var cryptoSymbolCatalogs sync.Map // *Server → *cryptoSymbolCatalog

func (s *Server) cryptoSymbolCatalog() *cryptoSymbolCatalog {
	if v, ok := cryptoSymbolCatalogs.Load(s); ok {
		return v.(*cryptoSymbolCatalog)
	}
	v, _ := cryptoSymbolCatalogs.LoadOrStore(s, newCryptoSymbolCatalog(defaultCryptoSymbolFetchers))
	return v.(*cryptoSymbolCatalog)
}

// outbound 返回资金费率监控当前用的代理与已启用的加密源（ConfigureLiveCrypto 每次热重载都会更新）。
func (m *fundingMonitor) outbound() (string, []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.proxy, slices.Clone(m.venues)
}

// httpClient 按代理设置返回出站客户端；代理变了就换一个，并清掉失败冷却（缓存的数据和代理无关，保留）。
func (c *cryptoSymbolCatalog) httpClient(proxy string) *http.Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client != nil && c.proxy == proxy {
		return c.client
	}
	if c.client != nil {
		c.client.CloseIdleConnections()
	}
	transport := &http.Transport{} // 不读环境变量代理：只按配置决定直连或经代理（与资金费率一致）
	if proxy != "" {
		if u, err := url.Parse(proxy); err == nil && u.Host != "" && u.Scheme != "" {
			transport.Proxy = http.ProxyURL(u)
		}
	}
	c.proxy = proxy
	c.client = &http.Client{Transport: transport, Timeout: cryptoSymbolsTimeout}
	for _, v := range c.venues {
		v.mu.Lock()
		v.failedAt = time.Time{}
		v.mu.Unlock()
	}
	return c.client
}

func (c *cryptoSymbolCatalog) venue(name string) *cryptoVenueCache {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := c.venues[name]
	if v == nil {
		v = &cryptoVenueCache{}
		c.venues[name] = v
	}
	return v
}

// load 取一家交易所的清单与 24h 行情：新鲜就直接用缓存；过期就刷新，刷新失败时退回旧数据（stale）。
// 清单完全取不到时返回错误（错误只冷却 5 分钟，不会被缓存 24 小时）。
func (c *cryptoSymbolCatalog) load(ctx context.Context, name string, client *http.Client, now time.Time) (*cryptoSymbolSnapshot, error) {
	f, ok := c.fetchers[name]
	if !ok {
		return nil, errUnknownCryptoVenue
	}
	v := c.venue(name)
	v.mu.Lock()
	defer v.mu.Unlock()
	cooling := !v.failedAt.IsZero() && now.Sub(v.failedAt) < cryptoSymbolsRetry
	// 调用方断开不该让一次刷新半途作废、进而冷却；用脱离取消的上下文，清单与行情两次请求合计不超过 12 秒。
	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cryptoSymbolsTimeout)
	defer cancel()
	var lastErr error
	if !cooling && (v.symbols == nil || now.Sub(v.symbolsAt) >= cryptoSymbolsTTL) {
		if syms, err := f.symbols(fetchCtx, client); err == nil && len(syms) > 0 {
			v.symbols, v.symbolsAt = syms, now
		} else {
			lastErr = err
			v.failedAt = now
		}
	}
	if v.symbols == nil {
		if lastErr == nil {
			lastErr = errCryptoSymbolsCooling
		}
		return nil, lastErr
	}
	cooling = !v.failedAt.IsZero() && now.Sub(v.failedAt) < cryptoSymbolsRetry
	if !cooling && (v.tickers == nil || now.Sub(v.tickersAt) >= cryptoTickersTTL) {
		if tickers, err := f.tickers(fetchCtx, client); err == nil {
			v.tickers, v.tickersAt = tickers, now
		} else {
			v.failedAt = now
		}
	}
	return &cryptoSymbolSnapshot{
		venue: name, symbols: v.symbols, symbolsAt: v.symbolsAt, tickers: v.tickers, tickersAt: v.tickersAt,
		stale: now.Sub(v.symbolsAt) >= cryptoSymbolsTTL || v.tickers == nil || now.Sub(v.tickersAt) >= cryptoTickersTTL,
	}, nil
}

type cryptoSymbolsError string

func (e cryptoSymbolsError) Error() string { return string(e) }

const (
	errUnknownCryptoVenue   = cryptoSymbolsError("unknown venue")
	errCryptoSymbolsCooling = cryptoSymbolsError("刚失败过，5 分钟后再试")
)

// cryptoSymbolVenueOrder 是 auto 时的尝试顺序：默认交易所 → 已启用的加密源 → 币安 → OKX（去重，只认 binance / okx）。
func cryptoSymbolVenueOrder(primary string, sources []string) []string {
	var out []string
	for _, v := range append(append([]string{primary}, sources...), "binance", "okx") {
		if (v == "binance" || v == "okx") && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

type cryptoSymbolItem struct {
	ds.CryptoSymbol
	ds.CryptoTicker24h
	Pct24h   *float64 `json:"pct24h"` // (last / open24h − 1) × 100，两者都有时才给
	Followed bool     `json:"followed"`
}

type cryptoSymbolsResponse struct {
	Venue     string             `json:"venue"`
	Total     int                `json:"total"`     // 过滤后的总数（limit 之前）
	SymbolsAt int64              `json:"symbolsAt"` // 清单取到的时间（UTC 毫秒）
	TickersAt int64              `json:"tickersAt"` // 24h 行情取到的时间；没取到为 0
	Stale     bool               `json:"stale"`     // 用的是过期缓存（刷新失败）
	Items     []cryptoSymbolItem `json:"items"`
}

// normalizeCryptoQuery 统一搜索词：大写，去掉 - / _ 与空白（doge-usdt、DOGE/USDT 都按 DOGEUSDT 搜）。
func normalizeCryptoQuery(q string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '-', '/', '_', ' ', '\t':
			return -1
		}
		return r
	}, strings.ToUpper(strings.TrimSpace(q)))
}

// cryptoSymbolMatchRank 是搜索命中的档次（越小越靠前）：交易对完全一致 0、基础币一致 1、基础币前缀 2、交易对包含 3；不命中 -1。
func cryptoSymbolMatchRank(sym ds.CryptoSymbol, q string) int {
	switch {
	case q == "":
		return 3
	case sym.Symbol == q:
		return 0
	case sym.Base == q:
		return 1
	case strings.HasPrefix(sym.Base, q):
		return 2
	case strings.Contains(sym.Symbol, q):
		return 3
	}
	return -1
}

// buildCryptoSymbols 按查询条件从快照里挑出交易对：symbols 精确列表优先（按请求顺序，不受 limit）；
// 否则按 q、quote 过滤，先按命中档次、再按 24h 成交额从高到低（没有成交额的排最后），最后按交易对字母序。
func buildCryptoSymbols(snap *cryptoSymbolSnapshot, q, quote string, exact []string, limit int, followed []string) cryptoSymbolsResponse {
	resp := cryptoSymbolsResponse{Venue: snap.venue, SymbolsAt: snap.symbolsAt.UnixMilli(), Stale: snap.stale, Items: []cryptoSymbolItem{}}
	if snap.tickers != nil {
		resp.TickersAt = snap.tickersAt.UnixMilli()
	}
	item := func(sym ds.CryptoSymbol) cryptoSymbolItem {
		it := cryptoSymbolItem{CryptoSymbol: sym, CryptoTicker24h: snap.tickers[sym.Symbol], Followed: slices.Contains(followed, sym.Symbol)}
		if it.Last != nil && it.Open != nil {
			it.Pct24h = new((*it.Last / *it.Open - 1) * 100)
		}
		return it
	}
	if len(exact) > 0 {
		index := make(map[string]ds.CryptoSymbol, len(snap.symbols))
		for _, sym := range snap.symbols {
			index[sym.Symbol] = sym
		}
		for _, code := range exact {
			if sym, ok := index[code]; ok {
				resp.Items = append(resp.Items, item(sym))
			}
		}
		resp.Total = len(resp.Items)
		return resp
	}
	type ranked struct {
		item cryptoSymbolItem
		rank int
	}
	var hits []ranked
	for _, sym := range snap.symbols {
		switch {
		case quote == "other" && sym.Quote == "USDT":
			continue
		case quote != "" && quote != "other" && sym.Quote != quote:
			continue
		}
		rank := cryptoSymbolMatchRank(sym, q)
		if rank < 0 {
			continue
		}
		hits = append(hits, ranked{item(sym), rank})
	}
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		av, bv := a.item.QuoteVolume, b.item.QuoteVolume
		if (av == nil) != (bv == nil) {
			return av != nil
		}
		if av != nil && *av != *bv {
			return *av > *bv
		}
		return a.item.Symbol < b.item.Symbol
	})
	resp.Total = len(hits)
	for i := 0; i < len(hits) && i < limit; i++ {
		resp.Items = append(resp.Items, hits[i].item)
	}
	return resp
}

func (s *Server) cryptoSymbols(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	venue := query.Get("venue")
	if venue == "" {
		venue = "auto"
	}
	if venue != "auto" && venue != "binance" && venue != "okx" {
		writeErr(w, http.StatusBadRequest, "venue 须为 auto、binance 或 okx")
		return
	}
	limit := cryptoSymbolsLimit
	if raw := query.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeErr(w, http.StatusBadRequest, "limit 须为正整数")
			return
		}
		limit = min(n, cryptoSymbolsMaxLimit)
	}
	quote := strings.ToUpper(strings.TrimSpace(query.Get("quote")))
	if quote == "OTHER" {
		quote = "other"
	}
	var exact []string
	for _, code := range strings.Split(query.Get("symbols"), ",") {
		if code = normalizeCryptoQuery(code); code != "" && !slices.Contains(exact, code) {
			exact = append(exact, code)
		}
		if len(exact) >= cryptoSymbolsMaxLimit {
			break
		}
	}

	proxy, sources := s.funding.outbound()
	catalog := s.cryptoSymbolCatalog()
	client := catalog.httpClient(proxy)
	order := []string{venue}
	if venue == "auto" {
		order = cryptoSymbolVenueOrder(s.opt.Crypto.Primary(), sources)
	}
	now := s.now()
	for _, name := range order {
		snap, err := catalog.load(r.Context(), name, client, now)
		if err != nil {
			continue
		}
		writeJSON(w, http.StatusOK, buildCryptoSymbols(snap, normalizeCryptoQuery(query.Get("q")), quote, exact, limit, s.opt.Crypto.Symbols()))
		return
	}
	writeErr(w, http.StatusBadGateway, "交易所列表暂时取不到")
}
