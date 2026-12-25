package web

import (
	"context"
	"net/http"
	"strconv"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// T2：通达信资金流 / 盘中异动 / 涨跌排行 REST（全部需登录，响应小驼峰）。
// 按需拉取 + 短缓存由 job.TDXMonitor 负责；失败返回 HTTP 200 + available:false，不阻塞页面。
// 每个接口带 source（tdx-mac / tdx-quote）、asOf（拉取时刻 Unix 毫秒）、cached（是否来自缓存）。

const (
	tdxUnusualDefaultLimit = 50
	tdxUnusualMaxLimit     = 200
	tdxTopDefaultLimit     = 20
	tdxTopMaxLimit         = 100
)

// tdxMarketName 把协议市场编号映射为 sh/sz/bj。
func tdxMarketName(market uint8) string {
	switch market {
	case tdx.MarketSH:
		return "sh"
	case tdx.MarketBJ:
		return "bj"
	default:
		return "sz"
	}
}

// tdxSecurityNames 批量取证券名称（失败降级为空 map；缺名称时 name 为空并在后台补名，不阻塞接口）。
func (s *Server) tdxSecurityNames(r *http.Request, codes []string) map[string]string {
	if len(codes) == 0 {
		return map[string]string{}
	}
	items := make([]store.Security, 0, len(codes))
	for _, c := range codes {
		items = append(items, store.Security{Kind: store.SecStock, Code: c})
	}
	names := s.secNames(r.Context(), items)
	out := make(map[string]string, len(codes))
	for _, c := range codes {
		if n := names[store.SecStock+":"+c]; n != "" {
			out[c] = n
		}
	}
	return out
}

func tdxLimit(raw string, def, max int) int {
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		n = def
	}
	if n > max {
		n = max
	}
	return n
}

// tdxCapitalFlow GET /api/tdx/capital-flow?code=600519
func (s *Server) tdxCapitalFlow(w http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	if len(code) != 6 || ds.KindOf(code) != ds.KindStock {
		writeErr(w, http.StatusBadRequest, "code 必须是 6 位股票代码")
		return
	}
	if s.tdxMonitor == nil {
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "reason": "TDX 监控未启用", "source": "tdx-mac", "asOf": 0, "cached": false, "code": code})
		return
	}
	res := s.tdxMonitor.CapitalFlow(r.Context(), code)
	payload := map[string]any{"available": res.Available, "source": "tdx-mac", "asOf": res.AsOf, "cached": res.Cached, "code": code}
	if !res.Available {
		payload["reason"] = res.Reason
		writeJSON(w, http.StatusOK, payload)
		return
	}
	f := res.Flow
	// 单位：元（gotdx MACCapitalFlow 口径，见 docs/tdx-capabilities.md）。
	payload["flow"] = map[string]any{
		"todayMainIn":      f.TodayMainIn,
		"todayMainOut":     f.TodayMainOut,
		"todayMainNetIn":   f.TodayMainNetIn,
		"todayRetailIn":    f.TodayRetailIn,
		"todayRetailOut":   f.TodayRetailOut,
		"todayRetailNetIn": f.TodayRetailNetIn,
		"fiveDayMainBuy":   f.FiveDayMainBuy,
		"fiveDayMainSell":  f.FiveDayMainSell,
		"fiveDayMainNetIn": f.FiveDayMainNetIn,
		"fiveDaySuperNet":  f.FiveDaySuperNet,
		"fiveDayLargeNet":  f.FiveDayLargeNet,
		"fiveDayMediumNet": f.FiveDayMediumNet,
		"fiveDaySmallNet":  f.FiveDaySmallNet,
	}
	writeJSON(w, http.StatusOK, payload)
}

// tdxUnusual GET /api/tdx/unusual?limit=50&mine=1&mineOnly=1
// 只读后台采集器的内存缓冲（V2），立即返回。按时间倒序；mine=1 时自选与持仓相关的排在前面（最多占一半），
// mineOnly=1 只看相关的。warming=true 表示今天的列表还在后台定位；stale=true 表示最近一轮采集失败、
// 返回的是 asOf 时刻的数据。desc/value 为协议原文，text 为白话描述，均按纯文本处理。
func (s *Server) tdxUnusual(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := tdxLimit(q.Get("limit"), tdxUnusualDefaultLimit, tdxUnusualMaxLimit)
	if s.tdxMonitor == nil {
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "reason": "TDX 监控未启用", "source": "tdx-quote", "asOf": 0, "cached": false, "items": []any{}})
		return
	}
	mineOnly := q.Get("mineOnly") == "1"
	var mine map[string]bool
	if q.Get("mine") == "1" || mineOnly {
		mine = s.mineStockCodes(r.Context())
	}
	res := s.tdxMonitor.Unusual(r.Context(), limit, mine, mineOnly)
	payload := map[string]any{
		"available": res.Available, "source": "tdx-quote", "asOf": res.AsOf, "cached": true,
		"warming": res.Warming, "elapsedSec": res.ElapsedSec, "stale": res.Stale, "day": res.Day, "total": res.Total,
		"mineCount": len(mine),
	}
	if res.Reason != "" {
		payload["reason"] = res.Reason
	}
	if !res.Available || res.Warming {
		payload["items"] = []any{}
		writeJSON(w, http.StatusOK, payload)
		return
	}
	codes := make([]string, 0, len(res.Items))
	for _, it := range res.Items {
		codes = append(codes, it.Code)
	}
	names := s.tdxSecurityNames(r, codes)
	items := make([]map[string]any, 0, len(res.Items))
	for _, it := range res.Items {
		items = append(items, map[string]any{
			"code": it.Code, "name": names[it.Code], "market": tdxMarketName(it.Market), "time": it.Time,
			"desc": it.Desc, "value": it.Value, "type": it.Type, "text": it.Text, "dir": it.Dir, "mine": mine[it.Code],
		})
	}
	payload["items"] = items
	writeJSON(w, http.StatusOK, payload)
}

// mineStockCodes 返回“与我相关”的个股代码：自选股票、组合持仓里的股票、模拟盘已成交净持有的股票。
// 读失败的来源跳过（只影响排序，不影响接口可用性）。
func (s *Server) mineStockCodes(ctx context.Context) map[string]bool {
	return s.store.MineStockCodes(ctx)
}

// tdxTopBoard GET /api/tdx/top-board?type=rise|fall|amplitude|speed|volumeRatio|commissionRatio|turnover&limit=20
func (s *Server) tdxTopBoard(w http.ResponseWriter, r *http.Request) {
	typ := r.URL.Query().Get("type")
	if !job.ValidTopBoardType(typ) {
		writeErr(w, http.StatusBadRequest, "type 必须是 rise/fall/amplitude/speed/volumeRatio/commissionRatio/turnover 之一")
		return
	}
	limit := tdxLimit(r.URL.Query().Get("limit"), tdxTopDefaultLimit, tdxTopMaxLimit)
	if s.tdxMonitor == nil {
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "reason": "TDX 监控未启用", "source": "tdx-quote", "asOf": 0, "cached": false, "type": typ, "items": []any{}})
		return
	}
	res := s.tdxMonitor.TopBoard(r.Context(), typ, limit)
	payload := map[string]any{"available": res.Available, "source": "tdx-quote", "asOf": res.AsOf, "cached": res.Cached, "type": typ}
	if !res.Available {
		payload["reason"] = res.Reason
		payload["items"] = []any{}
		writeJSON(w, http.StatusOK, payload)
		return
	}
	codes := make([]string, 0, len(res.Items))
	for _, it := range res.Items {
		codes = append(codes, it.Code)
	}
	names := s.tdxSecurityNames(r, codes)
	items := make([]map[string]any, 0, len(res.Items))
	for _, it := range res.Items {
		items = append(items, map[string]any{"code": it.Code, "name": names[it.Code], "market": tdxMarketName(it.Market), "price": it.Price, "value": it.Value})
	}
	payload["items"] = items
	writeJSON(w, http.StatusOK, payload)
}
