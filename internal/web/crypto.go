package web

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"time"

	ds "market-thermometer/internal/datasource"
)

// ---- 加密货币：本地 K 线、实时价、手动同步 ----

func (s *Server) cryptoState(w http.ResponseWriter, r *http.Request) {
	c := s.opt.Crypto
	perp := c.PerpConfig()
	venues := c.Venues()
	if perp.Enabled {
		for _, v := range perp.Venues {
			if !slices.Contains(venues, v) {
				venues = append(venues, v)
			}
		}
	}
	meta := map[string]any{"venues": venues, "perpEnabled": perp.Enabled, "perpSymbols": perp.Symbols, "perpVenues": perp.Venues, "primary": c.Primary()}
	if !c.Configured() {
		meta["configured"] = false
		writeJSON(w, http.StatusOK, meta)
		return
	}
	cov, err := s.store.KlineCoverages(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	meta["configured"] = true
	meta["symbols"] = c.Symbols()
	meta["intervals"] = c.Intervals()
	meta["status"] = c.Status()
	meta["coverage"] = cov
	writeJSON(w, http.StatusOK, meta)
}

// cryptoSymbol 校验品种必须是配置里的。
func (s *Server) cryptoSymbol(w http.ResponseWriter, sym string) bool {
	if !s.opt.Crypto.Configured() {
		writeErr(w, http.StatusBadRequest, "未配置加密行情")
		return false
	}
	if !slices.Contains(s.opt.Crypto.Symbols(), sym) {
		writeErr(w, http.StatusBadRequest, "未配置的品种")
		return false
	}
	return true
}

// cryptoMinTsMs 是加密货币按需回溯的最早下限（2017-01-01 UTC），防止无限向过去空翻。
const cryptoMinTsMs int64 = 1483228800000

// cryptoFirstScreenBudget 是首屏（to=0）等待后台补拉的最长时间；超出即返回本地已有数据（RP1）。
const cryptoFirstScreenBudget = 5 * time.Second

// cryptoKlines 返回 to（UTC 毫秒，不含；0 为最新）之前最多 limit 根，more 表示更早还有。
// venue=auto（默认）按配置顺序合并读取；venue=okx/binance 只读该交易所，
// 仅当该交易所在该 market/symbol/interval 下一行数据都没有时才回退 auto 结果并置 fallback=true。
// - to == 0：若本地无数据或最新 K 线滞后超过 1 个周期，实时从交易所补齐最新 K 线并入库 DuckDB；
// - to > 0：优先读本地 DuckDB；本地见底时自动从交易所继续向前拉取更早历史并缓存入库，支持无限左拖加载。
func (s *Server) cryptoKlines(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sym, iv := q.Get("symbol"), q.Get("interval")
	market := q.Get("market")
	if market == "" {
		market = "spot"
	}
	if market != "spot" && market != "perp" {
		writeErr(w, http.StatusBadRequest, "market 须为 spot 或 perp")
		return
	}
	requestedVenue := q.Get("venue")
	if requestedVenue == "" {
		requestedVenue = "auto"
	}
	if requestedVenue != "auto" && requestedVenue != "okx" && requestedVenue != "binance" {
		writeErr(w, http.StatusBadRequest, "venue 须为 auto、okx 或 binance")
		return
	}
	if market == "perp" {
		if !s.cryptoPerpSymbol(w, sym) {
			return
		}
	} else if !s.cryptoSymbol(w, sym) {
		return
	}
	// 回退规则：选定交易所完全没有数据行才回退 auto；有数据就只返回它的数据（即使有缺口）。
	fallback := false
	if requestedVenue != "auto" {
		last, err := s.store.KlineLastForVenue(r.Context(), requestedVenue, market, sym, iv)
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		fallback = last == 0
	}
	venue := requestedVenue
	if fallback {
		venue = "auto"
	}
	klinesBefore := func(to int64, limit int) ([]ds.Kline, string, error) {
		if venue != "auto" {
			ks, err := s.store.KlinesBeforeVenue(r.Context(), venue, market, sym, iv, to, limit)
			src := ""
			if len(ks) > 0 {
				src = venue
			}
			return ks, src, err
		}
		return s.store.KlinesBeforeMarketWithSource(r.Context(), market, sym, iv, to, limit)
	}
	fetchRange := func(ctx context.Context, from, to int64) (int, string, error) {
		if venue != "auto" {
			if market == "perp" {
				n, err := s.opt.Crypto.FetchPerpRangeVenue(ctx, venue, sym, iv, from, to)
				return n, venue, err
			}
			n, err := s.opt.Crypto.FetchRangeVenue(ctx, venue, sym, iv, from, to)
			return n, venue, err
		}
		if market == "perp" {
			return s.opt.Crypto.FetchPerpRange(ctx, sym, iv, from, to)
		}
		return s.opt.Crypto.FetchRange(ctx, sym, iv, from, to)
	}
	ivDur, ok := ds.KlineIntervals[iv]
	if !ok {
		writeErr(w, http.StatusBadRequest, "不支持的周期")
		return
	}
	ivMs := ivDur.Milliseconds()
	to, _ := strconv.ParseInt(q.Get("to"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 5000 {
		limit = 600
	}
	respond := func(ks []ds.Kline, source string, more bool) {
		var lastT int64
		if len(ks) > 0 {
			lastT = ks[len(ks)-1].T
		}
		writeJSON(w, http.StatusOK, map[string]any{"klines": ks, "more": more, "source": source,
			"venue": source, "requestedVenue": requestedVenue, "fallback": fallback, "lastT": lastT})
	}

	if to == 0 {
		// 首次加载或实时尾根同步：只要已过上一根收盘边界超过 2 秒，向交易所补拉最新已收盘 K 线。
		// RP1：先读本地数据，补拉经 singleflight 按 venue/market/symbol/interval 去重后在后台执行；
		// 响应最多等待 cryptoFirstScreenBudget，超预算直接返回本地已有数据（补拉继续后台落盘），
		// 避免数据源不遵守 ctx 或 DuckDB 写锁被占用（如启动预热）阻塞首屏。
		nowMs := s.now().UnixMilli()
		var last int64
		if venue != "auto" {
			last, _ = s.store.KlineLastForVenue(r.Context(), venue, market, sym, iv)
		} else {
			last, _ = s.store.KlineLastMarket(r.Context(), market, sym, iv)
		}
		ks, source, err := klinesBefore(0, limit+1)
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		// 页面复查本地覆盖时不能触发交易所补拉。
		if q.Get("local") != "1" && (last == 0 || nowMs-last >= 2*ivMs || (q.Get("live") == "1" && nowMs-last >= ivMs+1500)) {
			fetchFrom := nowMs - int64(min(limit, 500))*ivMs
			if last > 0 {
				fetchFrom = last - 2*ivMs
			}
			key := venue + ":" + market + ":" + sym + ":" + iv
			done := s.cryptoFetchGroup.DoChan(key, func() (any, error) {
				// 补拉在响应返回后可能继续落盘：登记到服务生命周期，关停时取消并在关库前等待。
				s.doBackground(func(life context.Context) {
					bctx, cancel := context.WithTimeout(life, 30*time.Second)
					defer cancel()
					_, _, _ = fetchRange(bctx, fetchFrom, nowMs)
				})
				return nil, nil
			})
			select {
			case <-done:
				if refreshed, refreshedSource, rerr := klinesBefore(0, limit+1); rerr == nil {
					ks, source = refreshed, refreshedSource
				}
			case <-time.After(cryptoFirstScreenBudget):
			case <-r.Context().Done():
				return
			}
		}
		more := len(ks) > limit
		if more {
			ks = ks[1:]
		} else if len(ks) > 0 && ks[0].T > cryptoMinTsMs {
			// 即使本地库存不足 limit 根，交易所仍可能有更早历史，允许前端继续左拖按需拉取
			more = true
		}
		respond(ks, source, more)
		return
	}

	ks, source, err := klinesBefore(to, limit+1)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if len(ks) > limit {
		respond(ks[1:], source, true)
		return
	}

	// 本地 DuckDB 已触底：实时向交易所拉取更早一批（最多 500 根）并落盘缓存
	fetchTo := to
	if len(ks) > 0 {
		fetchTo = ks[0].T
	}
	more := false
	if fetchTo > cryptoMinTsMs {
		chunkBars := int64(min(limit, 500))
		fetchFrom := max(cryptoMinTsMs, fetchTo-chunkBars*ivMs)
		fctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		n, _, _ := fetchRange(fctx, fetchFrom, fetchTo)
		cancel()
		if n > 0 {
			if refreshed, refreshedSource, rerr := klinesBefore(to, limit+1); rerr == nil {
				ks, source = refreshed, refreshedSource
			}
			if len(ks) > limit {
				ks = ks[1:]
				more = true
			} else if len(ks) > 0 && ks[0].T > cryptoMinTsMs {
				more = true
			}
		} else {
			// 上游无数据或偶发超时/限流时，保留“可能还有更早数据”，下次请求继续重试。
			more = true
		}
	}
	respond(ks, source, more)
}

func (s *Server) cryptoPrice(w http.ResponseWriter, r *http.Request) {
	sym := r.URL.Query().Get("symbol")
	if !s.cryptoSymbol(w, sym) {
		return
	}
	p, src, err := s.opt.Crypto.Price(r.Context(), sym)
	if err != nil {
		writeInternal(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"symbol": sym, "price": p, "source": src, "time": s.now()})
}

func (s *Server) startCryptoSync(w http.ResponseWriter, r *http.Request) {
	c := s.opt.Crypto
	if !c.Configured() {
		writeErr(w, http.StatusBadRequest, "未配置加密行情")
		return
	}
	if c.Status().Running {
		writeErr(w, http.StatusConflict, "加密行情同步正在进行")
		return
	}
	c.ClearUnlisted() // 主人手动点同步是明确想再试一次，不让“没有上架”的冷却挡住
	// 与请求无关，不能用 r.Context()；登记到服务生命周期，关停时取消并等待。
	if !s.goBackground(func(ctx context.Context) { _ = c.SyncOnce(ctx) }) {
		writeErr(w, http.StatusServiceUnavailable, "服务正在关停")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
}
