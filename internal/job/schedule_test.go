package job

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/market"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
	"market-thermometer/internal/strategy/registry"
)

type schedProbe struct {
	syncs, coreSyncs, dispatches int
	syncErr                      error
	have, degraded               bool
	dispatchErr                  error
	logs                         []string
}

func newTestScheduler(t *testing.T, clock *time.Time) (*Scheduler, *schedProbe) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	pr := &schedProbe{}
	s := NewScheduler(NewRunner(st, nil, market.CN, time.Now()), nil)
	s.now = func() time.Time { return *clock }
	s.logf = func(f string, a ...any) { pr.logs = append(pr.logs, fmt.Sprintf(f, a...)) }
	s.sync = func(context.Context) error { pr.syncs++; return pr.syncErr }
	s.syncCore = func(context.Context) error { pr.syncs++; pr.coreSyncs++; return pr.syncErr }
	s.complete = func(context.Context, string) (bool, bool, error) { return pr.have, pr.degraded, nil }
	s.dispatch = func(context.Context) (PushReport, error) { pr.dispatches++; return PushReport{}, pr.dispatchErr }
	s.weeklyFundamentals = func(context.Context) error { return nil }
	s.firstGlobals = func(context.Context) error { return nil }
	return s, pr
}

func TestFirstBackfillRunsOnlyOnceAfterBothSyncs(t *testing.T) {
	const day = "2026-12-01"
	clock := at(day, "18:00")
	s, _ := newTestScheduler(t, &clock)
	ctx := t.Context()
	st := s.runner.store
	var attempts []string
	s.weeklyFundamentals = func(context.Context) error { attempts = append(attempts, "fundamentals"); return nil }
	s.firstGlobals = func(context.Context) error { attempts = append(attempts, "global-indices"); return nil }
	set := func(key, value string) {
		t.Helper()
		if err := st.SetSetting(ctx, key, value); err != nil {
			t.Fatal(err)
		}
	}
	set(settingFastSuccess, day)
	s.tickFirstBackfill(ctx, day)
	if len(attempts) != 0 {
		t.Fatalf("ran before full-market sync: %v", attempts)
	}
	set(settingStocksSuccess, day)
	set(SettingFirstBackfill, "off")
	s.tickFirstBackfill(ctx, day)
	if len(attempts) != 0 {
		t.Fatalf("ran while disabled: %v", attempts)
	}
	set(SettingFirstBackfill, "on")
	s.tickFirstBackfill(ctx, day)
	s.tickFirstBackfill(ctx, day)
	if fmt.Sprint(attempts) != "[fundamentals global-indices]" {
		t.Fatalf("first backfill attempts: %v", attempts)
	}
}

func TestFirstBackfillFailureDoesNotMarkDone(t *testing.T) {
	const day = "2026-12-01"
	clock := at(day, "18:00")
	s, _ := newTestScheduler(t, &clock)
	ctx := t.Context()
	st := s.runner.store
	for _, key := range []string{settingFastSuccess, settingStocksSuccess, SettingFirstBackfill} {
		if err := st.SetSetting(ctx, key, map[string]string{settingFastSuccess: day, settingStocksSuccess: day, SettingFirstBackfill: "on"}[key]); err != nil {
			t.Fatal(err)
		}
	}
	s.weeklyFundamentals = func(context.Context) error { return errors.New("temporary failure") }
	s.tickFirstBackfill(ctx, day)
	if done, err := st.Setting(ctx, SettingFirstBackfill+".fundamentals.done"); err != nil || done != "" {
		t.Fatalf("failed backfill marked done: %q %v", done, err)
	}
}

func TestFirstBackfillCancellationSkipsTheRestOfTheDay(t *testing.T) {
	const day = "2026-12-01"
	clock := at(day, "18:00")
	s, _ := newTestScheduler(t, &clock)
	ctx := t.Context()
	st := s.runner.store
	for key, value := range map[string]string{settingFastSuccess: day, settingStocksSuccess: day, SettingFirstBackfill: "on"} {
		if err := st.SetSetting(ctx, key, value); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	s.weeklyFundamentals = func(context.Context) error { calls++; return ErrJobCanceled }
	s.tickFirstBackfill(ctx, day)
	s.tickFirstBackfill(ctx, day)
	if calls != 1 {
		t.Fatalf("canceled backfill retried same day: %d", calls)
	}
	if canceled, err := st.Setting(ctx, SettingFirstBackfill+".fundamentals.done.canceled"); err != nil || canceled != day {
		t.Fatalf("cancel marker = %q err=%v", canceled, err)
	}
}

func TestFirstBackfillTimeoutCountsTowardTotalFailureLimit(t *testing.T) {
	const day = "2026-12-01"
	clock := at(day, "18:00")
	s, _ := newTestScheduler(t, &clock)
	s.firstBackfillTimeout = time.Millisecond
	ctx := t.Context()
	st := s.runner.store
	for key, value := range map[string]string{settingFastSuccess: day, settingStocksSuccess: day, SettingFirstBackfill: "on"} {
		if err := st.SetSetting(ctx, key, value); err != nil {
			t.Fatal(err)
		}
	}
	s.weeklyFundamentals = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	s.tickFirstBackfill(ctx, day)
	if retry, err := st.Setting(ctx, SettingFirstBackfill+".fundamentals.done.retry"); err != nil || retry != day+":1" {
		t.Fatalf("retry marker = %q err=%v", retry, err)
	}
	if failures, err := st.Setting(ctx, SettingFirstBackfill+".fundamentals.done.failures"); err != nil || failures != "1" {
		t.Fatalf("failure total = %q err=%v", failures, err)
	}
	if err := st.SetSetting(ctx, SettingFirstBackfill+".fundamentals.done.failures", "3"); err != nil {
		t.Fatal(err)
	}
	calls := 0
	s.weeklyFundamentals = func(context.Context) error { calls++; return nil }
	s.tickFirstBackfill(ctx, day)
	if calls != 0 {
		t.Fatal("total failure limit did not stop automatic retry")
	}
}

func TestFirstBackfillRunnerTimeoutCountsAsFailure(t *testing.T) {
	const day = "2026-12-01"
	clock := at(day, "18:00")
	s, _ := newTestScheduler(t, &clock)
	s.firstBackfillTimeout = time.Millisecond
	ctx := t.Context()
	st := s.runner.store
	for key, value := range map[string]string{settingFastSuccess: day, settingStocksSuccess: day, SettingFirstBackfill: "on"} {
		if err := st.SetSetting(ctx, key, value); err != nil {
			t.Fatal(err)
		}
	}
	s.weeklyFundamentals = func(parent context.Context) error {
		jobCtx, id, err := s.runner.begin(parent, "fundamental")
		if err != nil {
			return err
		}
		<-jobCtx.Done()
		if status := s.runner.finish(id, "done", "fixture"); status.State == "canceled" {
			return ErrJobCanceled
		}
		return nil
	}
	s.tickFirstBackfill(ctx, day)
	failures, err := st.Setting(ctx, SettingFirstBackfill+".fundamentals.done.failures")
	if err != nil || failures != "1" {
		t.Fatalf("runner timeout failure total = %q err=%v", failures, err)
	}
}

func at(day, hhmm string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", day+" "+hhmm, ds.Shanghai)
	if err != nil {
		panic(err)
	}
	return t
}

func TestFullMarketFailuresRetryThreeTimes(t *testing.T) {
	ctx := t.Context()
	clock := at("2026-12-01", "18:00")
	s, _ := newTestScheduler(t, &clock)
	var calls int
	s.syncStocks = func(context.Context) error { calls++; return errors.New("fixture network failure") }
	if err := s.runner.store.SetSetting(ctx, settingFullStocksDue, clock.Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	s.tickStocks(ctx)
	firstDue, err := s.runner.store.Setting(ctx, settingFullStocksDue)
	if err != nil || firstDue != clock.Add(30*time.Minute).Format(time.RFC3339Nano) {
		t.Errorf("first retry time %q: %v", firstDue, err)
	}
	for range 4 {
		clock = clock.Add(30 * time.Minute)
		s.tickStocks(ctx)
	}
	if done, _ := s.runner.store.Setting(ctx, settingFullStocksDone); calls != 4 || done != "" {
		t.Fatalf("got %d attempts and success marker %q", calls, done)
	}
}

func TestFullMarketDueSurvivesMidnight(t *testing.T) {
	ctx := t.Context()
	clock := at("2026-12-01", "23:59")
	s, probe := newTestScheduler(t, &clock)
	probe.have = true
	if err := s.runner.store.SetSetting(ctx, SettingScheduleDeadline, "23:59"); err != nil {
		t.Fatal(err)
	}
	var calls int
	s.syncStocks = func(context.Context) error { calls++; return nil }
	s.tick(ctx)
	s.tickStocks(ctx)
	due := clock.Add(fullStocksDelay)
	clock = clock.Add(15 * time.Second)
	if err := s.queueStocks(ctx, "2026-12-01"); err != nil {
		t.Fatal(err)
	}
	clock = due
	s.tickStocks(ctx)
	s.tickStocks(ctx)
	if calls != 1 {
		t.Fatalf("got %d attempts for the queued trading day, want one", calls)
	}
	clock = at("2026-12-02", "17:00")
	if err := s.queueStocks(ctx, "2026-12-02"); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(fullStocksDelay)
	s.tickStocks(ctx)
	if calls != 2 {
		t.Fatalf("next trading day should queue a new full-market sync, got %d calls", calls)
	}
}

func TestDailySyncDoesNotRunCloseHooksOnWeekdayHoliday(t *testing.T) {
	ctx := t.Context()
	clock := at("2026-10-07", "18:00")
	s, _ := newTestScheduler(t, &clock)
	r := s.runner
	r.now = func() time.Time { return clock }
	if _, err := r.store.UpsertPoints(ctx, ds.CNHS300Close, "fixture", []ds.Point{{Date: "2026-09-30", Value: 4000}}, clock); err != nil {
		t.Fatal(err)
	}
	var called []string
	r.OnDailySync(func(date string) { called = append(called, date) })
	jobCtx, id, err := r.begin(ctx, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	r.finishDailySync(jobCtx, id, "done", "fixture", false)
	if len(called) != 0 {
		t.Fatalf("close hooks ran on holiday: %v", called)
	}
}

func TestDailySyncOnlyRunsStockRankingAfterBreadthUpdate(t *testing.T) {
	ctx := t.Context()
	clock := at("2026-12-02", "18:00")
	s, _ := newTestScheduler(t, &clock)
	r := s.runner
	r.now = func() time.Time { return clock }
	var called []string
	r.OnStocksSyncComplete(func(date string) { called = append(called, date) })
	jobCtx, id, err := r.begin(ctx, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	r.finishDailySync(jobCtx, id, "partial", "stocks failed", false)
	if len(called) != 0 {
		t.Fatalf("stock ranking callback ran without breadth update: %v", called)
	}
	jobCtx, id, err = r.begin(ctx, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	r.finishDailySync(jobCtx, id, "done", "stocks updated", true)
	if len(called) != 1 || called[0] != "2026-12-02" {
		t.Fatalf("stock ranking callback = %v, want one callback for the trading date", called)
	}
}

func TestSchedulerRetryUntilComplete(t *testing.T) {
	ctx := context.Background()
	clock := at("2026-11-25", "17:00") // 周三
	s, pr := newTestScheduler(t, &clock)

	s.tick(ctx) // 17:30 之前不动
	if pr.syncs != 0 {
		t.Fatalf("ran before start: %d", pr.syncs)
	}
	clock = at("2026-11-25", "17:30")
	s.tick(ctx) // 第一次：数据不完整 → 30 分钟后重试
	if pr.syncs != 1 || pr.dispatches != 0 {
		t.Fatalf("first: %+v", pr)
	}
	clock = at("2026-11-25", "17:45")
	s.tick(ctx) // 未到重试时间
	if pr.syncs != 1 {
		t.Fatalf("retried too early: %d", pr.syncs)
	}
	clock = at("2026-11-25", "18:00")
	pr.have = true
	s.tick(ctx) // 完整 → 推送并标记完成
	if pr.syncs != 2 || pr.dispatches != 1 {
		t.Fatalf("complete: %+v", pr)
	}
	clock = at("2026-11-25", "19:00")
	s.tick(ctx) // 当天不再重复
	if pr.syncs != 2 || pr.dispatches != 1 {
		t.Fatalf("ran twice: %+v", pr)
	}
	// 重启后（新的 Scheduler、同一个库）也不重复
	s2 := NewScheduler(s.runner, nil)
	s2.now, s2.sync = s.now, func(context.Context) error { pr.syncs++; return nil }
	s2.tick(ctx)
	if pr.syncs != 2 {
		t.Fatalf("ran after restart: %d", pr.syncs)
	}
	// 第二天重新开始
	clock = at("2026-11-26", "17:31")
	s.tick(ctx)
	if pr.syncs != 3 || pr.dispatches != 2 {
		t.Fatalf("next day: %+v", pr)
	}
}

func TestSchedulerDeadline(t *testing.T) {
	ctx := context.Background()
	clock := at("2026-10-15", "21:59") // 周四，交易日历未标休市
	s, pr := newTestScheduler(t, &clock)
	s.tick(ctx)
	clock = at("2026-10-15", "22:00")
	s.tick(ctx) // 截止：没有当日数据 → 视为非交易日，不推送
	if pr.syncs != 2 || pr.dispatches != 0 {
		t.Fatalf("no data at deadline: %+v", pr)
	}
	clock = at("2026-10-15", "23:00")
	s.tick(ctx)
	if pr.syncs != 2 {
		t.Fatalf("ran after deadline: %+v", pr)
	}

	// 截止时有当日数据但降级：照常推送
	clock = at("2026-10-16", "22:00")
	pr.have, pr.degraded = true, true
	s.tick(ctx)
	if pr.dispatches != 1 {
		t.Fatalf("degraded final: %+v", pr)
	}
}

func TestSchedulerWeekendBusyAndPushRetry(t *testing.T) {
	ctx := context.Background()
	clock := at("2026-11-28", "18:00") // 周六
	s, pr := newTestScheduler(t, &clock)
	s.tick(ctx)
	if pr.syncs != 0 {
		t.Fatalf("weekend: %+v", pr)
	}
	clock = at("2026-11-27", "17:30") // 周五：有手动任务在运行
	pr.syncErr = ErrBusy
	s.tick(ctx)
	if pr.syncs != 1 || pr.dispatches != 0 {
		t.Fatalf("busy: %+v", pr)
	}
	// 30 分钟后：数据完整，但推送全部失败 → 继续重试
	clock = at("2026-11-27", "18:00")
	pr.syncErr, pr.have, pr.dispatchErr = nil, true, errors.New("all channels failed")
	s.tick(ctx)
	if pr.dispatches != 1 {
		t.Fatalf("push fail: %+v", pr)
	}
	clock = at("2026-11-27", "18:30")
	pr.dispatchErr = nil
	s.tick(ctx)
	if pr.dispatches != 2 {
		t.Fatalf("push retry: %+v", pr)
	}
	clock = at("2026-11-27", "19:00")
	s.tick(ctx)
	if pr.dispatches != 2 {
		t.Fatalf("after success: %+v", pr)
	}
}

type eveningCloseSource struct{}

func (eveningCloseSource) Name() string            { return "test-evening-close" }
func (eveningCloseSource) Provides() []ds.MetricID { return []ds.MetricID{ds.CNHS300Close} }
func (eveningCloseSource) Fetch(context.Context, ds.MetricID, time.Time, time.Time) ([]ds.Point, error) {
	return []ds.Point{{Date: "2026-11-30", Value: 4000}, {Date: "2026-12-01", Value: 4100}}, nil
}

type eveningStockSource struct {
	mu    sync.Mutex
	shown []string
	lists int
}

func (*eveningStockSource) Name() string { return "test-evening-stocks" }

func (s *eveningStockSource) ListStocks(context.Context) ([]ds.Stock, error) {
	s.lists++
	return []ds.Stock{{Code: "600001", Kind: ds.KindStock}, {Code: "600000", Kind: ds.KindStock}}, nil
}

func (s *eveningStockSource) Bars(_ context.Context, code, _, _ string) ([]ds.StockBar, error) {
	s.mu.Lock()
	s.shown = append(s.shown, code)
	s.mu.Unlock()
	return []ds.StockBar{{Date: "2026-12-01", Close: 10, Mult: 1}}, nil
}

func TestSchedulerAt19UpdatesPrioritySecuritiesBeforeFullMarket(t *testing.T) {
	ctx := t.Context()
	clock := at("2026-12-01", "19:00")
	probe, _ := newTestScheduler(t, &clock)
	r := probe.runner
	r.now = func() time.Time { return clock }
	if err := r.store.SetSetting(ctx, SettingFirstBackfill, "off"); err != nil {
		t.Fatal(err)
	}
	primary := eveningCloseSource{}
	ds.Register(primary.Name(), func(ds.Env) (ds.Source, error) { return primary, nil })
	t.Cleanup(func() { ds.Unregister(primary.Name()) })
	hub, err := ds.NewHub(ds.Env{}, []string{primary.Name()}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	stocks := &eveningStockSource{}
	r.ConfigureRuntime(hub, r.runtimeCfg.Load().start, []ds.StockSource{stocks}, nil, 6, false, nil)
	var invalidated int
	r.OnStocksUpdated(func() { invalidated++ })
	for kind, code := range map[string]string{ds.KindStock: "600000", ds.KindFund: "510300", store.SecOFund: "110022"} {
		if err := r.store.WatchStock(ctx, kind, code, clock); err != nil {
			t.Fatal(err)
		}
	}
	account, err := r.store.CreateSimAccount(ctx, store.SimAccount{Cash: 10000, Start: "2026-11-30", Params: sim.DefaultParams()}, clock)
	if err != nil {
		t.Fatal(err)
	}
	orders, err := r.store.InsertSimOrders(ctx, account, []sim.Order{
		{Code: "600010", Kind: ds.KindStock, Qty: 100, Side: sim.Buy, PlacedDate: "2026-11-27"},
		{Code: "600011", Kind: ds.KindStock, Qty: 100, Side: sim.Buy, PlacedDate: "2026-12-01"},
	}, clock)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.UpdateSimOrders(ctx, []sim.Order{{ID: orders[0], Status: sim.StatusFilled, FillDate: "2026-11-30", FillPrice: 10, Amount: 1000}}, clock); err != nil {
		t.Fatal(err)
	}
	s := NewScheduler(r, nil)
	s.now = r.now
	s.tick(ctx)
	status := r.Current()
	if status == nil || status.Kind != fastSyncKind || status.Phase != "watchlist" || status.State != "done" || stocks.lists != 0 || invalidated != 1 {
		t.Fatalf("startup did not finish priority sync first: %+v, lists=%d, invalidations=%d", status, stocks.lists, invalidated)
	}
	seen := map[string]int{}
	for _, code := range stocks.shown {
		seen[code]++
	}
	if len(seen) != len(store.CoreThemeETFs())+3 || seen["510300"] != 1 || seen["600000"] != 1 || seen["600010"] != 1 || seen["600011"] != 1 {
		t.Fatalf("unexpected priority requests: %v", seen)
	}
	if rows, err := r.store.StockBars(ctx, "600000", ""); err != nil || len(rows) != 1 || rows[0].Date != "2026-12-01" {
		t.Fatalf("watchlist did not persist before background sync: %+v (%v)", rows, err)
	}

	clock = clock.Add(89 * time.Second)
	s.tickStocks(ctx)
	if stocks.lists != 0 {
		t.Fatal("whole-market scan started before 90 seconds")
	}
	// Restarting inside the sync window preserves the delayed task.
	s = NewScheduler(r, nil)
	s.now = r.now
	clock = clock.Add(time.Second)
	s.tickStocks(ctx)
	if stocks.lists != 1 || r.Current().Kind != "breadth" || r.Current().Phase != "derived" || len(stocks.shown) != len(seen)+1 || stocks.shown[len(stocks.shown)-1] != "600001" {
		t.Fatalf("background task should only fetch stale securities: lists=%d, codes=%v", stocks.lists, stocks.shown)
	}
	s.tickStocks(ctx)
	if stocks.lists != 1 {
		t.Fatal("background task repeated after completion")
	}
}

func TestSchedulerManualStocksPreventsAutomaticStart(t *testing.T) {
	ctx := t.Context()
	clock := at("2026-12-01", "19:00")
	s, probe := newTestScheduler(t, &clock)
	probe.have = true
	if err := s.runner.store.SetSetting(ctx, SettingFullStocksMode, FullStocksManual); err != nil {
		t.Fatal(err)
	}
	if err := s.runner.store.SetSetting(ctx, settingFullStocksDue, clock.Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	s.syncStocks = func(context.Context) error {
		t.Fatal("manual mode must suppress even an already queued full-market job")
		return nil
	}
	s.tick(ctx)
	clock = clock.Add(2 * time.Minute)
	s.tickStocks(ctx)
	if probe.syncs != 1 || probe.dispatches != 1 {
		t.Fatalf("manual mode suppressed fast sync or dispatch: %+v", probe)
	}
}

// 工作日节假日（交易日历休市）不跑每日同步：不在 17:30–22:00 反复重试，也不会在截止时告警。
func TestSchedulerSkipsWeekdayHoliday(t *testing.T) {
	ctx := t.Context()
	clock := at("2026-10-07", "18:00") // 国庆休市（周三）
	s, pr := newTestScheduler(t, &clock)
	s.tick(ctx)
	if pr.syncs != 0 || pr.dispatches != 0 {
		t.Fatalf("ran on holiday: %+v", pr)
	}
	if done, err := s.runner.store.Setting(ctx, SettingScheduleDone); err != nil || done != "2026-10-07" {
		t.Fatalf("schedule done = %q, %v", done, err)
	}
	clock = at("2026-10-07", "22:00")
	s.tick(ctx)
	if pr.syncs != 0 {
		t.Fatalf("retried on holiday: %+v", pr)
	}
	clock = at("2026-10-08", "17:30") // 节后第一个交易日照常同步
	s.tick(ctx)
	if pr.syncs != 1 {
		t.Fatalf("next trading day: %+v", pr)
	}
}

// 全市场任务过期超过 24 小时只跳过全市场同步本身，日常维护照常进行。
func TestStaleFullMarketTaskStillRunsMaintenance(t *testing.T) {
	ctx := t.Context()
	clock := at("2026-12-03", "18:00")
	s, _ := newTestScheduler(t, &clock)
	st := s.runner.store
	var calls int
	s.syncStocks = func(context.Context) error { calls++; return nil }
	due := clock.Add(-48 * time.Hour)
	if err := st.SetSettings(ctx, map[string]string{
		settingFullStocksDue:  due.Format(time.RFC3339Nano),
		settingFullStocksDate: "2026-12-01",
	}); err != nil {
		t.Fatal(err)
	}
	s.tickStocks(ctx)
	if calls != 0 {
		t.Fatalf("stale full-market task ran %d times", calls)
	}
	if done, err := st.Setting(ctx, settingMaintenanceDone); err != nil || done != "2026-12-03" {
		t.Fatalf("maintenance done = %q, %v; want today", done, err)
	}
}

// V3：首次初始化进行中时，调度器不启动整段的全市场同步（由初始化分片回填）；初始化结束后照常补跑。
func TestFullMarketDefersToInitialization(t *testing.T) {
	ctx := t.Context()
	clock := at("2026-12-01", "18:00")
	s, _ := newTestScheduler(t, &clock)
	var calls int
	s.syncStocks = func(context.Context) error { calls++; return nil }
	st := s.runner.store
	if err := st.SetSetting(ctx, settingFullStocksDue, clock.Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveJSON(ctx, SettingInitState, InitStatus{State: InitRunning}); err != nil {
		t.Fatal(err)
	}
	s.tickStocks(ctx)
	if done, _ := st.Setting(ctx, settingFullStocksDone); calls != 0 || done != "" {
		t.Fatalf("full-market sync must wait for initialization: calls=%d done=%q", calls, done)
	}
	if err := st.SaveJSON(ctx, SettingInitState, InitStatus{State: InitDone}); err != nil {
		t.Fatal(err)
	}
	s.tickStocks(ctx)
	if done, _ := st.Setting(ctx, settingFullStocksDone); calls != 1 || done != "2026-12-01" {
		t.Fatalf("after initialization: calls=%d done=%q", calls, done)
	}
}

// 首次初始化补核心指标期间，每日同步不抢任务槽；放行后照常同步。
func TestSchedulerWaitsForInitCorePhase(t *testing.T) {
	clock := at("2026-12-01", "18:00")
	s, pr := newTestScheduler(t, &clock)
	pending := true
	s.SetInitGate(func(context.Context) bool { return pending })
	pr.have = true
	s.tick(t.Context())
	if pr.syncs != 0 {
		t.Fatalf("daily sync ran while init core was pending: %d", pr.syncs)
	}
	pending = false
	clock = clock.Add(time.Minute)
	s.tick(t.Context())
	if pr.syncs != 1 {
		t.Fatalf("daily sync after the gate opened: %d", pr.syncs)
	}
}

func TestGlobalIndicesRefreshDailyWhenLagging(t *testing.T) {
	clock := at("2026-12-19", "05:30") // 周六清晨
	s, _ := newTestScheduler(t, &clock)
	ctx := t.Context()
	st := s.runner.store
	calls := 0
	var result error
	s.firstGlobals = func(context.Context) error { calls++; return result }
	// 应有日期按 UTC 前一天：北京时间周六 08:00（UTC 零点）以后才要求到周五 12-18，之前是周四。
	if got := GlobalIndexExpected(clock); got != "2026-12-17" {
		t.Fatalf("周六 05:30 的应有日期：%s", got)
	}
	if got := GlobalIndexExpected(at("2026-12-19", "08:30")); got != "2026-12-18" {
		t.Fatalf("周六 08:30 的应有日期：%s", got)
	}
	if got := GlobalIndexExpected(at("2026-12-21", "07:00")); got != "2026-12-18" {
		t.Fatalf("周一清晨仍看周五：%s", got)
	}
	s.tickGlobalIndices(ctx, clock)
	if calls != 0 {
		t.Fatal("还没有任何海外指数时留给首次回填")
	}
	if err := st.UpsertIndexBars(ctx, "global:SPX", "yahoo", []ds.IndexDailyBar{{Date: "2026-12-14", Close: 7000}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	s.tickGlobalIndices(ctx, clock)
	if calls != 0 {
		t.Fatal("06:00 以前不补（美股收盘数据可能还没定稿）")
	}
	clock = at("2026-12-19", "06:30")
	result = ErrBusy
	s.tickGlobalIndices(ctx, clock)
	if last, _ := st.Setting(ctx, settingGlobalDailyTry); calls != 1 || last != "" {
		t.Fatalf("别的任务在跑时不记尝试时间，下一分钟再看：%d %q", calls, last)
	}
	result = errors.New("Yahoo 限流")
	s.tickGlobalIndices(ctx, clock)
	s.tickGlobalIndices(ctx, clock.Add(time.Hour))
	if calls != 2 {
		t.Fatalf("失败后 6 小时内不重试：%d", calls)
	}
	clock = at("2026-12-19", "12:40")
	s.tickGlobalIndices(ctx, clock)
	if calls != 3 {
		t.Fatalf("6 小时后再试：%d", calls)
	}
	s.tickGlobalIndices(ctx, at("2026-12-20", "18:00"))
	if calls != 3 {
		t.Fatal("17:00 以后让给 A 股每日同步")
	}
	if err := st.UpsertIndexBars(ctx, "global:SPX", "yahoo", []ds.IndexDailyBar{{Date: "2026-12-18", Close: 7300}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	s.tickGlobalIndices(ctx, at("2026-12-20", "08:00"))
	if calls != 3 {
		t.Fatal("已更新到应有日期就不再补")
	}
}

// v7 W1：12-21 17:30 的极速同步部分失败（10 年国债、两融、流通市值没取到），以前照样记“数据完整”、当天不再重试。
// 没取到的项进当天打分时按不完整处理：每 30 分钟重试，最多 FastPartialMaxRetries（3）次，重试改跑不设预算的核心指标同步；
// 重试成功就照常推送收尾，次数用完按已有数据继续。
func TestSchedulerRetriesPartialFastSync(t *testing.T) {
	ctx := context.Background()
	clock := at("2026-11-25", "17:30") // 周三
	s, pr := newTestScheduler(t, &clock)
	pr.have = true
	// 没取到 10 年国债：当天直接参与打分，等重试再推送。
	pr.syncErr = &PartialSyncError{Failed: []string{string(ds.CNBondY10)}}
	s.tick(ctx)
	if pr.syncs != 1 || pr.dispatches != 0 {
		t.Fatalf("部分失败不当完整：%+v", pr)
	}
	if v, _ := s.runner.store.Setting(ctx, settingFullStocksDate); v != "2026-11-25" {
		t.Fatalf("部分失败照样安排全市场同步：%q", v)
	}
	for i, hhmm := range []string{"18:00", "18:30"} {
		clock = at("2026-11-25", hhmm)
		s.tick(ctx)
		if pr.syncs != i+2 || pr.dispatches != 0 {
			t.Fatalf("%s 第 %d 次重试：%+v", hhmm, i+1, pr)
		}
	}
	clock = at("2026-11-25", "19:00") // 第 3 次重试仍部分失败：重试用完，按已有数据继续推送、收尾
	s.tick(ctx)
	if pr.syncs != 4 || pr.coreSyncs != 3 || pr.dispatches != 1 {
		t.Fatalf("重试用完后收尾：%+v", pr)
	}
	clock = at("2026-11-25", "19:30")
	s.tick(ctx)
	if pr.syncs != 4 {
		t.Fatalf("收尾后当天不再跑：%+v", pr)
	}
	// 第二天第一次就部分失败、第一次重试就成功：照常推送收尾。
	clock = at("2026-11-26", "17:30")
	s.tick(ctx)
	clock = at("2026-11-26", "18:00")
	pr.syncErr = nil
	s.tick(ctx)
	if pr.syncs != 6 || pr.coreSyncs != 4 || pr.dispatches != 2 {
		t.Fatalf("重试成功后收尾：%+v", pr)
	}
}

// v7 W1（协调方定的取舍）：没取到的只是不进当天打分的项（两融、流通市值按前一交易日取值，T+1 发布）时，
// 17:30 照常打分推送收尾，缺的项后台每 30 分钟只同步一次核心指标，最多 3 次，之后等下一个交易日。
func TestSchedulerPartialNotInScoreRetriesInBackground(t *testing.T) {
	ctx := context.Background()
	clock := at("2026-11-25", "17:30") // 周三
	s, pr := newTestScheduler(t, &clock)
	pr.have = true
	pr.syncErr = &PartialSyncError{Failed: []string{string(ds.CNMarginBuy), string(ds.CNMarketFloatMV)}}
	s.tick(ctx)
	if pr.syncs != 1 || pr.dispatches != 1 {
		t.Fatalf("不进打分：照常推送收尾：%+v", pr)
	}
	for _, hhmm := range []string{"17:45", "18:00", "18:15", "18:30", "19:00", "19:30", "20:00"} {
		clock = at("2026-11-25", hhmm)
		s.tick(ctx)
	}
	if pr.coreSyncs != 3 || pr.dispatches != 1 {
		t.Fatalf("后台重试 3 次、不再推送：%+v", pr)
	}
	// 后台重试成功就停。
	clock = at("2026-11-26", "17:30")
	s.tick(ctx)
	clock = at("2026-11-26", "18:00")
	pr.syncErr = nil
	s.tick(ctx)
	clock = at("2026-11-26", "18:30")
	s.tick(ctx)
	if pr.coreSyncs != 4 || pr.dispatches != 2 {
		t.Fatalf("重试成功后不再重试：%+v", pr)
	}
}

func TestPartialAffectsScore(t *testing.T) {
	lagged := &PartialSyncError{Failed: []string{string(ds.CNMarginBuy), string(ds.CNMarketFloatMV)}}
	cases := []struct {
		name     string
		err      error
		degraded bool
		want     bool
	}{
		{"只缺 T+1 发布的两融、流通市值", lagged, false, false},
		{"缺了它们且当天分数降级（前一交易日也没有）", lagged, true, true},
		{"缺 10 年国债", &PartialSyncError{Failed: []string{string(ds.CNBondY10)}}, false, true},
		{"缺沪深300 收盘", &PartialSyncError{Failed: []string{string(ds.CNHS300Close)}}, false, true},
		{"只是自选没更新", &PartialSyncError{}, false, false},
		{"打分以外的指标", &PartialSyncError{Failed: []string{string(ds.CNHS300TRClose)}}, false, false},
	}
	for _, c := range cases {
		if got := partialAffectsScore(c.err, c.degraded, market.CN); got != c.want {
			t.Errorf("%s：%v，应为 %v", c.name, got, c.want)
		}
	}
	if !errors.Is(lagged, ErrSyncPartial) {
		t.Fatal("PartialSyncError 要能被 errors.Is(ErrSyncPartial) 认出")
	}
}

// v7 H2（Fable 建议的降级推送口径）：分数降级、只缺滞后数据的维度（两融杠杆）时，核心指标同步重试 3 次（约 19:00）后按降级推送；
// 缺的是当天直接进打分的输入时照旧等到 22:00。
func TestSchedulerPushesLaggedOnlyDegradeAfterRetries(t *testing.T) {
	ctx := context.Background()
	clock := at("2026-11-25", "17:30") // 周三
	s, pr := newTestScheduler(t, &clock)
	pr.have, pr.degraded = true, true
	s.laggedOnly = func(context.Context, string) ([]string, bool) { return []string{"两融杠杆"}, true }
	for _, hhmm := range []string{"17:30", "18:00", "18:30"} {
		clock = at("2026-11-25", hhmm)
		s.tick(ctx)
		if pr.dispatches != 0 {
			t.Fatalf("%s 还在重试：%+v", hhmm, pr)
		}
	}
	clock = at("2026-11-25", "19:00")
	s.tick(ctx)
	if pr.dispatches != 1 || pr.coreSyncs != 3 {
		t.Fatalf("重试 3 次后按降级推送：%+v", pr)
	}
	if !slices.ContainsFunc(pr.logs, func(l string) bool {
		return strings.Contains(l, "按降级推送") && strings.Contains(l, "两融杠杆")
	}) {
		t.Fatalf("日志写明缺的维度：%v", pr.logs)
	}

	// 第二天：缺的是当天直接进打分的输入（不是只缺滞后数据）——19:00 后照旧等，不推送。
	s.laggedOnly = func(context.Context, string) ([]string, bool) { return []string{"指数趋势"}, false }
	for _, hhmm := range []string{"17:30", "18:00", "18:30", "19:00", "19:30", "21:30"} {
		clock = at("2026-11-26", hhmm)
		s.tick(ctx)
	}
	if pr.dispatches != 1 {
		t.Fatalf("缺当天输入时等到 22:00：%+v", pr)
	}
	clock = at("2026-11-26", "22:00")
	s.tick(ctx)
	if pr.dispatches != 2 {
		t.Fatalf("22:00 截止时按降级推送：%+v", pr)
	}
}

func TestDegradedLineNamesMissingDims(t *testing.T) {
	nan := math.NaN()
	all := [4]float64{1, 1, 1, 1}
	if got := degradedLine(engine.Day{T: [4]float64{40, nan, 50, 60}, TS: 40}, all); !strings.Contains(got, "缺「两融杠杆」维度，按 3 维计算") || !strings.Contains(got, "次日发布") {
		t.Fatal(got)
	}
	if got := degradedLine(engine.Day{T: [4]float64{40, 30, nan, 60}, TS: 40}, all); !strings.Contains(got, "缺「市场广度」维度") || strings.Contains(got, "次日发布") {
		t.Fatal(got)
	}
	if got := degradedLine(engine.Day{T: [4]float64{40, 30, 50, 60}, TS: 40}, all); !strings.Contains(got, "备用") {
		t.Fatal(got)
	}
}

// v7 H3：温度没算出（缺两维及以上）时推送直说今天没有温度；按实际权重算维数，权重为 0 的维度不算缺。
func TestDegradedLineNoScoreAndWeights(t *testing.T) {
	nan := math.NaN()
	all := [4]float64{1, 1, 1, 1}
	got := degradedLine(engine.Day{T: [4]float64{nan, nan, 50, 60}, TS: nan}, all)
	if !strings.Contains(got, "今天的温度没算出（缺「交投热度、两融杠杆」维度；") || strings.Contains(got, "按 ") {
		t.Fatal(got)
	}
	// 市场广度没启用（权重 0）：缺两融杠杆时是“按 2 维计算”，不把广度算作缺。
	if got := degradedLine(engine.Day{T: [4]float64{40, nan, nan, 60}, TS: 40}, [4]float64{1, 1, 0, 1}); !strings.Contains(got, "缺「两融杠杆」维度，按 2 维计算") {
		t.Fatal(got)
	}
	// 同一条推送里维度名统一一套。
	if d := dims(engine.Day{T: [4]float64{1, 2, 3, 4}}); !strings.Contains(d, "交投热度 T1") || !strings.Contains(d, "两融杠杆 T2") || strings.Contains(d, "资金热度") {
		t.Fatal(d)
	}
}

// v7 H3：当天有分数行、但温度没算出——调度不当“数据完整”（按降级处理：等重试，截止时注明后推送）。
func TestScoredTodayTreatsNoScoreAsIncomplete(t *testing.T) {
	ctx := context.Background()
	clock := at("2026-11-25", "17:30")
	s, _ := newTestScheduler(t, &clock)
	p, err := s.runner.store.ActiveParams(ctx, clock)
	if err != nil {
		t.Fatal(err)
	}
	nan := math.NaN()
	day := engine.Day{Date: "2026-11-25", Close: 4000, T: [4]float64{nan, nan, 50, 60}, TS: nan, TBase: nan, TPct: nan}
	if err := s.runner.store.ReplaceScores(ctx, s.runner.mkt.ID, p.Version(), []engine.Day{day}); err != nil {
		t.Fatal(err)
	}
	have, degraded, err := s.scoredToday(ctx, "2026-11-25")
	if err != nil || !have || !degraded {
		t.Fatalf("温度没算出：have=%v degraded=%v err=%v", have, degraded, err)
	}
	// 缺的是交投热度、两融杠杆，但当天的成交额还没到：交投热度缺的是当天输入，等到 22:00。
	if _, ok := s.laggedOnlyDegrade(ctx, "2026-11-25"); ok {
		t.Fatal("当天成交额没到时不算只缺滞后数据")
	}
	// 当天成交额到了：缺的全是滞后维度（流通市值与两融同源同限速，一起缺），按 H2 口径约 19:00 推送。
	if _, err := s.runner.store.UpsertPoints(ctx, ds.CNCSIAllAmount, "fixture", []ds.Point{{Date: "2026-11-25", Value: 1.2e12}}, clock); err != nil {
		t.Fatal(err)
	}
	if dims, ok := s.laggedOnlyDegrade(ctx, "2026-11-25"); !ok || len(dims) != 2 {
		t.Fatalf("温度没算出、缺的全是滞后维度：%v %v", dims, ok)
	}
	// 缺的里有当天输入的维度（市场广度、指数趋势）：等到 22:00。
	day.T = [4]float64{40, 60, nan, nan}
	if err := s.runner.store.ReplaceScores(ctx, s.runner.mkt.ID, p.Version(), []engine.Day{day}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.laggedOnlyDegrade(ctx, "2026-11-25"); ok {
		t.Fatal("缺当天输入的维度时不走 19:00 推送")
	}
	if got := degradedLine(engine.Day{T: [4]float64{nan, nan, 50, 60}, TS: nan}, [4]float64{1, 1, 1, 1}); !strings.Contains(got, "次日发布") {
		t.Fatalf("只缺滞后维度时推送说明原因：%s", got)
	}
}

func TestCoreDeadlineRetriesWithoutCancelingDay(t *testing.T) {
	clock := at("2026-12-25", "18:00")
	s, _ := newTestScheduler(t, &clock)
	ctx := t.Context()
	s.sync = func(ctx context.Context) error {
		_, id, err := s.runner.begin(ctx, "sync-core")
		if err != nil {
			t.Fatal(err)
		}
		// 用已过期的内部期限代替五分钟等待，外层调度仍在运行。
		expired, cancel := context.WithDeadline(s.runner.jobContext, time.Now().Add(-time.Second))
		defer cancel()
		s.runner.jobContext = expired
		st := s.runner.finish(id, "partial", "")
		if st.State != "failed" || !strings.Contains(strings.Join(st.Log, ""), "超时") {
			t.Errorf("status=%+v", st)
		}
		return syncStatusErr(st, nil)
	}
	s.tick(ctx)
	if done, _ := s.runner.store.Setting(ctx, SettingScheduleDone); done != "" || !s.nextAttempt().After(clock) {
		t.Errorf("done=%q next=%v", done, s.nextAttempt())
	}
}

func TestCoreRetryRespectsTradingDateAndWindow(t *testing.T) {
	clock := at("2026-12-25", "22:15")
	s, pr := newTestScheduler(t, &clock)
	ctx := t.Context()
	if err := s.runner.store.SetSetting(ctx, SettingScheduleDeadline, "23:59"); err != nil {
		t.Fatal(err)
	}
	if err := s.runner.store.SetSetting(ctx, SettingScheduleDone, clock.Format(time.DateOnly)); err != nil {
		t.Fatal(err)
	}
	s.queueCoreRetry(ctx, clock, 1)
	s.tickCoreRetry(ctx, clock.Add(s.Retry))
	if pr.coreSyncs != 1 {
		t.Errorf("same-day retry count %d", pr.coreSyncs)
	}
	clock = at("2026-12-25", "23:40")
	s.queueCoreRetry(ctx, clock, 2)
	before := pr.coreSyncs
	s.tickCoreRetry(ctx, clock.Add(s.Retry))
	if pr.coreSyncs != before {
		t.Error("retried after midnight")
	}
	clock = at("2026-12-25", "20:10")
	s.queueCoreRetry(ctx, clock, 2)
	if err := s.runner.store.SetSetting(ctx, SettingScheduleDeadline, "20:30"); err != nil {
		t.Fatal(err)
	}
	s.tickCoreRetry(ctx, clock.Add(s.Retry))
	if pr.coreSyncs != before {
		t.Error("ignored changed deadline")
	}
	if v, err := s.runner.store.Setting(ctx, settingCoreRetryDue); err != nil || v != "" {
		t.Errorf("expired retry still queued %q %v", v, err)
	}
}

func TestCoreRetryKeepsValuationBlockedUntilLastAttempt(t *testing.T) {
	clock := at("2026-12-25", "20:50")
	s, pr := newTestScheduler(t, &clock)
	ctx, st := t.Context(), s.runner.store
	if err := st.SetSetting(ctx, SettingScheduleDone, clock.Format(time.DateOnly)); err != nil {
		t.Fatal(err)
	}
	s.queueCoreRetry(ctx, clock, 1)
	pr.syncErr = context.DeadlineExceeded
	s.tickCoreRetry(ctx, at("2026-12-25", "21:20"))
	if due, err := st.Setting(ctx, settingCoreRetryDue); err != nil || due == "" {
		t.Fatalf("超时后应保留重试，阻止估值订正提前启动，due=%q err=%v", due, err)
	}
	pr.syncErr = ErrSyncPartial
	s.tickCoreRetry(ctx, at("2026-12-25", "21:50"))
	if due, err := st.Setting(ctx, settingCoreRetryDue); err != nil || due != "" {
		t.Fatalf("下一轮超过截止时间，应允许估值订正，due=%q err=%v", due, err)
	}
	s.tickCoreRetry(ctx, at("2026-12-25", "21:51"))
	if pr.coreSyncs != 2 {
		t.Fatalf("重复执行 %d 次", pr.coreSyncs)
	}
}

func TestCoreUsesOfficialCalendar(t *testing.T) {
	now := at("2026-12-25", "19:00")
	s, _ := newTestScheduler(t, &now)
	st := s.runner.store
	ctx := t.Context()
	var days []store.CalendarDay
	for d := 1; d <= 31; d++ {
		date := time.Date(2026, 12, d, 0, 0, 0, 0, ds.Shanghai)
		days = append(days, store.CalendarDay{Date: date.Format(time.DateOnly), Open: d != 25 && d != 23 && date.Weekday() != time.Saturday && date.Weekday() != time.Sunday})
	}
	if _, err := st.ApplyOfficialCalendar(ctx, days, store.CalendarSourceOfficial, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", []ds.Point{{Date: "2026-12-22", Value: 1}}, now); err != nil {
		t.Fatal(err)
	}
	inputs, err := CheckCoreInputs(ctx, st, nil, market.CN, now, false)
	if err != nil || len(inputs) == 0 || inputs[0].Expected != "2026-12-24" || inputs[0].Lag != 1 {
		t.Fatalf("inputs=%+v err=%v", inputs, err)
	}
	if err := st.SetSettings(ctx, map[string]string{settingStockListAt: at("2026-12-22", "19:00").Format(time.RFC3339), settingStockListReused: at("2026-12-24", "19:00").Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	cal, err := st.TradingCalendar(ctx, "", "2026-12-25")
	if err != nil {
		t.Fatal(err)
	}
	if _, behind := (HealthCalendar{cal}).StockListReuse(ctx, st); behind != 1 {
		t.Errorf("证券清单落后 %d 天", behind)
	}
	if got, err := tradingCalendar(ctx, st, at("2026-12-23", "00:00"), at("2026-12-24", "00:00")); err != nil || len(got) != 1 || got[0] != "2026-12-24" {
		t.Errorf("风格日历 %v %v", got, err)
	}
	if _, err := st.UpsertPoints(ctx, market.CN.Roles[market.RoleBreadth], "fixture", []ds.Point{{Date: "2026-12-22", Value: 1}}, now); err != nil {
		t.Fatal(err)
	}
	gap, err := s.runner.followGap(ctx, StrategyDef{Kind: registry.KindMultiFactor}, "2026-12-24")
	if err != nil || !gap.Bars || gap.Long != "" {
		t.Errorf("跟踪缺数 %+v %v", gap, err)
	}
}

func TestSchedulerPartialAndPushShareRetry(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%v", restart), func(t *testing.T) {
			ctx := t.Context()
			clock := at("2026-12-24", "17:30")
			s, pr := newTestScheduler(t, &clock)
			pr.have = true
			pr.syncErr = &PartialSyncError{Failed: []string{string(ds.CNMarginBuy)}}
			pr.dispatchErr = errors.New("push failed")
			s.tick(ctx)
			if restart {
				next := NewScheduler(s.runner, nil)
				next.now, next.sync, next.syncCore, next.complete, next.dispatch, next.logf = s.now, s.sync, s.syncCore, s.complete, s.dispatch, s.logf
				s = next
			}
			pr.syncErr, pr.dispatchErr = nil, nil
			clock = at("2026-12-24", "17:40")
			if due, ok := s.NextSync(ctx); !ok || !due.Equal(at("2026-12-24", "18:00")) {
				t.Errorf("due %v %v", due, ok)
			}
			s.tick(ctx)
			if pr.syncs != 1 || pr.dispatches != 1 {
				t.Errorf("提前重试 %+v", pr)
			}
			clock = at("2026-12-24", "18:01")
			s.tick(ctx)
			if pr.syncs != 2 || pr.coreSyncs != 1 || pr.dispatches != 2 {
				t.Errorf("重复重试 %+v", pr)
			}
		})
	}
}

func TestGlobalIndexDueOnUSShortSession(t *testing.T) {
	clock := at("2026-11-28", "01:59")
	s, _ := newTestScheduler(t, &clock)
	ctx := t.Context()
	st := s.runner.store
	m := &USMarket{st: st}
	// 美东 11 月 27 日 13:00（北京次日 02:00）提前收盘。感恩节当天不开市。
	for _, tc := range []struct{ hm, closed, due string }{
		{"01:59", "2026-11-25", "2026-11-25"},
		{"02:00", "2026-11-27", "2026-11-25"},
		{"08:00", "2026-11-27", "2026-11-27"},
	} {
		now := at("2026-11-28", tc.hm)
		closed, _, ok := m.LastSession(ctx, now)
		if got := GlobalUSIndexExpected(ctx, st, now); !ok || closed != tc.closed || got != tc.due {
			t.Fatalf("%s 最近收盘 %s，应有 %s", tc.hm, closed, got)
		}
	}
}

func TestGlobalIndicesSkipChristmas(t *testing.T) {
	clock := at("2026-12-26", "10:00")
	s, _ := newTestScheduler(t, &clock)
	ctx := t.Context()
	if err := s.runner.store.UpsertIndexBars(ctx, "global:SPX", "fixture", []ds.IndexDailyBar{{Date: "2026-12-24", Close: 7000}}, clock); err != nil {
		t.Fatal(err)
	}
	calls := 0
	s.firstGlobals = func(context.Context) error { calls++; return nil }
	s.tickGlobalIndices(ctx, clock)
	if calls != 0 {
		t.Fatal("圣诞节不应要求标普 500 补日线")
	}
	s.tickGlobalIndices(ctx, at("2026-12-29", "10:00"))
	if calls != 1 {
		t.Fatal("下个交易日缺日线仍应补")
	}
}

func TestSchedulerFinishesAfterBreadthRescore(t *testing.T) {
	ctx := t.Context()
	const day = "2026-12-30"
	clock := at(day, "17:30")
	s, pr := newTestScheduler(t, &clock)
	pr.have, pr.degraded = true, true
	s.tick(ctx)
	if pr.syncs != 1 || pr.dispatches != 0 {
		t.Fatalf("首次同步：%+v", pr)
	}
	clock = at(day, "17:40")
	s.tick(ctx)
	if pr.syncs != 1 || pr.dispatches != 0 {
		t.Fatalf("全市场任务完成前重复取数：%+v", pr)
	}
	if err := s.runner.store.SetSetting(ctx, settingStocksSuccess, day); err != nil {
		t.Fatal(err)
	}
	pr.degraded = false
	// 重算已完整。再拉一遍反而可能因市盈率请求失败延后推送。
	pr.syncErr = &PartialSyncError{Failed: []string{string(ds.CNHS300PE)}}
	clock = at(day, "17:50")
	s.tick(ctx)
	if pr.syncs != 1 || pr.dispatches != 1 {
		t.Errorf("重算完整后应直接收尾：%+v", pr)
	}
	clock = at(day, "18:00")
	s.tick(ctx)
	if pr.syncs != 1 || pr.dispatches != 1 {
		t.Errorf("不应再取数或重复推送：%+v", pr)
	}
}

type slowPrioritySource struct{ eveningStockSource }

func (s *slowPrioritySource) Bars(ctx context.Context, code, from, to string) ([]ds.StockBar, error) {
	if code == "510300" {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(fastWatchBudget + 100*time.Millisecond):
		}
	}
	return s.eveningStockSource.Bars(ctx, code, from, to)
}

func TestScheduledWatchlistFinishesSlowPage(t *testing.T) {
	ctx := t.Context()
	clock := at("2026-12-01", "17:30")
	r, st, _ := newFastSyncRunner(t, clock, clock.AddDate(-3, 0, 0))
	if _, err := r.RunSyncFast(ctx); err != nil {
		t.Fatal(err)
	}
	var codes []string
	bars := map[string][]ds.StockBar{}
	for _, fund := range store.CoreThemeETFs() {
		codes = append(codes, fund.Code)
		bars[fund.Code] = []ds.StockBar{{Date: "2026-11-30", Close: 9, Mult: 1}}
	}
	if err := st.EnsureStocks(ctx, codes, clock); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", bars); err != nil {
		t.Fatal(err)
	}
	stocks := &slowPrioritySource{}
	r.SetStocks([]ds.StockSource{stocks}, 4)
	status, err := r.RunSyncFast(ctx)
	if err != nil || status.State != "done" || jobLogContains(status, "自动升级") || len(stocks.shown) != len(codes) {
		t.Fatalf("重点标的应在同一次调度完成：%+v %v (%d/%d)", status, err, len(stocks.shown), len(codes))
	}
}

type exhaustedPrioritySource struct{ eveningStockSource }

func (s *exhaustedPrioritySource) Bars(ctx context.Context, code, from, to string) ([]ds.StockBar, error) {
	if len(s.shown) > 0 {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return s.eveningStockSource.Bars(ctx, code, from, to)
}

func TestScheduledWatchlistSavesTailOnTimeout(t *testing.T) {
	ctx := t.Context()
	const day = "2026-12-01"
	clock := at(day, "17:30")
	r, st, _ := newFastSyncRunner(t, clock, clock.AddDate(-3, 0, 0))
	stocks := &exhaustedPrioritySource{}
	r.SetStocks([]ds.StockSource{stocks}, 1)
	s := NewScheduler(r, nil)
	s.now = func() time.Time { return clock }
	s.complete = func(context.Context, string) (bool, bool, error) { return true, true, nil }
	s.sync = func(ctx context.Context) error {
		short, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		return syncStatusErr(r.RunSyncFast(short))
	}
	s.tick(ctx)
	if cur := r.Current(); cur == nil || cur.State != "partial" || len(stocks.shown) != 1 {
		t.Fatalf("核心已成功，重点标的取数超时应部分完成：%+v", cur)
	}
	if rows, err := st.StockBars(ctx, stocks.shown[0], ""); err != nil || len(rows) != 1 || rows[0].Date != day {
		t.Fatalf("超时丢失了不足一批的日线：%v %v", rows, err)
	}
	if scheduled, err := st.Setting(ctx, settingFullStocksDate); err != nil || scheduled != day {
		t.Fatalf("未安排全市场同步：%q %v", scheduled, err)
	}
}

func TestSchedulerWaitsThroughBusyAndRestart(t *testing.T) {
	ctx := t.Context()
	const day = "2026-12-30"
	clock := at(day, "17:30")
	s, pr := newTestScheduler(t, &clock)
	pr.have, pr.degraded = true, true
	s.tick(ctx)
	clock = at(day, "18:00")
	pr.syncErr = ErrBusy
	s.tick(ctx)
	if err := s.runner.store.SetSetting(ctx, settingStocksSuccess, day); err != nil {
		t.Fatal(err)
	}
	clock = at(day, "18:01")
	pr.degraded = false
	restarted := NewScheduler(s.runner, nil)
	restarted.now, restarted.sync, restarted.complete, restarted.dispatch = s.now, s.sync, s.complete, s.dispatch
	restarted.tick(ctx)
	if pr.syncs != 2 || pr.dispatches != 1 {
		t.Fatalf("重启后应直接使用全市场重算结果：%+v", pr)
	}
}
