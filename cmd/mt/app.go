package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/ai"
	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/plugin"
	"market-thermometer/internal/plugin/ext"
	pmarket "market-thermometer/internal/plugin/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/web"
)

type app struct {
	mu            sync.Mutex
	reloadMu      sync.Mutex
	shutdownOnce  sync.Once
	scheduleOn    bool
	newsMode      string
	newsConfigKey string
	collectors    *job.CollectorSupervisor // 加密、Polymarket 采集循环的启停（跟随模块开关）；非 serve 时为 nil

	cfg        *config.Config
	cfgSource  string
	store      *store.Store
	pmgr       *pmarket.Manager
	hub        *ds.Hub
	runner     *job.Runner
	pusher     *job.Pusher
	webSrv     *web.Server
	crypto     *job.CryptoSyncer
	pm         *job.PMSyncer
	pmBook     *job.PMBookCollector
	shadow     *job.PMShadow
	news       *job.NewsHub
	tdxBoards  *job.TDXBoardSyncer
	tdxMonitor *job.TDXMonitor
	datasets   *job.DatasetSync
	ai         *ai.Runtime // P10-B1 投研模型运行时配置，热重载时更新
}

func defaultDBPath() string {
	if v := strings.TrimSpace(os.Getenv("MT_DB")); v != "" {
		return v
	}
	return "data/mt.db"
}

func listenOverride(flagValue string, yamlCfg *config.Config) string {
	for _, v := range []string{flagValue, os.Getenv("MT_LISTEN")} {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	if yamlCfg != nil {
		return yamlCfg.Listen
	}
	return ""
}

// 只替换运行时地址，保留库中原值供用户在设置页修正。
func storedListen(addr string) string {
	if addr != "" && config.ValidateListen(addr) == nil {
		return addr
	}
	fallback := config.Default().Listen
	if addr != "" {
		log.Printf("已保存的监听端口无效，临时使用 %s，请在网络设置中修正", fallback)
	}
	return fallback
}

// 转换期间数据库还未打开，监听地址与正式服务使用相同的优先级和回退规则。
func startupListen(flagValue string, yamlCfg *config.Config, dbPath string) string {
	if v := listenOverride(flagValue, yamlCfg); v != "" {
		return v
	}
	return storedListen(store.PeekListen(context.Background(), dbPath))
}

func setup(fs *flag.FlagSet, args []string) (*app, error) {
	cfgPath := fs.String("c", "", "可选：旧版 YAML 配置文件导入路径（留空则零配置启动，完全从数据库读取配置）")
	dbFlag := fs.String("db", "", "SQLite 主数据库路径（默认 data/mt.db，时序库自动落盘至同目录 market.duckdb）")
	tickFlag := fs.String("tick-db", "", "可选：旧版高频盘口 SQLite 路径（启动时自动无损迁入 tick.duckdb）")
	listenFlag := fs.String("listen", "", "可选：临时覆盖 HTTP 监听地址（如 127.0.0.1:8091）")
	allowedHostsFlag := fs.String("allowed-hosts", "", "可选：额外允许的 Host，逗号分隔（也可用 MT_ALLOWED_HOSTS）")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}

	var (
		cfg       *config.Config
		cfgSource string
		yamlCfg   *config.Config
	)
	dbPath := *dbFlag
	tickPath := *tickFlag
	if *cfgPath != "" {
		var err error
		yamlCfg, err = config.Load(*cfgPath)
		if err != nil {
			return nil, err
		}
		if dbPath == "" {
			dbPath = yamlCfg.DBPath
		}
		if tickPath == "" {
			tickPath = yamlCfg.TickDBPath
		}
	}
	if dbPath == "" {
		dbPath = defaultDBPath()
	}
	if tickPath == "" {
		tickPath = strings.TrimSpace(os.Getenv("MT_TICK_DB"))
	}
	if dir := filepath.Dir(dbPath); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o755)
	}
	override := listenOverride(*listenFlag, yamlCfg)
	stopConverting := func() {}
	if fs.Name() == "serve" {
		if override != "" {
			if err := config.ValidateListen(override); err != nil {
				return nil, err
			}
		}
		store.BeforeConvert = func() error {
			stop, err := serveConverting(startupListen(*listenFlag, yamlCfg, dbPath))
			if err == nil {
				stopConverting = stop
			}
			return err
		}
	}
	st, err := store.OpenWithTick(dbPath, tickPath)
	stopConverting() // 让出端口，随后由正式的服务接着用
	if err != nil {
		if _, tooNew := errors.AsType[*store.SchemaTooNewError](err); tooNew {
			return nil, err // 先于下面按 "lock" 字样的猜测判断：原话已经说明原因和办法
		}
		if strings.Contains(strings.ToLower(err.Error()), "lock") || strings.Contains(strings.ToLower(err.Error()), "used by another process") {
			return nil, fmt.Errorf("数据库正被运行中的 mt serve 占用，请直接在 Web 界面操作或先停止后台服务：%w", err)
		}
		return nil, err
	}
	ctx := context.Background()
	now := time.Now()
	switch {
	case yamlCfg != nil:
		cfg, cfgSource = yamlCfg, "yaml"
		if _, _, _, exists, err := st.LoadAppConfig(ctx); err == nil && !exists {
			_ = st.SaveAppConfig(ctx, yamlCfg, "imported", now)
			if yamlCfg.AdminPasswordHash != "" {
				_ = st.SaveAdminPasswordHash(ctx, yamlCfg.AdminPasswordHash, now)
			}
		}
	default:
		dbCfg, src, _, exists, err := st.LoadAppConfig(ctx)
		if err != nil {
			st.Close()
			return nil, fmt.Errorf("load db config: %w", err)
		}
		if exists {
			cfg, cfgSource = dbCfg, src
		} else if dbPath == defaultDBPath() {
			if legacy, lerr := config.Load("config.yaml"); lerr == nil {
				cfg, cfgSource = legacy, "imported"
				if err := st.SaveAppConfig(ctx, legacy, "imported", now); err != nil {
					st.Close()
					return nil, fmt.Errorf("import legacy config to db: %w", err)
				}
				if legacy.AdminPasswordHash != "" {
					_ = st.SaveAdminPasswordHash(ctx, legacy.AdminPasswordHash, now)
				}
				log.Printf("已自动迁移旧配置文件到数据库 app_config")
			}
		}
		if cfg == nil {
			cfg, cfgSource = config.Default(), "default"
			cfg.DBPath, cfg.TickDBPath = dbPath, tickPath
			if err := st.SaveAppConfig(ctx, cfg, "default", now); err != nil {
				st.Close()
				return nil, fmt.Errorf("init default config: %w", err)
			}
			if sets, serr := st.ListParams(ctx); serr == nil && len(sets) == 0 {
				_ = st.SaveParams(ctx, job.DefaultPositionRuleName, engine.CalibratedParams(), true, now)
			}
			log.Printf("零配置启动：已初始化内置默认配置到 %s", dbPath)
		}
	}
	if override != "" {
		cfg.Listen = override
	} else if fs.Name() == "serve" {
		cfg.Listen = storedListen(cfg.Listen)
	}
	allowedHosts := strings.TrimSpace(os.Getenv("MT_ALLOWED_HOSTS"))
	if strings.TrimSpace(*allowedHostsFlag) != "" {
		allowedHosts = strings.Trim(strings.TrimSpace(allowedHosts+","+*allowedHostsFlag), ",")
	}
	if allowedHosts != "" {
		seen := make(map[string]bool, len(cfg.AllowedHosts))
		for _, host := range cfg.AllowedHosts {
			seen[config.NormalizeHost(host)] = true
		}
		for _, raw := range strings.Split(allowedHosts, ",") {
			host := config.NormalizeHost(raw)
			if host == "" {
				log.Printf("忽略无效的 MT_ALLOWED_HOSTS 条目：%q", strings.TrimSpace(raw))
			}
			if host != "" && !seen[host] {
				cfg.AllowedHosts = append(cfg.AllowedHosts, host)
				seen[host] = true
			}
		}
	}
	if err := cfg.Normalize(); err != nil {
		st.Close()
		return nil, err
	}

	a := &app{
		cfg:        cfg,
		cfgSource:  cfgSource,
		store:      st,
		crypto:     job.NewCryptoSyncer(st, nil, nil, nil, 15*time.Minute),
		pm:         job.NewPMSyncer(st, nil, nil, 30, 10*time.Minute),
		tdxBoards:  job.NewTDXBoardSyncer(st),
		tdxMonitor: job.NewTDXMonitor(st),
		datasets:   job.NewDatasetSync(st),
		ai:         ai.NewRuntime(),
	}
	a.ai.Apply(cfg.AI, cfg.HTTPProxy)
	selectedNews := a.buildNewsSources(cfg)
	a.news = job.NewNewsHub(st, selectedNews)

	dataDir := filepath.Dir(dbPath)
	a.pmgr = pmarket.NewManager(
		st,
		dataDir,
		func() *http.Client {
			tr, _ := outboundTransport(a.currentCfg(), a.currentCfg().HTTPProxy != "")
			return &http.Client{Timeout: 60 * time.Second, Transport: tr}
		},
		func() string { return a.currentCfg().HTTPProxy },
	)

	// 1. 初始化插件市场并挂载本地已安装插件。
	if err := a.pmgr.Init(ctx); err != nil {
		log.Printf("插件管理器初始化警告：%v", err)
	}

	// 2. 兼容旧配置中的手工本地目录插件
	for _, pc := range cfg.Plugins {
		if pc.Disabled {
			continue
		}
		dir, _ := filepath.Abs(pc.Dir)
		p, err := ext.InstallOrReplace(ext.Spec{
			Dir: dir, Command: pc.Command, Timeout: time.Duration(pc.TimeoutS) * time.Second, PoolSize: pc.PoolSize,
		})
		if err != nil {
			log.Printf("本地插件 %s 加载失败（已跳过）：%v", pc.Dir, err)
			continue
		}
		p.SetConfig(pc.Config)
		m := p.Manifest()
		if saved, ok, err := st.PluginConfig(ctx, m.ID()); err == nil && ok {
			p.SetConfig(saved.Config)
			p.SetEnabled(saved.Enabled)
		}
		log.Printf("本地插件 %s（%s %s）已登记", m.Name, plugin.KindLabel[m.Kind], m.Version)
	}

	hub, err := ds.NewHub(ds.Env{HTTP: &http.Client{Timeout: 60 * time.Second, Transport: directTransport()}, Now: time.Now}, []string{}, nil, nil)
	if err != nil {
		st.Close()
		return nil, err
	}
	a.hub = hub
	a.runner = job.NewRunner(st, hub, market.CN, cfg.BackfillStartTime())

	// 3. 按当前数据库配置与已启用插件完成首次运行时绑定
	if err := a.applyRuntime(ctx, cfg); err != nil {
		st.Close()
		return nil, err
	}

	if b := cfg.Polymarket.Book; a.pm.Configured() && b.EveryMs > 0 {
		series := b.Series
		if len(series) == 0 {
			series = cfg.Polymarket.Series
		}
		a.pmBook = job.NewPMBookCollector(st, a.pm.Source(), series, time.Duration(b.EveryMs)*time.Millisecond, b.Levels, b.KeepDays)
		if a.crypto.Configured() {
			a.pmBook.WithSpot(a.crypto.Price)
		}
		if b.WS {
			pSpot, pPM := "", ""
			if cfg.Crypto.Proxy {
				pSpot = cfg.HTTPProxy
			}
			if cfg.Polymarket.Proxy {
				pPM = cfg.HTTPProxy
			}
			a.pmBook.WithWS(job.NewPMWSFeed(pSpot, pPM))
		}
	}
	if a.pmBook != nil && cfg.Polymarket.Strategy.Shadow {
		a.shadow = job.NewPMShadow(st, cfg.Polymarket.Strategy.MinEdge).WithDF(cfg.Polymarket.Strategy.DF).WithSource(a.pm.Source())
		a.pmBook.OnTick(a.shadow.Tick)
	}

	a.pmgr.SetReloadHook(a.Reload)
	return a, nil
}

func (a *app) currentCfg() *config.Config {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// isPluginActive 判断某个类型与名称的外部插件当前是否已登记且处于启用状态。
func isPluginActive(kind plugin.Kind, name string) bool {
	id := string(kind) + "/" + name
	if p := ext.Get(id); p != nil {
		return !p.Status().Disabled
	}
	_, ok := plugin.Get(kind, name)
	return ok
}

// activePluginsOfKind 返回当前所有已安装且处于启用状态的某类插件名称列表（优先保留 preferred 顺序，其后追加新安装的同类型插件）。
// 只自动追加主类型为该类的插件：协议 v2 插件以 provides 声明的其他角色（如同花顺的 stock_source 只做交叉校验）
// 不自动进入该类的主链路，需要时按名字引用（isPluginActive 经 ext.Get 能解析角色 ID）。
func activePluginsOfKind(kind plugin.Kind, preferred []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, name := range preferred {
		if !seen[name] && isPluginActive(kind, name) {
			seen[name] = true
			out = append(out, name)
		}
	}
	for _, mf := range plugin.All() {
		if mf.Kind == kind && !mf.Builtin && !seen[mf.Name] && isPluginActive(kind, mf.Name) {
			seen[mf.Name] = true
			out = append(out, mf.Name)
		}
	}
	return out
}

// Reload 从数据库重新加载最新配置与已挂载插件，并在不中断 Web 服务的前提下热更新全链路运行时。
func (a *app) Reload(ctx context.Context) error {
	a.reloadMu.Lock()
	defer a.reloadMu.Unlock()
	dbCfg, _, _, exists, err := a.store.LoadAppConfig(ctx)
	if err != nil {
		return err
	}
	if !exists {
		dbCfg = a.currentCfg().Clone()
	}
	if err := dbCfg.Normalize(); err != nil {
		return err
	}
	a.mu.Lock()
	a.cfg = dbCfg
	a.mu.Unlock()
	return a.applyRuntime(ctx, dbCfg)
}

func (a *app) applyRuntime(ctx context.Context, cfg *config.Config) error {
	// 官方美股插件只通过握手接收代理。更新已挂载进程，避免替换其他组件持有的适配器。
	if p := ext.Get("market_source/us-market"); p != nil {
		p.SetHTTPProxy(cfg.HTTPProxy)
	}
	// 热重载复用同一个直连 Transport（M：避免每次重载遗留一批无超时的空闲连接）。
	env := ds.Env{HTTP: &http.Client{Timeout: 60 * time.Second, Transport: directTransport()}, Now: time.Now}

	metricNames := activePluginsOfKind(plugin.KindMetric, cfg.Sources.Enabled)
	if err := a.hub.Reload(env, metricNames, cfg.Sources.Routes, cfg.Sources.Options); err != nil {
		log.Printf("Hub 热重载部分回退: %v", err)
	}
	if a.ai != nil && !cfg.AI.APIKeyReadFailed {
		a.ai.Apply(cfg.AI, cfg.HTTPProxy)
	}
	stockSrcs, _ := a.applyRuntimeStock(env, cfg)
	a.applyRuntimeNotify(cfg)
	a.applyRuntimeNews(cfg)
	cryptoNames := a.applyRuntimeCrypto(cfg)
	a.applyRuntimePM(cfg)

	var stockLabels []string
	for _, src := range stockSrcs {
		if mf, ok := plugin.Get(plugin.KindStock, src.Name()); ok && mf.Label != "" {
			stockLabels = append(stockLabels, mf.Label)
		} else {
			stockLabels = append(stockLabels, src.Name())
		}
	}
	if a.webSrv != nil {
		a.webSrv.UpdateRuntimeState(strings.Join(stockLabels, " → "), cryptoNames)
		a.webSrv.ConfigureLiveCrypto(cryptoNames, cryptoProxy(cfg))
	}

	a.mu.Lock()
	collectors := a.collectors
	a.mu.Unlock()
	collectors.Wake() // 新配置了数据源、改了采集开关或插件点亮了模块：重新评估要不要采集
	return nil
}

func cryptoProxy(cfg *config.Config) string {
	if cfg.Crypto.Proxy {
		return cfg.HTTPProxy
	}
	return ""
}

func outboundTransport(cfg *config.Config, proxy bool) (*http.Transport, error) {
	if cfg == nil || !proxy || cfg.HTTPProxy == "" {
		return directTransport(), nil
	}
	u, err := config.ParseProxy(cfg.HTTPProxy)
	if err != nil {
		return nil, errors.New("http_proxy: 代理地址格式不正确")
	}
	return sharedTransport(u), nil
}

func buildNotifyEnv(httpProxy string) (notify.Env, error) {
	direct := &http.Client{Timeout: 30 * time.Second, Transport: directTransport()}
	proxied := direct
	if httpProxy != "" {
		u, err := config.ParseProxy(httpProxy)
		if err != nil {
			// 旧库里的代理可能不合法。保留直连渠道，需代理的推送在发送前明确失败。
			log.Print("海外代理地址无效，代理推送和使用代理的境外数据源不可用，请在网络设置中修正")
			tr := &http.Transport{Proxy: func(*http.Request) (*url.URL, error) { return nil, err }}
			return notify.Env{HTTP: direct, Proxy: &http.Client{Timeout: direct.Timeout, Transport: tr}}, nil
		}
		proxied = &http.Client{Timeout: 30 * time.Second, Transport: sharedTransport(u)}
	}
	return notify.Env{HTTP: direct, Proxy: proxied}, nil
}

func (a *app) newPusher() (*job.Pusher, error) {
	penv, err := buildNotifyEnv(a.cfg.HTTPProxy)
	if err != nil {
		return nil, err
	}
	return job.NewPusher(a.store, penv, market.CN), nil
}
