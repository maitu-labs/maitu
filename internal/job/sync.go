// Package job 是后台任务层（回填、每日同步），Web 与 CLI 共用。
package job

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

// ErrBusy 表示已有任务在运行。
var ErrBusy = errors.New("已有任务在运行")
var ErrJobNotRunning = errors.New("该任务已结束或已被其他任务替换")
var ErrJobCanceled = errors.New("任务已取消")
var ErrNeedSync = errors.New("请先同步指标")

// incrementalOverlap：增量同步时向前多取的天数，用于覆盖数据源对近期数据的修订。
const incrementalOverlap = 10

// Status 是任务的实时状态，供 Web 轮询。
type Status struct {
	ID              int64     `json:"id"`
	Kind            string    `json:"kind"`
	Phase           string    `json:"phase,omitempty"` // core | watchlist | stocks | valuation | derived
	State           string    `json:"state"`           // running | done | failed | partial | canceled
	Total           int       `json:"total"`
	Done            int       `json:"done"`
	Current         string    `json:"current"`
	Log             []string  `json:"log"`
	StartedAt       time.Time `json:"startedAt"`
	FinishedAt      time.Time `json:"finishedAt,omitzero"`
	EtaSec          int64     `json:"etaSec,omitempty"`
	Cancelable      bool      `json:"cancelable"`
	CancelRequested bool      `json:"cancelRequested,omitempty"`
	// FailedMetrics：这次核心指标同步没取到的指标 ID（v7 W1：调度据此判断缺的项进不进当天打分）。
	FailedMetrics []string `json:"failedMetrics,omitempty"`

	// planned、processed 是本次要处理和已处理的数量，只用来估算剩余时间；为 0 时按 Total、Done 估。
	// 首次回填分片执行，Total、Done 是整体进度（不随分片重新计数），不能直接当本次的速度用。
	planned, processed int
	yield              bool // 有其他任务尝试启动，后台订正在本批提交后让路
}

// Runner 串行执行后台任务：同一时刻只允许一个。
type Runner struct {
	store *store.Store
	mkt   market.Market
	now   func() time.Time

	runtimeCfg          atomic.Pointer[runtimeCfg]
	fallbacks           atomic.Int64 // 本次同步回退到次级数据源的次数
	peFallback          func(context.Context, time.Time, time.Time, time.Time) ([]ds.Point, error)
	fullNames           func(context.Context, []string) (map[string]string, error) // 通达信清单名称被截断时取全称（腾讯报价）
	shortNames          func(context.Context, []string) (map[string]string, error) // 带交易所临时前缀的截断名称取完整简称（东财 F10）；nil 时用真实接口
	indexFallback       func(context.Context, string, bool, time.Time, time.Time, time.Time) (string, []ds.IndexDailyBar, error)
	globalIndexFallback func(context.Context, ds.GlobalMarketDef, time.Time, time.Time) (string, []ds.IndexDailyBar, error)
	strategyIndexLoads  singleflight.Group
	tr                  totalReturnSync
	mfResults           mfResultCache // 多因子回测结果（multifactor_cache.go）
	historyAttempts     sync.Map      // 内置选股方案 ID → historyAttempt，逐套退避，卡片接口并发读取

	// life 管理进程级后台 goroutine 与任务：begin 登记、finish 释放，Shutdown 取消并等待。
	// 零值 Runner（测试）为 nil，退化为不跟踪。
	life *Lifecycle

	mu                   sync.Mutex
	cur                  *Status
	jobContext           context.Context
	jobCancel            context.CancelFunc
	jobStopLife          func() bool // 解除“生命周期结束即取消任务”的挂钩
	phaseStartedAt       time.Time
	onStocksUpdated      []func()
	onValuationUpdated   []func()
	prefixedNameMiss     map[string]time.Time // 东财 F10 没给出完整简称的代码 → 下次再查的时间（expandPrefixedNames）
	onStocksSyncComplete []func(string)
	onDailySync          []func(string)
	onFastSync           []func()
	strategyWatcher      *StrategyWatcher
	strategyIndexRetry   map[string]time.Time
	stockListNote        string // 本次全市场同步沿用了旧证券清单时的说明（含清单日期），写进任务结果

	// extMu / extPending：已从数据源取走、但还没落盘的扩展字段（保存失败时放回，下次一起提交，不丢开高低）。
	extMu      sync.Mutex
	extPending map[string][]ds.StockExt

	// 财报文件服务器拒绝或限速后的冷却（见 syncFinFiles）。
	finBlockMu    sync.Mutex
	finBlockUntil time.Time
	finBlockWhy   string

	// prep：选股预备这一轮在内存里的进度（见 screener_prep.go）；只有初始化的预备阶段读写。
	prep *screenerPrepRun

	// 首次回填这一轮（目标日 stockRoundDay）里已经问过数据源的证券，见 syncStocksWith。
	stockRoundMu    sync.Mutex
	stockRoundDay   string
	stockRoundCodes map[string]bool
}

// OnDailySync registers a callback that queues work after daily sync and simulated matching finish.
func (r *Runner) OnDailySync(fn func(string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onDailySync = append(r.onDailySync, fn)
}

func (r *Runner) SetStrategyWatcher(w *StrategyWatcher) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.strategyWatcher = w
}

func (r *Runner) OnStocksUpdated(fn func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onStocksUpdated = append(r.onStocksUpdated, fn)
}

// OnValuationUpdated 注册估值写入一段（一次计算结束，或分片到时、被取消）之后的回调。
func (r *Runner) OnValuationUpdated(fn func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onValuationUpdated = append(r.onValuationUpdated, fn)
}

// OnStocksSyncComplete registers a callback after the full-market stock sync and derived data finish.
func (r *Runner) OnStocksSyncComplete(fn func(string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onStocksSyncComplete = append(r.onStocksSyncComplete, fn)
}

func (r *Runner) OnFastSync(fn func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onFastSync = append(r.onFastSync, fn)
}

// Lifecycle 返回进程级后台任务的生命周期；serve 的所有后台循环与 Web 触发的同步都应经它启动。
func (r *Runner) Lifecycle() *Lifecycle { return r.life }

// Go 在 Runner 生命周期内启动后台 goroutine；关停开始后返回 false 且不启动。
func (r *Runner) Go(fn func(ctx context.Context)) bool { return r.life.Go(fn) }

// Do 在当前 goroutine 同步执行 fn 并登记到 Runner 生命周期；关停开始后返回 false 且不执行。
func (r *Runner) Do(fn func(ctx context.Context)) bool { return r.life.Do(fn) }

// Shutdown 拒绝新任务，取消正在运行的任务与所有经 Go 启动的 goroutine，并等待它们退出。
// 返回 nil 之后不会再有经 Runner 发起的写库操作，调用方可以安全关库。
func (r *Runner) Shutdown(ctx context.Context) error { return r.life.Shutdown(ctx) }

func (r *Runner) stocksUpdated() {
	r.mu.Lock()
	callbacks := append([]func(){}, r.onStocksUpdated...)
	r.mu.Unlock()
	for _, fn := range callbacks {
		fn()
	}
}

func NewRunner(st *store.Store, hub *ds.Hub, mkt market.Market, backfillStart time.Time) *Runner {
	r := &Runner{
		store: st, mkt: mkt, now: time.Now, life: NewLifecycle(),
		peFallback: ds.FetchHS300PEFallback, indexFallback: ds.FetchIndexDailyFallback,
	}
	r.tr.wake = make(chan struct{}, 1)
	r.tr.changed = make(chan struct{}, 1)
	r.ConfigureRuntime(hub, backfillStart, nil, nil, 1, false, nil)
	r.globalIndexFallback = r.fetchGlobalStrategyIndex
	return r
}

// SourceNames 返回已配置的个股日线源、场内基金日线源与场外基金净值源名称。
func (r *Runner) SourceNames() (stocks, funds, fundNAV []string) {
	cfg := r.runtimeCfg.Load()
	for _, s := range cfg.stocks {
		stocks = append(stocks, s.Name())
	}
	for _, s := range cfg.chain(ds.KindFund) {
		if !cfg.skipFunds {
			funds = append(funds, s.Name())
		}
	}
	for _, s := range cfg.fundNAV {
		fundNAV = append(fundNAV, s.Name())
	}
	return
}

// Current 返回最近一个任务的状态快照（可能已结束）；从未运行过时返回 nil。
func (r *Runner) Current() *Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur == nil {
		return nil
	}
	c := *r.cur
	c.Log = append([]string(nil), r.cur.Log...)
	left, handled := c.Total-c.Done, c.Done
	if c.planned > 0 {
		left, handled = c.planned-c.processed, c.processed
	}
	if c.State == "running" && !c.CancelRequested && handled > 0 && left > 0 && c.Current != "score" {
		elapsed := r.now().Sub(r.phaseStartedAt).Seconds()
		if elapsed > 0 {
			c.EtaSec = max(1, int64(elapsed*float64(left)/float64(handled)))
		}
	}
	return &c
}

func (r *Runner) update(f func(s *Status)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur != nil {
		phase, done, total := r.cur.Phase, r.cur.Done, r.cur.Total
		f(r.cur)
		if r.cur.Phase != phase || r.cur.Done < done || (total == 0 && r.cur.Total > 0) {
			r.phaseStartedAt = r.now()
		}
	}
}

func (r *Runner) logf(format string, args ...any) {
	line := r.now().In(ds.Shanghai).Format("15:04:05 ") + fmt.Sprintf(format, args...)
	r.update(func(s *Status) { appendJobLog(s, line) })
}

func appendJobLog(s *Status, line string) {
	const maxLines = 500
	if len(s.Log) == maxLines {
		copy(s.Log, s.Log[1:])
		s.Log[maxLines-1] = line
		return
	}
	s.Log = append(s.Log, line)
}

// StartSync 在后台启动同步任务。full=true 时从 backfill_start 全量拉取，否则从库中最新日期往前 10 天增量拉取。
func (r *Runner) StartSync(full bool) (*Status, error) {
	ctx, id, err := r.begin(r.life.Context(), syncKind(full))
	if err != nil {
		return nil, err
	}
	initial := r.Current()
	go r.runSync(ctx, id, full, false)
	return initial, nil
}

// StartSyncCore 极速同步核心市场指标并立刻打分（跳过全市场 7000+ 只个股扫描，通常 1~2 秒完成）。
func (r *Runner) StartSyncCore(full bool) (*Status, error) {
	kind := "sync-core"
	if full {
		kind = "backfill"
	}
	ctx, id, err := r.begin(r.life.Context(), kind)
	if err != nil {
		return nil, err
	}
	initial := r.Current()
	go r.runSync(ctx, id, full, true)
	return initial, nil
}

// RunSync 同步执行（供 CLI 使用），返回最终状态。
func (r *Runner) RunSync(ctx context.Context, full bool) (*Status, error) {
	ctx, id, err := r.begin(ctx, syncKind(full))
	if err != nil {
		return nil, err
	}
	return r.runSync(ctx, id, full, false), nil
}

// coreSyncTimeout 是 RunSyncCore 的总时限。
const coreSyncTimeout = 5 * time.Minute

// RunSyncCore 同步执行“只同步核心指标”（不设极速同步的时间预算、并发拉取），返回最终状态。
// v7 W1：极速同步因 4.5 秒预算没取到某些核心指标时，调度的重试用它（12-21 两融、流通市值在极速同步里超时，单独同步核心指标就齐了）。
func (r *Runner) RunSyncCore(ctx context.Context) (*Status, error) {
	// v7 W1：总时限 5 分钟。没有极速同步的预算，个别上游卡住时不能把调度（和数据页的任务槽）一直占着。
	ctx, cancel := context.WithTimeout(ctx, coreSyncTimeout)
	defer cancel()
	ctx, id, err := r.begin(ctx, "sync-core")
	if err != nil {
		return nil, err
	}
	st := r.runSync(ctx, id, false, true)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return st, fmt.Errorf("核心同步超时：%w", ctx.Err())
	}
	return st, nil
}

func syncKind(full bool) string {
	if full {
		return "backfill"
	}
	return "sync"
}

// begin 登记一个任务；每个成功的 begin 都必须由 finish（或 finishHeld + life.release）配对结束。
// 任务 ctx 同时挂在生命周期上：Shutdown 会取消任何 parent 派生的任务（包括 parent 为 Background 的）。
func (r *Runner) begin(parent context.Context, kind string) (context.Context, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur != nil && r.cur.State == "running" {
		if r.cur.Kind == valuationHistoryJob || r.cur.Kind == multiplierJob {
			r.cur.yield = true
		}
		return nil, 0, ErrBusy
	}
	if !r.life.acquire() {
		return nil, 0, ErrShuttingDown
	}
	now := r.now()
	id, err := r.store.JobStart(parent, kind, now)
	if err != nil {
		r.life.release()
		return nil, 0, err
	}
	r.jobContext, r.jobCancel = context.WithCancel(r.withRuntime(parent))
	r.jobStopLife = context.AfterFunc(r.life.Context(), r.jobCancel)
	r.phaseStartedAt = now
	r.cur = &Status{ID: id, Kind: kind, State: "running", StartedAt: now, Cancelable: true}
	return r.jobContext, id, nil
}

func (r *Runner) Cancel(id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur == nil || r.cur.ID != id || r.cur.State != "running" {
		return ErrJobNotRunning
	}
	r.cur.CancelRequested, r.cur.Cancelable = true, false
	r.jobCancel()
	return nil
}

func (r *Runner) runSync(ctx context.Context, id int64, full, skipStocks bool) *Status {
	mode := coreSequential
	if skipStocks {
		mode = coreParallel // 只同步核心指标（首页“补齐”）：并发拉取，中证三个指数的长历史可以同时下载
	}
	state, detail := r.syncCoreMetrics(ctx, full, mode)
	r.score(ctx, &state, &detail)

	// 完整模式保留原 CLI 与回填行为。
	breadthUpdated := false
	var dirty bool
	if !skipStocks {
		r.update(func(s *Status) { s.Phase = "stocks" })
		if ctx.Err() == nil && r.hasLocalStocks(ctx) {
			var err error
			if len(r.runtime(ctx).stocks) > 0 {
				err = r.syncStocks(ctx)
			} else {
				r.logf("未配置个股数据源，跳过个股日线同步，广度只用本地已有数据")
			}
			if err == nil {
				dirty = r.checkBeforeBreadth(ctx)
				err = r.computeDerived(ctx, true) // 近期日线可能被修正，从本地全量重算
			}
			if err == nil && len(r.runtime(ctx).stocks) > 0 {
				r.valuationAfterSync(ctx)
			}
			if err != nil {
				r.logf("✗ 市场广度：%v", err)
				if state == "done" {
					state = "partial"
				}
				detail += "；市场广度失败"
			} else {
				breadthUpdated = true
			}
		} else if len(r.runtime(ctx).stocks) > 0 {
			r.logf("个股日线尚未回填，跳过市场广度（在数据页点击“回填市场广度”）")
		}
		if ctx.Err() == nil {
			if err := r.refreshNames(ctx, false); err != nil {
				r.logf("✗ 证券名称：%v", err)
			}
		}
	}
	if !skipStocks && len(r.runtime(ctx).fundNAV) > 0 && ctx.Err() == nil {
		if err := r.syncFunds(ctx); err != nil {
			r.logf("✗ 基金净值：%v", err)
			if state == "done" {
				state = "partial"
			}
			detail += "；基金净值失败"
		}
	}
	if breadthUpdated {
		r.score(ctx, &state, &detail)
		r.finishMultiplierRebuild(ctx, dirty, state)
	}
	return r.finishDailySync(ctx, id, state, detail, breadthUpdated)
}

// coreMode 是核心指标的拉取方式。
type coreMode int

const (
	coreSequential coreMode = iota // 逐项拉取、不设预算（CLI 与完整同步）
	coreFast                       // 并发拉取、主源 2.5 秒预算（极速同步，只差今天时）
	coreParallel                   // 并发拉取、不设预算（首次初始化与历史不全时的升级同步）
	coreLagged                     // 只拉 T+1 发布的滞后指标（两融、流通市值）：并发、不设主源预算，由调用方给总时限（v7 H2）
)

func (r *Runner) syncCoreMetrics(ctx context.Context, full bool, mode coreMode) (state, detail string) {
	concurrent := mode != coreSequential
	var metrics []ds.Metric
	for _, m := range ds.Metrics() {
		if len(r.runtime(ctx).hub.Route(m.ID)) == 0 {
			continue
		}
		// v7 H2：极速同步的 4.5 秒预算只给当天就该有的指标；T+1 发布的滞后指标（LagDays>0）另走 coreLagged 阶段，
		// 不再和国债一起挤在东财的进程级限速里超时（12-21 前每天都在这里超时，本地停在 12-17，温度计少一维）。
		if (mode == coreFast && m.LagDays > 0) || (mode == coreLagged && m.LagDays == 0) {
			continue
		}
		metrics = append(metrics, m)
	}
	r.update(func(s *Status) { s.Phase, s.Total, s.Done = "core", len(metrics), 0 })

	to := r.now().In(ds.Shanghai)
	var failed, failedIDs []string
	var primaryBudget time.Duration
	if mode == coreFast {
		primaryBudget = 2500 * time.Millisecond
	}
	var hs300From time.Time
	var hs300FromErr error
	if len(r.runtime(ctx).hub.Route(ds.CNHS300Close)) > 0 && len(r.runtime(ctx).hub.Route(ds.CNHS300PE)) > 0 {
		closeFrom, closeErr := r.metricFrom(ctx, ds.CNHS300Close, full)
		peFrom, peErr := r.metricFrom(ctx, ds.CNHS300PE, full)
		hs300From, hs300FromErr = closeFrom, errors.Join(closeErr, peErr)
		if peFrom.Before(closeFrom) {
			hs300From = peFrom
		}
	}
	fetch := func(m ds.Metric) error {
		r.update(func(s *Status) { s.Current = m.Name })
		if m.ID == ds.CNHS300TRClose && r.hasTotalReturnSource(ctx) {
			// 历史补齐不能抢占极速打分预算。调度开启时交给同一个后台任务。
			err := r.syncCoreTotalReturn(ctx, mode)
			r.update(func(s *Status) { s.Done++ })
			return err
		}
		from, err := hs300From, hs300FromErr
		if from.IsZero() || (m.ID != ds.CNHS300Close && m.ID != ds.CNHS300PE) {
			from, err = r.metricFrom(ctx, m.ID, full)
		}
		if err == nil {
			err = r.syncOne(ctx, m, from, to, primaryBudget)
		}
		if err != nil {
			r.logf("✗ %s：%v", m.Name, err)
		}
		r.noteDomainResult(ctx, CoreHealthDomainKey(m.ID), err) // V4：数据健康中心显示最近一次失败原因
		r.update(func(s *Status) { s.Done++ })
		return err
	}
	if concurrent {
		closeReady := make(chan struct{})
		if !slices.ContainsFunc(metrics, func(m ds.Metric) bool { return m.ID == ds.CNHS300Close }) {
			close(closeReady)
		}
		results := make([]error, len(metrics))
		var wg sync.WaitGroup
		for i, m := range metrics {
			wg.Go(func() {
				if m.ID == ds.CNHS300Close {
					defer close(closeReady)
				}
				if m.ID == ds.CNHS300TRClose {
					<-closeReady // 备用估算依赖当日价格指数。
				}
				results[i] = fetch(m)
			})
		}
		wg.Wait()
		for i, err := range results {
			if err != nil {
				failed = append(failed, syncFailureLabel(metrics[i].Name, err))
				failedIDs = append(failedIDs, string(metrics[i].ID))
			}
		}
	} else {
		for _, m := range metrics {
			if err := fetch(m); err != nil {
				failed = append(failed, syncFailureLabel(m.Name, err))
				failedIDs = append(failedIDs, string(m.ID))
			}
			if ctx.Err() != nil {
				break
			}
		}
	}

	r.update(func(s *Status) { s.FailedMetrics = append(s.FailedMetrics, failedIDs...) })
	state, detail = "done", fmt.Sprintf("%d 个指标同步完成", len(metrics))
	switch {
	case len(failed) == len(metrics) && len(metrics) > 0:
		state, detail = "failed", "全部失败："+strings.Join(failed, ", ")
	case len(failed) > 0:
		state, detail = "partial", "部分失败："+strings.Join(failed, ", ")
	}
	r.logf("%s", detail)
	return state, detail
}

// 重试成功会清掉数据健康里的上次错误。任务记录保留原因分类，避免写入来源返回的原文。
func syncFailureLabel(name string, err error) string {
	if why := PlainError(err.Error()); why != "同步失败" {
		return name + " · " + why
	}
	if strings.Contains(err.Error(), "empty result") {
		return name + " · 来源返回空数据"
	}
	return name
}

func (r *Runner) finishDailySync(ctx context.Context, id int64, state, detail string, breadthUpdated bool) *Status {
	var date string
	if ctx.Err() == nil {
		r.settleSims(ctx) // 新数据到了：撮合模拟账户的待成交委托
		if state != "failed" {
			r.followSimAccounts(ctx, r.now())
			if candidate := dailySyncDate(r.now()); candidate != "" && r.IsTradingDay(ctx, candidate) {
				date = candidate
			}
		}
	}
	// 结束回调（因子排名等）仍可能写库：回调跑完才释放生命周期登记。
	status := r.finishHeld(id, state, detail)
	defer r.life.release()
	if status.State == "done" || status.State == "partial" {
		r.mu.Lock()
		watcher := r.strategyWatcher
		daily := append([]func(string){}, r.onDailySync...)
		stocksComplete := append([]func(string){}, r.onStocksSyncComplete...)
		r.mu.Unlock()
		now := r.now()
		if watcher != nil {
			watcher.enqueue(now)
		}
		if date != "" {
			if breadthUpdated {
				for _, fn := range stocksComplete {
					fn(date)
				}
			}
			for _, fn := range daily {
				fn(date)
			}
		}
	}
	return status
}

// IsTradingDay 使用本地沪深300 收盘序列判断日期。无任何收盘数据时回退到工作日。
func (r *Runner) IsTradingDay(ctx context.Context, date string) bool {
	day, err := time.ParseInLocation(time.DateOnly, date, ds.Shanghai)
	if err != nil || day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
		return false
	}
	open, err := r.store.IsTradingDay(ctx, date)
	if err != nil {
		log.Printf("交易日检查失败：%v", err)
	}
	return err == nil && open
}

func dailySyncDate(now time.Time) string {
	local := now.In(ds.Shanghai)
	date := local.Format(time.DateOnly)
	if local.Weekday() != time.Saturday && local.Weekday() != time.Sunday && date == ds.LatestFinalDate(now) {
		return date
	}
	return ""
}

// score：按生效参数全量重算得分（几百毫秒，幂等）。
func (r *Runner) score(ctx context.Context, state, detail *string) {
	if ctx.Err() != nil {
		return
	}
	r.update(func(s *Status) { s.Current = "score" })
	// 打分前检查输入完整性：缺什么写进日志，首页与数据页据此说明，而不是只显示“完成”。
	if inputs, err := CheckCoreInputs(ctx, r.store, r.runtime(ctx).hub, r.mkt, r.now(), r.runtime(ctx).hasStocks()); err == nil {
		if summary := inputSummary(inputs); summary != "" {
			r.logf("输入检查：%s", summary)
		}
	}
	res, err := Score(ctx, r.store, r.runtime(ctx).hub, r.mkt, r.now())
	if err != nil {
		r.logf("✗ 打分失败：%v", err)
		if *state == "done" {
			*state = "partial"
		}
		*detail += "；打分失败"
		return
	}
	r.logf("✓ 打分完成：参数 %s，%d 个交易日，最新 %s", res.Version, res.Days, res.Last.Date)
	// V6：收盘打分后留档当天的仓位建议与择时事件（只记最近一个已收盘交易日，重复打分不重复记）。
	if n := RecordScoreSignals(ctx, r.store, r.mkt.ID, res.params, res.days, res.allEvents, r.now()); n > 0 {
		r.logf("✓ 信号表现：记录 %s 的 %d 条信号", res.Last.Date, n)
	}
}

// finish 写入任务结束状态并释放生命周期登记。
func (r *Runner) finish(id int64, state, detail string) *Status {
	status := r.finishHeld(id, state, detail)
	r.life.release()
	return status
}

// finishHeld 与 finish 相同但不释放生命周期登记：调用方在结束回调跑完后自行 r.life.release()。
func (r *Runner) finishHeld(id int64, state, detail string) *Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.jobStopLife != nil {
		r.jobStopLife()
		r.jobStopLife = nil
	}
	finished := r.now()
	if r.jobContext.Err() != nil {
		switch {
		case errors.Is(r.jobContext.Err(), context.DeadlineExceeded):
			state, detail = "failed", "任务执行超时，已提交的数据可继续使用"
		case r.life.Closing():
			state, detail = "canceled", "服务正在关闭，已提交的数据可继续使用"
		default:
			state, detail = "canceled", "任务已取消，已提交的数据可继续使用"
		}
		appendJobLog(r.cur, finished.In(ds.Shanghai).Format("15:04:05 ")+detail)
	}
	if err := r.store.JobFinish(context.Background(), id, state, detail, finished); err != nil {
		log.Printf("任务 %d 写入结束状态失败：%v", id, err)
	}
	r.jobCancel()
	r.jobContext, r.jobCancel = nil, nil
	r.cur.State, r.cur.Current, r.cur.FinishedAt = state, "", finished
	r.cur.CancelRequested, r.cur.Cancelable = false, false
	status := *r.cur
	status.Log = slices.Clone(status.Log)
	return &status
}

// metricFrom 返回一项指标本次同步的起点：full 或本地历史不足 coreMinHistory 个交易日时从 backfill_start 拉起，
// 否则从本地最新日期往前 incrementalOverlap 天增量拉取。
func (r *Runner) metricFrom(ctx context.Context, metric ds.MetricID, full bool) (time.Time, error) {
	from := r.runtime(ctx).start
	if full {
		return from, nil
	}
	cov, err := r.store.Coverage(ctx)
	if err != nil {
		return time.Time{}, err
	}
	count, _, last, _ := metricHistory(cov, metric)
	if count < coreMinHistory || last == "" {
		return from, nil
	}
	t, err := time.Parse(time.DateOnly, last)
	if err != nil {
		return time.Time{}, err
	}
	return t.AddDate(0, 0, -incrementalOverlap), nil
}

func (r *Runner) syncOne(ctx context.Context, m ds.Metric, from, to time.Time, primaryBudget time.Duration) error {
	primaryCtx, cancel := ctx, func() {}
	if primaryBudget > 0 {
		primaryCtx, cancel = context.WithTimeout(ctx, primaryBudget)
	}
	src, pts, err := r.runtime(ctx).hub.Fetch(primaryCtx, m.ID, from, to)
	cancel()
	r.savePartialHistory(ctx, m, err)
	if err != nil && ctx.Err() == nil {
		// 中证官网 / 东财 K 线触发 403 或限流冷却时，自动回退腾讯 / 通达信指数备用源
		if fbSrc, fbPts, fbErr := r.fallbackMetric(ctx, m.ID, from, to); fbErr == nil && len(fbPts) > 0 {
			src, pts, err = fbSrc, fbPts, nil
		} else if fbErr != nil && err != nil {
			err = errors.Join(err, fbErr)
		}
	}
	if err != nil {
		return err
	}
	n, err := r.store.UpsertPoints(ctx, m.ID, src, pts, r.now())
	if err != nil {
		return err
	}
	rangeText := "无新数据"
	if n > 0 {
		rangeText = pts[0].Date + " ~ " + pts[n-1].Date
	}
	r.logf("✓ %s：来自 %s，%d 条（%s）", m.Name, src, n, rangeText)
	r.fillMetricTail(ctx, m, to)
	return nil
}

// savePartialHistory：主源分段拉长历史中途失败（如中证官网被 403）时，先保存已拿到的连续部分，
// 下次同步按本地最新日期续拉，而不是每次都从 2005 年重新请求。
func (r *Runner) savePartialHistory(ctx context.Context, m ds.Metric, err error) {
	var partial *ds.PartialFetchError
	if err == nil || !errors.As(err, &partial) || len(partial.Points) == 0 {
		return
	}
	n, saveErr := r.store.UpsertPoints(context.WithoutCancel(ctx), m.ID, partial.Source, partial.Points, r.now())
	if saveErr != nil {
		r.logf("✗ %s：保存已拿到的部分历史失败：%v", m.Name, saveErr)
		return
	}
	r.logf("… %s：%s 中途失败，已先保存 %d 条（%s ~ %s），下次从断点续拉", m.Name, partial.Source, n, partial.Points[0].Date, partial.Points[len(partial.Points)-1].Date)
}

// fillMetricTail：主源成功但最新日期仍落后于应有交易日时（例如中证全指成交额晚一两天才更新），
// 用备用源补齐尾部。备用源的点按来源单独落库，主源之后补上同一天时按来源优先级覆盖。
func (r *Runner) fillMetricTail(ctx context.Context, m ds.Metric, to time.Time) {
	// 只补收盘价与成交额：PE 的备用源是东财成分股估算（只给最近一天，且 push2 易被封），晚到时由打分的前值填充兜住。
	switch m.ID {
	case ds.CNHS300Close, ds.CNCSIAllAmount:
	default:
		return
	}
	if ctx.Err() != nil {
		return
	}
	last, err := r.store.LastDate(ctx, m.ID)
	day, _ := time.Parse(time.DateOnly, ds.LatestFinalDate(r.now()))
	expected, _ := r.store.PrevTradingDay(ctx, day.AddDate(0, 0, 1).Format(time.DateOnly))
	if err != nil || last == "" || expected == "" || last >= expected {
		return
	}
	from, err := time.Parse(time.DateOnly, last)
	if err != nil {
		return
	}
	src, pts, err := r.fallbackMetric(ctx, m.ID, from.AddDate(0, 0, 1), to)
	if err != nil || len(pts) == 0 {
		return
	}
	n, err := r.store.UpsertPoints(ctx, m.ID, src, pts, r.now())
	if err == nil && n > 0 {
		r.logf("✓ %s：主源只到 %s，用 %s 补齐 %d 条（至 %s）", m.Name, last, src, n, pts[n-1].Date)
	}
}

// fallbackMetric 为易触发 403/限流的核心指数指标提供腾讯 + 通达信多源自动兜底。
func (r *Runner) fallbackMetric(ctx context.Context, id ds.MetricID, from, to time.Time) (string, []ds.Point, error) {
	now := r.now()
	switch id {
	case ds.CNHS300PE:
		pts, err := r.peFallback(ctx, from, to, now)
		return ds.HS300PEFallbackSource, pts, err
	case ds.CNHS300TRClose:
		pts, err := r.estimateHS300TotalReturn(ctx, from, to)
		return ds.HS300TREstimatedSource, pts, err
	case ds.CNHS300Close:
		src, bars, err := r.indexFallback(ctx, "000300", false, from, to, now)
		if err != nil {
			return "", nil, err
		}
		pts := make([]ds.Point, 0, len(bars))
		for _, b := range bars {
			if b.Close > 0 {
				pts = append(pts, ds.Point{Date: b.Date, Value: b.Close})
			}
		}
		return src, pts, nil
	case ds.CNCSIAllAmount:
		// 先试东财中证全指日 K 的成交额（历史长、测试机实测可达），再试通达信。
		var emErr error
		if hub := r.runtime(ctx).hub; hub != nil {
			var pts []ds.Point
			pts, emErr = hub.FetchFrom(ctx, "eastmoney", id, from, to)
			if emErr == nil && len(pts) > 0 {
				return "eastmoney", pts, nil
			}
			if emErr != nil {
				emErr = fmt.Errorf("eastmoney: %w", emErr)
			}
		}
		src, bars, err := r.indexFallback(ctx, "000985", true, from, to, now)
		if err != nil {
			// 通达信没有中证全指：本地成交额缺得太多时，用国证A指的成交额（按接缝日比例对齐）先让温度算出来。
			pts, ok, proxyErr := r.amountProxy(ctx, from, to, now)
			if ok {
				return ds.CSIAllAmountProxySource, pts, nil
			}
			if proxyErr != nil {
				err = errors.Join(err, proxyErr)
			}
		}
		if err != nil {
			return "", nil, errors.Join(emErr, err)
		}
		pts := make([]ds.Point, 0, len(bars))
		for _, b := range bars {
			if b.Amount > 0 {
				pts = append(pts, ds.Point{Date: b.Date, Value: b.Amount})
			}
		}
		return src, pts, nil
	default:
		return "", nil, errors.New("无备用源")
	}
}

// amountProxyStale：其他来源的全市场成交额停在这么多天以前（中证官网长期 403、历史只拉到一半）时才启用国证A指代用。
// 只差几天时不拼接代用值，由每日同步和中证恢复后补齐。
const amountProxyStale = 90 * 24 * time.Hour

// amountProxy 用通达信国证A指（399317）的成交额代替中证全指成交额。两者都覆盖几乎全部 A 股，但比例随年份漂移
// （实测 2010 年约 1.17、2016 年约 1.07、2026 年约 1.02），所以本地已有中证等来源的历史时，按接缝日两者之比缩放，
// 只补接缝日之后的部分，避免序列出现台阶；本地完全没有时原样使用。返回 ok=false 表示不该用代用值（或取不到）。
func (r *Runner) amountProxy(ctx context.Context, from, to, now time.Time) ([]ds.Point, bool, error) {
	cov, err := r.store.Coverage(ctx)
	if err != nil {
		return nil, false, err
	}
	anchorDate, anchorSource := "", ""
	for _, c := range cov {
		if c.Metric == ds.CNCSIAllAmount && c.Source != ds.CSIAllAmountProxySource && c.Count > 0 && c.Last > anchorDate {
			anchorDate, anchorSource = c.Last, c.Source
		}
	}
	fetchFrom := from
	if anchorDate != "" {
		at, err := time.ParseInLocation(time.DateOnly, anchorDate, ds.Shanghai)
		if err != nil || now.Sub(at) < amountProxyStale {
			return nil, false, nil
		}
		if at.Before(fetchFrom) {
			fetchFrom = at
		}
	}
	_, bars, err := r.indexFallback(ctx, ds.CSIAllAmountProxyCode, true, fetchFrom, to, now)
	if err != nil {
		return nil, false, err
	}
	scale := 1.0
	if anchorDate != "" {
		anchor, err := r.store.Series(ctx, ds.CNCSIAllAmount, anchorSource, anchorDate, anchorDate)
		if err != nil || len(anchor) == 0 {
			return nil, false, err
		}
		i := slices.IndexFunc(bars, func(b ds.IndexDailyBar) bool { return b.Date == anchorDate })
		if i < 0 || bars[i].Amount <= 0 {
			return nil, false, fmt.Errorf("国证A指在 %s 没有成交额，无法与本地成交额对齐", anchorDate)
		}
		scale = anchor[0].Value / bars[i].Amount
	}
	pts := make([]ds.Point, 0, len(bars))
	for _, b := range bars {
		if b.Amount > 0 && b.Date > anchorDate {
			pts = append(pts, ds.Point{Date: b.Date, Value: b.Amount * scale})
		}
	}
	return pts, len(pts) > 0, nil
}

// TestStockSource 直接从指定个股数据源取一只证券的日线（插件管理页的测试调用）。
func (r *Runner) TestStockSource(ctx context.Context, name, code, from string) ([]ds.StockBar, error) {
	for _, s := range append(append([]ds.StockSource{}, r.runtime(ctx).stocks...), r.runtime(ctx).funds...) {
		if s.Name() == name {
			return s.Bars(ctx, code, from, "")
		}
	}
	src, err := ds.BuildStock(name, ds.Env{HTTP: &http.Client{Timeout: 60 * time.Second}, Now: r.now})
	if err != nil {
		return nil, fmt.Errorf("个股数据源 %s 未就绪: %w", name, err)
	}
	return src.Bars(ctx, code, from, "")
}
