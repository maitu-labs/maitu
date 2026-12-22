package web

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
)

// blockedDetail 给首页“暂不给出”卡片补上为什么缺（这几项指标最近一次同步失败的白话原因，例如中证官网 403）
// 和下次自动重试的时间（首次初始化核心阶段的重试时间；没有初始化在跑时为空，由每日 17:30 同步重试）。
func (s *Server) blockedDetail(ctx context.Context, metrics ...datasource.MetricID) (cause, retryAt string) {
	for _, m := range metrics {
		if e := job.DomainError(ctx, s.store, job.CoreHealthDomainKey(m), ""); e != nil {
			cause = e.Plain
			break
		}
	}
	if s.opt.Init != nil {
		if st := s.opt.Init.Status(ctx); st.State == job.InitRunning {
			for _, phase := range st.Phases {
				if phase.Key == "core" && phase.State == job.PhasePartial {
					retryAt = phase.RetryAt
				}
			}
		}
	}
	return cause, retryAt
}

// jf 把 NaN 转成 JSON null（encoding/json 无法编码 NaN）。
func jf(x float64) any {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return nil
	}
	return math.Round(x*1e4) / 1e4
}

func dayJSON(d engine.Day) map[string]any {
	t := make([]any, 4)
	for k := range 4 {
		t[k] = jf(d.T[k])
	}
	return map[string]any{
		"date": d.Date, "close": jf(d.Close),
		"erp": jf(d.ERP), "v": jf(d.V), "tier": d.Tier,
		"heat": jf(d.Heat), "leverage": jf(d.Leverage), "breadth": jf(d.Breadth), "rsiD": jf(d.RSID), "rsiW": jf(d.RSIW), "rMix": jf(d.RMix),
		"t": t, "tBase": jf(d.TBase), "tPct": jf(d.TPct), "tS": jf(d.TS),
		"nLow": d.NLow, "nHigh": d.NHigh, "degraded": d.Degraded,
	}
}

// overview 返回最新打分、前一日对照及最近一年的走势。
func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.ActiveParams(r.Context(), s.now())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	// v4 P18：按数据版本缓存（见 overview_cache.go）；版本在读数据之前算，读的过程中有写入时下一次请求一定重算。
	version := s.overviewVersion(p.Version(), datasource.LatestFinalDate(s.now()))
	cacheKey := version + "#" + r.URL.Query().Get("recent")
	if body, ok := s.overviewCache.get(cacheKey); ok {
		writeJSONBytes(w, body)
		return
	}
	days, err := s.store.Scores(r.Context(), market.CN.ID, p.Version(), "", "")
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	out := map[string]any{
		"market": market.CN.Name, "index": market.CN.Index, "paramsVersion": p.Version(), "params": p,
	}
	if sets, err := s.store.ListParams(r.Context()); err == nil {
		for _, ps := range sets {
			if ps.Active {
				out["paramsName"] = ps.Name
				break
			}
		}
	}
	raw := map[string]any{}
	if pt, degraded, err := s.store.LatestHS300PEForDisplay(r.Context(), datasource.LatestFinalDate(s.now())); err == nil && pt.Date != "" {
		raw["pe"], raw["peDate"] = jf(pt.Value), pt.Date
		raw["peDegraded"] = degraded
	}
	if pt, ok, err := s.store.LatestPoint(r.Context(), datasource.CNBondY10); err == nil && ok {
		raw["bondY10"], raw["bondDate"] = jf(pt.Value), pt.Date
	}
	out["raw"] = raw
	if _, phase, err := s.store.LatestPhase(r.Context(), market.CN.ID, p.Version()); err == nil {
		out["phase"] = phase
	}
	if evs, err := s.store.Events(r.Context(), market.CN.ID, p.Version()); err == nil {
		// 最近的择时事件（不含估值档切换和降级记录）；仓位建议与回测、模拟盘同一规则（engine.CurrentAdvice）
		var recent []json.RawMessage
		var events []engine.Event
		for _, rawEv := range evs {
			var e engine.Event
			if json.Unmarshal(rawEv, &e) == nil {
				events = append(events, e)
			}
		}
		for i := len(evs) - 1; i >= 0 && len(recent) < 5; i-- {
			var e struct{ Type string }
			if json.Unmarshal(evs[i], &e) == nil && e.Type != engine.EvTierChange && e.Type != engine.EvDegraded {
				recent = append(recent, evs[i])
			}
		}
		out["recentEvents"] = recent
		if advice, ok := engine.CurrentAdvice(days, events, p.Position); ok {
			out["position"] = map[string]any{
				"tier": advice.Tier, "base": jf(advice.Base), "overlay": jf(advice.Overlay), "weight": jf(advice.Weight), "lastSignal": advice.LastSignal,
				"rule": advice.Rule, "ruleLabel": engine.PositionRuleLabel(advice.Rule),
			}
		}
	}
	// 打分输入完整性：首页据此说明缺什么；估值档未知时不给仓位（不按“合理”档的 50% 冒充建议）。
	inputs, inputsErr := job.CheckCoreInputs(r.Context(), s.store, s.hub, market.CN, s.now(), s.runner.HasStockSource())
	if inputsErr != nil {
		log.Printf("核心输入检查失败：%v", inputsErr)
	} else {
		out["inputs"] = inputs
	}
	if n := len(days); n > 0 && (math.IsNaN(days[n-1].TS) || math.IsInf(days[n-1].TS, 0)) {
		reason, missing := job.TemperatureBlock(inputs)
		if missing == nil {
			missing = []string{}
		}
		cause, retryAt := s.blockedDetail(r.Context(), datasource.CNCSIAllAmount, datasource.CNHS300Close)
		// v7 H3：缺的维度（按当前权重）：首页写“今天的温度还没算出（缺交投热度、两融杠杆）”。
		dims := engine.MissingDims(days[n-1], p.Weights)
		if dims == nil {
			dims = []string{}
		}
		out["temperatureBlocked"] = map[string]any{
			"reason": reason, "missing": missing, "cause": cause, "retryAt": retryAt, "dims": dims,
			"fix": map[string]string{"action": "sync-core", "label": "补齐", "estimate": "约 1–2 分钟"},
		}
	}
	if n := len(days); n > 0 && days[n-1].Tier == "" {
		out["position"] = nil
		reason, missing := job.ValuationBlock(inputs, p)
		if missing == nil {
			missing = []string{}
		}
		cause, retryAt := s.blockedDetail(r.Context(), datasource.CNHS300PE, datasource.CNBondY10)
		out["positionBlocked"] = map[string]any{
			"reason": reason, "missing": missing, "cause": cause, "retryAt": retryAt,
			"fix": map[string]string{"action": "sync-core", "label": "补齐", "estimate": "约 1–2 分钟"},
		}
	}
	if n := len(days); n > 0 {
		out["last"] = dayJSON(days[n-1])
		if n > 1 {
			out["prev"] = dayJSON(days[n-2])
		}
		// v4 P8：首页只要近 60 个交易日（recent=60，股债利差小图），研究页取默认的近 250 个交易日。
		keep := 250
		if v, err := strconv.Atoi(r.URL.Query().Get("recent")); err == nil && v > 0 && v < keep {
			keep = v
		}
		from := max(0, n-keep)
		recent := make([]map[string]any, 0, n-from)
		for _, d := range days[from:] {
			recent = append(recent, map[string]any{"date": d.Date, "close": jf(d.Close), "tS": jf(d.TS), "v": jf(d.V), "erp": jf(d.ERP)})
		}
		out["recent"] = recent
	}
	body, err := json.Marshal(normalizeListJSON(out))
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	body = append(body, '\n')
	// 温度或仓位被挡住时，原因与重试时间来自数据源健康状态（不在数据版本里），不缓存。
	_, tBlocked := out["temperatureBlocked"]
	_, pBlocked := out["positionBlocked"]
	if !tBlocked && !pBlocked && inputsErr == nil {
		s.overviewCache.put(version, cacheKey, body)
	}
	writeJSONBytes(w, body)
}

// scores：按列返回历史得分，供历史页画图。
func (s *Server) scores(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.ActiveParams(r.Context(), s.now())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	q := r.URL.Query()
	days, err := s.store.Scores(r.Context(), market.CN.ID, p.Version(), q.Get("from"), q.Get("to"))
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	n := len(days)
	cols := map[string][]any{}
	for _, k := range []string{"close", "v", "tS", "t1", "t2", "t3", "t4"} {
		cols[k] = make([]any, n)
	}
	dates := make([]string, n)
	tiers := make([]string, n)
	for i, d := range days {
		dates[i], tiers[i] = d.Date, d.Tier
		cols["close"][i], cols["v"][i], cols["tS"][i] = jf(d.Close), jf(d.V), jf(d.TS)
		cols["t1"][i], cols["t2"][i], cols["t3"][i], cols["t4"][i] = jf(d.T[0]), jf(d.T[1]), jf(d.T[2]), jf(d.T[3])
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"paramsVersion": p.Version(), "dates": dates, "tiers": tiers, "series": cols,
		"thresholds": map[string]float64{"cheap": p.CheapBelow, "expensive": p.ExpensiveAbove, "extreme": p.Extreme},
	})
}

// indicesHistory 返回主要代表性宽基指数的日线收盘价序列，供「历史走势」页与沪深300/温度计同屏叠加对比。
func (s *Server) indicesHistory(w http.ResponseWriter, r *http.Request) {
	rawCodes := strings.TrimSpace(r.URL.Query().Get("codes"))
	fromStr := strings.TrimSpace(r.URL.Query().Get("from"))
	fromTime := time.Date(2010, 1, 1, 0, 0, 0, 0, datasource.Shanghai)
	if fromStr != "" {
		t, err := time.Parse(time.DateOnly, fromStr)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "指数起始日期格式应为 YYYY-MM-DD")
			return
		}
		fromTime = t
	}
	allowed := map[string]datasource.MajorIndexDef{}
	for _, m := range datasource.MajorIndices {
		allowed[m.Code] = m
	}
	var codes []string
	if rawCodes != "" {
		for part := range strings.SplitSeq(rawCodes, ",") {
			c := strings.TrimSpace(part)
			if _, ok := allowed[c]; !ok {
				writeErr(w, http.StatusBadRequest, "未知宽基指数代码")
				return
			}
			codes = append(codes, c)
		}
	}
	now := s.now()
	series := map[string]map[string]float64{}
	sources := map[string]string{}
	for _, code := range codes {
		bars, source, err := s.loadIndexHistory(r.Context(), code, fromTime, now, datasource.FetchIndexDailyFallback)
		if err != nil {
			log.Printf("读取指数历史 %s: %v", code, err)
			continue
		}
		if len(bars) > 0 {
			m := make(map[string]float64, len(bars))
			for _, bar := range bars {
				m[bar.Date] = bar.Close
			}
			series[code], sources[code] = m, source
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"catalog": datasource.MajorIndices,
		"series":  series,
		"sources": sources,
	})
}

func (s *Server) loadIndexHistory(ctx context.Context, code string, from, now time.Time, fetch func(context.Context, string, bool, time.Time, time.Time, time.Time) (string, []datasource.IndexDailyBar, error)) ([]datasource.IndexDailyBar, string, error) {
	s.indexHistoryMu.Lock()
	defer s.indexHistoryMu.Unlock()
	finalDate, _ := time.Parse(time.DateOnly, datasource.LatestFinalDate(now))
	for finalDate.Weekday() == time.Saturday || finalDate.Weekday() == time.Sunday {
		finalDate = finalDate.AddDate(0, 0, -1)
	}
	end, first := finalDate.Format(time.DateOnly), from.Format(time.DateOnly)
	start := time.Date(2005, 1, 1, 0, 0, 0, 0, time.UTC)
	if from.Before(start) {
		start = from
	}
	bars, source, err := s.store.IndexBars(ctx, code, start.Format(time.DateOnly), end)
	if err != nil {
		return nil, "", err
	}
	if len(bars) > 0 {
		last, _ := time.Parse(time.DateOnly, bars[len(bars)-1].Date)
		start = last.AddDate(0, 0, 1)
	}
	if !start.After(finalDate) && !now.Before(s.indexRetryAt[code]) {
		fctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		src, latest, fetchErr := fetch(fctx, code, false, start, finalDate, now)
		cancel()
		if fetchErr == nil && len(latest) > 0 {
			if err := s.store.UpsertIndexBars(ctx, code, src, latest, now); err != nil {
				return nil, "", err
			}
			return s.store.IndexBars(ctx, code, first, end)
		}
		if s.indexRetryAt == nil {
			s.indexRetryAt = make(map[string]time.Time)
		}
		s.indexRetryAt[code] = now.Add(5 * time.Minute)
	}
	for i, bar := range bars {
		if bar.Date >= first {
			return bars[i:], source, nil
		}
	}
	return nil, "", nil
}
