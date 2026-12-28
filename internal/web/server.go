// Package web 提供 HTTP API 与内嵌前端。
package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/sync/singleflight"

	"market-thermometer/internal/ai"
	"market-thermometer/internal/ai/tools"
	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/plugin"
	pmarket "market-thermometer/internal/plugin/market"
	"market-thermometer/internal/pmtrade"
	"market-thermometer/internal/quote"
	"market-thermometer/internal/store"
)

type Options struct {
	DiagnosticLog      *DiagnosticLog
	StockSource        string // 个股数据源名称（展示用）
	PasswordHash       string
	TrustProxy         bool                        // 是否信任反向代理传入的访客 IP（Cf-Connecting-IP / X-Real-IP，用于登录限速）与 X-Forwarded-Proto；还要求 RemoteAddr 属于 TrustedProxies
	TrustedProxies     []netip.Prefix              // 可信反向代理网段；为空时默认 127.0.0.1/32 与 ::1/128
	ClientIPHeader     string                      // 可信代理下只采信这一个访客 IP 头（见 ParseClientIPHeader）；为空时依次尝试 Cf-Connecting-IP、X-Real-IP
	SetupToken         string                      // 首次初始化口令所需的一次性令牌；为空时只允许回环直连初始化（若开启）
	SetupTokenFile     string                      // 令牌落盘路径，初始化成功后删除
	SetupAllowLoopback bool                        // 允许本机回环直连（无代理转发头）免令牌初始化
	Static             fs.FS                       // 前端构建产物；为 nil 时不托管静态文件
	Pusher             *job.Pusher                 // 推送；为 nil 时用直连、无代理的默认配置
	PluginManager      *pmarket.Manager            // 插件市场与独立进程挂载管理器
	OnReload           func(context.Context) error // 配置或插件变更后的运行时热重载钩子
	Crypto             *job.CryptoSyncer           // 加密行情同步器；为 nil 时加密页显示未配置
	CryptoSources      []string                    // 已配置的加密行情插件名
	PM                 *job.PMSyncer               // Polymarket 同步器；为 nil 时预测市场页显示未配置
	PMSim              *pmtrade.Sim                // Web、人工审批和自动策略共用的模拟撮合实例
	PMBook             *job.PMBookCollector        // 盘口采集器；为 nil 时不采集
	PMShadow           *job.PMShadow               // 策略影子模式；为 nil 时未启用
	PMArb              *job.PMArbMonitor           // 后台套利扫描器；为 nil 时按需创建
	News               *job.NewsHub                // 实时新闻采集与 SSE 发布器
	TDXMonitor         *job.TDXMonitor             // T2 资金流/异动/涨跌排行按需监控；为 nil 时接口返回 available:false
	Names              *job.NameKeeper             // V1 证券名称后台补名；为 nil 时缺名称只返回空 name
	Datasets           *job.DatasetSync            // T2 专题数据集（涨停池、异动原因）同步；为 nil 时相关模块一律不显示
	// FundNotice 查询深市场内基金近期的公告原文。
	FundNotice func(context.Context, string, time.Time) ds.FundNotice
	// ListedUnit 按场内代码核验单位净值。
	ListedUnit func(context.Context, string) (ds.ListedUnit, error)
	// Quote 是 V9b 行情引擎（通达信主、腾讯备）；为 nil 时沿用旧的腾讯批量轮询。Server 负责关闭它。
	Quote    *quote.Engine
	Events   *job.EventSyncer  // P10-A2 事件日历联网同步；为 nil 时同步接口返回 503
	Research *job.ResearchData // P10-A3 按需投研深度信源；为 nil 时相关接口返回 503
	// Modules 判断加密、Polymarket 的后台采集开不开（v9 L13-C，跟随模块开关）；nil 表示不受限制。
	Modules *job.ModuleGate
	// OnModules 在保存功能模块开关之后调用（后台采集随之启停）；可为 nil。
	OnModules func()
	Init      *job.Initializer    // V3 首次初始化；为 nil 时 /api/init 只报告是否需要初始化
	Boards    *job.TDXBoardSyncer // V4 行业板块同步（数据健康中心一键修复）；为 nil 时板块只读、不提供修复
	// ScheduleOff：服务以 -schedule=false 运行（没有每日例行同步与自动重试）。数据健康只在这时写“-schedule=false”的说明。
	ScheduleOff  bool
	US           *job.USMarket  // U2 美股数据服务（插件 market_source 提供数据）；为 nil 时按需创建一个不跑同步的实例
	AI           *ai.Runtime    // P10-B1 投研模型运行时配置；为 nil 时按 Config 新建（单测）
	Config       *config.Config // 启动时生效的完整配置（只读回退）
	ConfigSource string         // 配置来源：db | default | imported
	// v6.1 P2-9：构建信息（cmd/mt 的 -ldflags 注入），GET /api/version 原样返回；本地编译时是 dev / none / unknown。
	Version   string
	Commit    string
	BuildDate string
}

type Server struct {
	mu             sync.RWMutex
	authMu         sync.RWMutex
	opt            Options
	store          *store.Store
	hub            *ds.Hub
	runner         *job.Runner
	pusher         *job.Pusher
	limiter        *loginLimiter
	loginGate      *passwordGate                     // 登录口令校验的公共名额：来源之间轮转，放慢时每秒最多约 2 次
	priorityGate   *passwordGate                     // 登录成功过的设备与回环直连的单独名额
	loginHold      time.Duration                     // 放慢期间每次校验至少占用名额多久（测试缩短）
	reauthGate     *passwordGate                     // 已登录后二次确认的并发上限，与登录分开，登录被刷时不受影响
	checkPassword  func(hash, password []byte) error // bcrypt 校验（测试可替换）
	loginAudit     loginAudit
	releaseMu      sync.Mutex
	trustedProxies []netip.Prefix
	ai             *ai.Runtime
	aiTestGate     aiTestGate
	aiChats        atomic.Int32 // P10-C1 同时进行的副驾对话数
	configSaveMu   sync.Mutex   // 串行化整份配置与 AI 配置的读-改-写
	aiToolsOnce    sync.Once
	aiTools        *tools.Registry
	aiScreens      aiScreenPages // query_screener 翻页沿用的名单
	// v7 跟进：副驾页面事实的内存缓存（插件慢时顶到 3 秒上限就读上一次的结果）与美股大盘工具的短缓存。
	aiFacts      aiFactsCache
	aiUSOverview aiOverviewCache
	aiInsight    aiInsightState // v4 P2 AI 解读生成器（懒加载）
	pmStats      pmStatsCache   // v4 P16 /api/pm 统计缓存
	startedAt    time.Time
	allowedHosts map[string]bool

	pmSim            *pmtrade.Sim // 预测市场模拟盘；未配置预测市场时为 nil
	stockSource      string       // 个股数据源名称，仅用于展示
	compact          compactJob   // 最近一次“整理空间”
	screenerCache    screenerCache
	screenerHistory  screenerHistory
	warmupScan       atomic.Pointer[store.BackgroundScan] // 正在进行的后台预算（warmup.go）
	boardIndex       boardIndex
	marketBreadth    marketBreadthCache
	radarState       radarState
	liveQuotes       *job.LiveQuoteHub
	us               *job.USMarket
	usIntraday       usIntradayCache
	usSearchMu       sync.Mutex
	usSearchCache    map[string]usSearchEntry
	usSplitChecked   map[string]time.Time // 除权当天向插件确认拆股的时间（代码|美东日期），同一天 10 分钟最多一次
	funding          fundingMonitor
	listedGroup      singleflight.Group
	cryptoFetchGroup singleflight.Group // RP1：首屏补拉按 venue/market/symbol/interval 去重，后台完成不阻塞响应
	priceAlerts      *job.AlertEngine
	indexWarmup      *job.IndexWarmup
	intraday         *tdxIntradayPool
	mday             *minuteDayDeps // 日 K 双击弹出的历史某日分时（minute_day.go）
	usExHosts        usExHostOrder  // 美股历史分时：最近取到过数据的扩展行情主站排前面（minute_day_us.go）
	usExFetch        usExFetch      // 测试替换美股扩展行情历史分时；nil 时用 fetchUSExHistory
	usExConn         usExConn       // 美股历史分时：上次取到数据的主站连接短时复用
	// consistency 是数据健康“数值一致性”的后台检查结果；intradayProbe 联网核对分时根数（只在正式运行时设置，测试可替换）。
	consistency          consistencyState
	intradayProbe        func(ctx context.Context, now time.Time) []intradayCount
	quoteEngine          *quote.Engine                                                       // V9b 行情引擎（可为 nil）
	indexNames           func(ctx context.Context, keys []string) (map[string]string, error) // 内置名单之外的指数名称（sh000922 → 中证红利）
	tdxMonitor           *job.TDXMonitor
	datasets             *job.DatasetSync
	names                *job.NameKeeper
	indexHistoryMu       sync.Mutex
	temperatureLabMu     sync.Mutex // 温度计实验室同一时间只跑一个任务（按实例隔离，测试互不干扰）
	indexRetryAt         map[string]time.Time
	modelHealthCache     modelHealthCache
	dataHealth           dataHealthCache    // V4 数据健康中心结果缓存（60 秒）
	dataHealthGroup      singleflight.Group // V4 同一时刻只算一份数据健康
	dataHealthPendingMu  sync.Mutex
	dataHealthPending    map[string]time.Time // V4 等首次初始化让出任务槽的修复（数据域 → 排队时间）
	trackBacktest        trackBacktestCache
	overviewCache        overviewCache      // v4 P18：/api/overview 按数据版本缓存
	jobsStream           jobsStreamState    // v4 P18：jobs 推送主题的后台循环
	briefPosCache        briefPositionCache // v4 P18：今日一句话的仓位段按数据版本缓存
	apiWrites            atomic.Uint64      // v4 P18：非 GET 的 API 请求次数（按数据版本缓存的接口据此失效）
	sessionCheckInterval time.Duration
	streamSlots          streamLimiter // P9-B1：并发 SSE 连接数保护（单会话 / 全局）
	pmProposalCache      pmProposalCache
	now                  func() time.Time
	autoBrief            autoBriefState
	mcp                  mcpRemote // WP-13 远程只读 MCP（/api/mcp）的限流与信号量
	home                 homeState // V8 首页“今日”：全市场扫描、指数报价、我的今天的缓存与推送
	homeIdx              homeIndexState
	newsCountsCache      newsCountsCache // v4 P1：news/counts 10 秒结果缓存（入库、已读时失效）
	streamConns          sync.Map        // v4 P1：可在连接内改订阅的多路复用 SSE（连接 id → *streamConn）
}

var requestSequence atomic.Uint64

func New(opt Options, st *store.Store, hub *ds.Hub, runner *job.Runner) *Server {
	pusher := opt.Pusher
	if pusher == nil {
		c := &http.Client{Timeout: 30 * time.Second}
		pusher = job.NewPusher(st, notify.Env{HTTP: c, Proxy: c}, market.CN)
	}
	srv := &Server{opt: opt, stockSource: opt.StockSource, store: st, hub: hub, runner: runner, pusher: pusher, limiter: newLoginLimiter(), checkPassword: bcrypt.CompareHashAndPassword, startedAt: time.Now(), now: time.Now, sessionCheckInterval: 60 * time.Second}
	srv.loginHold = loginSlowCheckHold
	srv.loginGate = newPasswordGate(func() (int, time.Duration) {
		if srv.limiter.Slow(srv.now()) {
			return 1, srv.loginHold
		}
		return loginSlots(), 0
	})
	srv.priorityGate = newPasswordGate(steadyPace(1))
	srv.reauthGate = newPasswordGate(steadyPace(1))
	pusher.SetTrackLine(srv.pushTrackLine) // v6-W3：信号推送末尾附一行回测与上线表现（方案 0.5 C1）
	srv.pmProposalCache.query = st.PMProposals
	srv.trustedProxies = opt.TrustedProxies
	if len(srv.trustedProxies) == 0 {
		srv.trustedProxies, _ = ParseTrustedProxies(DefaultTrustedProxies)
	}
	srv.ai = opt.AI
	if srv.ai == nil {
		srv.ai = ai.NewRuntime()
		if opt.Config != nil {
			srv.ai.Apply(opt.Config.AI, opt.Config.HTTPProxy)
		}
	}
	srv.ai.SetUsage(st) // P10-B2 每日对话配额持久化到 ai_usage_daily
	srv.allowedHosts = allowedHosts(opt.Config)
	srv.intraday = newTDXIntradayPool()
	srv.mday = newMinuteDayDeps(tdxMinuteDaySource{pool: srv.intraday})
	srv.tdxMonitor = opt.TDXMonitor
	if srv.tdxMonitor != nil { // V6：自选与持仓的盘中异动留档为信号
		srv.tdxMonitor.SetUnusualHook(job.NewUnusualSignalRecorder(st, srv.mineStockCodes).Record)
	}
	srv.names = opt.Names
	srv.datasets = opt.Datasets
	if srv.datasets != nil {
		srv.datasets.SetOnSync(srv.home.myday.invalidate)
	}
	srv.home.market = job.NewHomeMarket(st)
	srv.liveQuotes = job.NewLiveQuoteHub(opt.Crypto, func(ctx context.Context, kind, code string) (any, error) {
		return srv.loadSecurityQuote(ctx, kind, code)
	}, func() bool { return isCNTradingSession(srv.now()) })
	srv.liveQuotes.SetStockBatch(func(ctx context.Context, requests []job.StockQuoteRequest) (map[string]any, error) {
		return srv.loadSecurityQuotes(ctx, requests)
	})
	srv.us = opt.US
	if srv.us == nil {
		srv.us = job.NewUSMarket(st, ds.Env{Now: time.Now})
	}
	srv.liveQuotes.SetUSMarket(srv.us)
	srv.usIntraday.items = map[string]usIntradayEntry{}
	if opt.Quote != nil {
		srv.quoteEngine = opt.Quote
		srv.indexNames = job.FetchIndexNames
		opt.Quote.SetNames(srv.quoteNames)
		srv.liveQuotes.SetQuoteEngine(opt.Quote)
	}
	if opt.News != nil {
		newsHub := opt.News
		newsHub.SetPublisher(func(item ds.NewsItem) {
			srv.newsCountsCache.invalidate() // v4 P1：新增或升级的资讯会改变计数
			srv.liveQuotes.PublishNewsEvent(srv.newsEvent(newsHub, item))
		})
	}
	if opt.Config != nil { // 主机名与监听地址改了要重启才生效（含 MT_ALLOWED_HOSTS 等启动参数），用启动时的有效值
		accessURL := opt.Config.AccessURL()
		pusher.SetAccessURL(func() string { return accessURL })
	}
	if opt.Events != nil {
		opt.Events.BindReminders(pusher, func(d job.CalendarDigest) {
			srv.liveQuotes.Publish("alerts", job.LiveEvent{Type: "calendar_reminder", Data: d})
		})
	}
	pusher.SetOnFailure(func() { srv.liveQuotes.Publish("alerts", job.LiveEvent{Type: "notify_failed", Data: map[string]any{}}) })
	srv.priceAlerts = job.NewAlertEngine(st, srv.liveQuotes, pusher, func() time.Time { return srv.now() })
	if opt.Crypto != nil {
		srv.priceAlerts.SetPerpConfig(opt.Crypto.PerpConfig)
	}
	if runner != nil {
		srv.indexWarmup = job.NewIndexWarmup(runner, srv.warmRadar)
		runner.OnStocksUpdated(srv.invalidateScreenerCache)
		runner.OnStocksUpdated(func() { srv.goBackground(srv.refreshAutoStrategyStats) })
		runner.OnStocksUpdated(srv.invalidateMarketBreadth)
		runner.OnStocksUpdated(srv.home.prevAmt.invalidate)
		runner.OnValuationUpdated(srv.home.market.CapsUpdated)
		job.RegisterFactorRankSync(runner, st)
		runner.OnDailySync(srv.priceAlerts.QueueDaily)
		runner.OnDailySync(srv.indexWarmup.QueueDaily)
		runner.OnDailySync(srv.home.myday.invalidateBase)
		runner.OnFastSync(srv.indexWarmup.QueueRadar)
		runner.OnTotalReturnUpdated(srv.totalReturnUpdated)
	}
	srv.pmSim = opt.PMSim
	srv.initHome()
	if opt.Static != nil {
		srv.intradayProbe = srv.probeIntradayCounts
	}
	if opt.Static != nil {
		// v5 F2（复评 P2-8）：先算一次数据健康放进缓存。部署后第一次打开页面时，bootstrap 的“数据健康”一项直接给缓存，
		// 不再因为现算超过每项 600ms 的限时而让外壳回落单独请求（复评在部署 3 分钟后测到外壳 5–13 个）。
		if runner != nil {
			srv.goBackground(srv.refreshAutoStrategyStats)
			srv.goBackground(func(ctx context.Context) { srv.cachedDataHealth(ctx) })
		}
	}
	return srv
}

// goBackground 在 Runner 生命周期内启动与请求无关的后台工作：关停时取消 ctx，并在关库前等待其退出。
// 已开始关停时不启动并返回 false。没有 Runner（部分测试）时退化为普通 goroutine。
func (s *Server) goBackground(fn func(ctx context.Context)) bool {
	if s.runner == nil {
		go fn(context.Background())
		return true
	}
	return s.runner.Go(fn)
}

// doBackground 在当前 goroutine 同步执行会写库的后台工作，并登记到 Runner 生命周期（关停时取消并等待）。
func (s *Server) doBackground(fn func(ctx context.Context)) bool {
	if s.runner == nil {
		fn(context.Background())
		return true
	}
	return s.runner.Do(fn)
}

func (s *Server) RunPriceAlerts(ctx context.Context) { s.priceAlerts.Run(ctx) }

func (s *Server) RunIndexWarmup(ctx context.Context) {
	if s.indexWarmup != nil {
		s.indexWarmup.Run(ctx)
	}
}

func (s *Server) ConfigureLiveCrypto(sources []string, proxy string) {
	if s.opt.Modules.Crypto(context.Background()) {
		s.liveQuotes.ConfigureCrypto(sources, s.opt.Crypto.Symbols(), proxy, s.opt.Crypto.PerpConfig(), s.opt.Crypto.Primary())
	} else { // 加密模块没有打开：不连交易所
		s.liveQuotes.ConfigureCrypto(nil, nil, proxy, config.CryptoPerp{}, s.opt.Crypto.Primary())
	}
	s.funding.configure(sources, proxy)
}

// Close 停止行情推流并回收盘中行情连接，并补写还没落库的登录失败汇总。
func (s *Server) Close() {
	s.closeLoginAudit()
	if s.quoteEngine != nil {
		s.quoteEngine.Close()
	}
	s.liveQuotes.Close()
	s.funding.configure(nil, "")
	s.intraday.close()
	if s.tdxMonitor != nil {
		s.tdxMonitor.Close()
	}
}

func (s *Server) getHub() *ds.Hub {
	return s.hub
}

// UpdateRuntimeState 在运行时热重载后同步 Server 内的展示元数据。
func (s *Server) UpdateRuntimeState(stockSource string, cryptoSources []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stockSource = stockSource
	s.opt.CryptoSources = cryptoSources
}

func (s *Server) Handler() http.Handler {
	api := http.NewServeMux()
	s.registerAuthRoutes(api)
	s.registerResearchRoutes(api)
	s.registerBacktestRoutes(api)
	s.registerMarketRoutes(api)
	s.registerPortfolioRoutes(api)
	s.registerPluginRoutes(api)
	s.registerStorageRoutes(api)
	s.registerCryptoRoutes(api)
	s.registerNewsRoutes(api)
	s.registerTDXRoutes(api)
	s.registerDatasetRoutes(api) // T2 专题数据集（涨停池、异动原因）
	s.registerAdminRoutes(api)
	s.registerMCPRoutes(api)
	api.HandleFunc("GET /api/auth/me", s.auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}))
	api.Handle("/api/", s.auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "not found")
	})))
	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", s.healthz)
	root.Handle("/api/", s.guard(gzipAPI(s.countAPIWrites(api))))
	if s.opt.Static != nil {
		spa := spaHandler(s.opt.Static)
		root.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
			spa.ServeHTTP(w, r)
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := requestHost(r.Host)
		if !hostAllowed(host, s.allowedHosts) {
			writeErr(w, http.StatusForbidden, "host "+host+" not allowed; configure allowed_hosts, MT_ALLOWED_HOSTS, or -allowed-hosts")
			return
		}
		root.ServeHTTP(w, r)
	})
}

func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
			writeErr(w, http.StatusForbidden, "origin mismatch")
			return
		}
		limit := int64(1 << 20)
		if r.Method == http.MethodPost && r.URL.Path == "/api/workspace/import" {
			limit = workspaceRequestLimit
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		next.ServeHTTP(w, r)
	})
}

func (s *Server) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err == nil {
			ok, err := s.store.ValidSession(r.Context(), c.Value, s.now())
			if err != nil {
				writeInternal(w, http.StatusInternalServerError, err)
				return
			}
			if ok {
				h(w, r)
				return
			}
		}
		writeErr(w, http.StatusUnauthorized, "未登录")
	}
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	// 排队与校验不能拿着 authMu：登录被刷时会排十几秒，改口令要等它，其他登录又要等改口令。
	hash, ok := s.checkAdminPassword(w, r, req.Password, loginText)
	if !ok {
		return
	}
	s.authMu.RLock()
	defer s.authMu.RUnlock()
	if cur, err := s.passwordHash(r.Context()); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	} else if cur != hash { // 校验期间口令被改过：旧口令不能再换到新会话
		writeErr(w, http.StatusUnauthorized, "口令刚刚修改过，请用新口令登录")
		return
	}
	token := newToken()
	if err := s.store.CreateSession(r.Context(), token, s.now(), sessionTTL); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.setSessionCookie(w, r, token)
	s.rememberDevice(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// logoutAll 退出所有设备：撤销全部会话（含当前这个），并作废全部设备标识。
func (s *Server) logoutAll(w http.ResponseWriter, r *http.Request) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if err := s.store.DeleteAllSessions(r.Context()); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r.Context(), "auth.logout_all", "admin", nil)
	s.clearSessionCookie(w, r)
	http.SetCookie(w, deviceCookieValue("", -1))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: s.requestIsHTTPS(r), SameSite: http.SameSiteLaxMode})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		_ = s.store.DeleteSession(r.Context(), c.Value)
	}
	s.clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type sourceOption struct {
	Name  string `json:"name"`
	Label string `json:"label"`
}

type metricView struct {
	ds.Metric
	Route             []string         `json:"route"`
	RouteLabels       []string         `json:"routeLabels"`
	AvailableSources  []sourceOption   `json:"availableSources"`
	Coverage          []store.Coverage `json:"coverage"`
	First             string           `json:"first"`
	Last              string           `json:"last"`
	Days              int              `json:"days"`
	Sources           []metricSource   `json:"sources"`
	BehindTradingDays int              `json:"behindTradingDays"`
}

type metricSource struct {
	Source   string `json:"source"`
	Label    string `json:"label"`
	First    string `json:"first"`
	Last     string `json:"last"`
	Days     int    `json:"days"`
	Priority int    `json:"priority,omitempty"`
}

func pluginDisplayLabel(kind plugin.Kind, name string) string {
	if name == "derived" || name == "ma200" {
		return "本地自动计算"
	}
	if mf, ok := plugin.Get(kind, name); ok && mf.Label != "" {
		return mf.Label
	}
	fallback := map[string]string{
		"csindex":        "中证指数",
		"eastmoney":      "东方财富",
		"eastmoney-fund": "天天基金",
		"tdx":            "通达信行情",
		"tencent":        "腾讯财经",
		"stockdb":        "StockDB",
		"binance":        "币安 Binance",
		"okx":            "欧易 OKX",
		"polymarket":     "Polymarket",
	}
	if l, ok := fallback[name]; ok {
		return l
	}
	return name
}

func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	cov, err := s.store.Coverage(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	byMetric := map[ds.MetricID][]store.Coverage{}
	for _, c := range cov {
		byMetric[c.Metric] = append(byMetric[c.Metric], c)
	}
	now := s.now()
	latestFinal := ds.LatestFinalDate(now)

	out := []metricView{}
	for _, m := range ds.Metrics() {
		route := s.hub.Route(m.ID)
		if route == nil {
			route = []string{}
		}
		labels := make([]string, 0, len(route))
		for _, name := range route {
			labels = append(labels, pluginDisplayLabel(plugin.KindMetric, name))
		}
		availNames := s.hub.AvailableProviders(m.ID)
		avail := make([]sourceOption, 0, len(availNames))
		for _, name := range availNames {
			avail = append(avail, sourceOption{Name: name, Label: pluginDisplayLabel(plugin.KindMetric, name)})
		}

		mcov := byMetric[m.ID]
		points, _, err := job.LoadMetricRange(r.Context(), s.store, m.ID, route, mcov, "", "")
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		priority := make(map[string]int)
		for i, source := range job.MetricSourceOrder(m.ID, route, mcov, "", "") {
			priority[source] = i + 1
		}
		sources := make([]metricSource, 0, len(mcov))
		for _, c := range mcov {
			sources = append(sources, metricSource{Source: c.Source, Label: pluginDisplayLabel(plugin.KindMetric, c.Source), First: c.First, Last: c.Last, Days: c.Count, Priority: priority[c.Source]})
		}
		slices.SortStableFunc(sources, func(a, b metricSource) int {
			if a.Priority == 0 || b.Priority == 0 {
				return b.Priority - a.Priority
			}
			return a.Priority - b.Priority
		})
		first, bestLast := "", ""
		if len(points) > 0 {
			first, bestLast = points[0].Date, points[len(points)-1].Date
		}
		behind := 0
		if bestLast != "" && bestLast < latestFinal {
			// 计算交易日滞后（跳过周末，减去指标自身披露延迟 LagDays）
			if t1, e1 := time.Parse("2006-01-02", bestLast); e1 == nil {
				if t2, e2 := time.Parse("2006-01-02", latestFinal); e2 == nil {
					weekdays := 0
					for d := t1.AddDate(0, 0, 1); !d.After(t2); d = d.AddDate(0, 0, 1) {
						if wd := d.Weekday(); wd != time.Saturday && wd != time.Sunday {
							weekdays++
						}
					}
					behind = max(0, weekdays-m.LagDays)
				}
			}
		}

		out = append(out, metricView{
			Metric:            m,
			Route:             route,
			RouteLabels:       labels,
			AvailableSources:  avail,
			Coverage:          mcov,
			First:             first,
			Last:              bestLast,
			Days:              len(points),
			Sources:           sources,
			BehindTradingDays: behind,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// saveMetricRoute 在数据同步页直接可视化切换某个指标的数据来源优先级，保存并热重载。
func (s *Server) saveMetricRoute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Metric  string   `json:"metric"`
		Sources []string `json:"sources"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	m, ok := ds.Lookup(ds.MetricID(req.Metric))
	if !ok || m.Deprecated {
		writeErr(w, http.StatusBadRequest, "未知指标")
		return
	}
	if m.Derived {
		writeErr(w, http.StatusBadRequest, "该指标由本地日线自动派生计算，无需手工指定外部来源")
		return
	}
	s.configSaveMu.Lock()
	defer s.configSaveMu.Unlock()
	cfg, err := s.currentConfig(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if cfg.Sources.Routes == nil {
		cfg.Sources.Routes = map[string][]string{}
	}
	var cleaned []string
	seen := map[string]bool{}
	for _, src := range req.Sources {
		src = strings.TrimSpace(src)
		if src != "" && !seen[src] {
			seen[src] = true
			cleaned = append(cleaned, src)
		}
	}
	if len(cleaned) == 0 {
		delete(cfg.Sources.Routes, req.Metric) // 空数组恢复自动默认路由
	} else {
		cfg.Sources.Routes[req.Metric] = cleaned
	}
	if err := s.store.SaveAppConfig(r.Context(), cfg, "db", s.now()); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if s.opt.OnReload != nil {
		_ = s.reloadRuntime(r.Context(), "metric.route") // 失败已记录日志
	} else {
		_ = s.hub.Reload(ds.Env{HTTP: &http.Client{Timeout: 60 * time.Second}, Now: s.now}, cfg.Sources.Enabled, cfg.Sources.Routes, cfg.Sources.Options)
	}
	s.audit(r.Context(), "metric.route", req.Metric, map[string]any{"sources": cleaned})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "route": s.hub.Route(m.ID)})
}

func (s *Server) series(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := ds.MetricID(q.Get("metric"))
	if _, ok := ds.Lookup(id); !ok {
		writeErr(w, http.StatusBadRequest, "unknown metric")
		return
	}
	source := q.Get("source")
	if source == "" {
		cov, err := s.store.Coverage(r.Context())
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		have := map[string]bool{}
		for _, c := range cov {
			if c.Metric == id {
				have[c.Source] = true
			}
		}
		for _, name := range s.hub.Route(id) {
			if have[name] {
				source = name
				break
			}
		}
	}
	pts := []ds.Point{}
	if source != "" {
		var err error
		if pts, err = s.store.Series(r.Context(), id, source, q.Get("from"), q.Get("to")); err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"metric": id, "source": source, "sourceLabel": pluginDisplayLabel(plugin.KindMetric, source), "points": pts})
}

func (s *Server) startSync(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Full     bool `json:"full"`
		CoreOnly bool `json:"coreOnly"`
		Fast     bool `json:"fast"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	var (
		st  *job.Status
		err error
	)
	if req.Fast {
		st, err = s.runner.StartSyncFast()
	} else if req.CoreOnly {
		st, err = s.runner.StartSyncCore(req.Full)
	} else {
		st, err = s.runner.StartSync(req.Full)
	}
	if errors.Is(err, job.ErrBusy) {
		writeInternal(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusAccepted, st)
}

func (s *Server) startBreadth(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Full bool `json:"full"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	var st *job.Status
	var err error
	if req.Full {
		st, err = s.runner.StartBreadth(true)
	} else {
		st, err = s.runner.StartSyncStocks()
	}
	switch {
	case errors.Is(err, job.ErrBusy):
		writeInternal(w, http.StatusConflict, err)
	case errors.Is(err, job.ErrNoStockSource):
		writeInternal(w, http.StatusBadRequest, err)
	case err != nil:
		writeInternal(w, http.StatusInternalServerError, err)
	default:
		writeJSON(w, http.StatusAccepted, st)
	}
}

func (s *Server) stockStats(w http.ResponseWriter, r *http.Request) {
	st, err := s.store.StockStats(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.mu.RLock()
	srcLabel := s.stockSource
	s.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{"stats": st, "source": srcLabel})
}

func (s *Server) currentJob(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.runner.Current())
}

func (s *Server) cancelJob(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID int64 `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ID <= 0 {
		writeErr(w, http.StatusBadRequest, "请提供正在运行的任务 ID")
		return
	}
	if err := s.runner.Cancel(req.ID); err != nil {
		writeInternal(w, http.StatusConflict, err)
		return
	}
	s.audit(r.Context(), "job.cancel", strconv.FormatInt(req.ID, 10), nil)
	writeJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
}

func (s *Server) recentJobs(w http.ResponseWriter, r *http.Request) {
	jobs, err := s.store.RecentJobs(r.Context(), 20)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if jobs == nil {
		jobs = []store.JobRun{}
	}
	writeJSON(w, http.StatusOK, jobs)
}

func spaHandler(static fs.FS) http.Handler {
	files := http.FileServerFS(static)
	gz := newStaticGzip(static)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" {
			if fi, err := fs.Stat(static, p); err == nil && !fi.IsDir() {
				if strings.HasPrefix(p, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				if (r.Method == http.MethodGet || r.Method == http.MethodHead) && gz.serve(w, r, p) {
					return
				}
				files.ServeHTTP(w, r)
				return
			}
			// v4 P1：缺失的分块返回 404，不再回落为 index.html。部署后新二进制里没有旧分块，
			// 旧页面按需加载旧分块时拿到 404，前端据此整页刷新一次换到新版本（见 web/index.html 的 boot 脚本）；
			// 若回落为 HTML，浏览器会把它当模块解析失败，页面白屏且无法判断原因。
			if strings.HasPrefix(p, "assets/") {
				w.Header().Set("Cache-Control", "no-store")
				http.NotFound(w, r)
				return
			}
		}
		serveIndex(w, r, static, gz)
	})
}

// index.html 的缓存头（v4 P1）：
//   - 浏览器每次都带 ETag 再校验，未变时 304（几百字节），不再每次整页回源；
//   - Cloudflare 边缘可在 60 秒内先回缓存的首页、后台再校验（需在 Cloudflare 为首页开启缓存规则，见 docs/deploy.md）。
//
// 部署切换期间边缘可能短暂回旧 HTML：旧 HTML 引用的分块已不在新二进制里，会得到上面的 404，
// 前端 boot 脚本捕获分块加载失败后带 ?r= 参数整页刷新一次（换一个边缘缓存键）拿到新 HTML，不会白屏。
const (
	spaIndexCacheControl = "public, max-age=0, must-revalidate"
	spaIndexEdgeControl  = "public, max-age=0, stale-while-revalidate=60"
)

// serveIndex 返回 index.html：带弱 ETag（内容哈希）支持 304，可压缩时 gzip。
func serveIndex(w http.ResponseWriter, r *http.Request, static fs.FS, gz *staticGzip) {
	index, err := fs.ReadFile(static, "index.html")
	if err != nil {
		http.Error(w, "前端尚未构建：请在 web/ 目录执行 pnpm build 后重新编译", http.StatusNotFound)
		return
	}
	sum := sha256.Sum256(index)
	etag := `W/"` + hex.EncodeToString(sum[:12]) + `"`
	h := w.Header()
	h.Set("Cache-Control", spaIndexCacheControl)
	h.Set("Cloudflare-CDN-Cache-Control", spaIndexEdgeControl)
	h.Set("ETag", etag)
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && gz.serve(w, r, "index.html") {
		return
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(index)
}

// etagMatches 按弱比较判断 If-None-Match 是否命中（支持逗号分隔的多个值与 *）。
func etagMatches(header, etag string) bool {
	want := strings.TrimPrefix(etag, "W/")
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part != "" && (part == "*" || strings.TrimPrefix(part, "W/") == want) {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(normalizeListJSON(v)); err != nil {
		log.Printf("web: encode: %v", err)
	}
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"code": code, "error": msg})
}

func writeInternal(w http.ResponseWriter, code int, err error) {
	msg := "internal server error"
	if store.IsDiskFull(err) {
		code, msg = http.StatusInsufficientStorage, "磁盘空间不足，请释放空间后再试"
	} else if code < http.StatusInternalServerError {
		writeErr(w, code, err.Error())
		return
	}
	requestID := strconv.FormatUint(requestSequence.Add(1), 16)
	log.Printf("web: request %s failed: %v", requestID, err)
	w.Header().Set("X-Request-ID", requestID)
	writeJSON(w, code, map[string]any{"code": code, "error": msg, "requestId": requestID})
}
