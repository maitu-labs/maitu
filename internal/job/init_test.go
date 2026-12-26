package job

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// fakeInit 让 Initializer 的各阶段立即返回预设结果，并记录执行顺序。
type fakeInit struct {
	mu      sync.Mutex
	order   []string
	results map[string][]phaseResult // 每次调用依次取一个；取完后返回 done
	block   map[string]bool          // 为 true 的阶段一直等到任务被取消
}

func (f *fakeInit) run(ctx context.Context, key string) phaseResult {
	f.mu.Lock()
	f.order = append(f.order, key)
	block := f.block[key]
	var res phaseResult
	if queue := f.results[key]; len(queue) > 0 {
		res, f.results[key] = queue[0], queue[1:]
	} else {
		res = phaseResult{state: "done", detail: key + " ok"}
	}
	f.mu.Unlock()
	if block {
		<-ctx.Done()
	}
	return res
}

func (f *fakeInit) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.order)
}

func newTestInitializer(t *testing.T, clock *time.Time) (*Initializer, *Runner, *store.Store, *fakeInit) {
	t.Helper()
	r, st, _ := newFastSyncRunner(t, *clock, time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
	r.now = func() time.Time { return *clock }
	in := NewInitializer(r)
	in.logf = t.Logf
	in.stockRest = time.Millisecond
	in.scheduleDue = func(context.Context) bool { return false }
	fake := &fakeInit{results: map[string][]phaseResult{}, block: map[string]bool{}}
	in.run = fake.run
	return in, r, st, fake
}

func stepUntilDone(t *testing.T, in *Initializer, limit int) {
	t.Helper()
	for range limit {
		in.step(t.Context())
		if in.Status(t.Context()).State == InitDone {
			return
		}
	}
	t.Fatalf("initializer did not finish: %+v", in.Status(t.Context()))
}

func phaseState(st InitStatus, key string) InitPhase {
	for _, phase := range st.Phases {
		if phase.Key == key {
			return phase
		}
	}
	return InitPhase{}
}

// 空库自动开始：八个阶段按顺序作为独立任务执行，状态落库。
func TestInitializerAutoStartsOnEmptyCoreAndRunsPhasesInOrder(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	in, _, st, fake := newTestInitializer(t, &clock)
	if !in.Needed(t.Context()) {
		t.Fatal("empty core history must need initialization")
	}
	manual := NewInitializer(in.runner)
	if manual.Status(t.Context()).AutoStarting || manual.autoStart(t.Context()) {
		t.Fatal("auto start must stay off unless enabled (mt serve -schedule=false)")
	}
	in.SetAuto(true)
	if !in.Status(t.Context()).AutoStarting {
		t.Fatal("empty core history with scheduling enabled must wait for automatic startup")
	}
	if !in.autoStart(t.Context()) || in.Status(t.Context()).State != InitRunning {
		t.Fatalf("auto start: %+v", in.Status(t.Context()))
	}
	stepUntilDone(t, in, 14)
	if got := fake.calls(); !slices.Equal(got, []string{"core", "names", "watchlist", "indices", "prep", "stocks", "valuation", "fundamentals", "derived"}) {
		t.Fatalf("order: %v", got)
	}
	jobs, err := st.RecentJobs(t.Context(), 10)
	if err != nil || len(jobs) != 9 || jobs[0].Job != "init-derived" || jobs[1].Job != "init-fundamentals" || jobs[2].Job != "init-valuation" || jobs[4].Job != "init-prep" || jobs[8].Job != "init-core" {
		t.Fatalf("each phase is its own job: %+v %v", jobs, err)
	}
	// 重启后读到“已完成”，不会再次自动开始。
	again := NewInitializer(in.runner)
	again.SetAuto(true)
	if again.autoStart(t.Context()) || again.Status(t.Context()).State != InitDone {
		t.Fatalf("finished initialization must not restart: %+v", again.Status(t.Context()))
	}
}

// 某阶段部分失败不挡住后面的阶段，按退避重试；进程重启后接着做。
func TestInitializerRetriesPartialPhaseAndResumesAfterRestart(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	in, r, _, fake := newTestInitializer(t, &clock)
	fake.results["names"] = []phaseResult{{state: "partial", detail: "名称源 502"}}
	fake.results["stocks"] = []phaseResult{{state: "done", detail: "本片结束", more: true}}
	in.Start(t.Context(), "测试")
	for range 10 {
		in.step(t.Context())
	}
	st := in.Status(t.Context())
	if names := phaseState(st, "names"); names.State != PhasePartial || names.RetryAt == "" || names.Attempts != 1 {
		t.Fatalf("names: %+v", names)
	}
	// 全市场第一片没做完，第二片完成；广度与因子要等全市场结束。
	if got := fake.calls(); !slices.Equal(got, []string{"core", "names", "watchlist", "indices", "prep", "stocks", "stocks", "valuation", "fundamentals", "derived"}) {
		t.Fatalf("order: %v", got)
	}
	if st.State != InitRunning {
		t.Fatalf("names still pending retry: %+v", st)
	}

	// 模拟重启：新的 Initializer 从库里读出进度，到了重试时间只补做名称。
	clock = clock.Add(2 * time.Minute)
	restarted := NewInitializer(r)
	restarted.logf, restarted.run, restarted.scheduleDue = t.Logf, fake.run, func(context.Context) bool { return false }
	stepUntilDone(t, restarted, 5)
	if got := fake.calls(); got[len(got)-1] != "names" || len(got) != 11 {
		t.Fatalf("after restart: %v", got)
	}
	if names := phaseState(restarted.Status(t.Context()), "names"); names.State != PhaseDone {
		t.Fatalf("names after retry: %+v", names)
	}
}

// 任务槽被其他任务占用时等待，不放弃；每日同步到点时全市场分片让路。
func TestInitializerWaitsForBusyRunnerAndDailySync(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	in, r, _, fake := newTestInitializer(t, &clock)
	in.Start(t.Context(), "测试")
	_, id, err := r.begin(t.Context(), "sync")
	if err != nil {
		t.Fatal(err)
	}
	in.step(t.Context())
	if st := in.Status(t.Context()); len(fake.calls()) != 0 || st.Waiting == "" || phaseState(st, "core").State != PhasePending {
		t.Fatalf("busy runner: %v %+v", fake.calls(), st)
	}
	r.finish(id, "done", "")
	due := true
	in.scheduleDue = func(context.Context) bool { return due }
	for range 5 {
		in.step(t.Context())
	}
	if got := fake.calls(); !slices.Equal(got, []string{"core", "names", "watchlist", "indices"}) {
		t.Fatalf("stocks must yield to the daily sync: %v", got)
	}
	due = false
	stepUntilDone(t, in, 6)
}

// 暂停会取消正在执行的初始化任务，继续后从断点接着做。
func TestInitializerPauseAndResume(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	in, r, _, fake := newTestInitializer(t, &clock)
	fake.block["core"] = true
	fake.results["core"] = []phaseResult{{state: "partial", detail: "被取消"}}
	in.Start(t.Context(), "测试")
	done := make(chan struct{})
	go func() { in.step(t.Context()); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if job := r.Current(); job != nil && job.Kind == "init-core" && job.State == "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("init-core job did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if st := in.Pause(t.Context()); st.State != InitPaused {
		t.Fatalf("pause: %+v", st)
	}
	<-done
	st := in.Status(t.Context())
	if st.State != InitPaused || phaseState(st, "core").State != PhasePending || r.Current().State != "canceled" {
		t.Fatalf("after pause: %+v job=%+v", st, r.Current())
	}
	in.step(t.Context()) // 暂停期间不推进
	if len(fake.calls()) != 1 {
		t.Fatalf("paused initializer must not run phases: %v", fake.calls())
	}
	fake.block["core"] = false
	if st := in.Resume(t.Context()); st.State != InitRunning {
		t.Fatalf("resume: %+v", st)
	}
	stepUntilDone(t, in, 14)
	if got := fake.calls(); got[1] != "core" {
		t.Fatalf("core must run again after resume: %v", got)
	}
}

// 没有个股数据源时，全市场相关阶段跳过而不是失败。
func TestInitStocksSkipsWithoutStockSource(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	_, r, _, _ := newTestInitializer(t, &clock)
	for _, res := range []phaseResult{r.initStocks(t.Context(), time.Minute, nil), r.initWatchlist(t.Context()), r.initValuation(t.Context(), time.Minute, nil), r.initFundamentals(t.Context()), r.initDerived(t.Context())} {
		if res.state != PhaseSkipped || res.detail == "" {
			t.Fatalf("want skipped: %+v", res)
		}
	}
}

// 全市场分片在更早阶段快到重试时间、或每日同步快开始时缩短，给它们让路。
func TestStockSliceLimitYieldsToRetriesAndDailySync(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai) // 周四
	in, r, _, _ := newTestInitializer(t, &clock)
	s := NewScheduler(r, nil)
	s.now = func() time.Time { return clock }
	in.SetDailySync(s.NextSync)
	in.Start(t.Context(), "测试")
	in.mu.Lock()
	defer in.mu.Unlock()
	if got := in.stockSliceLimit(t.Context(), 3); got != initStockSlice {
		t.Fatalf("default slice: %v", got)
	}
	in.status.Phases[0].State = PhasePartial
	in.status.Phases[0].RetryAt = clock.Add(2 * time.Minute).UTC().Format(time.RFC3339)
	if got := in.stockSliceLimit(t.Context(), 3); got != 2*time.Minute {
		t.Fatalf("core retry in 2 minutes: %v", got)
	}
	in.status.Phases[0].State, in.status.Phases[0].RetryAt = PhaseDone, ""
	clock = time.Date(2026, 12, 10, 17, 28, 0, 0, ds.Shanghai)
	if got := in.stockSliceLimit(t.Context(), 3); got != time.Minute {
		t.Fatalf("daily sync starts at 17:30, slice ends a minute before: %v", got)
	}
	clock = time.Date(2026, 12, 10, 17, 28, 50, 0, ds.Shanghai)
	if got := in.stockSliceLimit(t.Context(), 3); got != initStockMinSlice {
		t.Fatalf("minimum slice: %v", got)
	}
}

// slowStockSource：前 fast 只立即返回日线，其余一直等到请求被取消（模拟分片到时）。
type slowStockSource struct {
	mu       sync.Mutex
	fast     map[string]bool
	listDown bool
	onBars   func(string, bool)
	blockErr error
}

func (*slowStockSource) Name() string { return "test-slow-stock" }

func (s *slowStockSource) ListStocks(context.Context) ([]ds.Stock, error) {
	s.mu.Lock()
	down := s.listDown
	s.mu.Unlock()
	if down {
		return nil, errors.New("清单源超时")
	}
	return []ds.Stock{{Code: "600001", Kind: ds.KindStock}, {Code: "600002", Kind: ds.KindStock}, {Code: "600003", Kind: ds.KindStock}, {Code: "600004", Kind: ds.KindStock}}, nil
}

func (s *slowStockSource) Bars(ctx context.Context, code, _, _ string) ([]ds.StockBar, error) {
	s.mu.Lock()
	fast := s.fast[code]
	s.mu.Unlock()
	if s.onBars != nil {
		s.onBars(code, fast)
	}
	if !fast {
		<-ctx.Done()
		s.mu.Lock()
		s.blockErr = ctx.Err()
		s.mu.Unlock()
		return nil, ctx.Err()
	}
	return []ds.StockBar{{Date: "2026-12-09", Close: 10, Mult: 1}, {Date: "2026-12-10", Close: 10.5, Mult: 1}}, nil
}

// 单个抓取 worker 到达第一只慢证券时，前面的结果都已交给消费端。
// 由假源发出让路信号，独立的截止时间只负责发现测试本身卡住。
func (s *slowStockSource) runSlice(t *testing.T, ctx context.Context, r *Runner, blocked string, observe func()) phaseResult {
	t.Helper()
	yield := make(chan struct{}, 1)
	var got string
	s.onBars = func(code string, fast bool) {
		if observe != nil {
			observe()
		}
		if !fast {
			got = code
			yield <- struct{}{}
		}
	}
	defer func() { s.onBars = nil }()
	run, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res := r.initStocks(run, time.Minute, yield)
	if got != blocked || run.Err() != nil || !res.more || res.state != "done" {
		t.Fatalf("yield at %q, want %q: %+v (%v)", got, blocked, res, run.Err())
	}
	return res
}

func TestInitStocksSliceDeadline(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	_, r, _, _ := newTestInitializer(t, &clock)
	r.SetStocks([]ds.StockSource{&slowStockSource{}}, 1)
	if res := r.initStocks(t.Context(), time.Nanosecond, nil); !res.more || res.state != "done" || res.progress {
		t.Fatalf("expired slice should resume: %+v", res)
	}
}

// V3：全市场分片到时只停止拉取，已拉到、还没凑满一批（100 只）的日线照样写入，下一片接着做。
func TestInitStocksSliceKeepsFetchedBars(t *testing.T) {
	// 临时库的连接池也要在虚拟时钟内创建和关闭。
	synctest.Test(t, func(t *testing.T) {
		clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
		_, r, st, _ := newTestInitializer(t, &clock)
		src := &slowStockSource{fast: map[string]bool{"600001": true, "600002": true}}
		r.SetStocks([]ds.StockSource{src}, 1)
		// 假时钟只在抓取第三只证券阻塞后前进，覆盖真实的分片截止分支。
		res := r.initStocks(t.Context(), time.Second, nil)
		if !res.more || res.state != "done" || !res.progress || !errors.Is(src.blockErr, context.DeadlineExceeded) {
			t.Fatalf("slice result: %+v, blocked fetch: %v", res, src.blockErr)
		}
		stats, err := st.StockStats(t.Context())
		if err != nil || stats.Stocks != 4 || stats.WithBars != 2 {
			t.Fatalf("bars fetched before the slice ended must be saved: %+v %v", stats, err)
		}
		// 下一片：清单源挂了也不影响，直接沿用本地清单接着回填。
		src.mu.Lock()
		src.listDown = true
		src.fast["600003"], src.fast["600004"] = true, true
		src.mu.Unlock()
		res = r.initStocks(t.Context(), time.Minute, nil)
		if res.state != "done" || res.more {
			t.Fatalf("second slice with the list source down: %+v", res)
		}
		if stats, _ := st.StockStats(t.Context()); stats.WithBars != 4 {
			t.Fatalf("after second slice: %+v", stats)
		}
	})
}

// 全市场日线覆盖不足时不计算广度（避免几十只股票算出的“全市场广度”写进温度）。
func TestInitDerivedNeedsMarketCoverage(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	_, r, _, _ := newTestInitializer(t, &clock)
	src := &slowStockSource{fast: map[string]bool{"600001": true}}
	r.SetStocks([]ds.StockSource{src}, 1)
	src.runSlice(t, t.Context(), r, "600002", nil)
	if res := r.initDerived(t.Context()); res.state != PhaseSkipped || !strings.Contains(res.detail, "1 / 4") {
		t.Fatalf("derived with 25%% coverage: %+v", res)
	}
}

// 全市场阶段只数“连续无进展”的失败：每次失败前有进展，就不会累积到放弃。
func TestInitializerStockFailuresResetOnProgress(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	in, _, _, fake := newTestInitializer(t, &clock)
	for range initMaxAttempts + 2 {
		fake.results["stocks"] = append(fake.results["stocks"], phaseResult{state: "partial", detail: "清单源超时", progress: true})
	}
	in.Start(t.Context(), "测试")
	for range 5 {
		in.step(t.Context()) // core、names、watchlist、indices、prep
	}
	for range initMaxAttempts + 2 {
		in.step(t.Context())
		stocks := phaseState(in.Status(t.Context()), "stocks")
		if stocks.State != PhasePartial || stocks.Attempts != 1 {
			t.Fatalf("stocks after a failure with progress: %+v", stocks)
		}
		clock = clock.Add(2 * time.Minute) // 过了第一次重试的等待
	}
}

// 服务关停取消了正在执行的阶段：不算用户暂停，重启后接着做。
func TestInitializerShutdownIsNotPause(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	in, r, st, fake := newTestInitializer(t, &clock)
	fake.block["core"] = true
	in.Start(t.Context(), "测试")
	done := make(chan struct{})
	go func() { in.step(t.Context()); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if job := r.Current(); job != nil && job.Kind == "init-core" && job.State == "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("init-core job did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	shutdownCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := r.Shutdown(shutdownCtx); err != nil {
		t.Fatal(err)
	}
	<-done
	restarted := NewInitializer(NewRunner(st, nil, r.mkt, time.Now()))
	if s := restarted.Status(t.Context()); s.State != InitRunning || phaseState(s, "core").State != PhasePending {
		t.Fatalf("after shutdown the initializer must resume on restart: %+v", s)
	}
}

// 核心阶段有进展（拉到了新数据）时带上 progress，失败计数不累计。
func TestInitCoreReportsProgress(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	_, r, _, _ := newTestInitializer(t, &clock)
	if res := r.initCore(t.Context()); !res.progress {
		t.Fatalf("first core run fetched history, must report progress: %+v", res)
	}
	if res := r.initCore(t.Context()); res.progress {
		t.Fatalf("nothing new on the second run: %+v", res)
	}
}

// V4：一键修复请全市场分片让路——本片提前结束（稍后继续，不算暂停），已拉到的日线照样写入。
func TestInitStocksYieldEndsSliceEarly(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	in, r, st, _ := newTestInitializer(t, &clock)
	if in.YieldSlot() {
		t.Fatal("no stocks slice running: nothing to yield")
	}
	src := &slowStockSource{fast: map[string]bool{"600001": true}}
	r.SetStocks([]ds.StockSource{src}, 1)
	src.runSlice(t, t.Context(), r, "600002", nil)
	if stats, _ := st.StockStats(t.Context()); stats.WithBars != 1 {
		t.Fatalf("bars fetched before yielding must be saved: %+v", stats)
	}
}

// 版本升级：已完成初始化的实例出现新阶段（个股估值、财报）时只补做这些阶段，不用用户手动触发，也不重跑已完成的阶段。
func TestInitializerUpgradeRunsNewPhasesOnly(t *testing.T) {
	clock := time.Date(2026, 12, 11, 12, 0, 0, 0, ds.Shanghai)
	in, r, st, fake := newTestInitializer(t, &clock)
	old := InitStatus{State: InitDone, StartedAt: "2026-12-10T03:00:00Z", FinishedAt: "2026-12-10T23:34:00Z"}
	for _, key := range []string{"core", "names", "watchlist", "stocks", "derived"} {
		old.Phases = append(old.Phases, InitPhase{Key: key, State: PhaseDone})
	}
	if err := st.SaveJSON(t.Context(), SettingInitState, old); err != nil {
		t.Fatal(err)
	}
	if s := in.Status(t.Context()); s.State != InitRunning || !strings.Contains(s.Reason, "个股估值") || !strings.Contains(s.Reason, "财报") {
		t.Fatalf("upgrade must resume initialization: %+v", s)
	}
	stepUntilDone(t, in, 5)
	if got := fake.calls(); !slices.Equal(got, []string{"indices", "valuation", "fundamentals"}) {
		t.Fatalf("only the new phases run: %v", got)
	}
	// 再次启动：都做过了，保持完成。
	again := NewInitializer(r)
	again.run = fake.run
	if s := again.Status(t.Context()); s.State != InitDone {
		t.Fatalf("after upgrade: %+v", s)
	}
}

// 空库首次初始化的核心阶段做完一轮之前，每日同步让路（CorePending 为真）；做过一轮后不再拦。
func TestInitializerCorePendingGatesDailySync(t *testing.T) {
	clock := time.Date(2026, 12, 10, 18, 0, 0, 0, ds.Shanghai)
	in, _, _, fake := newTestInitializer(t, &clock)
	if in.CorePending(t.Context()) {
		t.Fatal("auto off (-schedule=false): never gate")
	}
	in.SetAuto(true)
	if !in.CorePending(t.Context()) {
		t.Fatal("empty core history about to auto-start must gate the daily sync")
	}
	in.Start(t.Context(), "测试")
	if !in.CorePending(t.Context()) {
		t.Fatal("core phase pending must gate")
	}
	fake.results["core"] = []phaseResult{{state: "partial", detail: "中证官网超时"}}
	in.step(t.Context())
	if got := phaseState(in.Status(t.Context()), "core"); got.State != PhasePartial {
		t.Fatalf("core: %+v", got)
	}
	if in.CorePending(t.Context()) {
		t.Fatal("after one core attempt the daily sync may cut in again")
	}

	// 启动时 autoStart 已决定不开始（例如关了自动初始化），之后核心历史缺了也不能一直拦每日同步。
	t.Run("idle after autoStart decided", func(t *testing.T) {
		idle, _, _, _ := newTestInitializer(t, &clock)
		idle.autoStart(t.Context()) // auto 关：决定不开始
		idle.SetAuto(true)
		if !idle.Needed(t.Context()) || idle.CorePending(t.Context()) {
			t.Fatal("idle after autoStart decided must not gate the daily sync")
		}
	})
}

// roundStockSource 每只证券都只有到 last 为止的日线；每片最多答复 perSlice 只，之后挂到分片结束。
type roundStockSource struct {
	mu       sync.Mutex
	last     string
	perSlice int
	answered int
	calls    map[string]int
	// onBlocked 在本片答复够数、下一只开始挂起时调用一次（模拟这时点了暂停）。
	onBlocked func()
}

func (*roundStockSource) Name() string { return "test-round-stock" }

func (*roundStockSource) ListStocks(context.Context) ([]ds.Stock, error) {
	return []ds.Stock{{Code: "600001", Kind: ds.KindStock}, {Code: "600002", Kind: ds.KindStock}, {Code: "600003", Kind: ds.KindStock}, {Code: "600004", Kind: ds.KindStock}}, nil
}

func (s *roundStockSource) Bars(ctx context.Context, code, _, _ string) ([]ds.StockBar, error) {
	s.mu.Lock()
	blocked := s.perSlice > 0 && s.answered >= s.perSlice
	if !blocked {
		s.answered++
		s.calls[code]++
	}
	hook := s.onBlocked
	if blocked {
		s.onBlocked = nil
	}
	s.mu.Unlock()
	if blocked {
		if hook != nil {
			hook()
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return []ds.StockBar{{Date: "2026-12-08", Close: 10, Mult: 1}, {Date: s.last, Close: 10.5, Mult: 1}}, nil
}

func (s *roundStockSource) nextSlice() {
	s.mu.Lock()
	s.answered = 0
	s.mu.Unlock()
}

func (s *roundStockSource) total() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.calls {
		n += c
	}
	return n
}

// R2-07：周末、节假日新装。日线只到周五，“已到最新”要按最近的开市日判断，不能按自然日把全市场再拉一遍。
func TestInitStocksWeekendDoesNotRefetch(t *testing.T) {
	clock := time.Date(2026, 12, 12, 10, 0, 0, 0, ds.Shanghai) // 周六
	_, r, st, _ := newTestInitializer(t, &clock)
	src := &roundStockSource{last: "2026-12-11", calls: map[string]int{}}
	r.SetStocks([]ds.StockSource{src}, 1)
	if res := r.initStocks(t.Context(), time.Minute, nil); res.state != "done" || res.more {
		t.Fatalf("第一片：%+v", res)
	}
	if stats, _ := st.StockStats(t.Context()); stats.WithBars != 4 || src.total() != 4 {
		t.Fatalf("第一片后：%+v，请求 %d 次", stats, src.total())
	}
	for _, now := range []time.Time{clock, time.Date(2026, 12, 13, 16, 0, 0, 0, ds.Shanghai)} { // 周六上午、周日下午
		clock = now
		if res := r.initStocks(t.Context(), time.Minute, nil); res.state != "done" || res.more {
			t.Fatalf("%s 再跑：%+v", now.Format(time.DateOnly), res)
		}
		if src.total() != 4 {
			t.Fatalf("%s 休市，周五的日线已经齐了，不该再请求：%v", now.Format(time.DateOnly), src.calls)
		}
	}
	if got := r.latestBarDay(t.Context()); got != "2026-12-11" { // 自选同步（syncWatchlist）用的是同一个判断
		t.Fatalf("周日下午应有的最后一天是 %s，应为周五", got)
	}
}

// R2-07：数据源没有目标日的日线（没登记的休市日、整体晚出数）时，一片拉不完全市场也要能收尾：
// 这一轮问过的下一片不再问，不能每片都从头重拉同一批。
func TestInitStocksSlicesFinishWhenNoNewBars(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai) // 周四收盘后，数据源只到周三
	_, r, st, _ := newTestInitializer(t, &clock)
	src := &roundStockSource{last: "2026-12-09", perSlice: 2, calls: map[string]int{}}
	r.SetStocks([]ds.StockSource{src}, 1)
	slice := func() phaseResult {
		t.Helper()
		ctx, id, err := r.begin(t.Context(), "init-stocks")
		if err != nil {
			t.Fatal(err)
		}
		src.nextSlice()
		res := r.initStocks(ctx, 300*time.Millisecond, nil)
		r.finish(id, "done", "")
		return res
	}
	var res phaseResult
	for range 6 {
		if res = slice(); !res.more {
			break
		}
	}
	if res.state != "done" || res.more {
		t.Fatalf("6 片后还没收尾：%+v，请求 %v", res, src.calls)
	}
	if stats, _ := st.StockStats(t.Context()); stats.WithBars != 4 {
		t.Fatalf("收尾时日线不全：%+v", stats)
	}
	for code, n := range src.calls {
		if n != 1 {
			t.Fatalf("%s 这一轮请求了 %d 次，应为 1 次：%v", code, n, src.calls)
		}
	}
	// 一轮做完后记录清掉：下一轮（例如之后的重试）照常再问一遍。
	src.mu.Lock()
	src.perSlice = 0
	src.mu.Unlock()
	if res = slice(); res.state != "done" || res.more || src.total() != 8 {
		t.Fatalf("新的一轮：%+v，请求 %v", res, src.calls)
	}
}

// histStockSource 的每只证券都有 2010 年以来的日线，按 from 返回，并记下每次请求的起点。
type histStockSource struct {
	mu    sync.Mutex
	froms map[string][]string
}

func (*histStockSource) Name() string { return "test-hist-stock" }

func (*histStockSource) ListStocks(context.Context) ([]ds.Stock, error) {
	return []ds.Stock{{Code: "600001", Kind: ds.KindStock}, {Code: "600002", Kind: ds.KindStock}}, nil
}

func (s *histStockSource) Bars(_ context.Context, code, from, to string) ([]ds.StockBar, error) {
	s.mu.Lock()
	s.froms[code] = append(s.froms[code], from)
	s.mu.Unlock()
	var out []ds.StockBar
	for _, d := range []string{"2010-01-04", "2015-06-01", "2020-06-01", "2023-06-01", "2026-12-09", "2026-12-10"} {
		if d >= from && (to == "" || d <= to) {
			out = append(out, ds.StockBar{Date: d, Close: 10, Mult: 1})
		}
	}
	return out, nil
}

// R2-12：全市场回填之前先在个股页打开过一只股票，只取了最近五年。回填不能因为它“已到最新”就跳过，
// 要从头补一遍；补过之后恢复成普通的增量。
func TestStocksBackfillDeepensOnDemandHistory(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	_, r, st, _ := newTestInitializer(t, &clock)
	src := &histStockSource{froms: map[string][]string{}}
	r.SetStocks([]ds.StockSource{src}, 1)
	if err := st.UpsertStockList(t.Context(), []ds.Stock{{Code: "600001", Kind: ds.KindStock}, {Code: "600002", Kind: ds.KindStock}}, clock); err != nil {
		t.Fatal(err)
	}
	// 个股页：最近五年
	if n, err := r.FetchStockRange(t.Context(), "600001", ds.KindStock, "2021-12-10", ""); err != nil || n != 3 {
		t.Fatalf("按需取数：%d %v", n, err)
	}
	if bars, _ := st.StockBars(t.Context(), "600001", ""); len(bars) != 3 || bars[0].Date != "2023-06-01" {
		t.Fatalf("按需取数后：%+v", bars)
	}
	if res := r.initStocks(t.Context(), time.Minute, nil); res.state != "done" || res.more {
		t.Fatalf("回填：%+v", res)
	}
	for _, code := range []string{"600001", "600002"} {
		bars, err := st.StockBars(t.Context(), code, "")
		if err != nil || len(bars) != 6 || bars[0].Date != "2010-01-04" {
			t.Fatalf("%s 回填后应有 2010 年以来的 6 根：%+v %v", code, bars, err)
		}
	}
	if got := src.froms["600001"]; len(got) != 2 || got[1] != stockFetchFrom {
		t.Fatalf("600001 的请求起点 %v，第二次应从 %s 取", got, stockFetchFrom)
	}
	// 补过之后：已到最新就不再请求
	if res := r.initStocks(t.Context(), time.Minute, nil); res.state != "done" || len(src.froms["600001"]) != 2 || len(src.froms["600002"]) != 1 {
		t.Fatalf("补完再跑：%+v %v", res, src.froms)
	}
	// 取全之后再按需取最近一段
	if _, err := r.FetchStockRange(t.Context(), "600001", ds.KindStock, "2026-12-01", ""); err != nil {
		t.Fatal(err)
	}
	if list, _ := st.StockList(t.Context()); len(list) < 2 || list[0].Shallow() {
		t.Fatalf("取全之后的按需增量不该把它标回只有近期一段：%+v", list)
	}
	// 老库里早就被截短、程序认不出来的：手动标记后，下一次全市场同步从头取
	if n, err := st.MarkHistoryShallow(t.Context(), []string{"600002"}); err != nil || n != 1 {
		t.Fatalf("手动标记：%d %v", n, err)
	}
	if err := r.syncStocks(r.withRuntime(t.Context())); err != nil {
		t.Fatal(err)
	}
	if got := src.froms["600002"]; len(got) != 2 || got[1] != stockFetchFrom {
		t.Fatalf("标记后的全市场同步应从 %s 取：%v", stockFetchFrom, got)
	}
	if list, _ := st.StockList(t.Context()); list[1].Shallow() {
		t.Fatalf("从头取过之后不该还是只有近期一段：%+v", list[1])
	}
}

// #284 复审：极速同步（自选、持仓）只有几秒，遇到只有近期一段的证券也只补最近几天，不从头取；
// 补历史交给首次初始化和全市场同步。
func TestWatchlistSyncOnlyCatchesUpShallowCodes(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	_, r, st, _ := newTestInitializer(t, &clock)
	src := &histStockSource{froms: map[string][]string{}}
	r.SetStocks([]ds.StockSource{src}, 1)
	if err := st.UpsertStockList(t.Context(), []ds.Stock{{Code: "600001", Kind: ds.KindStock}}, clock); err != nil {
		t.Fatal(err)
	}
	if err := st.WatchStock(t.Context(), store.SecStock, "600001", clock); err != nil {
		t.Fatal(err)
	}
	// 个股页按需取了最近五年
	if _, err := r.FetchStockRange(t.Context(), "600001", ds.KindStock, "2021-12-10", ""); err != nil {
		t.Fatal(err)
	}
	clock = time.Date(2026, 12, 11, 16, 0, 0, 0, ds.Shanghai) // 第二天收盘后
	src.mu.Lock()
	src.froms = map[string][]string{}
	src.mu.Unlock()
	if err := r.syncWatchlist(r.withRuntime(t.Context()), t.Context()); err != nil {
		t.Fatal(err)
	}
	got := src.froms["600001"]
	if len(got) != 1 || got[0] < "2026-11-01" {
		t.Fatalf("极速同步对只有近期一段的证券应只回看十几天：%v", got)
	}
	list, _ := st.StockList(t.Context())
	if i := slices.IndexFunc(list, func(x store.StockInfo) bool { return x.Code == "600001" }); i < 0 || !list[i].Shallow() {
		t.Fatalf("仍记为只有近期一段，留给全市场同步补：%+v", list)
	}
}

type builtinHistSource struct{ *histStockSource }

func (builtinHistSource) Name() string { return "tdx" }

// 内置源没有北交所日线：自选里有北交所股票时，极速同步不去问，也不因为它一直没有日线而每次都当成“要补历史”。
func TestWatchlistSyncSkipsBeijingSharesOnBuiltinSources(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	_, r, st, _ := newTestInitializer(t, &clock)
	src := &histStockSource{froms: map[string][]string{}}
	r.SetStocks([]ds.StockSource{builtinHistSource{src}}, 1)
	bars := map[string][]ds.StockBar{}
	var codes []string
	for _, etf := range store.CoreThemeETFs() {
		bars[etf.Code] = []ds.StockBar{{Date: "2026-12-10", Close: 1, Mult: 1}}
		codes = append(codes, etf.Code)
	}
	if err := st.EnsureStocks(t.Context(), codes, clock); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(t.Context(), "test", bars); err != nil {
		t.Fatal(err)
	}
	if err := st.WatchStock(t.Context(), store.SecStock, "920121", clock); err != nil {
		t.Fatal(err)
	}
	ctx := r.withRuntime(t.Context())
	if r.watchlistNeedsHistory(ctx) {
		t.Fatal("内置源给不出北交所日线，不该当成要补历史")
	}
	if err := r.syncWatchlist(ctx, t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := src.froms["920121"]; len(got) != 0 {
		t.Fatalf("不该问内置源：%v", got)
	}
	// 换成外部个股插件就照旧去取
	r.SetStocks([]ds.StockSource{src}, 1)
	if ctx = r.withRuntime(t.Context()); !r.watchlistNeedsHistory(ctx) {
		t.Fatal("外部插件可能有北交所日线")
	}
}

// R2-07 复审：取到日线的证券要等这一批写成功才记“这一轮问过”。暂停（任务被取消）时这一批没落库，
// 继续之后要重新取，不能跳过它们、缺着数报完成。
func TestInitStocksRefetchesBarsLostToPause(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	_, r, st, _ := newTestInitializer(t, &clock)
	src := &roundStockSource{last: "2026-12-09", perSlice: 2, calls: map[string]int{}}
	r.SetStocks([]ds.StockSource{src}, 1)
	ctx, id, err := r.begin(t.Context(), "init-stocks")
	if err != nil {
		t.Fatal(err)
	}
	src.onBlocked = func() { _ = r.Cancel(id) } // 取到 2 只、还没凑满一批时暂停
	res := r.initStocks(ctx, time.Minute, nil)
	r.finish(id, "canceled", "")
	if stats, _ := st.StockStats(t.Context()); stats.WithBars != 0 {
		t.Fatalf("暂停时这一批不该落库（落库用的是任务自己的 ctx）：%+v %+v", stats, res)
	}
	// 继续
	src.mu.Lock()
	src.perSlice = 0
	src.mu.Unlock()
	ctx, id, err = r.begin(t.Context(), "init-stocks")
	if err != nil {
		t.Fatal(err)
	}
	res = r.initStocks(ctx, time.Minute, nil)
	r.finish(id, "done", "")
	if stats, _ := st.StockStats(t.Context()); res.state != "done" || res.more || stats.WithBars != 4 {
		t.Fatalf("继续之后应把没落库的重新取回来：%+v %+v，请求 %v", res, stats, src.calls)
	}
	if src.calls["600001"] != 2 || src.calls["600002"] != 2 || src.calls["600003"] != 1 || src.calls["600004"] != 1 {
		t.Fatalf("没落库的 2 只应各再取一次：%v", src.calls)
	}
}

// R2-07 复审：整批写库失败时同样不记，下一片重新取。
func TestInitStocksRefetchesAfterSaveFailure(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	_, r, st, _ := newTestInitializer(t, &clock)
	src := &roundStockSource{last: "2026-12-09", calls: map[string]int{}}
	r.SetStocks([]ds.StockSource{src}, 1)
	list, _ := src.ListStocks(t.Context()) // 清单先入库，下面直接用本地清单
	if err := r.saveStockList(t.Context(), list); err != nil {
		t.Fatal(err)
	}
	ctx, id, err := r.begin(t.Context(), "init-stocks")
	if err != nil {
		t.Fatal(err)
	}
	broken, cancel := context.WithCancel(ctx)
	cancel() // 落库用的 ctx 已失效：4 只都取到了，写库失败
	if err := r.syncStocksWith(ctx, broken, true); err == nil {
		t.Fatal("写库失败应返回错误")
	}
	if stats, _ := st.StockStats(t.Context()); stats.WithBars != 0 || src.total() != 4 {
		t.Fatalf("写库失败后：%+v，请求 %v", stats, src.calls)
	}
	// 下一片：重新取，写成功
	if err := r.syncStocksWith(ctx, ctx, true); err != nil {
		t.Fatal(err)
	}
	r.finish(id, "done", "")
	if stats, _ := st.StockStats(t.Context()); stats.WithBars != 4 || src.total() != 8 {
		t.Fatalf("重试后应 4 只都有日线、各取两次：%+v %v", stats, src.calls)
	}
}

// R2-18：阶段已经选好、还没占到任务槽时点了暂停，这个阶段不能再启动。
func TestInitializerPauseBeforePhaseBegins(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	in, r, _, fake := newTestInitializer(t, &clock)
	in.Start(t.Context(), "测试")
	in.beforeBegin = func() { in.Pause(t.Context()) }
	in.step(t.Context())
	if calls := fake.calls(); len(calls) != 0 {
		t.Fatalf("暂停之后阶段仍然启动了：%v", calls)
	}
	if cur := r.Current(); cur != nil && cur.State == "running" {
		t.Fatalf("暂停之后还有任务在跑：%+v", cur)
	}
	st := in.Status(t.Context())
	if st.State != InitPaused || phaseState(st, "core").State != PhasePending {
		t.Fatalf("状态：%+v", st)
	}
	// 继续之后照常从这个阶段做起
	in.beforeBegin = nil
	in.Resume(t.Context())
	in.step(t.Context())
	if calls := fake.calls(); len(calls) != 1 || calls[0] != "core" {
		t.Fatalf("继续之后：%v", calls)
	}
}

// R2-18：暂停后马上点继续，被取消的旧阶段晚一步收尾，不能把“进行中”改回“已暂停”。
func TestInitializerResumeWhileCanceledPhaseFinishes(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	in, _, _, fake := newTestInitializer(t, &clock)
	started, release := make(chan struct{}), make(chan struct{})
	first := true
	in.run = func(ctx context.Context, key string) phaseResult {
		if first {
			first = false
			close(started)
			<-ctx.Done() // 被暂停取消
			<-release    // 收尾慢了一步：这期间用户点了继续
			return phaseResult{state: "partial", detail: "已取消"}
		}
		return fake.run(ctx, key)
	}
	in.Start(t.Context(), "测试")
	done := make(chan struct{})
	go func() { in.step(t.Context()); close(done) }()
	<-started
	if st := in.Pause(t.Context()); st.State != InitPaused {
		t.Fatalf("暂停：%+v", st)
	}
	if st := in.Resume(t.Context()); st.State != InitRunning {
		t.Fatalf("继续：%+v", st)
	}
	close(release)
	<-done
	st := in.Status(t.Context())
	if st.State != InitRunning || phaseState(st, "core").State != PhasePending {
		t.Fatalf("旧阶段收尾后应仍在进行、核心阶段重新排队：%+v", st)
	}
	stepUntilDone(t, in, 20)
}

// 没有点过继续时，取消仍然让整体暂停（在任务进度里点取消也是这条路）。
func TestInitializerCancelFromTasksStillPauses(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	in2, r2, _, fake2 := newTestInitializer(t, &clock)
	fake2.block["core"] = true
	in2.Start(t.Context(), "测试")
	done2 := make(chan struct{})
	go func() { in2.step(t.Context()); close(done2) }()
	for range 5000 {
		if cur := r2.Current(); cur != nil && cur.State == "running" {
			if err := r2.Cancel(cur.ID); err != nil {
				t.Fatal(err)
			}
			break
		}
		time.Sleep(time.Millisecond)
	}
	<-done2
	if st := in2.Status(t.Context()); st.State != InitPaused {
		t.Fatalf("在任务进度里取消后应暂停：%+v", st)
	}
}

func TestInitializerSnapshotMatchesStatus(t *testing.T) {
	now := time.Now()
	in, _, _, _ := newTestInitializer(t, &now)
	ctx := t.Context()
	in.load(ctx)
	for _, state := range []string{InitIdle, InitRunning, InitPaused, InitDone} {
		in.status.State, in.current = state, "stocks"
		full, got := in.Status(ctx), in.Snapshot(ctx)
		if got.State != full.State || got.Current != full.Current || len(got.Phases) != len(full.Phases) {
			t.Fatalf("snapshot = %+v, status = %+v", got, full)
		}
		for i, p := range full.Phases {
			q := got.Phases[i]
			if p.Key != q.Key || p.Label != q.Label || p.State != q.State {
				t.Fatalf("phase = %+v, want %+v", q, p)
			}
		}
		got.Phases[0].State = "changed"
		if in.Snapshot(ctx).Phases[0].State == "changed" {
			t.Fatal("snapshot shares mutable phases")
		}
	}
}

func TestInitializerSnapshotSkipsProgressChecks(t *testing.T) {
	now := time.Now()
	in, _, st, _ := newTestInitializer(t, &now)
	boards := NewTDXBoardSyncer(st)
	in.SetBoards(boards)
	in.load(t.Context())
	in.status.State = InitDone
	// Needed 每次调用 CheckCoreInputs 时取一次当前时间，Progress 同理。
	core, board := 0, 0
	in.now = func() time.Time { core++; return now }
	boards.now = func() time.Time { board++; return now }
	in.Status(t.Context())
	if core != 1 || board != 1 {
		t.Fatalf("full checks: core=%d board=%d", core, board)
	}
	core, board = 0, 0
	in.Snapshot(t.Context())
	if core != 0 || board != 0 {
		t.Fatalf("snapshot checks: core=%d board=%d", core, board)
	}
}

// 选股预备的 60 分钟时限从它第一次开始算：分片返回后再进来、进程重启后，这个时间都不变。
func TestInitPrepStartTimeSurvivesSlicesAndRestart(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	in, r, st, fake := newTestInitializer(t, &clock)
	fake.results["prep"] = []phaseResult{{state: "done", more: true, progress: true}, {state: "done", more: true, progress: true}}
	in.Start(t.Context(), "测试")
	for range 5 {
		in.step(t.Context()) // core、names、watchlist、indices、prep 的第一片
	}
	first := in.phaseStarted("prep")
	if !first.Equal(clock) || phaseState(in.Status(t.Context()), "prep").State == PhaseDone {
		t.Fatalf("预备第一片之后：开始时间 %v，状态 %+v", first, phaseState(in.Status(t.Context()), "prep"))
	}
	clock = clock.Add(10 * time.Minute)
	in.step(t.Context()) // 第二片
	if got := in.phaseStarted("prep"); !got.Equal(first) {
		t.Fatalf("第二片不该刷新开始时间：%v → %v", first, got)
	}
	clock = clock.Add(10 * time.Minute)
	restarted := NewInitializer(NewRunner(st, nil, r.mkt, clock))
	restarted.Status(t.Context()) // 从库里读回状态（执行阶段之前总会先读）
	if got := restarted.phaseStarted("prep"); !got.Equal(first) {
		t.Fatalf("重启后开始时间应还是第一次开始的时间：%v → %v", first, got)
	}
}
