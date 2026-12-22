package job

import (
	"context"
	"encoding/json"
	"log"
	"slices"
	"sync"
	"time"

	"market-thermometer/internal/config"
	"market-thermometer/internal/store"
)

// v9 L13-C：加密与 Polymarket 的后台采集跟随功能模块开关。
//
// 两个模块出厂都是关的，采集以前却一直开着（盘口每 2.5 秒一次），只看 A 股的用户也在持续请求和占磁盘。
// 现在：模块关着就不请求、不写库；打开后马上开始，关掉就停下，已有数据保留。
// crypto.collect、polymarket.collect 可以单独指定：on 模块关着也采，off 一直不采，留空跟随模块。

// ModuleGate 判断加密、Polymarket 的后台采集此刻该不该开。nil 表示不受模块开关限制（命令行与测试）。
type ModuleGate struct {
	store *store.Store
	cfg   func() *config.Config

	mu   sync.Mutex
	last map[string]bool // 读库失败时沿用上一次的判断，不因一次读取失败停掉采集
}

func NewModuleGate(st *store.Store, cfg func() *config.Config) *ModuleGate {
	return &ModuleGate{store: st, cfg: cfg, last: map[string]bool{}}
}

// Crypto 报告加密行情（现货、永续 K 线与衍生品、交易所实时推送）是否采集。
// 跟随模块时，下面两种情况加密模块关着也照常采集：Polymarket 在采集（影子策略与短期盘回放读本地 1 分钟线），
// 或有启用中的加密告警（告警是用户自己设的，不能因为没打开模块就悄悄失效）。
func (g *ModuleGate) Crypto(ctx context.Context) bool {
	if g == nil {
		return true
	}
	return g.on(ctx, "crypto", g.cfg().Crypto.Collect, func() (bool, error) {
		if g.Predict(ctx) {
			return true, nil
		}
		return hasCryptoAlert(ctx, g.store)
	})
}

// Predict 报告 Polymarket（事件与价格历史、盘口、套利扫描）是否采集。
func (g *ModuleGate) Predict(ctx context.Context) bool {
	if g == nil {
		return true
	}
	return g.on(ctx, "predict", g.cfg().Polymarket.Collect, nil)
}

func (g *ModuleGate) on(ctx context.Context, module, collect string, also func() (bool, error)) bool {
	switch collect {
	case config.CollectOn:
		return true
	case config.CollectOff:
		return false
	}
	mods, err := g.store.UIModules(ctx)
	on := mods[module]
	if err == nil && !on && also != nil {
		on, err = also()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err != nil {
		return g.last[module]
	}
	g.last[module] = on
	return on
}

func hasCryptoAlert(ctx context.Context, st *store.Store) (bool, error) {
	alerts, err := st.PriceAlerts(ctx, true)
	if err != nil {
		return false, err
	}
	if slices.ContainsFunc(alerts, func(a store.PriceAlert) bool { return a.Kind == "crypto" }) {
		return true, nil
	}
	composites, err := st.CompositeAlerts(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(composites, func(c store.CompositeAlert) bool {
		return c.Enabled && slices.ContainsFunc(c.Conditions, func(x store.AlertCondition) bool {
			return x.Kind == "crypto" || store.IsPerpMetric(x.Metric)
		})
	}), nil
}

// SettingCollectMigrated：升级时已按旧设置定过一次采集开关（只做一次）。
const SettingCollectMigrated = "collect.follow_modules"

// MigrateCollect 在采集改为跟随模块后的第一次启动时处理旧设置：模块关着、但用户改过采集设置（和出厂默认不同）的，
// 写成 collect=on，照旧采集；没改过的留空，跟随模块（也就是停止采集）。返回改过的分区名；cfg 被就地修改，由调用方保存。
func MigrateCollect(cfg *config.Config, modules map[string]bool) []string {
	def := config.Default()
	var kept []string
	if c := cfg.Crypto; c.Collect == "" && !modules["crypto"] && (len(c.Sources) > 0 || c.Perp.Enabled) && collectKey(cryptoCollectFields(c)) != collectKey(cryptoCollectFields(def.Crypto)) {
		cfg.Crypto.Collect = config.CollectOn
		kept = append(kept, "crypto")
	}
	if p := cfg.Polymarket; p.Collect == "" && !modules["predict"] && p.Source != "" && collectKey(pmCollectFields(p)) != collectKey(pmCollectFields(def.Polymarket)) {
		cfg.Polymarket.Collect = config.CollectOn
		kept = append(kept, "polymarket")
	}
	return kept
}

// 只比较决定“采什么、多久采一次”的字段；代理、默认交易所、策略参数与传输方式（ws）不算采集设置。
func cryptoCollectFields(c config.Crypto) config.Crypto {
	out := config.Crypto{Sources: c.Sources, Symbols: c.Symbols, History: c.History, EveryMin: c.EveryMin}
	if c.Perp.Enabled {
		out.Perp = c.Perp
	}
	return out
}

func pmCollectFields(p config.Polymarket) config.Polymarket {
	out := config.Polymarket{Source: p.Source, Series: p.Series, HistoryDays: p.HistoryDays, EveryMin: p.EveryMin, Book: p.Book}
	out.Book.WS = false
	if len(out.Book.Series) == 0 {
		out.Book.Series = nil
	}
	return out
}

func collectKey(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// Collector 是一个跟随开关启停的后台采集循环。Run 必须在 ctx 结束后返回；Want 每次评估时调用，要能很快返回。
type Collector struct {
	Name string
	Want func(ctx context.Context) bool
	Run  func(ctx context.Context)
}

type collectorState struct {
	Collector
	cancel context.CancelFunc // 非 nil 表示循环还没退出
	noted  bool               // 已经写过一次“没有打开”
}

// CollectorSupervisor 按 Want 启停采集循环：同一个循环退出之前不会再起第二个（采集器内部状态不支持并行）。
type CollectorSupervisor struct {
	items       []*collectorState
	wake        chan struct{}
	every       time.Duration // 没有收到通知时多久评估一次（例如命令行改了库、告警增删）
	onReconcile func(ctx context.Context)
	logf        func(string, ...any)
}

func NewCollectorSupervisor(items ...Collector) *CollectorSupervisor {
	s := &CollectorSupervisor{wake: make(chan struct{}, 1), every: 30 * time.Second, logf: log.Printf}
	for _, c := range items {
		s.items = append(s.items, &collectorState{Collector: c})
	}
	return s
}

// OnReconcile 注册每次评估时附带调用的回调（交易所实时推送的重订；须可重复调用）。须在 Run 之前调用。
func (s *CollectorSupervisor) OnReconcile(fn func(ctx context.Context)) { s.onReconcile = fn }

// Wake 请求立即重新评估（模块开关、采集设置或插件变化后调用）。nil 时什么也不做。
func (s *CollectorSupervisor) Wake() {
	if s == nil {
		return
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run 评估并启停，直到 ctx 结束；返回前等全部采集循环退出。
func (s *CollectorSupervisor) Run(ctx context.Context) {
	exited := make(chan *collectorState)
	running := 0
	t := time.NewTicker(s.every)
	defer t.Stop()
	for {
		if ctx.Err() == nil {
			for _, it := range s.items {
				want := it.Want(ctx)
				switch {
				case want && it.cancel == nil:
					runCtx, cancel := context.WithCancel(ctx)
					it.cancel, it.noted = cancel, false
					running++
					s.logf("%s：开始后台采集", it.Name)
					go func() {
						it.Run(runCtx)
						exited <- it
					}()
				case !want && it.cancel != nil:
					it.cancel() // 重复调用无害；退出后从 exited 收到
				case !want && !it.noted:
					it.noted = true
					s.logf("%s：没有打开对应模块或没有配置数据源，后台不采集", it.Name)
				}
			}
			if s.onReconcile != nil {
				s.onReconcile(ctx)
			}
		}
		done := ctx.Done()
		if ctx.Err() != nil {
			if running == 0 {
				return
			}
			done = nil // 正在退出：只等采集循环结束
		}
		select {
		case <-done:
		case it := <-exited:
			it.cancel()
			it.cancel, it.noted = nil, true
			running--
			if ctx.Err() == nil {
				s.logf("%s：已停止后台采集，已有数据保留", it.Name)
			}
		case <-s.wake:
		case <-t.C:
		}
	}
}
