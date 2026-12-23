package web

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/plugin"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// v4 P15：插件市场为空时，Polymarket 也能直接用内置数据源（与 notify_builtin 同一做法）。
func TestBuiltinPolymarketSourceIsLinked(t *testing.T) {
	mf, ok := plugin.Get(plugin.KindPrediction, pmBuiltinSource)
	if !ok || !mf.Builtin {
		t.Fatalf("内置 Polymarket 数据源没有以内置插件登记（插件市场按内置优先处理同名插件），实际 %+v %v", mf, ok)
	}
	src, err := ds.BuildPrediction(pmBuiltinSource, ds.Env{HTTP: &http.Client{Timeout: time.Second}, Now: time.Now})
	if err != nil || src == nil || src.Name() != pmBuiltinSource {
		t.Fatalf("内置 Polymarket 数据源构建失败：%v %v", src, err)
	}
	if !pmSourceAvailable(pmBuiltinSource) || pmSourceAvailable("") || pmSourceAvailable("no-such-source") {
		t.Fatal("pmSourceAvailable 判定不对")
	}
}

func TestPMSetupStateReasons(t *testing.T) {
	withPM := func(source string, proxy bool, httpProxy string) *config.Config {
		c := config.Default()
		c.Polymarket.Source, c.Polymarket.Proxy, c.HTTPProxy = source, proxy, httpProxy
		return c
	}
	for name, c := range map[string]struct {
		cfg      *config.Config
		reason   string
		proxySet bool
	}{
		"没有配置":      {nil, "off", false},
		"source 为空": {withPM("", false, ""), "off", false},
		"数据源名写错":    {withPM("polymarket-old", false, ""), "source", false},
		"代理地址无效":    {withPM(pmBuiltinSource, true, "::bad"), "proxy", true},
		"刚写入还在重建":   {withPM(pmBuiltinSource, false, ""), "pending", false},
	} {
		got := pmSetupState(c.cfg)
		if got["configured"] != false || got["available"] != true || got["builtin"] != pmBuiltinSource {
			t.Errorf("%s：基本字段不对 %+v", name, got)
		}
		if got["reason"] != c.reason || got["proxySet"] != c.proxySet {
			t.Errorf("%s：reason=%v proxySet=%v，期望 %s %v", name, got["reason"], got["proxySet"], c.reason, c.proxySet)
		}
		series, _ := got["defaultSeries"].([]string)
		if len(series) == 0 || !slices.Equal(series, config.Default().Polymarket.Series) {
			t.Errorf("%s：默认系列不对 %v", name, series)
		}
	}
}

// 未配置时 GET /api/pm 说清缺什么、能否一键启用；只给“代理是否已填”，不给代理地址。
func TestPMStateUnconfiguredExplainsSetup(t *testing.T) {
	h, st := newTestServerStore(t)
	cfg := config.Default()
	cfg.Polymarket.Source = ""
	cfg.HTTPProxy = "http://user:secret@203.0.113.9:7890"
	if err := st.SaveAppConfig(t.Context(), cfg, "db", time.Now()); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/pm", "", testAdminCookies(t, h), "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/pm: %d %s", w.Code, w.Body)
	}
	if body := w.Body.String(); strings.Contains(body, "secret") || strings.Contains(body, "203.0.113.9") {
		t.Fatalf("响应里不能出现代理地址：%s", body)
	}
	var got struct {
		Configured    bool     `json:"configured"`
		Available     bool     `json:"available"`
		Reason        string   `json:"reason"`
		Builtin       string   `json:"builtin"`
		DefaultSeries []string `json:"defaultSeries"`
		ProxySet      bool     `json:"proxySet"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Configured || !got.Available || got.Reason != "off" || got.Builtin != pmBuiltinSource || len(got.DefaultSeries) == 0 || !got.ProxySet {
		t.Fatalf("未配置说明不对：%+v", got)
	}
}

// blockingPM 在 EventsAfter 里阻塞到 release 关闭，用来制造“正在同步”的状态。
type blockingPM struct {
	ds.PredictionSource
	entered chan struct{}
	release chan struct{}
}

func (b *blockingPM) Name() string { return "blocking" }
func (b *blockingPM) EventsAfter(ctx context.Context, _ ds.PMEventQuery, _ string) ([]ds.PMEvent, string, error) {
	select {
	case b.entered <- struct{}{}:
	default:
	}
	select {
	case <-b.release:
	case <-ctx.Done():
	}
	return nil, "", nil
}
func (b *blockingPM) Events(context.Context, ds.PMEventQuery) ([]ds.PMEvent, error) { return nil, nil }

// 一键启用后热重建已经自动开始同步，页面再请求“立即同步”时按已受理返回（202），不让页面出现 409。
func TestPMSyncWhileRunningIsAccepted(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	src := &blockingPM{entered: make(chan struct{}, 1), release: make(chan struct{})}
	pm := job.NewPMSyncer(st, src, []string{"btc-up-or-down-15m"}, 1, time.Hour)
	done := make(chan struct{})
	go func() { _ = pm.SyncOnce(context.Background()); close(done) }()
	t.Cleanup(func() { close(src.release); <-done })
	select {
	case <-src.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("同步没有开始")
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	h := New(Options{PasswordHash: string(hash), PM: pm}, st, hub, job.NewRunner(st, hub, market.CN, time.Now())).Handler()
	w := do(h, http.MethodPost, "/api/pm/sync", "", testAdminCookies(t, h), "http://mt.local")
	if w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), `"running":true`) {
		t.Fatalf("正在同步时再请求同步应返回 202 running=true，实际 %d %s", w.Code, w.Body)
	}
}
