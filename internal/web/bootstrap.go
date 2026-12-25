package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"market-thermometer/internal/config"
)

// v4 P1：GET /api/bootstrap 一次取齐外壳（顶栏、通知、告警）首屏要的数据。
// 以前每打开一页外壳要发 13 个请求，经 Cloudflare → 隧道 → 源站每个往返 0.4–0.7 秒，排队后在浏览器里显示 1–5 秒。
//
//   - 无需登录即可调用：未登录时只返回 auth（与 /api/auth/status 相同），前端据此进登录页；
//   - 每一项都直接调用对应 GET 接口的处理函数，数据与单独请求逐字节一致，前端按 path 预置到请求层，
//     各组件照常调用原接口时直接取用，不再发请求；
//   - 每一项独立限时 600ms（v4 P16 从 300ms 放宽：资讯计数未命中缓存约 140ms、并发时更久，300ms 下每页都要回落
//     3–5 个单独请求；首页数据不再等 bootstrap，见 web/src/shellSnapshot.ts），超时或失败只在该项写 error，其余照常返回；超时的计算在后台继续
//     （不随本请求取消），结果进各自的缓存（如数据健康），前端回落单独请求时能更快拿到；
//   - 配置只给前端外壳需要的子集（资讯源与通知偏好），不含任何密钥。

const (
	bootstrapItemTimeout = 600 * time.Millisecond
	bootstrapDetachedMax = 10 * time.Second // 超时项在后台最多再算这么久
)

// bootstrapNotifyMine / bootstrapNotifyImportant 与通知中心打开页面时恢复通知的两次查询一致
// （web/src/ui/NotificationCenter.tsx）；参数不一致时前端只是取不到预置数据、照常单独请求。
const (
	bootstrapNotifyMine      = "/api/news?category=mine&collapse=cluster&limit=20&minImportance=1&unread=1"
	bootstrapNotifyImportant = "/api/news?category=all&collapse=cluster&limit=50&minImportance=2&unread=1"
)

type bootstrapItem struct {
	Path   string          `json:"path,omitempty"` // 对应的 GET 接口（含查询串）；为空表示只在 bootstrap 里提供
	Data   json.RawMessage `json:"data,omitempty"`
	Error  string          `json:"error,omitempty"`
	Status int             `json:"status,omitempty"` // 失败时的 HTTP 状态（超时为 504）
}

type bootstrapResponse struct {
	At    string                   `json:"at"`
	Since int64                    `json:"since"` // 资讯计数用的 since（毫秒），回显给前端
	Auth  json.RawMessage          `json:"auth"`
	Items map[string]bootstrapItem `json:"items"`
}

// bootstrapNewsConfig 是外壳需要的配置子集：资讯源（资讯页来源筛选）与通知偏好（分级通知）。
type bootstrapNewsConfig struct {
	News struct {
		Sources []string          `json:"sources"`
		Notify  config.NewsNotify `json:"notify"`
	} `json:"news"`
}

type bootstrapSource struct {
	name    string
	path    string
	handler http.HandlerFunc
}

func (s *Server) bootstrapSources(since int64) []bootstrapSource {
	counts := "/api/news/counts"
	if since > 0 {
		counts += "?since=" + strconv.FormatInt(since, 10)
	}
	return []bootstrapSource{
		{"modules", "/api/modules", s.uiModulesGet},
		{"marketStatus", "/api/market/status", s.marketStatus},
		{"job", "/api/jobs/current", s.currentJob},
		{"health", "/api/data/health", s.bootstrapHealth},
		{"newsCounts", counts, s.newsCounts},
		{"newsMine", bootstrapNotifyMine, s.news},
		{"newsImportant", bootstrapNotifyImportant, s.news},
		{"alertWatch", "/api/alerts/watch-status", s.listAlertWatchStatuses},
		{"alertLast", "/api/alerts/logs?limit=1", s.listPriceAlertLogs},
		{"pm", "/api/pm", s.pmState},                                 // v4 P5 导航按 Polymarket 是否配置决定是否显示入口
		{"usStatus", "/api/us/status", s.usStatus},                   // U2 美股入口按是否装了美股插件显示或隐藏
		{"notifyFailures", "/api/notify/failures", s.notifyFailures}, // 页面没开着时没发出去的推送，打开后提示一次
		{"notifyStatus", "/api/notify/status", s.notifyStatus},       // v9 设告警弹窗打开时马上知道有没有推送渠道
		{"config", "", s.bootstrapConfig},
	}
}

// bootstrapConfig 只输出资讯源与通知偏好（不经 /api/config，后者带全部配置）。
func (s *Server) bootstrapConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.currentConfig(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	var out bootstrapNewsConfig
	out.News.Sources = cfg.News.Sources
	out.News.Notify = cfg.News.Notify
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) bootstrap(w http.ResponseWriter, r *http.Request) {
	since := max(parseInt(r.URL.Query().Get("since")), 0)
	resp := bootstrapResponse{At: s.now().UTC().Format(time.RFC3339), Since: since, Items: map[string]bootstrapItem{}}

	auth := s.bootstrapRun(r, "/api/auth/status", s.authStatus)
	if auth.Error != "" {
		writeErr(w, auth.Status, auth.Error)
		return
	}
	resp.Auth = auth.Data
	var status struct {
		Authenticated bool `json:"authenticated"`
	}
	if json.Unmarshal(auth.Data, &status) == nil && status.Authenticated {
		sources := s.bootstrapSources(since)
		items := make([]bootstrapItem, len(sources))
		var wg sync.WaitGroup
		for i, src := range sources {
			wg.Go(func() { items[i] = s.bootstrapRun(r, src.path, src.handler) })
		}
		wg.Wait()
		for i, src := range sources {
			resp.Items[src.name] = items[i]
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		log.Printf("web: encode bootstrap: %v", err)
	}
}

// bootstrapRun 以内部子请求调用 handler（GET target，沿用本请求的 Cookie 等请求头），限时 bootstrapItemTimeout。
func (s *Server) bootstrapRun(r *http.Request, target string, handler http.HandlerFunc) bootstrapItem {
	item := bootstrapItem{Path: target}
	u, err := url.Parse(target)
	if target == "" {
		u, err = &url.URL{Path: "/api/bootstrap"}, nil
	}
	if err != nil {
		item.Error, item.Status = "内部地址无效", http.StatusInternalServerError
		return item
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), bootstrapDetachedMax)
	sub := r.Clone(ctx)
	sub.Method = http.MethodGet
	sub.URL = u
	sub.RequestURI = u.RequestURI()
	sub.Body = http.NoBody
	sub.ContentLength = 0
	rec := &bootstrapRecorder{header: http.Header{}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		defer func() {
			if p := recover(); p != nil {
				log.Printf("web: bootstrap %s panic: %v", target, p)
				rec.panicked = true
			}
		}()
		handler(rec, sub)
	}()
	timer := time.NewTimer(bootstrapItemTimeout)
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

// bootstrapRecorder 收集子请求的响应；只在处理函数返回（done 关闭）之后读取，不与写入并发。
type bootstrapRecorder struct {
	header   http.Header
	status   int
	body     bytes.Buffer
	panicked bool
}

func (b *bootstrapRecorder) Header() http.Header { return b.header }
func (b *bootstrapRecorder) WriteHeader(code int) {
	if b.status == 0 {
		b.status = code
	}
}
func (b *bootstrapRecorder) Write(p []byte) (int, error) {
	if b.status == 0 {
		b.status = http.StatusOK
	}
	return b.body.Write(p)
}

// bootstrapHealthStale：bootstrap 里的数据健康最多用多旧的缓存（任务状态没变时）。
const bootstrapHealthStale = 5 * time.Minute

// bootstrapHealth 先给最近一次算好的数据健康（任务状态未变、不超过 5 分钟），过了 60 秒缓存期就在后台重算；
// 没有可用缓存时照常现算。冷算一次要几百毫秒，直接现算会超出 bootstrap 每项 300ms 的限时，
// 顶栏只能再单独请求一次；顶栏状态点每分钟本来就会刷新，先显示稍旧的结果再更新不影响判断。
func (s *Server) bootstrapHealth(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	progress := s.healthProgress(r.Context())
	s.dataHealth.mu.Lock()
	value, at, cachedKey := s.dataHealth.value, s.dataHealth.at, s.dataHealth.key
	s.dataHealth.mu.Unlock()
	if at.IsZero() || cachedKey != progress.key || now.Before(at) || now.Sub(at) >= bootstrapHealthStale {
		writeJSON(w, http.StatusOK, s.healthFor(r.Context(), now, progress))
		return
	}
	if now.Sub(at) >= dataHealthTTL {
		s.goBackground(func(ctx context.Context) { s.cachedDataHealth(ctx) })
	}
	writeJSON(w, http.StatusOK, value)
}
