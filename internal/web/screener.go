package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"market-thermometer/internal/job"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
)

// screenerCache 的互斥锁只保护缓存字段读写；构建经 singleflight 合并，不再持锁扫库。
type screenerCache struct {
	mu      sync.Mutex
	asOf    string
	version string
	builtAt time.Time
	rows    []store.ScreenerRow
	gen     uint64 // 失效代际：构建途中发生失效时，旧构建结果不写回缓存
	flight  singleflight.Group
}

type screenerBuild struct {
	rows []store.ScreenerRow
	asOf string
}

func (s *Server) invalidateScreenerCache() {
	s.screenerCache.mu.Lock()
	s.screenerCache.gen++
	s.screenerCache.rows = nil
	s.screenerCache.asOf = ""
	s.screenerCache.builtAt = time.Time{}
	s.screenerCache.mu.Unlock()
	s.screenerHistory.drop()
	// 清理持久化快照需要投研写锁，放在缓存锁之外，避免长写期间拖住所有读请求。
	_ = s.store.ClearScreenerSnapshot(context.Background())
}

func (s *Server) syncFundamentals(w http.ResponseWriter, r *http.Request) {
	var req struct {
		From string `json:"from"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "财报同步参数无效")
		return
	}
	if err := job.ResetFirstBackfillFailures(r.Context(), s.store, "fundamentals"); err != nil {
		writeErr(w, http.StatusInternalServerError, "首次回填重试状态清理失败")
		return
	}
	status, err := s.runner.StartFundamentalSync(strings.TrimSpace(req.From))
	if err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusAccepted, status)
}

// screener 基于本地 stock_bar + stock_daily_ext 进行全市场筛选、排序与可选的历史截面后验回测。
func (s *Server) screener(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	weights, err := parseScreenerWeights(q.Get("factorWeights"))
	if err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	refresh := q.Get("refresh") == "1"
	asOfReq := strings.TrimSpace(q.Get("asOf"))
	if asOfReq != "" {
		if _, err := time.Parse("2006-01-02", asOfReq); err != nil {
			writeErr(w, http.StatusBadRequest, "历史截面日期格式应为 YYYY-MM-DD")
			return
		}
	}

	// 筛选条件解析与过滤共用 store.ScreenerMatcher（多因子回测的逐期股票池过滤用同一实现）。
	filter := screen.FromQuery(q)
	if err := filter.Check(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.runScreen(ctx, filter, asOfReq, refresh, &screenPage{sort: q.Get("sort"), ranked: weights != nil})
	if err != nil {
		var notFound *store.BoardNotFoundError
		var unknown *store.ExcludeNotFoundError
		if errors.As(err, &notFound) || errors.As(err, &unknown) {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if res.HistoryLacking != "" {
		res.Matched = nil // 不出名单：没有名次可排，也没有东西可以批量加自选
	}
	rows, matched, asOf, elapsedMs := res.Rows, res.Matched, res.AsOf, res.ElapsedMs

	sortKey := q.Get("sort")
	if sortKey == "" {
		sortKey = "mv"
	}
	desc := q.Get("desc") != "0"
	var neutralFactors []string
	if weights != nil {
		neutralFactors = scoreScreenerRows(matched, weights)
		sortKey, desc = "compositeScore", true
	}
	store.SortScreenerRows(matched, sortKey, desc)

	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	total := len(matched)
	if len(matched) > limit {
		matched = matched[:limit]
	}
	fillScreenerNames(ctx, s, matched)

	v, err := s.store.ScreenerBacktestVersion(ctx)
	if err != nil && !errors.Is(err, store.ErrMarketChanging) {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	rev, err := s.store.HS300CalendarRevision(ctx)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	var backtest *store.ScreenerBacktestSummary
	if asOfReq != "" && len(matched) > 0 {
		btBegan := time.Now()
		if bt, err := s.store.FillScreenerForwardReturns(ctx, asOf, res.ForwardDays, matched); err == nil {
			backtest = bt
		}
		elapsedMs += time.Since(btBegan).Milliseconds()
	}

	stockCount, reportCount, valuationCount, dividendCount := 0, 0, 0, 0
	for _, row := range rows {
		if row.Kind == "stock" {
			stockCount++
			if row.ROE != nil || row.ProfitYoY != nil || row.DebtRatio != nil {
				reportCount++
			}
			if row.TotalMV != nil || row.PETTM != nil || row.PB != nil {
				valuationCount++
			}
			if row.DivYieldTTM != nil {
				dividendCount++
			}
		}
	}
	response := map[string]any{
		"calendarRevision": rev, "backtestVersion": v,
		"asOf":                asOf,
		"universe":            len(rows),
		"total":               total,
		"watched":             res.Watched,
		"pricing":             res.Pricing,
		"elapsedMs":           elapsedMs,
		"items":               matched,
		"backtest":            backtest,
		"fundamentalCoverage": map[string]int{"covered": reportCount, "total": stockCount},
		// V13：估值（市值 / PE / PB）与股息率的覆盖；估值缺失时选股页说明缺什么，而不是“放宽条件”。
		"valuationCoverage": map[string]int{"covered": valuationCount, "total": stockCount},
		"dividendCoverage":  map[string]int{"covered": dividendCount, "total": stockCount},
		"valuationSource":   s.runner != nil && s.runner.HasValuationSource(ctx),
	}
	if weights != nil {
		response["factorWeights"] = weights
		response["neutralFactors"] = neutralFactors
	}
	// 预备截面：股票行是新装时先用最近一年多的日线算的。页面据此写“历史还在补”，近 5 年分位、股息率不出数。
	if res.Prep {
		response["prep"] = true
		req := screenerBacktestRequest{Filters: map[string]string{}, Sort: sortKey, Desc: q.Get("desc"), FactorWeights: weights}
		for k := range q {
			req.Filters[k] = q.Get(k)
		}
		spec, _, _, _ := sbtSpec(req, asOf)
		if _, err := s.store.FormalMarketDay(ctx, job.MarketNeeds(spec), asOf); errors.Is(err, store.ErrMarketFilling) {
			response["backtestWait"] = err.Error()
		} else if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
	}
	if res.HistoryLacking != "" {
		response["historyLacking"] = res.HistoryLacking
	}
	response["industryCoverage"] = res.IndustryCount
	if len(res.Excluded) > 0 {
		response["excluded"], response["noIndustry"] = res.Excluded, res.NoIndustry
	}
	if len(res.NoData) > 0 {
		response["noDataMarkets"] = res.NoData
	}
	if res.Industry != nil {
		response["industry"] = res.Industry
	}
	if res.Board != nil {
		response["board"] = res.Board
	}
	if asOfReq != "" && res.IndustryCount > 0 {
		response["boardNote"] = "行业与板块成分为当前通达信快照，历史截面按当前成分归类（含后视信息）"
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) screenerPresetsList(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ScreenerPresets(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) screenerPresetSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string `json:"name"`
		FiltersJSON string `json:"filtersJson"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len([]rune(name)) > 32 {
		writeErr(w, http.StatusBadRequest, "方案名称须为 1–32 个字符")
		return
	}
	if strings.TrimSpace(req.FiltersJSON) == "" || len(req.FiltersJSON) > 8192 {
		writeErr(w, http.StatusBadRequest, "筛选条件数据非法")
		return
	}
	saved, err := s.store.SaveScreenerPreset(r.Context(), name, req.FiltersJSON, s.now())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) screenerPresetDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "无效的方案 ID")
		return
	}
	if err := s.store.DeleteScreenerPreset(r.Context(), id); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) sectorETFs(w http.ResponseWriter, r *http.Request) {
	began := time.Now()
	items, asOf, err := s.store.SectorETFRadar(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	sufficiency := store.SectorETFSufficiency(items)
	writeJSON(w, http.StatusOK, map[string]any{
		"asOf":       asOf,
		"items":      items,
		"elapsedMs":  time.Since(began).Milliseconds(),
		"sufficient": sufficiency.Sufficient,
		"reason":     sufficiency.Reason,
	})
}

func (s *Server) stockWatchList(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.StockWatched(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	for _, it := range list {
		if it.Name == "" && it.Kind != store.SecOFund {
			s.names.Request(it.Code)
		}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) stockWatchAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind string `json:"kind"`
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	req.Code = strings.TrimSpace(req.Code)
	if (req.Kind != "stock" && req.Kind != "fund" && req.Kind != "ofund") || len(req.Code) != 6 {
		writeErr(w, http.StatusBadRequest, "无效的证券类别或代码")
		return
	}
	if err := s.store.WatchStock(r.Context(), req.Kind, req.Code, s.now()); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if req.Kind == "ofund" {
		_ = s.store.WatchFund(r.Context(), req.Code, s.now())
	} else {
		s.home.myday.invalidateMine()
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) stockWatchDelete(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	code := r.PathValue("code")
	if err := s.store.UnwatchStock(r.Context(), kind, code); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if kind == "ofund" {
		_ = s.store.UnwatchFund(r.Context(), code)
	} else {
		s.home.myday.invalidateMine()
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// screenerBuildTimeout 是一次全市场选股快照构建的上限（冷启动扫描较慢）。
const screenerBuildTimeout = 5 * time.Minute

func (s *Server) loadScreener(ctx context.Context, refresh bool) ([]store.ScreenerRow, string, int64, error) {
	began := time.Now()
	// 取版本也可能等待。先记下代际，期间被清空的旧请求不能把结果写回。
	c := &s.screenerCache
	c.mu.Lock()
	gen := c.gen
	c.mu.Unlock()
	version, err := s.store.AnalyticsVersion(ctx)
	if err != nil {
		return nil, "", 0, err
	}
	if version == "" {
		rows, asOf, err := s.store.BuildScreenerSnapshot(ctx)
		return rows, asOf, time.Since(began).Milliseconds(), err
	}
	c.mu.Lock()
	if !refresh && c.gen == gen && c.version == version && len(c.rows) > 0 && time.Since(c.builtAt) < 10*time.Minute {
		rows, asOf := c.rows, c.asOf
		c.mu.Unlock()
		return rows, asOf, time.Since(began).Milliseconds(), nil
	}
	c.mu.Unlock()
	// refresh 请求不搭非 refresh 的在途构建；代际拼进 key，失效后的新请求不会复用旧构建。
	key := version + "|" + strconv.FormatUint(gen, 10)
	if refresh {
		key += "|refresh"
	}
	built, err := sharedLoad(ctx, s, &c.flight, key, screenerBuildTimeout, func(ctx context.Context) (screenerBuild, error) {
		rows, asOf, err := s.store.BuildScreenerSnapshot(ctx)
		if err != nil {
			return screenerBuild{}, err
		}
		c.mu.Lock()
		if c.gen == gen {
			c.version = version
			c.rows, c.asOf, c.builtAt = rows, asOf, time.Now()
		}
		c.mu.Unlock()
		return screenerBuild{rows: rows, asOf: asOf}, nil
	})
	if err != nil {
		return nil, "", 0, err
	}
	return built.rows, built.asOf, time.Since(began).Milliseconds(), nil
}

// fillScreenerNames 给结果页里快照建好后才补到名称的行填上名称（快照会缓存，名称可能是旧的空值），
// 仍缺的交给后台补名。
func fillScreenerNames(ctx context.Context, s *Server, rows []store.ScreenerRow) {
	var items []store.Security
	for _, row := range rows {
		if row.Name == "" {
			items = append(items, store.Security{Kind: row.Kind, Code: row.Code})
		}
	}
	if len(items) == 0 {
		return
	}
	names := s.secNames(ctx, items)
	for i := range rows {
		if rows[i].Name == "" {
			rows[i].Name = names[rows[i].Kind+":"+rows[i].Code]
		}
	}
}
