package web

import (
	"net/http"
	"strconv"
	"strings"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// v4 P6：云图浮窗的迷你日 K（方案 7.1）。
// 复用 /api/securities/stock/{code}/series 的取数与 OHLC 修正，但只读本地库（local=1：悬停时不联网补数），
// 只返回最近 n 根（默认 150，前 30 根用来让 MA30 热身，图上画 120 根），体积从整段历史的几百 KB 降到十几 KB。

const (
	cloudKlineDefault = 150
	cloudKlineMin     = 30
	cloudKlineMax     = 250
)

// marketCloudKline GET /api/market/cloud/kline?code=600519&n=150
func (s *Server) marketCloudKline(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	code := strings.TrimSpace(q.Get("code"))
	if !reFundCode.MatchString(code) {
		writeErr(w, http.StatusBadRequest, "证券代码应为 6 位数字")
		return
	}
	n := cloudKlineDefault
	if v := strings.TrimSpace(q.Get("n")); v != "" {
		parsed, err := strconv.Atoi(v)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "n 应为 30–250 的整数")
			return
		}
		n = min(max(parsed, cloudKlineMin), cloudKlineMax)
	}
	ctx := r.Context()
	name := s.secName(ctx, store.SecStock, code)
	bars, ext, err := s.store.StockKlineTail(ctx, code, n)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	n = len(bars)
	dates, closes := make([]string, n), make([]float64, n)
	for i, b := range bars {
		dates[i], closes[i] = b.Date, b.Close
	}
	needsRefresh := s.runner != nil && s.runner.HasStockSource() && (n == 0 || dates[n-1] < ds.LatestFinalDate(s.now()))
	out := map[string]any{
		"code": code, "name": name, "needsRefresh": needsRefresh, "source": "本地日线库（不复权）",
		"dates": dates, "close": closes,
	}
	if len(ext) > 0 {
		open, high, low, vol := make([]*float64, n), make([]*float64, n), make([]*float64, n), make([]*float64, n)
		for i, e := range ext {
			// 同一条 SQL 已按该收盘价夹紧高低价，不会触发跨快照倒挂修正，无需算整段复权价。
			open[i], high[i], low[i], vol[i] = stockOHLC(e, closes[i], 0)
		}
		out["open"], out["high"], out["low"], out["volume"] = open, high, low, vol
	}
	w.Header().Set("Cache-Control", "private, max-age=60")
	writeJSON(w, http.StatusOK, out)
}
