package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestZeroConfigSetupAndHotReload(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "zero.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hub, err := ds.NewHub(ds.Env{Now: time.Now}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	runner := job.NewRunner(st, hub, market.CN, time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	shadow := job.NewPMShadow(st, 0.03).WithDF(0)
	def := config.Default()
	def.Plugins = []config.Plugin{{Dir: "/safe/plugin", Command: []string{"python", "main.py"}}}
	if err := st.SaveAppConfig(t.Context(), def, "default", time.Now()); err != nil {
		t.Fatal(err)
	}

	srv := New(Options{PMShadow: shadow, Config: def, ConfigSource: "default", SetupToken: "fixture-setup-token"}, st, hub, runner)
	h := srv.Handler()

	// 1. 首次启动：initialized=false
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "http://localhost/api/auth/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d %s", rec.Code, rec.Body.String())
	}
	var stResp struct {
		Initialized   bool `json:"initialized"`
		Authenticated bool `json:"authenticated"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &stResp)
	if stResp.Initialized || stResp.Authenticated {
		t.Fatalf("expected uninitialized, got %+v", stResp)
	}

	// 2. 通过 /api/auth/setup 初始化管理员口令并自动获得登录 Cookie
	req := httptest.NewRequest("POST", "http://localhost/api/auth/setup", bytes.NewBufferString(`{"password":"zeroconfig123","setupToken":"fixture-setup-token"}`))
	req.Header.Set("Origin", "http://localhost")
	req.Host = "localhost"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("setup=%d %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie after setup")
	}
	cookie := cookies[0]

	// 二次 setup 必须被拒绝
	req2 := httptest.NewRequest("POST", "http://localhost/api/auth/setup", bytes.NewBufferString(`{"password":"anotherpass1","setupToken":"fixture-setup-token"}`))
	req2.Header.Set("Origin", "http://localhost")
	req2.Host = "localhost"
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusConflict {
		t.Fatalf("expected 409 on repeat setup, got %d", rec2.Code)
	}

	// 3. 修改配置（含热更新 minEdge/df，且尝试篡改 plugins 必须被忽略）
	next := def.Clone()
	next.Polymarket.Strategy.DF = 6
	next.Polymarket.Strategy.MinEdge = 0.05
	next.Plugins = []config.Plugin{{Dir: "/evil", Command: []string{"sh", "-c", "rm -rf /"}}}
	body, _ := json.Marshal(next)
	putReq := httptest.NewRequest("PUT", "http://localhost/api/config", bytes.NewReader(body))
	putReq.Header.Set("Origin", "http://localhost")
	putReq.Host = "localhost"
	putReq.AddCookie(cookie)
	putRec := httptest.NewRecorder()
	h.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("put config=%d %s", putRec.Code, putRec.Body.String())
	}

	// 验证 PMShadow 已实时热更新
	ss := shadow.Status()
	if ss.DF != 6 || ss.MinEdge != 0.05 {
		t.Fatalf("expected hot-reloaded shadow df=6 minEdge=0.05, got df=%v minEdge=%v", ss.DF, ss.MinEdge)
	}

	// 验证外部插件未被 Web 篡改
	loaded, _, _, ok, err := st.LoadAppConfig(t.Context())
	if err != nil || !ok {
		t.Fatalf("load config failed: %v %v", ok, err)
	}
	if len(loaded.Plugins) != 1 || loaded.Plugins[0].Dir != "/safe/plugin" {
		t.Fatalf("plugins should remain immutable from Web, got %+v", loaded.Plugins)
	}
}

func TestConfigSavePreservesExplicitNewsDisabled(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "news-config.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hub, err := ds.NewHub(ds.Env{Now: time.Now}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	def := config.Default()
	if err := st.SaveAppConfig(t.Context(), def, "default", time.Now()); err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Options{PasswordHash: string(hash), Config: def}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	h := srv.Handler()
	cookie := testAdminCookies(t, h)[0]
	next := def.Clone()
	next.News.Enabled = false
	next.News.Sources = nil
	body, _ := json.Marshal(next)
	req := httptest.NewRequest(http.MethodPut, "http://localhost/api/config", bytes.NewReader(body))
	req.Header.Set("Origin", "http://localhost")
	req.Host = "localhost"
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("save status=%d body=%s", rec.Code, rec.Body.String())
	}
	loaded, _, _, ok, err := st.LoadAppConfig(t.Context())
	if err != nil || !ok || loaded.News.Enabled {
		t.Fatalf("saved news config=%+v ok=%v err=%v", loaded.News, ok, err)
	}
}

// RV2：新闻配置保存后实际会热生效（cmd/mt 的 a.news.Reconfigure），hotReloadKeys 应包含 news。
func TestConfigHotReloadKeysIncludeNews(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "hot-reload-keys.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hub, err := ds.NewHub(ds.Env{Now: time.Now}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	def := config.Default()
	if err := st.SaveAppConfig(t.Context(), def, "default", time.Now()); err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Options{PasswordHash: string(hash), Config: def}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	h := srv.Handler()
	cookie := testAdminCookies(t, h)[0]
	req := httptest.NewRequest(http.MethodGet, "http://localhost/api/config", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("config status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		HotReloadKeys []string `json:"hotReloadKeys"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	for _, k := range resp.HotReloadKeys {
		if k == "news" {
			return
		}
	}
	t.Fatalf("hotReloadKeys 应包含 news（新闻配置保存后热生效）：%v", resp.HotReloadKeys)
}
