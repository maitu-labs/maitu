package job

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

// 首次初始化（V3）：mt serve 启动时发现核心历史为空或不全，就自动分九个阶段补齐数据，不需要用户点任何按钮。
// 每个阶段是一个独立的后台任务（kind=init-<阶段>），完成即解锁对应功能；状态落在 settings，重启后接着做。
//
//	1 core      核心指标完整历史（不套极速同步的 4.5 秒预算）→ 温度、估值、仓位建议
//	2 names     证券清单与名称                             → 名称、搜索
//	3 watchlist 自选、持仓与核心 ETF 日线                   → 看盘、我的今天
//	4 indices   境内宽基与海外指数日线                       → 指数走势、风格罗盘、全球市场
//	5 stocks    全市场日线第一遍：每只股票只取最近一年多（分片执行、可暂停、可续传、限并发）→ 选股、看盘
//	6 valuation 个股估值（股本 × 本地日线、按公告日对齐的财报，分片执行、可暂停）→ 选股市值与 PE/PB、价值因子
//	7 history   全市场日线第二遍：把股票更早的历史补全、取场内基金（同样分片），补完后把估值从头重算一遍
//	                                                                   → 回测、因子、市场广度、多年分位
//	7 fundamentals 东财财报与现金分红（重点股票最近几期；全市场财报历史已在第 6 阶段由通达信写入）
//	8 derived   广度、温度重算与因子快照                     → 温度第四维、选股方案
const (
	SettingInitState = "init.state"

	InitIdle    = "idle"    // 从未需要或从未开始
	InitRunning = "running" // 正在按阶段推进
	InitPaused  = "paused"  // 用户暂停（或取消了某个阶段的任务）
	InitDone    = "done"    // 全部阶段结束（个别阶段可能失败，见各阶段状态）

	PhasePending = "pending"
	PhaseRunning = "running"
	PhaseDone    = "done"
	PhasePartial = "partial" // 部分完成，会按退避重试
	PhaseFailed  = "failed"  // 重试次数用完
	PhaseSkipped = "skipped" // 不适用（例如未配置个股数据源）

	initTick          = 5 * time.Second
	initStockSlice    = 5 * time.Minute  // 全市场回填每片最长运行时间；片与片之间让出任务槽，其他任务和每日同步可以插队
	initStockRest     = 15 * time.Second // 两片之间的间隔
	initStockMaxConc  = 4                // 全市场回填的并发上限（不超过配置的并发；实测瓶颈是通达信往返延迟，不是 CPU/内存）
	initStockMinSlice = 30 * time.Second // 为了给更早的阶段或每日同步让路而缩短分片时，至少跑这么久
	initSyncMargin    = time.Minute      // 每日同步开始前这么久就不再起新的分片，留给收尾写库
	initMaxAttempts   = 5
	initIndexTimeout  = 2 * time.Minute // 指数日线每一组（境内、海外）的总时限
	initNamesMin      = 1000            // 名称少于这么多条视为名称还没取到
)

// initRetryDelay：失败或部分完成后的重试间隔（第 n 次失败后等待）。
var initRetryDelay = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour}

// InitPhase 是一个初始化阶段的状态。
type InitPhase struct {
	Key        string `json:"key"`
	Label      string `json:"label"`
	Unlocks    string `json:"unlocks"`
	Estimate   string `json:"estimate"`
	State      string `json:"state"`
	Detail     string `json:"detail,omitempty"`
	Attempts   int    `json:"attempts,omitempty"`
	Done       int    `json:"done,omitempty"`  // 全市场日线：已有日线的证券数
	Total      int    `json:"total,omitempty"` // 全市场日线：清单内证券数
	StartedAt  string `json:"startedAt,omitempty"`
	FinishedAt string `json:"finishedAt,omitempty"`
	RetryAt    string `json:"retryAt,omitempty"`
}

// InitStatus 是首次初始化的整体状态（GET /api/init）。
type InitStatus struct {
	State      string      `json:"state"`
	Reason     string      `json:"reason,omitempty"`
	StartedAt  string      `json:"startedAt,omitempty"`
	FinishedAt string      `json:"finishedAt,omitempty"`
	Phases     []InitPhase `json:"phases"`
	Current    string      `json:"current,omitempty"` // 正在执行的阶段
	Waiting    string      `json:"waiting,omitempty"` // 为什么暂时没有推进（例如其他任务占用）
	EtaSec     int64       `json:"etaSec,omitempty"`  // 全市场日线剩余时间估算
	Needed     bool        `json:"needed"`            // 核心历史不全（空闲时用来提示“需要初始化”）
	// LongHistoryPending：长历史还没就绪（见 store 的 stocks.long_history_pending）。页面据此写“历史还在补”，
	// 不从各阶段的状态去猜；剩余时间仍看 EtaSec（第二遍正在做时才有）。
	LongHistoryPending bool `json:"longHistoryPending,omitempty"`
}

var initPhaseDefs = []InitPhase{
	{Key: "core", Label: "核心指标", Unlocks: "温度、估值、仓位建议", Estimate: "1–4 分钟"},
	{Key: "names", Label: "证券清单与名称", Unlocks: "证券名称、搜索", Estimate: "约 1 分钟"},
	{Key: "watchlist", Label: "自选、持仓与核心 ETF", Unlocks: "看盘、首页“我的”", Estimate: "1–2 分钟"},
	{Key: "indices", Label: "指数日线", Unlocks: "指数走势、风格罗盘、全球市场", Estimate: "约 1 分钟"},
	{Key: "stocks", Label: "全市场股票日线（最近一年多）", Unlocks: "选股、看盘", Estimate: "约 15–30 分钟，看网络快慢（后台进行）"},
	{Key: "valuation", Label: "个股估值", Unlocks: "选股市值与 PE/PB、价值因子", Estimate: "几分钟到十几分钟（后台进行）"},
	{Key: "history", Label: "更早的历史日线与场内基金", Unlocks: "回测、因子、市场广度、多年估值分位、场内基金", Estimate: "1.5–2.5 小时，看网络快慢（后台进行）"},
	{Key: "fundamentals", Label: "财报与分红（东财）", Unlocks: "重点股票最近几期财报、确认的现金分红", Estimate: "约 10–30 分钟（后台进行）"},
	{Key: "derived", Label: "广度与因子快照", Unlocks: "温度第四维、选股方案", Estimate: "几分钟"},
}

// phaseResult 是一次阶段执行的结果。more=true 表示本阶段还没做完、稍后继续（全市场分片）。
type phaseResult struct {
	state, detail string
	more          bool
	progress      bool // 本次有实际进展（全市场日线覆盖增加）：失败计数从头算，只数连续无进展的失败
	// retryAt 不为零：这次没做完是因为在等（例如数据源拒绝后的冷却），到这个时间再试，不算一次失败。
	retryAt time.Time
}

// Initializer 驱动首次初始化。所有阶段都经 Runner 的任务槽执行，与其他任务串行。
type Initializer struct {
	runner *Runner
	store  *store.Store
	now    func() time.Time
	logf   func(format string, args ...any)

	auto      bool        // 启动时发现核心历史不全就自动开始（mt serve -schedule=true）
	decided   atomic.Bool // autoStart 已做过决定（开始或不开始）；之后 idle 状态不再拦每日同步
	stockRest time.Duration

	mu       sync.Mutex
	status   InitStatus
	loaded   bool
	current  string
	waiting  string
	stockETA map[string]int64 // 最近一次估出的全市场日线剩余秒数（按阶段 stocks / history）：两片之间沿用
	valuing  string           // 最近一次的估值进度（valuationProgress）：两片之间沿用
	slice    time.Duration    // 本次全市场分片的时长上限（step 计算，runPhase 使用）
	control  int              // 每次开始、暂停、继续加 1：正在收尾的旧阶段据此知道之后又有过操作，不覆盖它
	// 财报文件后台预取（取全市场日线时顺便下，见 startFinPrefetch）：正在下时 prefetchStop 不为 nil；下齐后 prefetched 为 true。
	prefetchStop context.CancelFunc
	prefetched   bool
	wake         chan struct{}
	yield        chan struct{} // V4：数据健康中心的一键修复请求全市场分片提前结束、让出任务槽

	// boards 在后台单独同步行业分类（不占任务槽）；只在状态里多列一行进度，不参与阶段推进。nil 表示没有启用。
	boards *TDXBoardSyncer

	// beforeBegin 在选好阶段之后、占任务槽之前调用（只给测试用，模拟这时点了暂停）。
	beforeBegin func()
	// run 执行一个阶段（测试可替换）；默认调用 Runner 上的实现。
	run func(ctx context.Context, key string) phaseResult
	// scheduleDue 报告每日同步是否正等着任务槽（全市场分片在此期间让路）。
	scheduleDue func(ctx context.Context) bool
	// nextDailySync 是今天的每日同步下一次在什么时候跑（Scheduler.NextSync）；nil 表示没有启用定时任务。
	nextDailySync func(ctx context.Context) (time.Time, bool)
}

func NewInitializer(r *Runner) *Initializer {
	in := &Initializer{runner: r, store: r.store, now: r.now, logf: log.Printf, stockRest: initStockRest, wake: make(chan struct{}, 1), yield: make(chan struct{}, 1), stockETA: map[string]int64{}}
	in.run = in.runPhase
	in.scheduleDue = in.dailySyncDue
	return in
}

// YieldSlot 请正在运行的全市场日线分片提前结束（算“本片结束、稍后继续”，不算暂停），
// 让一键修复等短任务在两片之间的间隔里拿到任务槽。当前不是全市场分片时返回 false。
func (in *Initializer) YieldSlot() bool {
	cur := in.runner.Current()
	if cur == nil || cur.State != "running" || (cur.Kind != "init-stocks" && cur.Kind != "init-history" && cur.Kind != "init-valuation") {
		return false
	}
	select {
	case in.yield <- struct{}{}:
	default:
	}
	return true
}

// SetAuto 设置是否在启动时自动开始（-schedule=false 时不主动联网）。
func (in *Initializer) SetAuto(auto bool) { in.auto = auto }

// SetDailySync 接上每日同步的下一次时刻，全市场分片据此让路。要在 Run 之前调用。
func (in *Initializer) SetDailySync(next func(ctx context.Context) (time.Time, bool)) {
	in.nextDailySync = next
}

// SetBoards 让初始化清单带上行业分类的进度（nil：没有启用板块同步，不列）。
func (in *Initializer) SetBoards(b *TDXBoardSyncer) { in.boards = b }

func freshPhases() []InitPhase {
	phases := slices.Clone(initPhaseDefs)
	for i := range phases {
		phases[i].State = PhasePending
	}
	return phases
}

func (in *Initializer) ts() string { return in.now().UTC().Format(time.RFC3339) }

// load 读取持久化状态；只在第一次调用时读库。调用方持有 in.mu。
func (in *Initializer) load(ctx context.Context) {
	if in.loaded {
		return
	}
	var saved InitStatus
	ok, err := in.store.LoadJSON(ctx, SettingInitState, &saved)
	if err != nil {
		in.logf("读取初始化状态失败，按未开始处理：%v", err)
	}
	if ok && len(saved.Phases) > 0 {
		// 补齐新版本新增的阶段，保留已有进度；上次进程退出时正在执行的阶段从头再做（各阶段都是增量的）。
		byKey := map[string]InitPhase{}
		for _, phase := range saved.Phases {
			byKey[phase.Key] = phase
		}
		saved.Phases = freshPhases()
		for i, def := range saved.Phases {
			if old, ok := byKey[def.Key]; ok {
				old.Label, old.Unlocks, old.Estimate = def.Label, def.Unlocks, def.Estimate
				if old.State == PhaseRunning {
					old.State = PhasePending
				}
				saved.Phases[i] = old
			}
		}
		// 升级前的版本没有“更早的历史日线”这一阶段：那时全市场日线是一次取全的。全市场日线已经结束的，
		// 这一阶段直接记成同样的结果，不为它把已完成的初始化重新打开；还没结束的照常排在后面。
		if _, had := byKey["history"]; !had {
			if stocks, ok := byKey["stocks"]; ok && (stocks.State == PhaseDone || stocks.State == PhaseSkipped || stocks.State == PhaseFailed) {
				for i := range saved.Phases {
					if saved.Phases[i].Key == "history" {
						saved.Phases[i].State, saved.Phases[i].FinishedAt = stocks.State, stocks.FinishedAt
						saved.Phases[i].Detail = "升级前的版本已经把全市场日线一次取全"
					}
				}
			}
		}
		in.status = saved
		in.upgradeDone()
	} else {
		in.status = InitStatus{State: InitIdle, Phases: freshPhases()}
	}
	in.loaded = true
}

// save 持久化当前状态。调用方持有 in.mu。
func (in *Initializer) save(ctx context.Context) {
	if err := in.store.SaveJSON(context.WithoutCancel(ctx), SettingInitState, in.status); err != nil {
		in.logf("保存初始化状态失败：%v", err)
	}
}

func (in *Initializer) signal() {
	select {
	case in.wake <- struct{}{}:
	default:
	}
}

// InitInProgress 表示首次初始化正在进行或被暂停（按持久化状态判断，调度器据此把全市场回填交给初始化）。
func InitInProgress(ctx context.Context, st *store.Store) bool {
	var saved InitStatus
	ok, err := st.LoadJSON(ctx, SettingInitState, &saved)
	return err == nil && ok && (saved.State == InitRunning || saved.State == InitPaused)
}

// Needed 表示核心历史是否不全（需要初始化核心指标）。
func (in *Initializer) Needed(ctx context.Context) bool {
	r := in.runner
	inputs, err := CheckCoreInputs(ctx, in.store, r.runtime(ctx).hub, r.mkt, in.now(), r.runtime(ctx).hasStocks())
	return err == nil && !CoreHistoryReady(inputs)
}

// Filling 报告首次初始化正在进行、并且 key 这一阶段还没做完。只看内存里的状态，不像 Status 那样查库，可以每次请求都问。
func (in *Initializer) Filling(ctx context.Context, key string) bool {
	return in.unfinished(ctx, key, InitRunning)
}

// Unfinished 同 Filling，但暂停也算：用户点“继续”就会接着做。
func (in *Initializer) Unfinished(ctx context.Context, key string) bool {
	return in.unfinished(ctx, key, InitRunning, InitPaused)
}

func (in *Initializer) unfinished(ctx context.Context, key string, states ...string) bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.load(ctx)
	return slices.Contains(states, in.status.State) && slices.ContainsFunc(in.status.Phases, func(p InitPhase) bool {
		return p.Key == key && (p.State == PhasePending || p.State == PhaseRunning || p.State == PhasePartial)
	})
}

// CorePending 报告首次初始化的“核心指标”阶段是否还没开始做或正在做（含即将自动开始的空库）。
// 每日同步在这段时间里让路：空库上它会自动升级成完整同步，和初始化的核心阶段重复，还会占住任务槽
// 让核心阶段多等几分钟（全新部署在 17:30 后启动时，首页 5 分钟内出不了温度和仓位）。
// 核心阶段做过一轮（部分完成、失败、完成）后不再拦，每日同步照常插队。
func (in *Initializer) CorePending(ctx context.Context) bool {
	in.mu.Lock()
	in.load(ctx)
	state, auto := in.status.State, in.auto
	core := ""
	for _, phase := range in.status.Phases {
		if phase.Key == "core" {
			core = phase.State
		}
	}
	in.mu.Unlock()
	switch state {
	case InitIdle:
		// 只拦启动时与自动开始的那一瞬间竞争（空库马上就会开始初始化）；autoStart 决定不开始后，
		// 即使以后核心历史又缺了，也不能让每日同步一直等一个不会开始的初始化。
		return !in.decided.Load() && auto && in.Needed(ctx)
	case InitRunning:
		return core == PhasePending || core == PhaseRunning
	}
	return false
}

// Status 返回当前状态快照。
func (in *Initializer) Status(ctx context.Context) InitStatus {
	in.mu.Lock()
	in.load(ctx)
	st := in.status
	st.Phases = slices.Clone(in.status.Phases)
	st.Current, st.Waiting = in.current, in.waiting
	state := st.State
	in.mu.Unlock()
	if state != InitRunning {
		st.Needed = in.Needed(ctx)
	}
	if pending, _, _, err := in.store.HistoryPending(ctx); err == nil {
		st.LongHistoryPending = pending
	}
	// 正在执行的阶段带上实时进度；全市场日线额外估算剩余时间。
	for i := range st.Phases {
		if st.Phases[i].Key == "valuation" && st.Phases[i].State == PhaseRunning {
			if now := in.valuationNow(); now != "" {
				st.Phases[i].Detail = now
			}
		}
		key := st.Phases[i].Key
		if (key != "stocks" && key != "history") || (st.Phases[i].State != PhaseRunning && st.Phases[i].State != PhasePending && st.Phases[i].State != PhasePartial) {
			continue
		}
		done, total, eta := in.stockProgress(ctx, key)
		st.Phases[i].Done, st.Phases[i].Total = done, total
		// 剩余时间只给正在做的那一遍：第二遍排队时还没有速度可估。
		if key == "stocks" || phaseStateOf(st.Phases, "stocks") == PhaseDone || phaseStateOf(st.Phases, "stocks") == PhaseSkipped {
			st.EtaSec = eta
		}
	}
	if in.boards != nil {
		// 排在“全市场日线”之前：它几分钟就好，全市场日线要几十分钟到几小时。
		at := slices.IndexFunc(st.Phases, func(p InitPhase) bool { return p.Key == "stocks" })
		st.Phases = slices.Insert(st.Phases, max(at, 0), in.boards.InitPhase(ctx))
	}
	return st
}

// valuationNow 是估值阶段现在做到哪了；两片之间沿用上一片最后的进度。
func (in *Initializer) valuationNow() string {
	text := ""
	if cur := in.runner.Current(); cur != nil && cur.State == "running" && cur.Kind == "init-valuation" {
		text = valuationProgress(cur)
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if text != "" {
		in.valuing = text
	}
	return in.valuing
}

// stockProgress 是全市场日线的整体进度与剩余秒数。这一阶段的任务正在跑时直接用任务的数，
// 顶栏、数据健康、首页清单与选股页看到的是同一份；两片之间用库里的数，剩余时间沿用上一片估的。
// key 是 "stocks"（第一遍：有日线的 / 全部）或 "history"（第二遍：历史已补全的 / 有日线的）。
func (in *Initializer) stockProgress(ctx context.Context, key string) (done, total int, eta int64) {
	if in.runner != nil {
		// 只在任务正在取日线时用它的数：第二遍收尾时同一个任务还会重算估值，那时的数是估值的。
		if cur := in.runner.Current(); cur != nil && cur.State == "running" && cur.Kind == "init-"+key && cur.Phase == "stocks" && cur.planned > 0 {
			in.mu.Lock()
			defer in.mu.Unlock()
			if cur.EtaSec > 0 {
				in.stockETA[key] = cur.EtaSec
			}
			return cur.Done, cur.Total, in.stockETA[key]
		}
	}
	funds := in.runner == nil || !in.runner.runtime(ctx).skipFunds
	var err error
	if key == "history" {
		done, total, err = in.store.HistoryProgress(ctx, funds)
	} else {
		done, total, err = in.store.BarCoverage(ctx, false) // 第一遍只做股票
	}
	if err != nil {
		return 0, 0, 0
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	return done, total, in.stockETA[key]
}

func phaseStateOf(phases []InitPhase, key string) string {
	for _, p := range phases {
		if p.Key == key {
			return p.State
		}
	}
	return ""
}

// Start 开始（或重新开始）初始化：未完成的阶段重新排队，失败计数清零。
func (in *Initializer) Start(ctx context.Context, reason string) InitStatus {
	in.mu.Lock()
	in.load(ctx)
	if in.status.State != InitRunning {
		if in.status.State == InitDone || in.status.State == InitIdle {
			in.status.Phases = freshPhases()
			in.status.StartedAt, in.status.FinishedAt = in.ts(), ""
		}
		for i := range in.status.Phases {
			phase := &in.status.Phases[i]
			if phase.State != PhaseDone && phase.State != PhaseSkipped {
				phase.State, phase.Attempts, phase.RetryAt = PhasePending, 0, ""
			}
		}
		in.status.State, in.status.Reason = InitRunning, reason
		in.control++
		if in.status.StartedAt == "" {
			in.status.StartedAt = in.ts()
		}
		in.save(ctx)
		in.logf("首次初始化开始：%s", reason)
	}
	in.mu.Unlock()
	in.signal()
	return in.Status(ctx)
}

// Pause 暂停初始化；正在执行的初始化任务会被取消（已写入的数据保留，继续时从断点接着做）。
func (in *Initializer) Pause(ctx context.Context) InitStatus {
	in.mu.Lock()
	in.load(ctx)
	if in.status.State == InitRunning {
		in.status.State = InitPaused
		in.control++
		in.save(ctx)
	}
	// step 在持有 in.mu 时占任务槽：在锁里看到的就是这次暂停要取消的那个任务（没有就是没启动）。
	// 解锁之后再查的话，另一个页面这时点了继续、新阶段已经启动，迟到的取消会打到新任务上。
	var target int64
	if job := in.runner.Current(); job != nil && job.State == "running" && strings.HasPrefix(job.Kind, "init-") {
		target = job.ID
	}
	if in.prefetchStop != nil {
		in.prefetchStop() // 暂停时后台的财报预取也停
	}
	in.mu.Unlock()
	if target != 0 {
		_ = in.runner.Cancel(target) // 按任务号取消：它已经结束的话这里什么也不做
	}
	return in.Status(ctx)
}

// Resume 继续暂停的初始化。
func (in *Initializer) Resume(ctx context.Context) InitStatus {
	in.mu.Lock()
	in.load(ctx)
	resumed := in.status.State == InitPaused
	in.mu.Unlock()
	if !resumed {
		return in.Status(ctx)
	}
	return in.Start(ctx, "继续初始化")
}

// Run 是后台循环：启动时决定是否自动开始，之后按阶段推进，直到 ctx 结束。
func (in *Initializer) Run(ctx context.Context) {
	in.autoStart(ctx)
	t := time.NewTicker(initTick)
	defer t.Stop()
	for {
		delay := in.step(ctx)
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			case <-in.wake:
				timer.Stop()
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-in.wake:
		}
	}
}

// autoStart：从未初始化过、且核心历史为空或不全时自动开始（只在 auto 打开时）。返回是否开始。
func (in *Initializer) autoStart(ctx context.Context) bool {
	defer in.decided.Store(true)
	in.mu.Lock()
	in.load(ctx)
	idle := in.status.State == InitIdle
	in.mu.Unlock()
	if !idle || !in.auto || !in.Needed(ctx) {
		return false
	}
	in.Start(ctx, "检测到核心历史为空或不全，自动开始")
	return true
}

// next 选出下一个可以执行的阶段；都结束时返回 ok=false 并把整体状态置为完成。调用方持有 in.mu。
func (in *Initializer) next() (idx int, ok bool) {
	now := in.now()
	open := false
	for i, phase := range in.status.Phases {
		switch phase.State {
		case PhaseDone, PhaseSkipped, PhaseFailed:
			continue
		}
		open = true
		if (phase.Key == "valuation" || phase.Key == "history") && !in.phaseSettled("stocks") {
			continue // 估值、第二遍等第一遍结束。第二遍不等估值：估值在等重试时不该挡住它。
		}
		if (phase.Key == "derived" || phase.Key == "fundamentals") && !(in.phaseSettled("stocks") && in.phaseSettled("history")) {
			continue // 财报、广度与因子要等全市场日线两遍都结束
		}
		if phase.RetryAt != "" {
			if at, err := time.Parse(time.RFC3339, phase.RetryAt); err == nil && now.Before(at) {
				continue
			}
		}
		return i, true
	}
	if !open {
		in.status.State, in.status.FinishedAt = InitDone, in.ts()
	}
	return -1, false
}

func (in *Initializer) phaseSettled(key string) bool {
	for _, phase := range in.status.Phases {
		if phase.Key == key {
			return phase.State == PhaseDone || phase.State == PhaseSkipped || phase.State == PhaseFailed
		}
	}
	return true
}

// step 推进一步，返回距下一次推进至少要等多久（0 表示按常规节拍）。
func (in *Initializer) step(ctx context.Context) time.Duration {
	if ctx.Err() != nil {
		return 0
	}
	in.mu.Lock()
	in.load(ctx)
	if in.status.State != InitRunning {
		in.mu.Unlock()
		return 0
	}
	idx, ok := in.next()
	if !ok {
		if in.status.State == InitDone {
			in.save(ctx)
			in.logf("首次初始化结束")
		}
		in.mu.Unlock()
		return 0
	}
	key := in.status.Phases[idx].Key
	in.mu.Unlock()

	sliced := key == "stocks" || key == "history" || key == "valuation"
	if sliced && in.scheduleDue(ctx) {
		if cur := in.runner.Current(); cur != nil && cur.State == "running" {
			in.setWaiting("其他后台任务正在运行，结束后自动继续")
		} else {
			in.setWaiting("每日同步马上开始，做完后接着回填全市场")
		}
		return 0
	}
	if sliced {
		in.mu.Lock()
		in.slice = in.stockSliceLimit(ctx, idx)
		in.mu.Unlock()
	}
	if in.beforeBegin != nil {
		in.beforeBegin()
	}
	parent := in.runner.life.Context()
	// 核对状态和占任务槽在同一把锁里做：选好阶段之后才点的暂停，要么在这之前生效（不启动），
	// 要么在任务登记之后生效（Pause 取消得到它），不会出现“已暂停、任务却启动了”。
	in.mu.Lock()
	if in.status.State != InitRunning || idx >= len(in.status.Phases) || in.status.Phases[idx].Key != key {
		in.mu.Unlock()
		return 0
	}
	jobCtx, id, err := in.runner.begin(parent, "init-"+key)
	if err != nil {
		if errors.Is(err, ErrBusy) {
			in.waiting = "其他后台任务正在运行，结束后自动继续"
		} else if !errors.Is(err, ErrShuttingDown) {
			in.waiting = err.Error()
		}
		in.mu.Unlock()
		return 0
	}
	phase := &in.status.Phases[idx]
	phase.State, phase.RetryAt = PhaseRunning, ""
	if phase.StartedAt == "" {
		phase.StartedAt = in.ts()
	}
	in.current, in.waiting = key, ""
	control := in.control
	in.save(ctx)
	if key == "stocks" {
		in.startFinPrefetch()
	}
	in.mu.Unlock()

	res := in.run(jobCtx, key)
	jobState := res.state
	if jobState == PhaseSkipped {
		jobState = "done"
	}
	finished := in.runner.finish(id, jobState, res.detail)

	in.mu.Lock()
	defer in.mu.Unlock()
	in.current = ""
	phase = &in.status.Phases[idx]
	phase.Detail = res.detail
	switch {
	case finished.State == "canceled" && (ctx.Err() != nil || in.runner.life.Context().Err() != nil):
		// 服务关停（重启、升级）取消了任务：保持“进行中”，重启后接着做。
		phase.State = PhasePending
		phase.Detail = "服务重启，启动后接着做，已写入的数据保留"
	case finished.State == "canceled":
		// 用户在任务进度里取消，或点了暂停：整体暂停，等用户继续。
		// 这个阶段启动之后又有过暂停、继续（control 变了）：整体状态以那次操作为准，这里只把自己的阶段放回排队。
		// 否则“暂停后马上点继续”会被这里晚到的收尾改回暂停。
		phase.State = PhasePending
		if in.status.State == InitRunning && in.control == control {
			in.status.State = InitPaused
		}
		phase.Detail = "已暂停，已写入的数据保留"
		if in.status.State == InitRunning {
			phase.Detail = "已写入的数据保留，接着做"
		}
	case res.more:
		phase.State, phase.Attempts = PhaseRunning, 0
		in.save(ctx)
		return in.stockRest
	case res.state == "done" || res.state == PhaseSkipped:
		phase.State, phase.FinishedAt, phase.Attempts = res.state, in.ts(), 0
		if phase.State == "done" {
			phase.State = PhaseDone
		}
	case !res.retryAt.IsZero() && res.retryAt.After(in.now()):
		// 在等冷却结束：这段时间本来就不发请求，按退避间隔去试只会白白用掉重试次数。
		phase.State, phase.RetryAt = PhasePartial, res.retryAt.UTC().Format(time.RFC3339)
	default:
		if res.progress {
			phase.Attempts = 0
		}
		phase.Attempts++
		if phase.Attempts >= initMaxAttempts {
			phase.State, phase.FinishedAt = PhaseFailed, in.ts()
		} else {
			phase.State = PhasePartial
			delay := initRetryDelay[min(phase.Attempts, len(initRetryDelay))-1]
			phase.RetryAt = in.now().Add(delay).UTC().Format(time.RFC3339)
		}
	}
	in.save(ctx)
	return 0
}

// startFinPrefetch 在全市场日线第一遍开始时，后台先下个股估值要用的财报文件（约 55 个，走 HTTP，不占任务槽）。
// 这样日线取完时财报多半已经在本地，估值阶段不用再等几分钟到十几分钟的下载。每片开始都会走到这里：
// 正在下、或已经下齐就不再启动。调用方持有 in.mu。
func (in *Initializer) startFinPrefetch() {
	if in.prefetchStop != nil || in.prefetched || in.phaseSettled("valuation") {
		return
	}
	ctx, stop := context.WithCancel(in.runner.life.Context())
	in.prefetchStop = stop
	run := func(context.Context) {
		ok := in.runner.PrefetchFinFiles(ctx)
		stop()
		in.mu.Lock()
		in.prefetchStop, in.prefetched = nil, ok
		in.mu.Unlock()
	}
	if !in.runner.life.Go(run) {
		stop()
		in.prefetchStop = nil
	}
}

func (in *Initializer) setWaiting(reason string) {
	in.mu.Lock()
	in.waiting = reason
	in.mu.Unlock()
}

// stockSliceLimit：全市场分片最长 initStockSlice；更早的阶段快到重试时间、或每日同步快开始时提前结束，
// 让核心指标等更重要的阶段不被几分钟的分片拖住。调用方持有 in.mu。
func (in *Initializer) stockSliceLimit(ctx context.Context, idx int) time.Duration {
	now := in.now()
	limit := initStockSlice
	for _, phase := range in.status.Phases[:idx] {
		if phase.State != PhasePartial || phase.RetryAt == "" {
			continue
		}
		if at, err := time.Parse(time.RFC3339, phase.RetryAt); err == nil {
			limit = min(limit, at.Sub(now))
		}
	}
	if in.nextDailySync != nil {
		if at, ok := in.nextDailySync(ctx); ok {
			limit = min(limit, at.Add(-initSyncMargin).Sub(now))
		}
	}
	return max(limit, initStockMinSlice)
}

// dailySyncDue：每日同步马上就要开始时，全市场分片让出任务槽，等它先跑；它已经在跑时任务槽本来就占着。
// 离下一次还早（撞上别的任务、或部分失败后等着重试）时照常回填，只把分片缩短到那之前结束。
func (in *Initializer) dailySyncDue(ctx context.Context) bool {
	if in.nextDailySync == nil {
		return false // 没有启用定时任务
	}
	at, ok := in.nextDailySync(ctx)
	return ok && !in.now().Before(at.Add(-initSyncMargin))
}

// runPhase 在 Runner 任务里执行一个阶段。
func (in *Initializer) runPhase(ctx context.Context, key string) phaseResult {
	r := in.runner
	switch key {
	case "core":
		return r.initCore(ctx)
	case "names":
		return r.initNames(ctx)
	case "watchlist":
		return r.initWatchlist(ctx)
	case "indices":
		return r.initIndices(ctx)
	case "stocks":
		in.mu.Lock()
		slice := in.slice
		in.mu.Unlock()
		if slice <= 0 {
			slice = initStockSlice
		}
		select { // 丢掉上一片之后才到的让路请求
		case <-in.yield:
		default:
		}
		res := r.initStocks(ctx, slice, in.yield)
		return res
	case "history":
		in.mu.Lock()
		slice := in.slice
		in.mu.Unlock()
		if slice <= 0 {
			slice = initStockSlice
		}
		select {
		case <-in.yield:
		default:
		}
		return r.initHistory(ctx, slice, in.yield)
	case "valuation":
		in.mu.Lock()
		slice := in.slice
		in.mu.Unlock()
		if slice <= 0 {
			slice = initStockSlice
		}
		select {
		case <-in.yield:
		default:
		}
		return r.initValuation(ctx, slice, in.yield)
	case "fundamentals":
		return r.initFundamentals(ctx)
	case "derived":
		return r.initDerived(ctx)
	}
	return phaseResult{state: "failed", detail: "未知阶段 " + key}
}

// coreSnapshot 记下各核心指标的条数与最新日期，用来判断一次重试有没有进展。
func (r *Runner) coreSnapshot(ctx context.Context) map[market.Role]CoreInput {
	out := map[market.Role]CoreInput{}
	if inputs, err := CheckCoreInputs(ctx, r.store, r.runtime(ctx).hub, r.mkt, r.now(), r.runtime(ctx).hasStocks()); err == nil {
		for _, in := range inputs {
			out[in.Role] = in
		}
	}
	return out
}

func (r *Runner) initCore(ctx context.Context) phaseResult {
	r.logf("首次初始化 · 核心指标：拉取完整历史（不套极速同步预算）")
	before := r.coreSnapshot(ctx)
	state, detail := r.syncCoreMetrics(ctx, false, coreParallel)
	r.score(ctx, &state, &detail)
	r.followAfterRescore(ctx)
	if ctx.Err() == nil {
		r.mu.Lock()
		callbacks := slices.Clone(r.onFastSync)
		r.mu.Unlock()
		for _, fn := range callbacks {
			fn() // 估值雷达等首页依赖核心指标的预热
		}
	}
	// 有进展（某项指标条数增加或最新日期前移，例如中证官网续拉了几段）就不累计失败次数。
	progress := false
	for role, after := range r.coreSnapshot(ctx) {
		if old := before[role]; after.Count > old.Count || after.Latest > old.Latest {
			progress = true
		}
	}
	if inputs, err := CheckCoreInputs(ctx, r.store, r.runtime(ctx).hub, r.mkt, r.now(), r.runtime(ctx).hasStocks()); err == nil && !CoreHistoryReady(inputs) {
		if state == "done" {
			state = "partial"
		}
		detail = "核心历史仍不完整：" + inputSummary(inputs)
	}
	return phaseResult{state: state, detail: detail, progress: progress}
}

func (r *Runner) initNames(ctx context.Context) phaseResult {
	var notes []string
	if len(r.runtime(ctx).stocks) > 0 {
		list, from, err := r.listStocks(ctx)
		switch {
		case err != nil:
			notes = append(notes, fmt.Sprintf("证券清单：%v", err))
		case list != nil:
			if err := r.saveStockList(ctx, list); err != nil {
				return phaseResult{state: "failed", detail: err.Error()}
			}
			r.logf("✓ 证券清单：来自 %s，%d 只", from, len(list))
			r.stocksUpdated()
		}
		r.collectNames(ctx)
	}
	if count, _ := r.store.NameCount(ctx); count < initNamesMin {
		if err := r.refreshNames(ctx, true); err != nil {
			notes = append(notes, fmt.Sprintf("证券名称：%v", err))
		}
	}
	count, err := r.store.NameCount(ctx)
	if err != nil {
		return phaseResult{state: "failed", detail: err.Error()}
	}
	if count < initNamesMin {
		notes = append([]string{fmt.Sprintf("只取到 %d 条名称", count)}, notes...)
		return phaseResult{state: "partial", detail: strings.Join(notes, "；")}
	}
	detail := fmt.Sprintf("已有 %d 条证券名称", count)
	if len(notes) > 0 {
		detail += "（" + strings.Join(notes, "；") + "）"
	}
	return phaseResult{state: "done", detail: detail}
}

func (r *Runner) initWatchlist(ctx context.Context) phaseResult {
	if !r.runtime(ctx).hasStocks() {
		return phaseResult{state: PhaseSkipped, detail: "未配置个股数据源"}
	}
	r.update(func(s *Status) { s.Phase = "watchlist" })
	if err := r.syncWatchlist(ctx, ctx); err != nil {
		return phaseResult{state: "partial", detail: err.Error()}
	}
	return phaseResult{state: "done", detail: "自选、持仓与核心 ETF 日线已就绪"}
}

// initIndices 补境内宽基与海外指数的日线。平时它们靠收盘后的例行同步更新，新装时第一次要等到下一个交易日晚上，
// 期间数据健康会一直报缺失，所以放进初始化。只差海外指数时算完成：境外行情源在部分网络下一直连不上，
// 不能让后面的阶段一直等它重试；例行同步之后还会自动再试（tickFirstBackfill、tickGlobalIndices）。
func (r *Runner) initIndices(ctx context.Context) phaseResult {
	return r.warmIndices(ctx, NewIndexWarmup(r, nil))
}

func (r *Runner) warmIndices(ctx context.Context, w *IndexWarmup) phaseResult {
	r.update(func(s *Status) { s.Phase = "indices" })
	warm := func(global bool) error {
		r.update(func(s *Status) { s.Done = 0 })
		ctx, cancel := context.WithTimeout(ctx, initIndexTimeout)
		defer cancel()
		return w.warm(ctx, global, "", func(total int, name string, done bool) {
			r.update(func(s *Status) {
				s.Total, s.Current = total, name
				if done {
					s.Done++
				}
			})
		})
	}
	cnErr := warm(false)
	globalErr := warm(true)
	switch {
	case cnErr != nil:
		return phaseResult{state: "partial", detail: "境内指数没有取全：" + cnErr.Error()}
	case globalErr != nil:
		r.logf("海外指数没有取全：%v", globalErr)
		return phaseResult{state: "done", detail: "境内指数已就绪；海外指数没有取全，例行同步之后自动再试"}
	}
	return phaseResult{state: "done", detail: "境内与海外指数日线已就绪"}
}

// initStocks 做一片全市场日线的第一遍：还没有日线的证券只取最近一年多（stockSyncRecent），最多运行 slice，
// 并发不超过 initStockMaxConc。syncStocks 本身按“本地还没有日线的排在最前”断点续传，下一片接着做。
// yield 收到信号时本片提前结束（与到时一样，已拉到的照常写入，稍后继续）；nil 表示不接受让路。
func (r *Runner) initStocks(ctx context.Context, slice time.Duration, yield <-chan struct{}) phaseResult {
	return r.initStockPass(ctx, slice, yield, stockSyncRecent)
}

// initHistory 做一片第二遍（stockSyncDeepen）：把只有近期一段的股票从头取一遍、取场内基金、其余追到最新。
// 同样分片、可让路、可续传。日线都取完之后，把估值按完整历史重算（只读本地数据，不联网），再检查
// “长历史还没就绪”能不能清掉。日线和重算共用这一片的截止时间：分片是掐着每日同步的时间给的，
// 各拿一整片的话会压过 17:30。重算没做完、或者清不掉标记时，这个阶段不算完成，按退避重试。
func (r *Runner) initHistory(ctx context.Context, slice time.Duration, yield <-chan struct{}) phaseResult {
	began := time.Now()
	res := r.initStockPass(ctx, slice, yield, stockSyncDeepen)
	if res.state != "done" || res.more {
		return res
	}
	// 日线、场内基金这一片都处理完了：收尾。只差估值时在剩下的时间里重算（共用这一片的截止时间）。
	left := slice - time.Since(began)
	if lh, _ := r.store.LongHistoryState(ctx); lh.Pending && lh.Redo > 0 && left < min(10*time.Second, slice/2) {
		return phaseResult{state: "done", more: true, progress: true, detail: res.detail + "；下一片把估值按完整历史重算"}
	}
	sliceCtx, cancel := context.WithTimeout(ctx, max(left, time.Second))
	defer cancel()
	if yield != nil {
		stop := make(chan struct{})
		defer close(stop)
		go func() {
			select {
			case <-yield:
				cancel()
			case <-stop:
			case <-sliceCtx.Done():
			}
		}()
	}
	ready, err := r.finishLongHistory(sliceCtx, ctx)
	lh, _ := r.store.LongHistoryState(ctx)
	left2 := fmt.Sprintf("还有 %d 只股票、%d 只基金只有近期日线，%d 只股票、%d 只基金还没取到日线，%d 只股票的估值没按完整历史重算",
		lh.Shallow, lh.ShallowFunds, lh.UnfetchedStocks, lh.UnfetchedFunds, lh.Redo)
	switch {
	case ready:
		res.detail += "；估值已按完整历史重算，长历史就绪"
		return res
	case err != nil:
		return phaseResult{state: "partial", detail: fmt.Sprintf("%s；%v（%s）", res.detail, err, left2)}
	case ctx.Err() == nil && sliceCtx.Err() != nil:
		return phaseResult{state: "done", more: true, progress: true, detail: res.detail + "；正在把估值按完整历史重算"}
	default:
		// 这一片没出错，却还有没做完的（个别证券这次没取到）：阶段不算完成，按退避重试；长历史保持未就绪。
		return phaseResult{state: "partial", detail: res.detail + "；长历史还没就绪：" + left2 + "，稍后重试"}
	}
}

func (r *Runner) initStockPass(ctx context.Context, slice time.Duration, yield <-chan struct{}, mode stockSyncMode) phaseResult {
	cfg := r.runtime(ctx)
	if len(cfg.stocks) == 0 {
		return phaseResult{state: PhaseSkipped, detail: "未配置个股数据源，选股与广度不可用"}
	}
	if mode, _ := r.store.Setting(ctx, SettingFullStocksMode); mode == FullStocksManual {
		return phaseResult{state: PhaseSkipped, detail: "全市场日线已设为仅手动同步"}
	}
	// 进展：第一遍看有日线的股票数，第二遍看历史已取全的证券数。
	measure := func() (done, total int) {
		if mode == stockSyncDeepen {
			deep, n, _ := r.store.HistoryProgress(ctx, !cfg.skipFunds)
			return deep, n
		}
		st, _ := r.store.StockStats(ctx)
		return st.WithBars, st.Stocks
	}
	before, _ := measure()
	stats, _ := r.store.StockStats(ctx)
	limited := *cfg
	limited.stockConc = min(max(1, cfg.stockConc), initStockMaxConc)
	runCtx := context.WithValue(ctx, runtimeKey{r}, &limited)
	sliceCtx, cancel := context.WithTimeout(runCtx, slice)
	defer cancel()
	if yield != nil {
		stop := make(chan struct{})
		defer close(stop)
		go func() {
			select {
			case <-yield:
				r.logf("全市场回填：让出任务槽给一键修复，本片提前结束，稍后继续")
				cancel()
			case <-stop:
			case <-sliceCtx.Done():
			}
		}()
	}
	r.update(func(s *Status) { s.Phase = "stocks" })
	// 分片到时只停止拉取：落库用任务本身的 ctx，已拉到但未凑满一批的日线照样写入（用户取消时任务 ctx 才会结束）。
	// 名称阶段已把证券清单入库：有本地清单就直接用，不再每片请求清单源（实测清单请求是失败的主要来源）。
	err := r.syncStocksWith(sliceCtx, runCtx, stats.Stocks > 0, mode)
	after, total := measure()
	progress := fmt.Sprintf("已有日线 %d / %d 只", after, total)
	finished := "股票最近一年多的日线取完，" + progress + "；更早的历史和场内基金接着补"
	if mode == stockSyncDeepen {
		progress = fmt.Sprintf("历史已取全 %d / %d 只", after, total)
		finished = "更早的历史日线与场内基金取完，" + progress
	}
	grew := after > before
	switch {
	case err == nil:
		return phaseResult{state: "done", detail: finished, progress: grew}
	case ctx.Err() == nil && sliceCtx.Err() != nil: // 到时，或让路给一键修复
		return phaseResult{state: "done", detail: "本片结束，" + progress + "，稍后继续", more: true, progress: grew}
	default:
		return phaseResult{state: "partial", detail: fmt.Sprintf("%v（%s）", err, progress), progress: grew}
	}
}

// initValuation 做一片个股估值（财报文件 → 股本 → 计算，都可续做）：最多运行 slice，yield 收到信号时提前结束。
func (r *Runner) initValuation(ctx context.Context, slice time.Duration, yield <-chan struct{}) phaseResult {
	if r.valuationSource(ctx) == nil {
		return phaseResult{state: PhaseSkipped, detail: "未配置估值原料数据源（通达信 tdx），选股的市值与 PE/PB 不可用"}
	}
	if !r.hasLocalStocks(ctx) {
		return phaseResult{state: PhaseSkipped, detail: "没有个股日线，跳过个股估值"}
	}
	before, _ := r.store.ValuationTargets(ctx, ValuationFrom)
	sliceCtx, cancel := context.WithTimeout(ctx, slice)
	defer cancel()
	var yielded atomic.Bool
	if yield != nil {
		stop := make(chan struct{})
		defer close(stop)
		go func() {
			select {
			case <-yield:
				r.logf("个股估值：让出任务槽给一键修复，本片提前结束，稍后继续")
				yielded.Store(true)
				cancel()
			case <-stop:
			case <-sliceCtx.Done():
			}
		}()
	}
	r.update(func(s *Status) { s.Phase = "valuation" })
	res, err := r.syncValuation(sliceCtx, ctx, valuationOpts{})
	after, _ := r.store.ValuationTargets(ctx, ValuationFrom)
	// 有进展：新算出估值的股票、下好的财报文件、补到的股本，或者写入了估值行（只续算老股票时前三个都不变）。
	progress := valuedCount(after) > valuedCount(before) || res.files > 0 || res.shares > 0 || res.rows > 0
	detail := fmt.Sprintf("已有估值 %d / %d 只；%s", valuedCount(after), len(after), res.summary())
	r.noteDomainResult(ctx, HealthDomainValuation, err)
	until, why := r.finBlocked()
	switch {
	case err == nil && res.finCooling && r.now().Before(until):
		// 还在冷却期、这次一个请求也没发：到冷却结束再试，不算一次失败（否则按 1、5、15 分钟去试，白白用掉次数）。
		return phaseResult{state: "partial", progress: progress, retryAt: until,
			detail: fmt.Sprintf("财报文件服务器%s，%s 之后再试；%s", why, until.In(ds.Shanghai).Format("15:04"), detail)}
	case err == nil && res.finRefused:
		// 这次真的被拒绝了：算一次失败。连续被拒到上限（initMaxAttempts 次，每次隔一个冷却期）就停下，
		// 后面的阶段照常进行；不设上限的话初始化会每半小时试一次、永远结束不了。
		return phaseResult{state: "partial", progress: progress,
			detail: fmt.Sprintf("财报文件服务器%s，%s 之后再试，连续 %d 次被拒后停止；%s", why, until.In(ds.Shanghai).Format("15:04"), initMaxAttempts, detail)}
	}
	switch {
	case err == nil && res.complete:
		return phaseResult{state: "done", detail: "个股估值已完成，" + detail, progress: progress}
	case ctx.Err() == nil && sliceCtx.Err() != nil && (progress || yielded.Load()): // 到时，或让路给一键修复（让路不算没有进展）
		return phaseResult{state: "done", detail: "本片结束，" + detail + "，稍后继续", more: true, progress: progress}
	case ctx.Err() == nil && sliceCtx.Err() != nil:
		// 整片没有进展（财报文件一个也没下完）：不算“稍后继续”。那样不累计次数，会每 15 秒从头再来一遍、
		// 一直不停；按部分完成处理，退避重试，连续几次都没有进展就停下并在清单里写明。
		return phaseResult{state: "partial", detail: "这一片没有进展（财报文件一个也没下完，可能是下载被卡住），稍后重试；" + detail}
	case err != nil:
		return phaseResult{state: "partial", detail: fmt.Sprintf("%v（%s）", err, detail), progress: progress}
	default:
		return phaseResult{state: "partial", detail: detail, progress: progress}
	}
}

func valuedCount(targets []store.ValuationTarget) int {
	n := 0
	for _, t := range targets {
		if t.LastVal > 0 {
			n++
		}
	}
	return n
}

// initDerivedMinCoverage：全市场日线覆盖率达到这个比例才计算广度，避免用几十只股票算出“全市场广度”写进温度。
const initDerivedMinCoverage = 0.95

func (r *Runner) initDerived(ctx context.Context) phaseResult {
	if !r.hasLocalStocks(ctx) {
		return phaseResult{state: PhaseSkipped, detail: "没有个股日线，跳过广度与因子"}
	}
	if stats, err := r.store.StockStats(ctx); err != nil {
		return phaseResult{state: "partial", detail: err.Error()}
	} else if stats.Stocks > 0 && float64(stats.WithBars) < initDerivedMinCoverage*float64(stats.Stocks) {
		return phaseResult{state: PhaseSkipped, detail: fmt.Sprintf("全市场日线只覆盖 %d / %d 只（不足 %.0f%%），暂不计算广度；每日同步补齐后自动计算", stats.WithBars, stats.Stocks, initDerivedMinCoverage*100)}
	}
	if err := r.historyPending(ctx); err != nil {
		return phaseResult{state: PhaseSkipped, detail: err.Error() + "；暂不计算广度，每日同步补齐后自动计算"}
	}
	state, detail := "done", "市场广度、温度与因子快照已更新"
	if _, err := r.computeDerived(ctx, true); err != nil {
		return phaseResult{state: "partial", detail: err.Error()}
	}
	r.score(ctx, &state, &detail)
	r.followAfterRescore(ctx)
	stats, err := r.store.StockStats(ctx)
	if err == nil && stats.Last != "" && ctx.Err() == nil {
		r.mu.Lock()
		callbacks := slices.Clone(r.onStocksSyncComplete)
		r.mu.Unlock()
		for _, fn := range callbacks {
			fn(stats.Last) // 全市场因子排名等
		}
	}
	return phaseResult{state: state, detail: detail}
}

// upgradePhases 是新版本加进来、对已完成初始化的实例也要补做一次的阶段（升级后不需要用户手动触发）。
var upgradePhases = map[string]bool{"valuation": true, "fundamentals": true}

// upgradeDone：已完成的初始化里出现了还没做过的新阶段（升级到新版本），就只把这些阶段重新跑一遍。调用方持有 in.mu。
func (in *Initializer) upgradeDone() {
	if in.status.State != InitDone {
		return
	}
	var labels []string
	for _, phase := range in.status.Phases {
		if upgradePhases[phase.Key] && phase.State == PhasePending {
			labels = append(labels, phase.Label)
		}
	}
	if len(labels) == 0 {
		return
	}
	in.status.State, in.status.FinishedAt = InitRunning, ""
	in.status.Reason = "版本升级：补做新增的初始化阶段（" + strings.Join(labels, "、") + "）"
	in.logf("首次初始化：%s", in.status.Reason)
}

// initFundamentals 用东财数据中心补齐重点股票（市值前 300 只与自选、持仓）最近几期财报与现金分红。
// 全市场的财报历史已在个股估值阶段由通达信专业财务数据写入；东财失败（限流、境外不可达）只记部分完成，按退避重试。
func (r *Runner) initFundamentals(ctx context.Context) phaseResult {
	if !r.runtime(ctx).hasStocks() || !r.hasLocalStocks(ctx) {
		return phaseResult{state: PhaseSkipped, detail: "没有个股日线，跳过财报同步"}
	}
	quarters, err := fundamentalQuarters("", r.now())
	if err != nil {
		return phaseResult{state: "failed", detail: err.Error()}
	}
	r.update(func(s *Status) { s.Phase = "fundamentals" })
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	before, _ := r.store.FundamentalCodes(ctx, "")
	err = r.syncFundamental(runCtx, quarters)
	after, _ := r.store.FundamentalCodes(ctx, "")
	progress := len(after) > len(before)
	if err != nil {
		return phaseResult{state: "partial", detail: "东财财报同步未完成：" + err.Error(), progress: progress}
	}
	return phaseResult{state: "done", detail: fmt.Sprintf("财报与现金分红已同步（%d 只股票有财报）", len(after)), progress: progress}
}
