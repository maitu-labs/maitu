package web

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"time"

	"market-thermometer/internal/datasource/tencent"
	"market-thermometer/internal/quote"
	"market-thermometer/internal/store"
)

// quoteNames 是行情引擎的名称查询：个股与场内基金查证券名称表（查不到时后台补名）。
// 指数不能查那张表（只按 6 位代码存：000922 是佳电股份，不是中证红利），引擎内置名单里没有的向腾讯按带市场前缀的代码问。
func (s *Server) quoteNames(ctx context.Context, keys []quote.Key) map[quote.Key]string {
	items := make([]store.Security, 0, len(keys))
	for _, k := range keys {
		if k.Kind == quote.KindStock || k.Kind == quote.KindFund {
			items = append(items, store.Security{Kind: k.Kind, Code: k.Code})
		}
	}
	names := s.secNames(ctx, items)
	out := make(map[quote.Key]string, len(keys))
	for _, k := range keys {
		if name := names[k.Kind+":"+k.Code]; name != "" && name != k.Code {
			out[k] = name
		}
	}
	var indices []string
	for _, k := range keys {
		if k.Kind == quote.KindIndex && quote.IndexName(k.Code) == "" {
			indices = append(indices, k.Code)
		}
	}
	if len(indices) > 0 && s.indexNames != nil {
		got, err := s.indexNames(ctx, indices)
		if err != nil {
			log.Printf("查指数名称：%v", err)
		}
		for _, k := range keys {
			if name := got[k.Code]; k.Kind == quote.KindIndex && name != "" {
				out[k] = name
			}
		}
	}
	return out
}

// fetchIndexNames 向腾讯查指数名称（带市场前缀的代码 → 名称），境内接口直连。
func fetchIndexNames(ctx context.Context, keys []string) (map[string]string, error) {
	return tencent.KeyedNames(ctx, indexNameHTTP, keys)
}

var indexNameHTTP = &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}

// engineKey 解析路径里的证券（个股、场内基金 6 位代码；指数带市场前缀，如 sh000001）。
func engineKey(w http.ResponseWriter, r *http.Request) (quote.Key, bool) {
	k, ok := quote.ParseKey(r.PathValue("kind"), r.PathValue("code"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "证券代码无效（个股与场内基金为 6 位代码，指数带市场前缀，如 sh000001）")
	}
	return k, ok
}

// securityMinute：GET /api/securities/{kind}/{code}/minute 当日分时全量（价、均价、量）。
// 焦点证券直接返回服务端合成并校准过的分时（带 seq，前端用推送的增量接上）；其余证券向通达信取一次。
func (s *Server) securityMinute(w http.ResponseWriter, r *http.Request) {
	k, ok := engineKey(w, r)
	if !ok {
		return
	}
	if s.quoteEngine == nil || !s.quoteEngine.DetailEnabled() {
		writeErr(w, http.StatusServiceUnavailable, "实时行情引擎未启用，暂无分时数据")
		return
	}
	if ev, ok := s.quoteEngine.MinuteSnapshot(k); ok && len(ev.Points) > 0 {
		writeJSON(w, http.StatusOK, minuteResponse(ev, s.now()))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	ev, err := s.quoteEngine.MinuteOnce(ctx, k)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "分时数据获取失败（通达信暂时不可用），稍后自动重试")
		return
	}
	writeJSON(w, http.StatusOK, minuteResponse(ev, s.now()))
}

func minuteResponse(ev quote.MinuteEvent, now time.Time) map[string]any {
	points := ev.Points
	if points == nil {
		points = []quote.MinutePoint{}
	}
	return map[string]any{
		"kind": ev.Kind, "code": ev.Code, "date": ev.Date, "preClose": ev.PreClose, "seq": ev.Seq,
		"synthetic": ev.Synthetic, "trading": isCNTradingSession(now), "points": points,
	}
}

// securityTicks：GET /api/securities/{kind}/{code}/ticks?since=ID&limit=N 逐笔成交。
// 焦点证券返回 ID 大于 since 的逐笔（断线重连后补齐）；其余证券向通达信取最近 limit 条（ID 只在本次响应内有效）。
func (s *Server) securityTicks(w http.ResponseWriter, r *http.Request) {
	k, ok := engineKey(w, r)
	if !ok {
		return
	}
	if k.Kind == quote.KindIndex {
		writeJSON(w, http.StatusOK, map[string]any{"kind": k.Kind, "code": k.Code, "available": false, "reason": "指数没有逐笔成交", "ticks": []quote.Tick{}})
		return
	}
	if s.quoteEngine == nil || !s.quoteEngine.DetailEnabled() {
		writeErr(w, http.StatusServiceUnavailable, "实时行情引擎未启用，暂无逐笔成交")
		return
	}
	since, _ := strconv.ParseUint(r.URL.Query().Get("since"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	if ticks, last, truncated, ok := s.quoteEngine.TicksSince(k, since, limit); ok {
		if ticks == nil {
			ticks = []quote.Tick{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"kind": k.Kind, "code": k.Code, "available": true, "focus": true, "last": last, "truncated": truncated, "ticks": ticks})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	ticks, err := s.quoteEngine.TicksOnce(ctx, k, min(limit, 800))
	if err != nil {
		writeErr(w, http.StatusBadGateway, "逐笔成交获取失败（通达信暂时不可用），稍后自动重试")
		return
	}
	if ticks == nil {
		ticks = []quote.Tick{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": k.Kind, "code": k.Code, "available": true, "focus": false, "ticks": ticks})
}

// quoteStatus：GET /api/quote/status 行情引擎状态（各源健康、供数状态、收到快照到写出推送的延迟分位数）。
func (s *Server) quoteStatus(w http.ResponseWriter, _ *http.Request) {
	if s.quoteEngine == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "status": s.quoteEngine.Status()})
}

// engineQuote 返回行情引擎里足够新的快照（≤5 秒），REST 兜底轮询直接用它，不再打上游。
func (s *Server) engineQuote(kind, code string) (quote.Quote, bool) {
	if s.quoteEngine == nil {
		return quote.Quote{}, false
	}
	k, ok := quote.ParseKey(kind, code)
	if !ok {
		return quote.Quote{}, false
	}
	q, ok := s.quoteEngine.Latest(k)
	if !ok || time.Since(time.UnixMilli(q.RecvAt)) > 5*time.Second {
		return quote.Quote{}, false
	}
	return q, true
}
