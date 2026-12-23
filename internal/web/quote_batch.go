package web

import (
	"context"
	"net/http"
	"strings"
	"time"

	"market-thermometer/internal/quote"
	"market-thermometer/internal/store"
)

const (
	// batchQuoteMax：一次最多取多少只（引擎再按每批 80 只向上游取）。
	batchQuoteMax = 160
	// batchQuoteMaxAge：引擎里这么久以内的快照直接用，不再打上游。
	batchQuoteMaxAge = 20 * time.Second
)

// quotesBatch：GET /api/quotes?keys=stock:600519,fund:510300,index:sh000300 批量取一次报价。
// 看盘左栏里没有推送名额的行用它低频取价（约 30 秒一次，v7 终审 P2-16）。经行情引擎取（同一套主备源与价格护栏），
// 不并入引擎的 3 秒轮询，所以自选再多也不增加常驻的上游请求。取不到的证券不在返回里。
func (s *Server) quotesBatch(w http.ResponseWriter, r *http.Request) {
	var keys []quote.Key
	seen := map[quote.Key]bool{}
	for raw := range strings.SplitSeq(r.URL.Query().Get("keys"), ",") {
		if raw = strings.TrimSpace(raw); raw == "" {
			continue
		}
		kind, code, _ := strings.Cut(raw, ":")
		k, ok := quote.ParseKey(kind, code)
		if !ok {
			writeErr(w, http.StatusBadRequest, "证券代码无效（写成 stock:600519、fund:510300、index:sh000300）")
			return
		}
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	if len(keys) > batchQuoteMax {
		writeErr(w, http.StatusBadRequest, "一次最多 160 只证券")
		return
	}
	if len(keys) == 0 {
		writeJSON(w, http.StatusOK, []quote.Quote{})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	if s.quoteEngine == nil { // 引擎没开：退回腾讯批量直取（没有指数）
		s.quotesBatchDirect(ctx, w, keys)
		return
	}
	got, err := s.quoteEngine.Quotes(ctx, keys, batchQuoteMaxAge)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "实时行情获取失败")
		return
	}
	names := s.quoteNames(ctx, keys)
	out := make([]quote.Quote, 0, len(got))
	for _, k := range keys {
		q, ok := got[k]
		if !ok {
			continue
		}
		if q.Name == "" {
			q.Name = names[k]
		}
		q.Bids, q.Asks = nil, nil // 列表不用五档
		out = append(out, q)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) quotesBatchDirect(ctx context.Context, w http.ResponseWriter, keys []quote.Key) {
	var secs []store.Security
	for _, k := range keys {
		if k.Kind != quote.KindIndex {
			secs = append(secs, store.Security{Kind: k.Kind, Code: k.Code})
		}
	}
	got, err := s.liveQuotesFor(ctx, secs)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "实时行情获取失败")
		return
	}
	out := make([]LiveQuote, 0, len(got))
	names := s.secNames(ctx, secs)
	for _, sec := range secs {
		if q, ok := got[sec.Kind+":"+sec.Code]; ok {
			q.Name = names[sec.Kind+":"+sec.Code]
			q.Bids, q.Asks = nil, nil
			out = append(out, q)
		}
	}
	writeJSON(w, http.StatusOK, out)
}
