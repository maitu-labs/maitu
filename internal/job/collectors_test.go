package job

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"market-thermometer/internal/config"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// 开关关着时采集循环一次都不跑；打开后马上开始，关掉后停下，再打开重新开始；同一个循环不会并行跑两份。
func TestCollectorSupervisorFollowsSwitch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var on atomic.Bool
		var starts, active, ticks atomic.Int32
		sup := NewCollectorSupervisor(Collector{Name: "盘口", Want: func(context.Context) bool { return on.Load() }, Run: func(ctx context.Context) {
			starts.Add(1)
			if active.Add(1) > 1 {
				t.Error("同一个采集循环并行跑了两份")
			}
			defer active.Add(-1)
			tick := time.NewTicker(2500 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					time.Sleep(time.Second) // 收尾要一点时间：这期间重新打开也要等它退出
					return
				case <-tick.C:
					ticks.Add(1)
				}
			}
		}})
		sup.logf = func(string, ...any) {}
		reconciled := 0
		sup.OnReconcile(func(context.Context) { reconciled++ })
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { sup.Run(ctx); close(done) }()

		time.Sleep(time.Hour)
		synctest.Wait()
		if starts.Load() != 0 || ticks.Load() != 0 || reconciled < 100 {
			t.Fatalf("关着时不采集：启动 %d 次、采集 %d 轮、评估 %d 次", starts.Load(), ticks.Load(), reconciled)
		}
		on.Store(true)
		sup.Wake()
		synctest.Wait()
		if starts.Load() != 1 {
			t.Fatalf("打开后应马上开始，不等下一次定时评估：%d", starts.Load())
		}
		time.Sleep(10 * time.Second)
		on.Store(false)
		sup.Wake()
		synctest.Wait()
		on.Store(true) // 收尾期间又打开
		sup.Wake()
		synctest.Wait()
		if starts.Load() != 1 {
			t.Fatal("上一份还没退出，不能起第二份")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if starts.Load() != 2 {
			t.Fatalf("上一份退出后应重新开始：%d", starts.Load())
		}
		on.Store(false) // 没有通知也会在定时评估时停下
		time.Sleep(time.Minute)
		synctest.Wait()
		n := ticks.Load()
		time.Sleep(time.Hour)
		synctest.Wait()
		if active.Load() != 0 || ticks.Load() != n {
			t.Fatalf("关掉后不再采集：%d → %d", n, ticks.Load())
		}
		on.Store(true)
		sup.Wake()
		synctest.Wait()
		cancel()
		<-done
		if active.Load() != 0 {
			t.Fatal("Run 返回前要等采集循环退出")
		}
		(*CollectorSupervisor)(nil).Wake() // 非 serve 时没有管理器
	})
}

func TestModuleGate(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "gate.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	cfg := config.Default()
	g := NewModuleGate(st, func() *config.Config { return cfg })
	check := func(name string, crypto, predict bool) {
		t.Helper()
		if c, p := g.Crypto(ctx), g.Predict(ctx); c != crypto || p != predict {
			t.Fatalf("%s：加密 %v、Polymarket %v，应为 %v、%v", name, c, p, crypto, predict)
		}
	}
	check("全新空库、出厂设置", false, false)
	if err := st.SaveUIModules(ctx, map[string]bool{"crypto": true}); err != nil {
		t.Fatal(err)
	}
	check("打开加密", true, false)
	if err := st.SaveUIModules(ctx, map[string]bool{"crypto": false, "predict": true}); err != nil {
		t.Fatal(err)
	}
	check("关掉加密、打开 Polymarket：影子策略要读本地 1 分钟线，加密照常采集", true, true)
	cfg.Crypto.Collect, cfg.Polymarket.Collect = config.CollectOn, config.CollectOff
	check("单独指定优先于模块开关", true, false)
	cfg.Crypto.Collect, cfg.Polymarket.Collect = config.CollectOff, ""
	check("加密单独指定不采", false, true)
	cfg.Crypto.Collect = ""
	if err := st.SaveUIModules(ctx, map[string]bool{"predict": false}); err != nil {
		t.Fatal(err)
	}
	check("都关掉", false, false)

	alert, err := st.SavePriceAlert(ctx, store.PriceAlert{Kind: "crypto", Code: "BTCUSDT", Metric: "price", Op: ">=", Threshold: 1, Enabled: true}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	check("有启用中的加密告警", true, false)
	if err := st.DeletePriceAlert(ctx, alert.ID); err != nil {
		t.Fatal(err)
	}
	check("告警删掉后跟随模块", false, false)
	if err := st.SaveUIModules(ctx, map[string]bool{"predict": true}); err != nil {
		t.Fatal(err)
	}
	check("再打开 Polymarket", true, true)
	var none *ModuleGate
	if !none.Crypto(ctx) || !none.Predict(ctx) {
		t.Fatal("没有接入模块开关时不限制")
	}
	st.Close()
	check("读库失败时沿用上一次判断", true, true)
}

// 升级：模块关、采集设置没改过的停止采集；改过的照旧采集；模块开着的不动。
func TestMigrateCollect(t *testing.T) {
	off, on := map[string]bool{}, map[string]bool{"crypto": true, "predict": true}
	for _, c := range []struct {
		name            string
		edit            func(*config.Config)
		mods            map[string]bool
		crypto, predict string
	}{
		{"出厂设置", func(*config.Config) {}, off, "", ""},
		{"只改了不影响采集的设置", func(c *config.Config) {
			c.Crypto.Primary, c.Crypto.Proxy, c.Polymarket.Proxy, c.Polymarket.Strategy.MinEdge, c.Polymarket.Book.WS = "okx", true, true, 0.05, false
			c.Crypto.Perp.Venues = []string{"okx"} // 永续没有启用
		}, off, "", ""},
		{"改了盘口间隔", func(c *config.Config) { c.Polymarket.Book.EveryMs = 10000 }, off, "", config.CollectOn},
		{"改了交易对", func(c *config.Config) { c.Crypto.Symbols = []string{"BTCUSDT"} }, off, config.CollectOn, ""},
		{"开了永续", func(c *config.Config) { c.Crypto.Perp.Enabled = true }, off, config.CollectOn, ""},
		{"自己关掉了数据源", func(c *config.Config) { c.Crypto.Sources, c.Polymarket.Source = nil, "" }, off, "", ""},
		{"模块开着", func(c *config.Config) { c.Crypto.Symbols, c.Polymarket.EveryMin = []string{"BTCUSDT"}, 5 }, on, "", ""},
		{"已经单独指定", func(c *config.Config) {
			c.Crypto.Symbols, c.Crypto.Collect = []string{"BTCUSDT"}, config.CollectOff
		}, off, config.CollectOff, ""},
	} {
		cfg := config.Default()
		c.edit(cfg)
		if err := cfg.Normalize(); err != nil {
			t.Fatal(err)
		}
		kept := MigrateCollect(cfg, c.mods)
		if cfg.Crypto.Collect != c.crypto || cfg.Polymarket.Collect != c.predict {
			t.Errorf("%s：加密 %q、Polymarket %q，应为 %q、%q（%v）", c.name, cfg.Crypto.Collect, cfg.Polymarket.Collect, c.crypto, c.predict, kept)
		}
	}
	bad := config.Default()
	bad.Crypto.Collect = "sometimes"
	if bad.Normalize() == nil {
		t.Error("不认识的取值要报错")
	}
	auto := config.Default()
	auto.Crypto.Collect = " Auto "
	if err := auto.Normalize(); err != nil || auto.Crypto.Collect != "" {
		t.Errorf("auto 等同留空：%q %v", auto.Crypto.Collect, err)
	}
}
