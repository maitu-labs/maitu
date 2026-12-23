package web

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

func (s *Server) news(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	query := store.NewsQuery{Limit: parseIntDefault(q.Get("limit"), 50), Since: parseInt(q.Get("since")), MinImportance: parseIntDefault(q.Get("minImportance"), 0), Market: q.Get("market"), Kind: q.Get("kind"), Collapse: q.Get("collapse"), Watched: q.Get("watched") == "1",
		Q: q.Get("q"), Unread: q.Get("unread") == "1", Now: s.now().UnixMilli()}
	// V11 资讯页：category=all（全部，隐藏与我无关的 0 级公告）/ mine（与我相关）/ 各分类。
	switch category := strings.TrimSpace(q.Get("category")); {
	case category == "all":
		query.HideNoise = true
	case category == store.NewsCatMine || store.IsNewsCategory(category):
		query.Category = category
	case category != "":
		writeErr(w, http.StatusBadRequest, "资讯分类无效")
		return
	}
	if after := strings.TrimSpace(q.Get("after")); after != "" {
		parts := strings.SplitN(after, ",", 2)
		query.After = parseInt(parts[0])
		if len(parts) == 2 {
			query.AfterID = newsCursorID(parts[1])
		}
	}
	if before := strings.TrimSpace(q.Get("before")); before != "" {
		parts := strings.SplitN(before, ",", 2)
		query.Before = parseInt(parts[0])
		if len(parts) == 2 {
			query.BeforeID = newsCursorID(parts[1])
		}
	}
	if raw := strings.TrimSpace(q.Get("sources")); raw != "" {
		query.Sources = strings.FieldsFunc(raw, func(r rune) bool { return r == ',' })
	}
	if id := strings.TrimSpace(q.Get("id")); id != "" {
		query.IDs = []string{newsCursorID(id)}
	}
	if raw := q.Get("codes"); raw != "" {
		query.Codes = strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' })
		if len(query.Codes) > 50 {
			query.Codes = query.Codes[:50]
		}
	}
	items, err := s.store.News(r.Context(), query)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	gateNewsAI(items, s.newsAIState(r.Context()).Enabled)
	s.fillNewsNames(r.Context(), items)
	writeJSON(w, http.StatusOK, items)
}

// fillNewsNames 给资讯的关联证券补名称（V1 约定：名称缺失时留空并在后台补名，不用代码冒充）。
func (s *Server) fillNewsNames(ctx context.Context, items []store.NewsRecord) {
	secs := []store.Security{}
	for _, item := range items {
		for _, code := range item.Codes {
			secs = append(secs, store.Security{Kind: store.SecStock, Code: code})
		}
	}
	if len(secs) == 0 {
		return
	}
	names := s.secNames(ctx, secs)
	for i := range items {
		for _, code := range items[i].Codes {
			if name := names[store.SecStock+":"+code]; name != "" {
				if items[i].Names == nil {
					items[i].Names = map[string]string{}
				}
				items[i].Names[code] = name
			}
		}
	}
}

// newsEvent 给实时推送的资讯补上关联证券名称与“与我相关”标记（名称有进程内缓存，自选持仓集合有 5 分钟缓存）。
func (s *Server) newsEvent(hub *job.NewsHub, item ds.NewsItem) job.NewsEvent {
	ev := job.NewsEvent{NewsItem: item}
	if len(item.Codes) == 0 {
		return ev
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rec := []store.NewsRecord{{NewsItem: item}}
	s.fillNewsNames(ctx, rec)
	ev.Names = rec[0].Names
	ev.Mine = hub.Interested(ctx, item)
	return ev
}

// newsQuotes 批量取资讯关联证券的实时涨跌（腾讯快照一次请求，最多 50 只），资讯列表与详情显示“名称 代码 涨跌”用。
// 只读，不进库；行情源失败时返回 502，前端只隐藏涨跌、不影响资讯本身。
func (s *Server) newsQuotes(w http.ResponseWriter, r *http.Request) {
	raw := strings.FieldsFunc(r.URL.Query().Get("codes"), func(r rune) bool { return r == ',' || r == ' ' })
	if len(raw) > 50 {
		writeErr(w, http.StatusBadRequest, "一次最多 50 只证券")
		return
	}
	requests := []job.StockQuoteRequest{}
	seen := map[string]bool{}
	for _, code := range raw {
		if !reFundCode.MatchString(code) {
			writeErr(w, http.StatusBadRequest, "证券代码无效")
			return
		}
		if seen[code] {
			continue
		}
		seen[code] = true
		requests = append(requests, job.StockQuoteRequest{Kind: newsCodeKind(code), Code: code})
	}
	type newsQuote struct {
		Price     float64 `json:"price"`
		ChangePct float64 `json:"changePct"`
		Trading   bool    `json:"trading"`
		Time      string  `json:"time"`
		Halted    bool    `json:"halted,omitempty"`
		NoTrade   bool    `json:"noTrade,omitempty"` // 当天没有成交，price 是前一次收盘
	}
	out := map[string]newsQuote{}
	if len(requests) == 0 {
		writeJSON(w, http.StatusOK, out)
		return
	}
	quotes, err := s.intraday.fetchTencentQuotes(r.Context(), requests, s.now())
	if err != nil && !errors.Is(err, errTencentQuotesEmpty) { // 解析出 0 条（如全部查无此代码）按空结果返回
		writeErr(w, http.StatusBadGateway, "行情源暂时不可用")
		return
	}
	for _, req := range requests {
		if q, ok := quotes[req.Kind+":"+req.Code]; ok && q.Price > 0 {
			out[req.Code] = newsQuote{Price: q.Price, ChangePct: q.ChangePct, Trading: q.Trading, Time: q.Time, Halted: q.Halted, NoTrade: noTradeQuote(q)}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// newsCodeKind 与前端 newsCodeKind 一致：场内基金代码段归 fund，其余按股票。
func newsCodeKind(code string) string {
	if ds.IsExchangeFund(code) {
		return store.SecFund
	}
	return store.SecStock
}

// newsCounts 返回最近 24 小时各分类的事件数与未读数（资讯页左栏、顶栏铃铛共用）；v4 P1 起缓存 10 秒。
func (s *Server) newsCounts(w http.ResponseWriter, r *http.Request) {
	counts, err := s.cachedNewsCounts(r.Context(), parseInt(r.URL.Query().Get("since")))
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, counts)
}

type newsReadRequest struct {
	IDs      []string `json:"ids"`
	All      bool     `json:"all"`
	Before   int64    `json:"before"`
	Category string   `json:"category"`
	Unread   bool     `json:"unread"`
}

// newsRead 标记已读：按 id 列表（unread=true 时撤销），或 all=true 把 before 之前（可限定分类）全部标为已读。
func (s *Server) newsRead(w http.ResponseWriter, r *http.Request) {
	var req newsReadRequest
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	if len(req.IDs) > 500 {
		writeErr(w, http.StatusBadRequest, "一次最多标记 500 条")
		return
	}
	if req.Category != "" && req.Category != "all" && req.Category != store.NewsCatMine && !store.IsNewsCategory(req.Category) {
		writeErr(w, http.StatusBadRequest, "资讯分类无效")
		return
	}
	now := s.now()
	var err error
	switch {
	case req.All:
		err = s.store.MarkNewsReadAll(r.Context(), req.Before, req.Category, now)
	case req.Unread:
		err = s.store.MarkNewsUnread(r.Context(), req.IDs)
	default:
		_, err = s.store.MarkNewsRead(r.Context(), req.IDs, now)
	}
	s.newsCountsCache.invalidate() // v4 P1：已读状态变了，缓存的未读数作废
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	counts, err := s.store.NewsCounts(r.Context(), now, parseInt(r.URL.Query().Get("since")))
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, counts)
}

type newsFeedbackRequest struct {
	ID       string `json:"id"`
	Expected string `json:"expected"`
}

// newsFeedback 记录“分类不对”反馈（方案 15.2 V11 风险项）：只写服务日志，供改规则时参考。
// 标题是不可信文本：日志里只写 id、来源、原分类与用户选的分类，不写正文。
func (s *Server) newsFeedback(w http.ResponseWriter, r *http.Request) {
	var req newsFeedbackRequest
	if !decodeJSON(w, r, &req, 4<<10) {
		return
	}
	if !store.IsNewsCategory(req.Expected) || strings.TrimSpace(req.ID) == "" || len(req.ID) > 256 {
		writeErr(w, http.StatusBadRequest, "反馈内容无效")
		return
	}
	items, err := s.store.NewsByIDs(r.Context(), []string{req.ID})
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if len(items) == 0 {
		writeErr(w, http.StatusNotFound, "资讯不存在或已清理")
		return
	}
	item := items[0]
	log.Printf("资讯分类反馈：id=%q source=%s 原分类=%s 用户认为=%s", item.ID, item.Source, item.Category, req.Expected)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) securityNews(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	code := r.PathValue("code")
	if (kind != store.SecStock && kind != store.SecFund) || len(code) != 6 || !reFundCode.MatchString(code) {
		writeErr(w, http.StatusBadRequest, "证券代码无效")
		return
	}
	items, err := s.store.SecurityNews(r.Context(), code, parseIntDefault(r.URL.Query().Get("limit"), 100))
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	gateNewsAI(items, s.newsAIState(r.Context()).Enabled)
	writeJSON(w, http.StatusOK, items)
}

func parseInt(v string) int64 { n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64); return n }
func parseIntDefault(v string, d int) int {
	n, _ := strconv.Atoi(strings.TrimSpace(v))
	if n <= 0 {
		return d
	}
	return n
}

// newsCursorID 兼容已发布旧前端的双重编码：URL.Query 已解码一次，
// id 仍含 % 时再解一次（wallstreetcn%3A… → wallstreetcn:…），避免 SQL 字节比较下游标永不前进。
func newsCursorID(raw string) string {
	if strings.Contains(raw, "%") {
		if decoded, err := url.QueryUnescape(raw); err == nil {
			return decoded
		}
	}
	return raw
}
