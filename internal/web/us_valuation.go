package web

// v8-G2（方案 4.5）：GET /api/securities/us/{code}/valuation。单独一个接口，不并进 GET /api/securities/us/{code}：
// 插件只有一个进程，估值慢了不能拖住报价头的首帧。
//
// 返回 {code, available, marketCap, currency, peTtm, loss, pb, dividendYieldPct, asOf, source:"tencent", fetchedAt, stale}，缺的字段为 null。
// available=false 时前端整条不出现：没装或停用插件、插件不提供估值、指数、插件没给这只的任何一项、取不到且没有上次的值。
// 插件这次取不到但有上次的值：照常返回上次的值，stale=true（前端悬停写明取数时间）。

import (
	"context"
	"net/http"
	"time"

	"market-thermometer/internal/job"
)

func (s *Server) securityUSValuation(w http.ResponseWriter, r *http.Request) {
	code, ok := normalizeUSCode(r.PathValue("code"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "美股代码应为字母，如 AAPL、BRK.B")
		return
	}
	ctx := r.Context()
	out := map[string]any{"code": code, "available": false}
	if !s.usInstalled() {
		writeJSON(w, http.StatusOK, out)
		return
	}
	// 指数没有估值：清单里标了 index 的不问插件
	if info := s.usInfos(ctx, []string{code})[code]; info.Type == "index" {
		writeJSON(w, http.StatusOK, out)
		return
	}
	vctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	v, has, err := s.us.Valuation(vctx, code)
	cancel()
	if err != nil || !has {
		writeJSON(w, http.StatusOK, out)
		return
	}
	out["available"] = true
	out["marketCap"], out["peTtm"], out["pb"], out["dividendYieldPct"] = v.MarketCap, v.PeTTM, v.PB, v.DividendYieldPct
	if v.Loss {
		out["loss"] = true
	}
	if v.AsOf != "" {
		out["asOf"] = v.AsOf
	}
	if v.Stale {
		out["stale"] = true
	}
	out["source"] = job.USValuationSource
	// 币种：协议没有给，按清单里这只证券的币种标单位（us-market 都是美元；清单没同步时按美元）
	out["currency"] = "USD"
	if sec, ok, _ := s.store.IntlSecurity(ctx, job.USMarketID, code); ok && sec.Currency != "" {
		out["currency"] = sec.Currency
	}
	out["fetchedAt"] = v.FetchedAt.UnixMilli()
	writeJSON(w, http.StatusOK, out)
}
