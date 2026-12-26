package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/portfolio"
	"market-thermometer/internal/store"
)

type paletteHit struct {
	store.Security
	Held    bool `json:"held,omitempty"`
	Watched bool `json:"watched,omitempty"`
}

func (s *Server) searchSecurities(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.SearchSecurities(r.Context(), r.URL.Query().Get("q"), 30)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	for _, it := range list {
		if it.Name == "" && it.Kind != store.SecOFund {
			s.names.Request(it.Code)
		}
	}
	n, err := s.store.NameCount(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	// 只给命令面板的同码候选补充归属，避免为了排序回放账户或额外发请求。
	if r.URL.Query().Get("palette") == "1" && len(list) > 0 {
		hits := make([]paletteHit, len(list))
		held, _ := s.store.SimHeldCodes(r.Context())
		watch, _ := s.store.StockWatched(r.Context())
		watched := make(map[string]bool, len(watch))
		for _, it := range watch {
			watched[it.Kind+":"+it.Code] = true
		}
		for i, it := range list {
			hits[i].Security = it
			hits[i].Held = held[it.Code] == it.Kind
			hits[i].Watched = watched[it.Kind+":"+it.Code]
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": hits, "names": n})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": list, "names": n})
}

func (s *Server) startNames(w http.ResponseWriter, r *http.Request) {
	st, err := s.runner.StartNames()
	if errors.Is(err, job.ErrBusy) {
		writeInternal(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, st)
}

func (s *Server) portfolios(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.Portfolios(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	for _, p := range list {
		for _, it := range p.Items {
			if it.Name == "" && it.Kind != store.SecOFund {
				s.names.Request(it.Code)
			}
		}
	}
	writeJSON(w, http.StatusOK, list)
}

// savePortfolio 新增（POST）或修改（PUT /{id}）组合。场外基金会自动加入自选，以便每日同步净值。
func (s *Server) savePortfolio(w http.ResponseWriter, r *http.Request) {
	var p store.Portfolio
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	p.ID = 0
	if idText := r.PathValue("id"); idText != "" {
		id, err := strconv.ParseInt(idText, 10, 64)
		if err != nil || id <= 0 {
			writeErr(w, http.StatusNotFound, "组合不存在")
			return
		}
		p.ID = id
	}
	p.Name, p.Note = strings.TrimSpace(p.Name), strings.TrimSpace(p.Note)
	if err := validatePortfolio(p); err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	id, err := s.store.SavePortfolio(r.Context(), p, s.now())
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "组合不存在")
		return
	}
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	for _, it := range p.Items {
		if it.Kind == store.SecOFund {
			if err := s.store.WatchFund(r.Context(), it.Code, s.now()); err != nil {
				writeInternal(w, http.StatusInternalServerError, err)
				return
			}
		}
	}
	saved, err := s.store.Portfolio(r.Context(), id)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func validatePortfolio(p store.Portfolio) error {
	if p.Name == "" || len([]rune(p.Name)) > 40 {
		return errors.New("组合名称须为 1–40 个字符")
	}
	if len([]rune(p.Note)) > 500 {
		return errors.New("备注最多 500 个字符")
	}
	if p.Start != "" {
		if _, err := time.Parse("2006-01-02", p.Start); err != nil {
			return errors.New("起始日格式应为 YYYY-MM-DD")
		}
	}
	if len(p.Items) == 0 || len(p.Items) > 100 {
		return errors.New("组合须有 1–100 个持仓")
	}
	seen := map[string]bool{}
	for _, it := range p.Items {
		switch {
		case it.Kind != store.SecStock && it.Kind != store.SecFund && it.Kind != store.SecOFund:
			return errors.New("持仓类别须为 stock / fund / ofund")
		case !reFundCode.MatchString(it.Code):
			return errors.New("证券代码应为 6 位数字")
		case !(it.Weight > 0 && it.Weight <= 1e6):
			return errors.New(it.Code + " 的权重须为正数")
		case seen[it.Kind+it.Code]:
			return errors.New(it.Code + " 重复")
		}
		seen[it.Kind+it.Code] = true
	}
	return nil
}

func (s *Server) deletePortfolio(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusNotFound, "组合不存在")
		return
	}
	if err := s.store.DeletePortfolio(r.Context(), id); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// analyzePortfolio 分析组合（只读本地数据）；?start= 覆盖组合保存的起始日。
func (s *Server) analyzePortfolio(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var p store.Portfolio
	if err == nil {
		p, err = s.store.Portfolio(r.Context(), id)
	}
	if err != nil {
		writeErr(w, http.StatusNotFound, "组合不存在")
		return
	}
	if r.Method == http.MethodPost {
		var req struct {
			Weights map[string]float64 `json:"weights"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "组合试算权重格式无效")
			return
		}
		items, err := trialPortfolioWeights(p.Items, req.Weights)
		if err != nil {
			writeInternal(w, http.StatusBadRequest, err)
			return
		}
		p.Items = items
	}
	start := p.Start
	if q := r.URL.Query().Get("start"); q != "" {
		if _, err := time.Parse("2006-01-02", q); err != nil {
			writeErr(w, http.StatusBadRequest, "起始日格式应为 YYYY-MM-DD")
			return
		}
		start = q
	}
	rebalance := r.URL.Query().Get("rebalance")
	switch rebalance {
	case "", "none", "monthly", "quarterly", "yearly", "threshold":
	default:
		writeErr(w, http.StatusBadRequest, "再平衡模式须为 none / monthly / quarterly / yearly / threshold")
		return
	}
	dca, _ := strconv.ParseFloat(r.URL.Query().Get("dca"), 64)
	if dca < 0 || dca > 1e8 {
		dca = 0
	}
	costBps := 0.0
	if raw := r.URL.Query().Get("costBps"); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v < 0 || v > 200 {
			writeErr(w, http.StatusBadRequest, "再平衡交易成本须在 0–200 基点之间")
			return
		}
		costBps = v
	}
	began := time.Now()
	out, err := job.AnalyzePortfolio(r.Context(), s.store, s.hub, market.CN, p, start, rebalance, dca, costBps)
	if err != nil {
		if errors.Is(err, job.ErrNeedSync) {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"portfolio": p, "result": out, "elapsedMs": time.Since(began).Milliseconds()})
}

func trialPortfolioWeights(items []store.PortfolioItem, weights map[string]float64) ([]store.PortfolioItem, error) {
	var trial []store.PortfolioItem
	matched := 0
	for _, item := range items {
		value, ok := weights[item.Kind+":"+item.Code]
		if !ok {
			continue
		}
		matched++
		if value < 0 || value > 1 {
			return nil, errors.New("试算权重须在 0–100% 之间")
		}
		if value > 0 {
			item.Weight = value
			trial = append(trial, item)
		}
	}
	if matched != len(weights) || len(trial) == 0 {
		return nil, errors.New("试算须包含至少一项正权重，并且只能使用当前组合持仓")
	}
	return trial, nil
}

func (s *Server) advancedPortfolio(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusNotFound, "组合不存在")
		return
	}
	p, err := s.store.Portfolio(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "组合不存在")
		return
	}
	cap := 1.0
	if raw := r.URL.Query().Get("maxWeight"); raw != "" {
		cap, err = strconv.ParseFloat(raw, 64)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "单资产权重上限格式无效")
			return
		}
	}
	out, err := job.AnalyzeAdvancedPortfolio(r.Context(), s.store, s.hub, market.CN, p, cap)
	if err != nil {
		if errors.Is(err, job.ErrNeedSync) {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

const sessionLookbackDays = 60

type sessionWindow struct {
	AsOf         string   `json:"asOf"`
	TradingDay   bool     `json:"tradingDay"`
	LastComplete string   `json:"lastComplete"`
	Dates        []string `json:"dates,omitempty"`
}

// 最后完整日只看本地交易日历和日线定稿时间。仅当日线逐日对齐时才附上 20 日窗口。
func completeSessions(now time.Time, cal store.TradingCalendar, dates []string) sessionWindow {
	today := now.Format(time.DateOnly)
	window := sessionWindow{AsOf: today, TradingDay: cal.Open(now)}
	cutoff := ds.LatestFinalDate(now)
	end := len(dates)
	if end > 0 && dates[end-1] == today && today > cutoff {
		end-- // 盘中可能已有今天的临时日线
	}
	matched := 0
	for i := range sessionLookbackDays {
		d := now.AddDate(0, 0, -i)
		day := d.Format(time.DateOnly)
		if day > cutoff || !cal.Open(d) {
			continue
		}
		if matched == 0 {
			window.LastComplete = day
		}
		if end < 20 || dates[end-1-matched] != day {
			break
		}
		matched++
		if matched == 20 {
			window.Dates = dates[end-20 : end]
			break
		}
	}
	return window
}

// securitySeries 返回一只证券的本地价格序列：股票、场内基金给不复权收盘价与后复权价；场外基金给单位净值与累计净值。
// 股票与场内基金支持按需实时刷新最新日线（当本地为空或滞后于最新定稿交易日时），
// 并支持 ?before=YYYY-MM-DD 向更早历史按需拉取并缓存入本地 DuckDB。
func (s *Server) securitySeries(w http.ResponseWriter, r *http.Request) {
	kind, code := r.PathValue("kind"), r.PathValue("code")
	if kind == "index" {
		s.strategyIndexSeries(w, r, code)
		return
	}
	if !reFundCode.MatchString(code) {
		writeErr(w, http.StatusBadRequest, "证券代码应为 6 位数字")
		return
	}
	names := s.secNames(r.Context(), []store.Security{{Kind: kind, Code: code}})
	out := map[string]any{"kind": kind, "code": code, "name": names[kind+":"+code]}
	switch kind {
	case store.SecStock, store.SecFund:
		bars, err := s.store.StockBars(r.Context(), code, "")
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		q := r.URL.Query()
		before := q.Get("before")
		hasSrc := s.runner.CanFetchBars(code, kind)
		hasMore := false
		if before != "" {
			// 向更早历史按需翻页：从 before 往前再拉 6 年
			if hasSrc && q.Get("local") != "1" && before > "1990-12-19" {
				if bt, perr := time.Parse("2006-01-02", before); perr == nil {
					fetchFrom := bt.AddDate(-6, 0, 0).Format("2006-01-02")
					if fetchFrom < "1990-01-01" {
						fetchFrom = "1990-01-01"
					}
					fetchTo := bt.AddDate(0, 0, -1).Format("2006-01-02")
					fctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
					_, _ = s.runner.FetchStockRange(fctx, code, kind, fetchFrom, fetchTo)
					cancel()
					if refreshed, rerr := s.store.StockBars(r.Context(), code, ""); rerr == nil {
						bars = refreshed
					}
				}
			}
			hasMore = hasSrc && len(bars) > 0 && bars[0].Date < before && bars[0].Date > "1990-12-19"
		} else {
			// 首次加载或主动刷新：若本地为空或最新日期落后于最新定稿交易日，实时按需补齐单只标的
			latestFinal := ds.LatestFinalDate(s.now())
			needLive := hasSrc && (len(bars) == 0 || bars[len(bars)-1].Date < latestFinal || q.Get("refresh") == "1")
			if needLive && q.Get("local") == "1" {
				out["needsRefresh"] = true
			} else if needLive {
				fetchFrom := s.now().In(ds.Shanghai).AddDate(-5, 0, 0).Format("2006-01-02")
				if len(bars) > 0 {
					if lt, perr := time.Parse("2006-01-02", bars[len(bars)-1].Date); perr == nil {
						fetchFrom = lt.AddDate(0, 0, -15).Format("2006-01-02")
					}
				}
				fctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				_, _ = s.runner.FetchStockRange(fctx, code, kind, fetchFrom, "")
				cancel()
				if refreshed, rerr := s.store.StockBars(r.Context(), code, ""); rerr == nil && len(refreshed) > 0 {
					bars = refreshed
				}
				if out["name"] == "" {
					if nn := s.secNames(r.Context(), []store.Security{{Kind: kind, Code: code}}); nn != nil {
						out["name"] = nn[kind+":"+code]
					}
				}
			}
			hasMore = hasSrc && len(bars) > 0 && bars[0].Date > "1990-12-19"
		}
		out["hasMore"] = hasMore
		dates, closes, mults := make([]string, len(bars)), make([]float64, len(bars)), make([]float64, len(bars))
		for i, b := range bars {
			dates[i], closes[i], mults[i] = b.Date, b.Close, b.Mult
		}
		hfq := portfolio.HFQ(dates, closes, mults)
		adj := make([]float64, len(dates))
		for i, d := range dates {
			adj[i] = hfq[d]
		}
		out["dates"], out["close"], out["adjusted"] = dates, closes, adj
		now := s.now().In(ds.Shanghai)
		today := now.Format(time.DateOnly)
		from := now.AddDate(0, 0, 1-sessionLookbackDays).Format(time.DateOnly)
		if cal, err := s.store.TradingCalendar(r.Context(), from, today); err == nil {
			window := completeSessions(now, cal, dates)
			out["sessionWindow"] = window
			// 只有日线与报价相邻时，快照昨收才能作为复权衔接基准。
			if len(dates) > 0 && dates[len(dates)-1] < today && window.TradingDay && cal.Previous(today) == dates[len(dates)-1] {
				out["nextSession"] = today
			}
		}
		// 扩展字段（OHLC、成交量、估值）按日期对齐；没有的日子为 null
		ext, err := s.store.StockExt(r.Context(), code)
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		if len(ext) > 0 {
			if len(dates) > 0 {
				out["valuation"] = store.ValuationWindows(ext, dates[len(dates)-1])
			}
			byDate := make(map[string]ds.StockExt, len(ext))
			for _, e := range ext {
				byDate[e.Date] = e
			}
			n := len(dates)
			qfqFactor := 1.0
			if n > 0 && adj[n-1] > 0 {
				qfqFactor = closes[n-1] / adj[n-1]
			}
			open, high, low, vol, pe, pb, totalMv := make([]*float64, n), make([]*float64, n), make([]*float64, n), make([]*float64, n), make([]*float64, n), make([]*float64, n), make([]*float64, n)
			floatMv := make([]*float64, n) // V10：看盘页换手率 = 成交额 ÷ 流通市值
			amount := make([]*float64, n)  // v7 K1：K 线悬停信息框的成交额（元，不复权口径不受复权影响）；没有的日子为 null
			for i, d := range dates {
				e, ok := byDate[d]
				if !ok {
					continue
				}
				pe[i], pb[i] = e.PETTM, e.PB
				if e.TotalMV != nil && *e.TotalMV > 0 {
					mvYi := *e.TotalMV / 1e8
					totalMv[i] = &mvYi
				}
				if e.FloatMV != nil && *e.FloatMV > 0 {
					floatYi := *e.FloatMV / 1e8
					floatMv[i] = &floatYi
				}
				if e.Amount > 0 {
					a := e.Amount
					amount[i] = &a
				}
				open[i], high[i], low[i], vol[i] = stockOHLC(e, closes[i], adj[i]*qfqFactor)
			}
			out["open"], out["high"], out["low"], out["volume"], out["peTtm"], out["pb"], out["totalMv"] = open, high, low, vol, pe, pb, totalMv
			out["floatMv"] = floatMv
			out["amount"] = amount
			out["extFrom"] = ext[0].Date
		}
	case store.SecOFund:
		navs, err := s.store.FundNAV(r.Context(), code)
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		dates, nav, acc := make([]string, len(navs)), make([]float64, len(navs)), make([]float64, len(navs))
		for i, n := range navs {
			dates[i], nav[i], acc[i] = n.Date, n.NAV, n.AccNAV
		}
		out["dates"], out["close"], out["adjusted"] = dates, nav, acc
	default:
		writeErr(w, http.StatusBadRequest, "类别须为 stock / fund / ofund")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) strategyIndexSeries(w http.ResponseWriter, r *http.Request, code string) {
	def, ok := ds.LookupStrategyIndex(code)
	if !ok {
		writeErr(w, http.StatusBadRequest, "未知指数代码")
		return
	}
	query := r.URL.Query()
	from, localOnly := query.Get("from"), query.Get("local") == "1"
	bars, err := s.runner.LoadStrategyIndex(r.Context(), code, from, "", !localOnly)
	if err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	dates, close := make([]string, len(bars)), make([]float64, len(bars))
	for i, bar := range bars {
		dates[i], close[i] = bar.Date, bar.Close
	}
	needsRefresh := false
	if localOnly {
		end, err := s.runner.StrategyIndexEnd(r.Context(), code, "", s.now())
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		needsRefresh = len(dates) == 0 || dates[len(dates)-1] < end || (from != "" && dates[0] > from)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kind": "index", "code": code, "name": def.Name, "dates": dates, "close": close, "adjusted": close, "needsRefresh": needsRefresh,
	})
}

// stockOHLC 与看盘、云图共用；没有扩展行情的日期保留 null。
func stockOHLC(e ds.StockExt, c, qfqC float64) (open, high, low, volume *float64) {
	if e.High <= 0 {
		return nil, nil, nil, nil
	}
	o, h, l, v := e.Open, e.High, e.Low, e.Volume
	// 修复历史前复权 OHLC 与不复权收盘价口径不一致导致的倒挂 K 线
	if c > 0 && (h < c*0.985 || l > c*1.015) {
		if qfqC > 0 && l <= qfqC*1.02 && h >= qfqC*0.98 {
			scale := c / qfqC
			o, h, l = o*scale, h*scale, l*scale
		}
	}
	if c > 0 {
		if o <= 0 {
			o = c
		}
		h = max(h, max(o, c))
		if l <= 0 {
			l = min(o, c)
		} else {
			l = min(l, min(o, c))
		}
	}
	return &o, &h, &l, &v
}
