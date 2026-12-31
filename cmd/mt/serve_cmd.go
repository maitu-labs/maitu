package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/cninfo"
	"market-thermometer/internal/datasource/eastmoney"
	"market-thermometer/internal/datasource/events"
	"market-thermometer/internal/datasource/research"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/plugin"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/pmtrade"
	"market-thermometer/internal/store"
	"market-thermometer/internal/web"
	"market-thermometer/internal/webui"
)

// resolveProxyTrust 合并 -trust-proxy / -trusted-proxies 与环境变量 MT_TRUST_PROXY / MT_TRUSTED_PROXIES：
// 命令行显式传入的参数优先，其次是非空的环境变量，最后是参数默认值。环境变量为空视为未设置，
// 这样 compose 里留空的变量与不写时行为一致。
func resolveProxyTrust(fs *flag.FlagSet, trustProxy bool, trustedProxies string, getenv func(string) string) (bool, []netip.Prefix, error) {
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	if !explicit["trust-proxy"] {
		if v := strings.TrimSpace(getenv("MT_TRUST_PROXY")); v != "" {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return false, nil, fmt.Errorf("MT_TRUST_PROXY 取值无效 %q（应为 true/false/1/0）", v)
			}
			trustProxy = b
		}
	}
	if !explicit["trusted-proxies"] {
		if v := strings.TrimSpace(getenv("MT_TRUSTED_PROXIES")); v != "" {
			trustedProxies = v
		}
	}
	proxies, err := web.ParseTrustedProxies(trustedProxies)
	if err != nil {
		return false, nil, err
	}
	return trustProxy, proxies, nil
}

// resolveClientIPHeader 合并 -client-ip-header 与 MT_CLIENT_IP_HEADER，优先级同 resolveProxyTrust。
func resolveClientIPHeader(fs *flag.FlagSet, value string, getenv func(string) string) (string, error) {
	explicit := false
	fs.Visit(func(f *flag.Flag) { explicit = explicit || f.Name == "client-ip-header" })
	if v := strings.TrimSpace(getenv("MT_CLIENT_IP_HEADER")); !explicit && v != "" {
		value = v
	}
	return web.ParseClientIPHeader(value)
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	trustProxy := fs.Bool("trust-proxy", false, "信任反向代理传入的访客 IP（Cf-Connecting-IP / X-Real-IP）与 X-Forwarded-Proto（部署在 Caddy/Nginx/Cloudflare Tunnel 之后时开启；仅对 -trusted-proxies 网段内的来源生效；也可用 MT_TRUST_PROXY）")
	trustedProxies := fs.String("trusted-proxies", web.DefaultTrustedProxies, "可信反向代理网段（逗号分隔的 CIDR 或 IP）；只有来自这些地址的请求才采信代理头（也可用 MT_TRUSTED_PROXIES）")
	clientIPHeader := fs.String("client-ip-header", "auto", "可信反向代理下只采信哪个访客 IP 头：Cf-Connecting-IP（Cloudflare Tunnel）或 X-Real-IP（Caddy/Nginx）；auto 依次尝试两者（也可用 MT_CLIENT_IP_HEADER）")
	setupLoopback := fs.Bool("setup-loopback", true, "允许本机回环直连（未经反代）免 setup token 初始化登录口令")
	schedule := fs.Bool("schedule", true, "启用每日定时同步与推送（交易日默认 17:30 起、22:00 截止，可在网页的系统设置里改）")
	newsMode := fs.String("news", "auto", "新闻采集模式：auto 跟随 schedule，on 强制开启，off 强制关闭")
	logFile := fs.String("log", "", "日志文件路径（自动按 20MB 轮转，保留 5 份；为空输出到 stderr）")
	a, err := setup(fs, args)
	if err != nil {
		return err
	}
	// 先占端口再做别的：取数、生成初始化令牌都在后面。到 Serve 之前连上来的浏览器会等着，不会被拒绝。
	ln, err := openListener(a.cfg.Listen)
	if err != nil {
		a.store.Close()
		return err
	}
	defer ln.Close()
	if err := a.startServeNews(*schedule, *newsMode); err != nil {
		a.store.Close()
		return err
	}
	if *logFile != "" {
		rf, err := openRotatingFile(*logFile, 20<<20, 5)
		if err != nil {
			a.store.Close()
			return fmt.Errorf("open log: %w", err)
		}
		defer rf.Close()
		log.SetOutput(rf)
	}
	diagnostics := &web.DiagnosticLog{}
	output := log.Writer()
	log.SetOutput(io.MultiWriter(output, diagnostics))
	defer log.SetOutput(output)
	// 关停顺序（defer 后进先出）：取消信号 → 后台任务 Shutdown 并等待 → webSrv.Close → 插件 → 关库。
	defer a.store.Close()
	defer ext.CloseAll()
	defer a.shutdownBackground() // 早退路径同样先停后台任务再关库（幂等）
	trust, proxies, err := resolveProxyTrust(fs, *trustProxy, *trustedProxies, os.Getenv)
	if err != nil {
		return err
	}
	ipHeader, err := resolveClientIPHeader(fs, *clientIPHeader, os.Getenv)
	if err != nil {
		return err
	}
	mainPath, _ := a.store.Paths()
	setupToken, setupTokenFile := prepareSetupToken(context.Background(), a.store, a.cfg.AdminPasswordHash, filepath.Dir(mainPath), a.cfg.Listen)
	if err := a.store.FailStaleJobs(context.Background(), time.Now()); err != nil {
		return err
	}
	if switched, err := job.MigrateDefaultPositionRule(context.Background(), a.store, time.Now()); err != nil {
		log.Printf("默认仓位规则迁移失败（保持原参数）：%v", err)
	} else if switched {
		log.Printf("仓位建议默认规则已改为“只看估值”（V14b 走步校准结论；原参数集保留，可在回测页切回）")
	}
	if res, err := job.Score(context.Background(), a.store, a.hub, market.CN, time.Now()); err != nil {
		log.Printf("启动重算得分提示（可先同步数据）：%v", err)
	} else {
		log.Printf("打分完成：参数 %s，%d 个交易日，最新 %s", res.Version, res.Days, res.Last.Date)
	}
	pusher, err := a.newPusher()
	if err != nil {
		return err
	}
	a.pusher = pusher
	newsPush := job.NewNewsPusher(a.store, pusher)
	newsPush.SetConfig(func() config.NewsPush { return a.currentCfg().News.Push })
	newsPush.SetNotify(func() config.NewsNotify { return a.currentCfg().News.Notify })
	a.news.SetPusher(newsPush)
	newsTagger := job.NewNewsTagger(a.store, a.ai.Complete)
	newsTagger.SetEnabled(func() bool { return a.currentCfg().News.LLMTags && a.ai.Configured() })
	a.news.SetTagger(newsTagger)
	if a.pmBook != nil {
		a.pmBook.OnAlert(pusher.SendAlert)
	}
	a.migrateCollect(context.Background())
	gate := job.NewModuleGate(a.store, a.currentCfg)
	pmBroker := pmtrade.NewRuntimeSim(a.store, a.pm.Source)
	if a.shadow != nil {
		a.shadow.WithBroker(pmBroker, pusher)
	}
	var pmArb *job.PMArbMonitor
	if a.pm.Configured() {
		pmArb = job.NewPMArbMonitor(a.store, a.pm.Source(), a.pm.Series(), 90*time.Second, pusher)
	}

	stocks, _, _ := a.runner.SourceNames()
	var stockLabels []string
	for _, name := range stocks {
		if mf, ok := plugin.Get(plugin.KindStock, name); ok && mf.Label != "" {
			stockLabels = append(stockLabels, mf.Label)
		} else {
			stockLabels = append(stockLabels, name)
		}
	}

	eventSyncer := job.NewEventSyncer(a.store, events.New(directHTTP(25*time.Second)))
	// V3 首次初始化：-schedule=true 时发现核心历史为空或不全就自动开始；关闭定时任务时只响应手动开始。
	initializer := job.NewInitializer(a.runner)
	initializer.SetAuto(*schedule)
	initializer.SetBoards(a.tdxBoardsIfScheduled(*schedule))
	names := job.NewNameKeeper(a.runner, a.store)
	// U2 美股：数据由插件（market_source，markets 含 US）提供；没装插件时同步循环什么都不做。
	usMarket := job.NewUSMarket(a.store, ds.Env{Now: time.Now})
	quoteEngine := newQuoteEngine(a.cfg.Realtime, func(ctx context.Context, date string) bool {
		open, err := a.store.IsTradingDayReadOnly(ctx, date)
		return err != nil || open // 查日历失败按交易日处理（宁可多轮询，不能盘中停推）
	}, localRefClose(a.store))
	cninfoClient := cninfo.New(directHTTP(20 * time.Second))
	webSrv := web.New(web.Options{
		FundNotice:         cninfoClient.FundNotice,
		DiagnosticLog:      diagnostics,
		Quote:              quoteEngine,
		PasswordHash:       a.cfg.AdminPasswordHash,
		TrustProxy:         trust,
		TrustedProxies:     proxies,
		ClientIPHeader:     ipHeader,
		SetupToken:         setupToken,
		SetupTokenFile:     setupTokenFile,
		SetupAllowLoopback: *setupLoopback,
		Static:             webui.FS(),
		StockSource:        strings.Join(stockLabels, " → "),
		PluginManager:      a.pmgr,
		OnReload:           a.Reload,
		AI:                 a.ai,
		Pusher:             pusher,
		Crypto:             a.crypto,
		CryptoSources:      activePluginsOfKind(plugin.KindCrypto, a.cfg.Crypto.Sources),
		PM:                 a.pm,
		PMSim:              pmBroker,
		PMBook:             a.pmBook,
		PMShadow:           a.shadow,
		PMArb:              pmArb,
		Config:             a.cfg,
		ConfigSource:       a.cfgSource,
		Version:            version,
		Commit:             commit,
		BuildDate:          buildDate,
		News:               a.news,
		TDXMonitor:         a.tdxMonitor,
		Datasets:           a.datasets,
		Names:              names,
		Events:             eventSyncer,
		ListedUnit:         eastmoney.NewFundSource(directHTTP(10 * time.Second)).ListedFundUnit,
		Init:               initializer,
		Modules:            gate,
		OnModules:          a.wakeCollectors,
		Boards:             a.tdxBoardsIfScheduled(*schedule),
		ScheduleOff:        !*schedule,
		US:                 usMarket,
		Research: job.NewResearchData(a.store, job.LiveResearchSources{
			Client: research.New(directHTTP(20 * time.Second)), Cninfo: cninfoClient,
		}),
	}, a.store, a.hub, a.runner)
	a.webSrv = webSrv
	webSrv.ConfigureLiveCrypto(activePluginsOfKind(plugin.KindCrypto, a.cfg.Crypto.Sources), cryptoProxy(a.cfg))
	defer webSrv.Close()
	defer a.shutdownBackground() // 在 webSrv.Close 之前：后台循环可能仍在使用推流与盘中行情
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// 所有后台循环都经 Runner 生命周期启动：Shutdown 统一取消并等待，之后才关库（M5）。
	life := a.runner.Lifecycle()
	strategyWatcher := job.NewStrategyWatcher(a.runner, pusher)
	a.runner.SetStrategyWatcher(strategyWatcher)
	a.runner.Go(func(ctx context.Context) { strategyWatcher.Run(ctx, webSrv.PushResearchBriefAfterSync) })
	a.runner.Go(webSrv.RunAnalyticsWarmup) // 选股快照与市场广度在后台先算好
	a.runner.Go(webSrv.RunPriceAlerts)
	a.runner.Go(pusher.RunDeliveries) // 外发消息的发送与重试；重启后从库里接着发，不受 -schedule 影响（告警也不受）
	// 美股日历、清单（每个美东日期一次）与日线（美东收盘定稿后）的后台同步，和 A 股同步一样受 -schedule 控制：
	// -schedule=false（预览实例等）时不主动请求上游，只在看盘页打开某只美股时按需补它的日线（同一只 10 分钟最多一次）。
	if *schedule {
		a.runner.Go(usMarket.Run)
		// v8-G3b：美股季度财务每周同步（自选个股，每分钟最多一只，避开美股常规时段，见 job/us_financials.go）
		a.runner.Go(job.SharedUSFinancials(a.store, usMarket).Run)
	}
	// v8-G3：美股财报日与一致预期（每日任务受 -schedule 控制；新加自选、看盘页的按需补取与 pending 重试任何时候都响应）
	a.runner.Go(func(ctx context.Context) { usMarket.Earnings().Run(ctx, *schedule) })
	if *schedule {
		a.runner.Go(names.Run) // 名称不足时立即拉取、每个交易日盘前刷新，并处理接口发来的补名请求
	} else {
		a.runner.Go(names.RunFill)
	}
	a.runner.Go(func(ctx context.Context) { job.RunSourceHealthFlush(ctx, a.store, job.SourceHealthFlushInterval) })
	a.runner.Go(func(ctx context.Context) { ext.RunHealthChecks(ctx, time.Minute) }) // 插件协议 v2：health.check
	var scheduler *job.Scheduler
	if *schedule {
		scheduler = job.NewScheduler(a.runner, pusher)
		scheduler.SetInitGate(initializer.CorePending)
		a.runner.Go(a.runner.RunTotalReturnHistory)
		initializer.SetDailySync(scheduler.NextSync) // 要在初始化开始之前接上
	}
	a.runner.Go(initializer.Run)
	// T2：专题数据集（涨停池、异动原因、板块）同步；没有安装提供方插件时什么也不做。
	// 不启用定时任务时懒启动：有人打开首页第三行或看盘页之后才开始。
	a.datasets.SetLazy(!*schedule)
	a.runner.Go(a.datasets.Run)
	if *schedule {
		a.runner.Go(webSrv.RunIndexWarmup)
		// V2：盘中异动后台采集（交易时段每 20 秒增量；未启用定时任务时由首次请求懒启动）。
		a.runner.Go(a.tdxMonitor.RunUnusualCollector)
		// V8：首页全市场扫描（交易时段每 60 秒；未启用定时任务时由首页第一次请求懒启动）。
		a.runner.Go(webSrv.RunHome)
	}
	if a.pmBook != nil {
		a.pmBook.SetLifecycle(life)
	}
	if a.shadow != nil {
		a.shadow.SetLifecycle(life)
	}
	if pmArb != nil {
		pmArb.SetLifecycle(life)
	}

	srv := &http.Server{
		Addr:              a.cfg.Listen,
		Handler:           webSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		// ReadTimeout 只约束读取请求头与请求体：net/http 在请求体读完后会清除读截止时间再做后台读，
		// 因此不影响 SSE 长连接与长耗时处理；SSE 自身的写超时保持不变。
		ReadTimeout: 30 * time.Second,
		IdleTimeout: 120 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}

	a.mu.Lock()
	a.scheduleOn = *schedule
	a.mu.Unlock()
	a.crypto.AttachLifecycle(life.Context())

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		// 收到信号立即开始取消后台任务，与 HTTP 连接排空并行，压缩总关停时间。
		var background sync.WaitGroup
		background.Go(a.shutdownBackground)
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shut); err != nil {
			_ = srv.Close()
		}
		background.Wait()
	}()
	if a.news != nil {
		a.news.SetRetention(func() store.NewsRetention {
			cfg := a.currentCfg()
			return store.NewsRetention{DefaultDays: cfg.News.Retention.DefaultDays, ImportantDays: cfg.News.Retention.ImportantDays, AnnouncementDays: cfg.News.Retention.AnnouncementDays}
		})
		a.runner.Go(a.news.Run)
		if newsCollectionEnabled(a.cfg, *schedule, *newsMode) {
			log.Printf("新闻采集已启用：%v（schedule=%v）", a.cfg.News.Sources, *schedule)
		} else {
			log.Printf("新闻采集未启用（schedule=%v，-news=%s）", *schedule, *newsMode)
		}
	}
	if *schedule {
		a.runner.Go(func(ctx context.Context) {
			a.runner.RecheckHeldFollows(ctx) // 上次退出前没来得及重新评估的策略，数据已补齐就补评一次；做完再开始调度，不和每日同步抢任务槽
			scheduler.Run(ctx)
		})
		a.runner.Go(job.NewTrackRecorder(a.runner).Run) // V6 信号战绩：选股预设留档、到期评估、预设回测
		from, until := scheduler.Window(context.Background())
		log.Printf("定时任务已启用：交易日 %s 同步，不完整时每 30 分钟重试，%s 截止", from, until)
	}
	a.startServeCollectors(gate, pmArb, *schedule)
	a.startServeTDXBoards(*schedule)
	a.startServeCalendar(*schedule)
	if *schedule {
		a.runner.Go(eventSyncer.Run)
	} else {
		a.runner.Go(eventSyncer.RecheckReminders)
	}
	log.Printf("mt %s (%s) listening on http://%s  允许的 Host: %v  已启用指标源: %v  分析引擎: %s", version, commit, a.cfg.Listen, a.cfg.AllowedHosts, a.hub.Sources(), store.AnalyticalEngine)
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-shutdownDone
	// 后台任务（含加密回填）已由 shutdownBackground 取消并等待，随后 defer 依次关闭插件与数据库。
	return nil
}

func healthcheckURL(listen string) string {
	addr := strings.TrimSpace(listen)
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://127.0.0.1:8080/healthz"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz"
}

func cmdHealthcheck(args []string) error {
	fs := flag.NewFlagSet("healthcheck", flag.ExitOnError)
	target := fs.String("url", "", "健康检查 URL（留空则按 MT_LISTEN 自动推导本机 /healthz）")
	timeout := fs.Duration("timeout", 4*time.Second, "请求超时时间")
	if err := fs.Parse(args); err != nil {
		return err
	}
	u := strings.TrimSpace(*target)
	if u == "" {
		u = healthcheckURL(os.Getenv("MT_LISTEN"))
	}
	cli := &http.Client{
		Timeout:   *timeout,
		Transport: &http.Transport{Proxy: nil},
	}
	resp, err := cli.Get(u)
	if err != nil {
		return fmt.Errorf("healthcheck %s: %w", u, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck %s: status %d", u, resp.StatusCode)
	}
	return nil
}
