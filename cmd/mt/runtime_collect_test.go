package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/config"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func collectApp(t *testing.T, cfg *config.Config) *app {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "collect.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.SaveAppConfig(t.Context(), cfg, "default", time.Now()); err != nil {
		t.Fatal(err)
	}
	a := &app{store: st, cfg: cfg, cfgSource: "default", crypto: job.NewCryptoSyncer(st, nil, nil, nil, time.Minute), pm: job.NewPMSyncer(st, nil, nil, 1, time.Minute)}
	a.applyRuntimeCrypto(cfg)
	a.applyRuntimePM(cfg)
	if !a.crypto.Configured() || !a.pm.Configured() {
		t.Fatal("出厂设置应带内置数据源")
	}
	a.pmBook = job.NewPMBookCollector(st, a.pm.Source(), cfg.Polymarket.Series, time.Second, 1, 1)
	return a
}

// 空库 + 出厂设置：四个采集循环（加密、Polymarket 事件、盘口、套利）都不开；打开模块后各自的循环才开。
func TestServeCollectorsFollowModules(t *testing.T) {
	a := collectApp(t, config.Default())
	ctx := t.Context()
	a.migrateCollect(ctx)
	gate := job.NewModuleGate(a.store, a.currentCfg)
	items := a.serveCollectors(gate, job.NewPMArbMonitor(a.store, a.pm.Source(), nil, time.Minute, nil))
	if len(items) != 4 {
		t.Fatalf("采集循环应有 4 个：%d", len(items))
	}
	want := func(name string, crypto, pm bool) {
		t.Helper()
		for _, it := range items {
			expect := pm
			if strings.HasPrefix(it.Name, "加密") {
				expect = crypto
			}
			if got := it.Want(ctx); got != expect {
				t.Errorf("%s：%s 采集=%v，应为 %v", name, it.Name, got, expect)
			}
		}
	}
	want("空库", false, false)
	if err := a.store.SaveUIModules(ctx, map[string]bool{"predict": true}); err != nil {
		t.Fatal(err)
	}
	want("打开 Polymarket（影子策略要用本地加密 1 分钟线）", true, true)
	if err := a.store.SaveUIModules(ctx, map[string]bool{"crypto": true, "predict": false}); err != nil {
		t.Fatal(err)
	}
	want("只开加密", true, false)
}

// 升级只处理一次：改过采集设置的写成 on 并存库；之后用户再改设置、再关模块，都不会被重新写回去。
func TestMigrateCollectOnce(t *testing.T) {
	cfg := config.Default()
	cfg.Polymarket.Book.EveryMs = 10000
	a := collectApp(t, cfg)
	ctx := t.Context()
	a.migrateCollect(ctx)
	saved, source, _, _, err := a.store.LoadAppConfig(ctx)
	if err != nil || source != "default" || saved.Polymarket.Collect != config.CollectOn || saved.Crypto.Collect != "" || a.currentCfg().Polymarket.Collect != config.CollectOn {
		t.Fatalf("改过盘口间隔的照旧采集：%+v %q %v", saved.Polymarket, source, err)
	}
	next := a.currentCfg().Clone()
	next.Polymarket.Collect, next.Crypto.Symbols = "", []string{"BTCUSDT"}
	a.cfg = next
	if err := a.store.SaveAppConfig(ctx, next, "db", time.Now()); err != nil {
		t.Fatal(err)
	}
	a.migrateCollect(ctx)
	if c := a.currentCfg(); c.Polymarket.Collect != "" || c.Crypto.Collect != "" {
		t.Fatalf("只处理一次：%q %q", c.Polymarket.Collect, c.Crypto.Collect)
	}
	a.cfgSource = "yaml" // -c 指定的 YAML 每次启动重新读入，每次都要判断
	a.migrateCollect(ctx)
	if c := a.currentCfg(); c.Polymarket.Collect != config.CollectOn || c.Crypto.Collect != config.CollectOn {
		t.Fatalf("YAML：%q %q", c.Polymarket.Collect, c.Crypto.Collect)
	}
}
