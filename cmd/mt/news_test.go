package main

import (
	"context"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/plugin"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestBuildNewsSourcesDisabledDoesNotCreateHTTPSources(t *testing.T) {
	cfg := config.Default()
	cfg.News.Enabled = false
	cfg.News.Sources = []string{"eastmoney_101"}
	a := &app{cfg: cfg}
	if sources := a.buildNewsSources(cfg); len(sources) != 0 {
		t.Fatalf("disabled news created %d sources", len(sources))
	}
}

func TestNewsCollectionModeFollowsScheduleByDefault(t *testing.T) {
	cfg := config.Default()
	if newsCollectionEnabled(cfg, false, "auto") {
		t.Fatal("auto mode must stay off when schedule is disabled")
	}
	if !newsCollectionEnabled(cfg, false, "on") {
		t.Fatal("on mode must collect without schedule")
	}
	if newsCollectionEnabled(cfg, true, "off") {
		t.Fatal("off mode must always disable collection")
	}
	if !newsCollectionEnabled(cfg, true, "auto") {
		t.Fatal("auto mode must collect when schedule is enabled")
	}
	cfg.News.Enabled = false
	if newsCollectionEnabled(cfg, true, "on") {
		t.Fatal("explicit config disable must override on mode")
	}
}

// serveNewsTestApp 复现 setup() 的新闻绑定：applyRuntime 先按零值
// scheduleOn/newsMode 跑一次，随后 cmdServe 才设置启动标志。
func serveNewsTestApp(cfg *config.Config) *app {
	a := &app{cfg: cfg}
	a.news = job.NewNewsHub(nil, a.buildNewsSources(cfg))
	a.applyRuntimeNews(cfg)
	return a
}

func TestServeNewsStartupOrder(t *testing.T) {
	a := serveNewsTestApp(config.Default())
	if err := a.startServeNews(false, "auto"); err != nil {
		t.Fatal(err)
	}
	if got := a.news.ActiveSources(); len(got) != 0 {
		t.Fatalf("-schedule=false without -news kept sources %v", got)
	}
	if err := a.startServeNews(false, "on"); err != nil {
		t.Fatal(err)
	}
	if got := a.news.ActiveSources(); len(got) == 0 {
		t.Fatal("-news=on must enable sources without schedule")
	}
	if err := a.startServeNews(false, "off"); err != nil {
		t.Fatal(err)
	}
	if got := a.news.ActiveSources(); len(got) != 0 {
		t.Fatalf("-news=off kept sources %v", got)
	}
	if err := a.startServeNews(true, "auto"); err != nil {
		t.Fatal(err)
	}
	if got := a.news.ActiveSources(); len(got) == 0 {
		t.Fatal("schedule=true with auto must enable sources")
	}
	if err := a.startServeNews(false, "bogus"); err == nil {
		t.Fatal("invalid -news mode must be rejected")
	}

	disabled := config.Default()
	disabled.News.Enabled = false
	b := serveNewsTestApp(disabled)
	if err := b.startServeNews(true, "on"); err != nil {
		t.Fatal(err)
	}
	if got := b.news.ActiveSources(); len(got) != 0 {
		t.Fatalf("news.enabled=false kept sources %v", got)
	}
}

func TestNewsFetchOneShotEnablesSourcesExplicitly(t *testing.T) {
	a := serveNewsTestApp(config.Default())
	if got := a.news.ActiveSources(); len(got) != 0 {
		t.Fatalf("one-shot setup must not auto-enable sources: %v", got)
	}
	a.enableNewsOnce()
	if got := a.news.ActiveSources(); len(got) == 0 {
		t.Fatal("mt news fetch must still fetch after explicit enable")
	}
	disabled := config.Default()
	disabled.News.Enabled = false
	b := serveNewsTestApp(disabled)
	b.enableNewsOnce()
	if got := b.news.ActiveSources(); len(got) != 0 {
		t.Fatalf("disabled config must stay empty: %v", got)
	}
}

func TestNewsRuntimeKeyIncludesSourceAndProxySettings(t *testing.T) {
	cfg := config.Default()
	base := newsRuntimeKey(cfg, true, "auto")
	cfg.News.Sources = append(cfg.News.Sources, "jin10")
	if base == newsRuntimeKey(cfg, true, "auto") {
		t.Fatal("source list change was not reflected in runtime key")
	}
	cfg.HTTPProxy = "http://127.0.0.1:7890"
	if base == newsRuntimeKey(cfg, true, "auto") {
		t.Fatal("proxy change was not reflected in runtime key")
	}
}

type fakePluginNews struct{}

func (fakePluginNews) Name() string { return "plugin_news_test" }
func (fakePluginNews) Fetch(context.Context, string) ([]ds.NewsItem, string, error) {
	return nil, "", nil
}

func TestBuildNewsSourcesIncludesExternalNewsPlugin(t *testing.T) {
	cfg := config.Default()
	cfg.News.Enabled = true
	cfg.News.Sources = []string{"eastmoney_101"}
	a := &app{cfg: cfg}
	before := newsRuntimeKey(cfg, true, "auto")
	m := plugin.Manifest{Name: "plugin_news_test", Kind: plugin.KindNews, Version: "0.1.0"}
	if err := plugin.Upsert(m); err != nil {
		t.Fatal(err)
	}
	defer plugin.Unregister(m.ID())
	ds.UpsertNews("plugin_news_test", func(ds.Env) (ds.NewsSource, error) { return fakePluginNews{}, nil })
	defer ds.UnregisterNews("plugin_news_test")
	if before == newsRuntimeKey(cfg, true, "auto") {
		t.Fatal("installing a news plugin must change the runtime key so Reload rebinds sources")
	}
	names := func() []string {
		var out []string
		for _, s := range a.buildNewsSources(cfg) {
			out = append(out, s.Name())
		}
		return out
	}
	// 设置页只列内置源：已安装并启用的新闻插件自动加入。
	if got := names(); len(got) != 2 || got[0] != "eastmoney_101" || got[1] != "plugin_news_test" {
		t.Fatalf("auto-appended sources %v", got)
	}
	// 写进 news.sources 时按配置顺序，且不重复。
	cfg.News.Sources = []string{"plugin_news_test", "eastmoney_101"}
	if got := names(); len(got) != 2 || got[0] != "plugin_news_test" || got[1] != "eastmoney_101" {
		t.Fatalf("configured sources %v", got)
	}
}

func TestServeNewsStartupKeepsRestriction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), store.Open)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		src := fakePluginNews{}
		m := plugin.Manifest{Name: src.Name(), Kind: plugin.KindNews, Version: "0.1.0"}
		if err := plugin.Upsert(m); err != nil {
			t.Fatal(err)
		}
		defer plugin.Unregister(m.ID())
		ds.UpsertNews(src.Name(), func(ds.Env) (ds.NewsSource, error) { return src, nil })
		defer ds.UnregisterNews(src.Name())
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		until := time.Now().Add(24 * time.Hour)
		if err := st.SaveJSON(ctx, "news.restriction."+src.Name(), map[string]any{"Status": 403, "Failures": 9, "RetryAt": until}); err != nil {
			t.Fatal(err)
		}
		cfg := config.Default()
		cfg.News.Sources = []string{src.Name()}
		a := &app{cfg: cfg, store: st}
		a.news = job.NewNewsHub(st, a.buildNewsSources(cfg))
		a.applyRuntimeNews(cfg) // setup 默认关闭，serve 随调度重新绑定。
		if err := a.startServeNews(true, "auto"); err != nil {
			t.Fatal(err)
		}
		go a.news.Run(ctx)
		synctest.Wait()
		if reports := a.news.Reports(); len(reports) != 1 || !reports[0].RetryAt.Equal(until) || reports[0].LimitStatus != 403 {
			t.Fatalf("启动绑定跳过了原有等待：%+v", reports)
		}
		// 同一进程运行中主动关闭再开启，才可绕过本地等待试一次。
		if err := a.startServeNews(false, "off"); err != nil {
			t.Fatal(err)
		}
		if err := a.startServeNews(true, "auto"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if reports := a.news.Reports(); len(reports) != 1 || !reports[0].RetryAt.IsZero() || reports[0].Error != "" {
			t.Fatalf("运行中重新启用没有立即拉取：%+v", reports)
		}
		cancel()
		synctest.Wait()
	})
}
