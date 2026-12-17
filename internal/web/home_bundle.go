package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// v4 P8：GET /api/home/bundle 首页首屏一个请求取齐（方案 7.2 第 4 条、10.3 第 6 条）。
// 以前首页首屏要发 27 个 API 请求（经 Cloudflare → 隧道 → 源站，每个往返 0.4–0.7 秒）。
//
//   - 每一项直接调用对应 GET 接口的处理函数（与单独请求逐字节一致），前端拿到后直接填进各面板；
//   - 每一项独立限时 homeBundleItemTimeout，超时或失败只在该项写 error，前端对这一项回落单独请求，
//     不拖垮整页；超时的计算在后台继续（不随本请求取消），结果进各自的缓存，回落请求能更快拿到；
//   - 仓位卡的近期走势只要 60 个交易日（/api/overview?recent=60），研究页的估值走势照常取全量。
//   - 第三行（涨跌榜、盘中异动、值得关注、重要资讯）用 ?part=lower 再取一次（首屏数据回来、第三行进入视口时），
//     本周事件、今日复盘由各自的组件在进入视口时取。

const (
	homeBundleItemTimeout = 2500 * time.Millisecond
	homeBundleDetachedMax = 20 * time.Second
	// homeBundleOverviewRecent：仓位卡的股债利差小图只画近 60 个交易日。
	homeBundleOverviewRecent = 60
	// homeBundleCloudTop：云图小图每个二级行业只画前 12 只，只取这么多（v4 P18，复评 P2-5）。
	homeBundleCloudTop = 12
)

type homeBundleResponse struct {
	At    string                   `json:"at"`
	Items map[string]bootstrapItem `json:"items"`
}

type homeBundleSource struct {
	name    string
	path    string
	handler http.HandlerFunc
}

func (s *Server) homeBundleSources() []homeBundleSource {
	return []homeBundleSource{
		{"status", "/api/market/status", s.marketStatus},
		{"market", "/api/home/market", s.homeMarket},
		{"myday", "/api/home/my-day", s.homeMyDay},
		{"overview", fmt.Sprintf("/api/overview?recent=%d", homeBundleOverviewRecent), s.overview},
		{"track", "/api/track-record?horizon=20&kind=position&subject=", s.trackRecord},
		{"health", "/api/data/health", s.bootstrapHealth},
		{"cloud", fmt.Sprintf("/api/market/cloud?scope=all&size=mv&top=%d", homeBundleCloudTop), s.marketCloud},
		{"brief", "/api/ai/insight?kind=" + todayBriefKind + "&subject=auto", s.aiInsightGet},
	}
}

// homeBundleLowerSources 是第三行：涨跌榜（涨幅前 8）、盘中异动（我的优先，前 8 条）、值得关注、重要资讯（重要度 ≥2 的最新 5 条）。
// 路径与前端各面板首次请求一致（web/src/api/endpoints.ts 的 tdxTopBoard / tdxUnusual / homeWatchworthy）。
func (s *Server) homeBundleLowerSources() []homeBundleSource {
	return []homeBundleSource{
		{"rank", "/api/tdx/top-board?type=rise&limit=8", s.tdxTopBoard},
		{"unusual", "/api/tdx/unusual?limit=8&mine=1", s.tdxUnusual},
		{"watchworthy", "/api/home/watchworthy", s.homeWatchworthy},
		{"news", "/api/news?category=all&collapse=cluster&limit=5&minImportance=2", s.news},
		{"situations", "/api/home/situations", s.homeSituations}, // T2：装了专题数据插件时替换盘中异动卡
	}
}

func (s *Server) homeBundle(w http.ResponseWriter, r *http.Request) {
	s.startHome()
	resp := homeBundleResponse{At: s.now().UTC().Format(time.RFC3339), Items: map[string]bootstrapItem{}}
	sources := s.homeBundleSources()
	if r.URL.Query().Get("part") == "lower" {
		sources = s.homeBundleLowerSources()
	}
	items := make([]bootstrapItem, len(sources))
	var wg sync.WaitGroup
	for i, src := range sources {
		wg.Go(func() { items[i] = s.homeBundleRun(r, src.path, src.handler, homeBundleItemTimeout) })
	}
	wg.Wait()
	for i, src := range sources {
		resp.Items[src.name] = items[i]
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		log.Printf("web: encode home bundle: %v", err)
	}
}

// homeBundleRun 以内部子请求调用 handler（GET target，沿用本请求的 Cookie 等请求头），限时 timeout。
// 与 bootstrapRun 同一做法（bootstrap 的每项限时 300ms 太紧：“我的今天”冷算要读每只股票的日线和实时报价）。
func (s *Server) homeBundleRun(r *http.Request, target string, handler http.HandlerFunc, timeout time.Duration) bootstrapItem {
	item := bootstrapItem{Path: target}
	u, err := url.Parse(target)
	if err != nil {
		item.Error, item.Status = "内部地址无效", http.StatusInternalServerError
		return item
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), homeBundleDetachedMax)
	sub := r.Clone(ctx)
	sub.Method = http.MethodGet
	sub.URL = u
	sub.RequestURI = u.RequestURI()
	sub.Body = http.NoBody
	sub.ContentLength = 0
	sub.Header.Del("Accept-Encoding") // 子请求要原文 JSON；整包在外层统一压缩
	rec := &bootstrapRecorder{header: http.Header{}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		defer func() {
			if p := recover(); p != nil {
				log.Printf("web: home bundle %s panic: %v", target, p)
				rec.panicked = true
			}
		}()
		handler(rec, sub)
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		item.Error, item.Status = "读取超时，稍后单独重试", http.StatusGatewayTimeout
		return item
	case <-r.Context().Done():
		item.Error, item.Status = "请求已取消", http.StatusGatewayTimeout
		return item
	}
	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	body := bytes.TrimSpace(rec.body.Bytes())
	switch {
	case rec.panicked:
		item.Error, item.Status = "内部错误", http.StatusInternalServerError
	case status != http.StatusOK:
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &e) != nil || e.Error == "" {
			e.Error = fmt.Sprintf("HTTP %d", status)
		}
		item.Error, item.Status = e.Error, status
	case !json.Valid(body):
		item.Error, item.Status = "响应格式无效", http.StatusInternalServerError
	default:
		item.Data = json.RawMessage(body)
	}
	return item
}
