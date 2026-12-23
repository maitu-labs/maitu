package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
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

func newConfigTestServer(t *testing.T, onReload func(context.Context) error) (http.Handler, *http.Cookie, *store.Store) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "config-b3.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, err := ds.NewHub(ds.Env{Now: time.Now}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	def := config.Default()
	def.Plugins = []config.Plugin{{Dir: "/safe/plugin", Command: []string{"python", "main.py"}}}
	if err := st.SaveAppConfig(t.Context(), def, "default", time.Now()); err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Options{PasswordHash: string(hash), Config: def, OnReload: onReload}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	h := srv.Handler()
	return h, testAdminCookies(t, h)[0], st
}

type configGetResponse struct {
	Config          config.Config `json:"config"`
	HotReloadKeys   []string      `json:"hotReloadKeys"`
	RestartKeys     []string      `json:"restartKeys"`
	PluginsReadOnly bool          `json:"pluginsReadOnly"`
}

type configSaveResponse struct {
	OK              bool          `json:"ok"`
	Config          config.Config `json:"config"`
	HotApplied      []string      `json:"hotApplied"`
	RestartRequired bool          `json:"restartRequired"`
	RestartKeys     []string      `json:"restartKeys"`
	Warnings        []string      `json:"warnings"`
}

func getConfig(t *testing.T, h http.Handler, cookie *http.Cookie) configGetResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://localhost/api/config", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET config status=%d %s", rec.Code, rec.Body.String())
	}
	var resp configGetResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func putConfig(t *testing.T, h http.Handler, cookie *http.Cookie, cfg any) configSaveResponse {
	t.Helper()
	body, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPut, "http://localhost/api/config", bytes.NewReader(body))
	req.Header.Set("Origin", "http://localhost")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT config status=%d %s", rec.Code, rec.Body.String())
	}
	var resp configSaveResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

// P9-B3：配置元数据与真实行为一致——插件只读、盘口采集与影子策略需重启。
func TestConfigMetadataMatchesRuntimeBehaviour(t *testing.T) {
	h, cookie, _ := newConfigTestServer(t, nil)
	resp := getConfig(t, h, cookie)
	if !resp.PluginsReadOnly {
		t.Fatal("pluginsReadOnly must be true: configSave always keeps the stored plugins")
	}
	for _, key := range []string{"listen", "allowedHosts", "polymarket.book", "polymarket.strategy.shadow"} {
		if !slices.Contains(resp.RestartKeys, key) {
			t.Fatalf("restartKeys missing %s: %v", key, resp.RestartKeys)
		}
	}
	for _, key := range []string{"crypto", "news", "polymarket", "stocks"} {
		if !slices.Contains(resp.HotReloadKeys, key) {
			t.Fatalf("hotReloadKeys missing %s: %v", key, resp.HotReloadKeys)
		}
	}
	// 尝试经 Web 改写插件命令：被忽略。
	cfg := resp.Config
	cfg.Plugins = []config.Plugin{{Dir: "/evil", Command: []string{"rm", "-rf", "/"}}}
	saved := putConfig(t, h, cookie, cfg)
	if len(saved.Config.Plugins) != 1 || saved.Config.Plugins[0].Dir != "/safe/plugin" {
		t.Fatalf("plugins were writable through /api/config: %+v", saved.Config.Plugins)
	}
}

func TestConfigSaveFlagsRestartOnlyForStartupOnlyKeys(t *testing.T) {
	h, cookie, _ := newConfigTestServer(t, func(context.Context) error { return nil })
	cfg := getConfig(t, h, cookie).Config
	cfg.Polymarket.EveryMin = 7 // 热重建
	saved := putConfig(t, h, cookie, cfg)
	if saved.RestartRequired || len(saved.RestartKeys) != 0 || !slices.Contains(saved.HotApplied, "runtime") {
		t.Fatalf("polymarket.everyMin should hot reload: %+v", saved)
	}
	cfg = saved.Config
	cfg.Polymarket.Book.EveryMs += 1000
	cfg.Polymarket.Strategy.Shadow = !cfg.Polymarket.Strategy.Shadow
	saved = putConfig(t, h, cookie, cfg)
	if !saved.RestartRequired || !slices.Contains(saved.RestartKeys, "polymarket.book") || !slices.Contains(saved.RestartKeys, "polymarket.strategy.shadow") {
		t.Fatalf("book/shadow change must require restart: %+v", saved)
	}
}

func TestConfigSaveReportsReloadFailure(t *testing.T) {
	h, cookie, _ := newConfigTestServer(t, func(context.Context) error { return errors.New("boom") })
	cfg := getConfig(t, h, cookie).Config
	saved := putConfig(t, h, cookie, cfg)
	if !saved.OK || len(saved.Warnings) == 0 || slices.Contains(saved.HotApplied, "runtime") {
		t.Fatalf("reload failure must surface as a warning: %+v", saved)
	}
}

// P9-B3：永续合约配置经 /api/config 读写往返（前端设置页「加密永续合约」卡片使用）。
func TestConfigCryptoPerpRoundTrip(t *testing.T) {
	h, cookie, st := newConfigTestServer(t, func(context.Context) error { return nil })
	cfg := getConfig(t, h, cookie).Config
	if cfg.Crypto.Perp.Enabled {
		t.Fatal("perp must default to disabled")
	}
	cfg.Crypto.Perp = config.CryptoPerp{Enabled: true, Venues: []string{"okx", "binance"}, Symbols: []string{"BTCUSDT", "ETHUSDT"}}
	saved := putConfig(t, h, cookie, cfg)
	if !saved.Config.Crypto.Perp.Enabled || saved.Config.Crypto.Perp.FundingDays == 0 {
		t.Fatalf("perp defaults not normalized: %+v", saved.Config.Crypto.Perp)
	}
	got := getConfig(t, h, cookie).Config.Crypto.Perp
	if !got.Enabled || !slices.Equal(got.Venues, []string{"okx", "binance"}) || !slices.Equal(got.Symbols, []string{"BTCUSDT", "ETHUSDT"}) {
		t.Fatalf("perp round trip = %+v", got)
	}
	stored, _, _, ok, err := st.LoadAppConfig(t.Context())
	if err != nil || !ok || !stored.Crypto.Perp.Enabled {
		t.Fatalf("stored perp = %+v ok=%v err=%v", stored.Crypto.Perp, ok, err)
	}
}
