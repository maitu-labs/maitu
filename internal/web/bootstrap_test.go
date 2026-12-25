package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func decodeBootstrap(t *testing.T, w *httptest.ResponseRecorder) bootstrapResponse {
	t.Helper()
	var resp bootstrapResponse
	if w.Code != http.StatusOK {
		t.Fatalf("bootstrap: %d %s", w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("bootstrap json: %v %s", err, w.Body)
	}
	return resp
}

func TestBootstrapUnauthenticatedReturnsOnlyAuth(t *testing.T) {
	h := newTestServer(t)
	resp := decodeBootstrap(t, do(h, http.MethodGet, "/api/bootstrap", "", nil, ""))
	var auth struct {
		Initialized   bool `json:"initialized"`
		Authenticated bool `json:"authenticated"`
	}
	if err := json.Unmarshal(resp.Auth, &auth); err != nil || !auth.Initialized || auth.Authenticated {
		t.Fatalf("auth=%s err=%v", resp.Auth, err)
	}
	if len(resp.Items) != 0 {
		t.Fatalf("unauthenticated bootstrap must not leak shell data: %v", resp.Items)
	}
}

func TestBootstrapMatchesIndividualEndpoints(t *testing.T) {
	h, st := newTestServerStore(t)
	ctx := context.Background()
	now := time.Now().UnixMilli()
	if _, err := st.SaveNews(ctx, []ds.NewsItem{{ID: "cls:1", Source: "cls_telegraph", TS: now - 60_000, FirstSeen: now - 60_000, Title: "央行降准", Importance: 2, ClusterID: "c1", Market: "cn"}}); err != nil {
		t.Fatal(err)
	}
	cookies := testAdminCookies(t, h)
	since := now - 3_600_000
	resp := decodeBootstrap(t, do(h, http.MethodGet, "/api/bootstrap?since="+itoa64(since), "", cookies, ""))
	if resp.Since != since {
		t.Fatalf("since echo: %d", resp.Since)
	}
	var auth struct {
		Authenticated bool `json:"authenticated"`
	}
	if err := json.Unmarshal(resp.Auth, &auth); err != nil || !auth.Authenticated {
		t.Fatalf("auth=%s", resp.Auth)
	}
	for _, name := range []string{"modules", "marketStatus", "job", "health", "newsCounts", "newsMine", "newsImportant", "alertWatch", "alertLast", "pm", "usStatus", "notifyFailures", "notifyStatus", "config"} {
		item, ok := resp.Items[name]
		if !ok || item.Error != "" || len(item.Data) == 0 {
			t.Fatalf("item %s: %+v", name, item)
		}
	}
	if got := resp.Items["newsCounts"].Path; got != "/api/news/counts?since="+itoa64(since) {
		t.Fatalf("counts path: %q", got)
	}
	// 预置到前端请求层的数据必须与单独请求逐字节一致（时间相关的 marketStatus / health 不比）。
	for _, name := range []string{"modules", "newsCounts", "newsMine", "newsImportant", "alertWatch", "alertLast", "job", "pm", "usStatus", "notifyFailures", "notifyStatus"} {
		item := resp.Items[name]
		w := do(h, http.MethodGet, item.Path, "", cookies, "")
		if w.Code != http.StatusOK || !bytes.Equal(bytes.TrimSpace(w.Body.Bytes()), []byte(item.Data)) {
			t.Fatalf("%s (%s) differs:\nbootstrap %s\nendpoint  %s", name, item.Path, item.Data, w.Body)
		}
	}
	var important []map[string]any
	if err := json.Unmarshal(resp.Items["newsImportant"].Data, &important); err != nil || len(important) != 1 {
		t.Fatalf("important news: %s", resp.Items["newsImportant"].Data)
	}
	// 配置只给资讯源与通知偏好
	cfg := string(resp.Items["config"].Data)
	if resp.Items["config"].Path != "" || !strings.Contains(cfg, `"sources"`) || !strings.Contains(cfg, `"notify"`) {
		t.Fatalf("config subset: path=%q %s", resp.Items["config"].Path, cfg)
	}
	for _, secret := range []string{"apiKey", "httpProxy", "password", "token", "webhook", "listen"} {
		if strings.Contains(strings.ToLower(cfg), strings.ToLower(secret)) {
			t.Fatalf("config subset must not contain %q: %s", secret, cfg)
		}
	}
}

func TestBootstrapItemTimeoutAndPanicDoNotFailTheRest(t *testing.T) {
	srv, _, _ := newTestServerWithStore(t)
	r := httptest.NewRequest(http.MethodGet, "/api/bootstrap", nil)
	release := make(chan struct{})
	defer close(release)
	slow := func(w http.ResponseWriter, r *http.Request) {
		<-release
		writeJSON(w, http.StatusOK, map[string]bool{"late": true})
	}
	start := time.Now()
	item := srv.bootstrapRun(r, "/api/slow", slow)
	if item.Error == "" || item.Status != http.StatusGatewayTimeout || len(item.Data) != 0 {
		t.Fatalf("slow item: %+v", item)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("item timeout took %v", elapsed)
	}
	boom := func(w http.ResponseWriter, r *http.Request) { panic("boom") }
	if item := srv.bootstrapRun(r, "/api/boom", boom); item.Status != http.StatusInternalServerError || item.Error == "" {
		t.Fatalf("panicking item: %+v", item)
	}
	failing := func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusServiceUnavailable, "暂不可用")
	}
	if item := srv.bootstrapRun(r, "/api/fail", failing); item.Status != http.StatusServiceUnavailable || item.Error != "暂不可用" {
		t.Fatalf("failing item: %+v", item)
	}
	query := func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"limit": r.URL.Query().Get("limit"), "method": r.Method})
	}
	if item := srv.bootstrapRun(r, "/api/alerts/logs?limit=1", query); string(item.Data) != `{"limit":"1","method":"GET"}` {
		t.Fatalf("sub-request must carry the item query: %+v", item)
	}
}

func itoa64(v int64) string { return strconv.FormatInt(v, 10) }

func TestBootstrapHealthServesRecentCacheAndRefreshes(t *testing.T) {
	srv, _, _ := newTestServerWithStore(t)
	r := httptest.NewRequest(http.MethodGet, "/api/bootstrap", nil)
	now := time.Now()
	srv.now = func() time.Time { return now }
	key := srv.healthProgress(r.Context()).key
	marker := dataHealthResponse{GeneratedAt: "2026-12-11T00:00:00Z", Status: "ok", Expected: "缓存标记", Domains: []job.HealthDomain{}}
	srv.dataHealth.mu.Lock()
	srv.dataHealth.value, srv.dataHealth.at, srv.dataHealth.key = marker, now.Add(-90*time.Second), key
	srv.dataHealth.mu.Unlock()
	item := srv.bootstrapRun(r, "/api/data/health", srv.bootstrapHealth)
	if item.Error != "" || !strings.Contains(string(item.Data), "缓存标记") {
		t.Fatalf("a recent cached health must be served at once: %+v", item)
	}
	// 后台重算完成后缓存更新为新结果
	deadline := time.Now().Add(5 * time.Second)
	for {
		srv.dataHealth.mu.Lock()
		refreshed := srv.dataHealth.value.Expected != "缓存标记"
		srv.dataHealth.mu.Unlock()
		if refreshed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stale health must be refreshed in the background")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// 太旧（超过 5 分钟）的缓存不用，现算
	srv.dataHealth.mu.Lock()
	srv.dataHealth.value, srv.dataHealth.at = marker, now.Add(-10*time.Minute)
	srv.dataHealth.mu.Unlock()
	if item := srv.bootstrapRun(r, "/api/data/health", srv.bootstrapHealth); strings.Contains(string(item.Data), "缓存标记") {
		t.Fatalf("too old cache must not be served: %s", item.Data)
	}
}

// v5 F2（复评 P2-8）：托管前端时，服务启动后在后台先算一次数据健康，部署后第一次打开页面时 bootstrap 直接给缓存。
func TestServerWarmsDataHealthAtStartup(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "warm.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, err := ds.NewHub(ds.Env{HTTP: &http.Client{Transport: healthOfflineTransport{}}}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	runner := job.NewRunner(st, hub, market.CN, time.Date(2005, 1, 1, 0, 0, 0, 0, time.UTC))
	t.Cleanup(func() { _ = runner.Shutdown(context.Background()) }) // 先于关库执行（Cleanup 后进先出）
	srv := New(Options{Static: fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("app")}}}, st, hub, runner)
	deadline := time.Now().Add(20 * time.Second)
	for {
		srv.dataHealth.mu.Lock()
		warmed := !srv.dataHealth.at.IsZero()
		srv.dataHealth.mu.Unlock()
		if warmed {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("data health was not warmed at startup")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// 2026-12-24 22:19、23:33 首屏接口 504：磁盘忙时一次提交要等几百毫秒到几秒的落盘，元数据库只有一条写连接，
// 登录状态检查和首屏各项的只读查询也排在它后面。只读查询走只读连接池，写连接被占住时首屏照常返回。
func TestBootstrapNotBlockedByBusyWriteConn(t *testing.T) {
	_, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	do(h, http.MethodGet, "/api/bootstrap", "", cookies, "") // 数据健康第一次现算可能超过每项限时，先热一次
	release, err := st.HoldWriteConn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	w := do(h, http.MethodGet, "/api/bootstrap", "", cookies, "")
	if w.Code != http.StatusOK {
		t.Fatalf("写连接被占住时首屏 %d：%s", w.Code, w.Body)
	}
	var resp bootstrapResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Items) == 0 {
		t.Fatal("已登录却没有首屏数据")
	}
	for name, item := range resp.Items {
		if item.Error != "" {
			t.Errorf("%s：%d %s", name, item.Status, item.Error)
		}
	}
}
