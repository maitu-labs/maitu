package main

import (
	"context"
	"log"
	"strings"
	"time"

	"market-thermometer/internal/config"
	"market-thermometer/internal/job"
	"market-thermometer/internal/plugin"
	"market-thermometer/internal/store"
)

// v9 L13-C：加密与 Polymarket 的后台采集跟随模块开关（规则见 internal/job/collectors.go）。

// serveCollectors 列出跟随开关启停的全部后台循环；新增采集循环要加在这里，不要直接 runner.Go。
func (a *app) serveCollectors(gate *job.ModuleGate, pmArb *job.PMArbMonitor) []job.Collector {
	predict := func(ctx context.Context) bool { return a.pm.Configured() && gate.Predict(ctx) }
	items := []job.Collector{
		{Name: "加密行情同步", Run: a.crypto.Run, Want: func(ctx context.Context) bool {
			return (a.crypto.Configured() || a.crypto.PerpConfigured()) && gate.Crypto(ctx)
		}},
		{Name: "Polymarket 同步", Run: a.pm.Run, Want: predict},
	}
	if a.pmBook.Configured() {
		items = append(items, job.Collector{Name: "Polymarket 盘口采集（每 " + a.pmBook.Status().Every + "）", Run: a.pmBook.Run, Want: predict})
	}
	if pmArb != nil {
		items = append(items, job.Collector{Name: "Polymarket 套利扫描（每 90s）", Run: pmArb.Run, Want: predict})
	}
	return items
}

// startServeCollectors 启动采集的启停管理。-schedule=false 时不起后台采集，但交易所实时推送仍跟随加密模块开关。
func (a *app) startServeCollectors(gate *job.ModuleGate, pmArb *job.PMArbMonitor, scheduleOn bool) {
	var items []job.Collector
	if scheduleOn {
		items = a.serveCollectors(gate, pmArb)
	}
	sup := job.NewCollectorSupervisor(items...)
	sup.OnReconcile(func(context.Context) {
		cfg := a.currentCfg()
		a.webSrv.ConfigureLiveCrypto(activePluginsOfKind(plugin.KindCrypto, cfg.Crypto.Sources), cryptoProxy(cfg))
	})
	a.mu.Lock()
	a.collectors = sup
	a.mu.Unlock()
	a.runner.Go(sup.Run)
}

func (a *app) wakeCollectors() {
	a.mu.Lock()
	sup := a.collectors
	a.mu.Unlock()
	sup.Wake()
}

// migrateCollect：采集改为跟随模块之后第一次启动，把用户改过的采集设置保留下来（写 collect=on），其余跟随模块。
// 数据库配置只处理一次；用 -c 指定的 YAML 每次启动都重新读入，所以每次都按它判断。
func (a *app) migrateCollect(ctx context.Context) {
	yaml := a.cfgSource == "yaml"
	done, err := a.store.Setting(ctx, job.SettingCollectMigrated)
	if err != nil || (done != "" && !yaml) {
		return
	}
	modules, err := a.store.UIModules(ctx)
	if err != nil {
		log.Printf("读取功能模块开关失败，采集设置下次启动再处理：%v", err)
		return
	}
	now := time.Now()
	next := a.currentCfg().Clone()
	kept := job.MigrateCollect(next, modules)
	if len(kept) > 0 {
		if err := saveCollect(ctx, a.store, next, kept, now); err != nil {
			log.Printf("保存采集开关失败，下次启动再处理：%v", err)
			return
		}
		a.mu.Lock()
		a.cfg = next
		a.mu.Unlock()
		log.Printf("采集改为跟随模块开关：%s 的采集设置改过，照旧采集（collect=on，可在设置里改）", strings.Join(kept, "、"))
	}
	if done == "" {
		if err := a.store.SetSetting(ctx, job.SettingCollectMigrated, now.UTC().Format(time.RFC3339)); err != nil {
			log.Printf("保存采集开关处理状态失败：%v", err)
		}
	}
}

// saveCollect 只把 collect 写进库里的配置，其余设置原样保留（YAML 启动时库里的配置可能和 YAML 不同）。
func saveCollect(ctx context.Context, st *store.Store, next *config.Config, kept []string, now time.Time) error {
	saved, source, _, ok, err := st.LoadAppConfig(ctx)
	if err != nil || !ok {
		return err
	}
	for _, key := range kept {
		switch key {
		case "crypto":
			saved.Crypto.Collect = next.Crypto.Collect
		case "polymarket":
			saved.Polymarket.Collect = next.Polymarket.Collect
		}
	}
	return st.SaveAppConfig(ctx, saved, source, now)
}
