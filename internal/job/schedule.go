package job

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

// SettingScheduleDone：调度已处理完的最后一个日期（YYYY-MM-DD），保证同一天只处理一次、重启后不重复。
const SettingScheduleDone = "schedule.done"
const SettingWeeklyFundamentals = "schedule.weekly_fundamentals"
const SettingIndexPrewarm = "schedule.prewarm_indices"
const SettingFirstBackfill = "schedule.first_backfill"
const settingWeeklyFundamentalsDone = "schedule.weekly_fundamentals.done"
const firstBackfillMaxRetries = 2
const firstBackfillMaxTotalFailures = 3
const SettingFullStocksMode = "schedule.full_stocks_mode"

const (
	FullStocksDelayed      = "delayed"
	FullStocksManual       = "manual"
	settingFullStocksDue   = "schedule.full_stocks.due"
	settingFullStocksDate  = "schedule.full_stocks.date"
	settingFullStocksDone  = "schedule.full_stocks.done"
	settingFullStocksRetry = "schedule.full_stocks.retry"
	settingMaintenanceDone = "schedule.daily_maintenance.done"
	settingFastSuccess     = "schedule.fast.success"
	settingStocksSuccess   = "schedule.full_stocks.success"
	fullStocksDelay        = 90 * time.Second
	fullStocksMaxAttempts  = 4
	fullStocksRetryDelay   = 30 * time.Minute

	// v7 W1：极速同步部分失败（例如 10 年国债、两融没取到）时按 Retry 间隔重试，最多这么多次，之后按已有数据继续推送、收尾。
	settingAwaitingBreadth  = "schedule.daily_retry.awaiting_breadth"
	settingDailyRetryDue    = "schedule.daily_retry.due" // 前台同步或推送失败的下一次尝试时间
	settingFastPartialRetry = "schedule.fast.partial"    // 值是“日期:已重试次数”
	settingCoreRetryDue     = "schedule.core_retry.due"  // 不影响当天打分的部分失败：原交易日|后台同步时刻（RFC3339）
	// FastPartialMaxRetries：极速同步部分失败后最多再试几次（数据健康“今日例行同步”一行引用）。
	FastPartialMaxRetries = 3
)

// ErrSyncPartial：极速同步跑完但有一部分没取到（任务状态 partial）。调度按不完整处理，不当“数据完整”。
var ErrSyncPartial = errors.New("极速同步部分失败")

// PartialSyncError 是带着“没取到哪些指标”的 ErrSyncPartial（errors.Is(err, ErrSyncPartial) 为真）。
type PartialSyncError struct {
	Failed []string // 没取到的核心指标 ID；只是自选、核心 ETF 没更新时为空
}

func (e *PartialSyncError) Error() string {
	return ErrSyncPartial.Error() + "（没取到的项见数据页任务日志）"
}
func (e *PartialSyncError) Unwrap() error { return ErrSyncPartial }

// partialAffectsScore（v7 W1，协调方定的取舍）：部分失败时，没取到的项进不进当天的打分。
//   - 当天的分数降级（缺一个维度）或没取到的是当天直接参与打分的输入（沪深300 收盘、市盈率、国债、成交额）：进打分，等重试再推送；
//   - 只缺按前一交易日取值的输入（两融、流通市值，T+1 发布）、或打分以外的指标与自选：不进打分，照常打分推送，缺的项后台重试。
func partialAffectsScore(err error, degraded bool, mkt market.Market) bool {
	if degraded {
		return true
	}
	var pe *PartialSyncError
	if !errors.As(err, &pe) {
		return false
	}
	for _, id := range pe.Failed {
		for role, metric := range mkt.Roles {
			if string(metric) == id && !market.LaggedRoles[role] {
				return true
			}
		}
	}
	return false
}

// Scheduler 是 mt serve 内置的每日任务（设计文档 §6.4）：
// 工作日 17:30 起更新首页及重点标的；当日数据不完整时每 30 分钟重试，22:00 截止。
// 全市场日线由独立后台任务在确认当日交易后延迟执行，也可设为仅手动。
// “完整”以引擎的口径判断：最新得分日期为当天且不是降级日。交易日以沪深300 当日有数据为准
// （打分的交易日历即沪深300 收盘价），到 22:00 仍没有当日得分则视为非交易日，静默结束。
// 交易日历（store.IsTradingDay）已知休市的工作日直接跳过。
// 完成后调用推送（推送自身按开关与去重决定是否发送）。
type Scheduler struct {
	Start, Deadline time.Duration // 距当日 0 点（北京时间）
	Retry           time.Duration

	runner *Runner
	pusher *Pusher
	now    func() time.Time
	logf   func(format string, args ...any)

	// 以下可在测试中替换
	sync                 func(ctx context.Context) error
	syncCore             func(ctx context.Context) error                         // 极速同步部分失败后的重试（只同步核心指标，不设预算）
	laggedOnly           func(ctx context.Context, date string) ([]string, bool) // 当天降级是否只缺滞后数据的维度（返回缺的维度名）
	complete             func(ctx context.Context, date string) (have, degraded bool, err error)
	dispatch             func(ctx context.Context) (PushReport, error)
	syncStocks           func(context.Context) error
	weeklyFundamentals   func(context.Context) error
	firstGlobals         func(context.Context) error
	firstBackfillTimeout time.Duration
	// initCorePending 返回 true 时本轮不做每日同步（首次初始化的核心阶段还没做完一轮，见 Initializer.CorePending）。
	initCorePending func(ctx context.Context) bool

	tryMu           sync.Mutex // 保护 nextTry：初始化也来问下一次什么时候跑（NextSync）
	nextTry         time.Time
	awaitingBreadth string // 极速同步成功、等待当天全市场重算，仅由 tick 读写
	weekMu          sync.Mutex
	nextWeekTry     time.Time
	nextValuation   time.Time // 只由 runStocks 串行读写，片间让出任务槽
	nextMultipliers time.Time
}

// SetInitGate 让每日同步在首次初始化的核心阶段做完一轮之前让路。
func (s *Scheduler) SetInitGate(pending func(ctx context.Context) bool) { s.initCorePending = pending }

// 每日同步默认 17:30 开始、22:00 截止（可在设置里改，见 scheduleWindow）。
const (
	DefaultScheduleStart    = 17*time.Hour + 30*time.Minute
	DefaultScheduleDeadline = 22 * time.Hour
)

const (
	// initBusyRetry：每日同步撞上首次初始化时隔多久再试。比调度的一分钟节拍短，保证下一次检查就试。
	initBusyRetry = 30 * time.Second
	// initBusyUntil：撞上首次初始化里不能中途让出的阶段（财报与分红要 10–30 分钟）时，过了截止时间还接着试到这个时刻，
	// 不然当天的同步就跳过了；留半小时在零点前跑完。
	initBusyUntil = 23*time.Hour + 30*time.Minute
)

func NewScheduler(r *Runner, p *Pusher) *Scheduler {
	s := &Scheduler{
		Start: DefaultScheduleStart, Deadline: DefaultScheduleDeadline, Retry: 30 * time.Minute,
		runner: r, pusher: p, now: time.Now, logf: log.Printf,
		firstBackfillTimeout: 30 * time.Minute,
	}
	if r != nil && r.store != nil {
		stamp, err := r.store.Setting(context.Background(), settingDailyRetryDue)
		if err != nil {
			s.logf("调度：读取每日重试时间失败：%v", err)
		}
		s.nextTry, _ = time.Parse(time.RFC3339Nano, stamp)
		s.awaitingBreadth, _ = r.store.Setting(context.Background(), settingAwaitingBreadth)
	}
	s.sync = func(ctx context.Context) error {
		st, err := r.RunSyncFast(ctx)
		return syncStatusErr(st, err)
	}
	// 部分失败后的重试：只同步核心指标、不设极速预算（极速同步的超时项单独同步往往就齐了）。
	s.syncCore = func(ctx context.Context) error {
		st, err := r.RunSyncCore(ctx)
		return syncStatusErr(st, err)
	}
	s.syncStocks = func(ctx context.Context) error {
		st, err := r.RunBreadth(ctx, false)
		if err == nil && st.State == "canceled" {
			return ErrJobCanceled
		}
		if err == nil && st.State == "failed" {
			err = errors.New("全市场任务失败，详见数据页任务日志")
		}
		return err
	}
	s.complete = s.scoredToday
	s.laggedOnly = s.laggedOnlyDegrade
	s.dispatch = func(context.Context) (PushReport, error) { return PushReport{}, nil }
	if p != nil {
		s.dispatch = p.Dispatch
	}
	s.weeklyFundamentals = r.runWeeklyFundamentals
	s.firstGlobals = NewIndexWarmup(r, nil).runGlobal
	return s
}

// Run 每分钟检查一次，直到 ctx 结束。
func (s *Scheduler) Run(ctx context.Context) {
	s.tick(ctx)
	stocksDone := make(chan struct{})
	go func() { defer close(stocksDone); s.runStocks(ctx) }()
	defer func() { <-stocksDone }() // 关停时等全市场循环退出，Run 返回后不再写库
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.tick(ctx)
		}
	}
}

func (s *Scheduler) runStocks(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		s.tickStocks(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Scheduler) queueStocks(ctx context.Context, today string) error {
	st := s.runner.store
	queuedDate, err := st.Setting(ctx, settingFullStocksDate)
	if err != nil {
		return err
	}
	if queuedDate == today {
		return nil
	}
	return st.SetSettings(ctx, map[string]string{
		settingFullStocksDue:   s.now().In(ds.Shanghai).Add(fullStocksDelay).Format(time.RFC3339Nano),
		settingFullStocksDate:  today,
		settingFullStocksRetry: "0",
	})
}

func (s *Scheduler) tickStocks(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	st := s.runner.store
	now := s.now().In(ds.Shanghai)
	today := now.Format(time.DateOnly)
	value, err := st.Setting(ctx, settingFullStocksDue)
	if err != nil {
		return
	}
	due, err := time.Parse(time.RFC3339Nano, value)
	if err != nil || now.Before(due) {
		return
	}
	taskDate, err := st.Setting(ctx, settingFullStocksDate)
	if err != nil {
		return
	}
	if taskDate == "" {
		taskDate = due.In(ds.Shanghai).Format(time.DateOnly)
	}
	// 过期超过 24 小时的全市场任务不再补跑，但后面的日常维护与首次回填照常进行
	stale := now.Sub(due) > 24*time.Hour
	done, err := st.Setting(ctx, settingFullStocksDone)
	if err != nil {
		return
	}
	mode, err := st.Setting(ctx, SettingFullStocksMode)
	if err != nil {
		return
	}
	if !stale && mode != FullStocksManual && done < taskDate {
		// 首次初始化进行中（或被用户暂停）时，全市场日线由初始化按片回填（可暂停、给核心指标重试让路），
		// 这里不再启动一个数小时、不可让路的整段同步；初始化结束后的下一次检查照常补跑（届时只剩增量）。
		if InitInProgress(ctx, st) {
			return
		}
		if !s.tryFullStocks(ctx, taskDate) {
			return
		}
	}
	if done, err := st.Setting(ctx, settingMaintenanceDone); err == nil && done < today {
		if err := s.runner.runDailyMaintenance(ctx); (err == nil || errors.Is(err, ErrJobCanceled)) && ctx.Err() == nil {
			if err := st.SetSetting(ctx, settingMaintenanceDone, today); err != nil {
				s.logf("调度：保存证券名称与净值维护状态失败：%v", err)
			}
		}
	}
	s.tickFirstBackfill(ctx, today)
	if taskDate == today && !stale && mode != FullStocksManual {
		s.tickValuationHistory(ctx, today)
		s.tickMultipliers(ctx, today)
	}
}

const valuationHistoryJob = "valuation-history"

// 每日同步、当日全市场任务和核心重试全部收尾后才订正。每片重新检查，其他任务先占用时让路。
func (s *Scheduler) canCorrectHistory(ctx context.Context, today string, next time.Time) bool {
	now := s.now().In(ds.Shanghai)
	if now.Before(next) || now.Format(time.DateOnly) != today || now.Hour() < 15 || !now.Before(atShanghai(today, 24*time.Hour-time.Minute)) {
		return false
	}
	r := s.runner
	for _, key := range []string{SettingScheduleDone, settingStocksSuccess} {
		if got, err := r.store.Setting(ctx, key); err != nil || got != today {
			return false
		}
	}
	due, err := r.store.Setting(ctx, settingCoreRetryDue)
	return err == nil && due == "" && !InitInProgress(ctx, r.store)
}

func (s *Scheduler) tickValuationHistory(ctx context.Context, today string) {
	if !s.canCorrectHistory(ctx, today, s.nextValuation) {
		return
	}
	now := s.now().In(ds.Shanghai)
	r := s.runner
	targets, err := r.store.ValuationHistoryTargets(ctx)
	if err != nil {
		s.logf("读取估值订正任务失败：%v", err)
		s.nextValuation = now.Add(time.Minute)
		return
	}
	if len(targets) == 0 {
		s.nextValuation = atShanghai(today, 24*time.Hour)
		return
	}
	jobCtx, id, err := r.begin(ctx, valuationHistoryJob)
	if err != nil {
		return
	}
	slice, cancel := context.WithTimeout(jobCtx, time.Minute)
	defer cancel()
	r.update(func(st *Status) { st.Phase = "valuation" })
	var res valuationResult
	err = r.computeValuation(slice, slice, targets, valuationOpts{full: true, history: true}, true, &res)
	state, detail := "done", res.summary()
	s.nextValuation = s.now().Add(15 * time.Second)
	if err != nil && slice.Err() == nil {
		state, detail = "failed", err.Error()
		s.nextValuation = s.now().Add(5 * time.Minute)
	}
	if r.finish(id, state, detail).State == "canceled" {
		s.nextValuation = atShanghai(today, 24*time.Hour)
	}
}

// settingGlobalDailyTry 记最近一次每日海外指数补齐的尝试时间（RFC3339）。
const settingGlobalDailyTry = "schedule.global_indices.last_try"

// globalDailyRetry：海外指数补齐失败（例如 Yahoo 限流）后，隔多久再试。
const globalDailyRetry = 6 * time.Hour

// GlobalIndexExpected 是海外数据源的取数上限。无专用日历时仍按工作日探查新数据，
// 但没有新收盘不代表缺数据，不能拿该上限做健康判断。
func GlobalIndexExpected(now time.Time) string {
	t := now.UTC().AddDate(0, 0, -1)
	for t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
		t = t.AddDate(0, 0, -1)
	}
	return t.Format(time.DateOnly)
}

// GlobalUSIndexExpected 只看已到海外日线更新时间（北京时间 08:00）的美股收盘。
// LastSession 优先用库内日历，包含临时休市和提前收盘，缺日历时按 NYSE 规则。
func GlobalUSIndexExpected(ctx context.Context, st *store.Store, now time.Time) string {
	date, _, _ := (&USMarket{st: st}).LastSession(ctx, now.UTC().Truncate(24*time.Hour))
	return date
}

// GlobalIndexDue 返回各指数应有日期。港股、美债、美元指数和黄金各属不同市场，
// 目前每个市场只有一个标的且没有日历，只认该源实际取得的最后日期，不互相推断。
func GlobalIndexDue(ctx context.Context, st *store.Store, now time.Time, dates map[string]string) map[string]string {
	us := GlobalUSIndexExpected(ctx, st, now)
	due := make(map[string]string, len(ds.GlobalMarkets))
	for _, def := range ds.GlobalMarkets {
		code := "global:" + def.Code
		due[code] = dates[code]
		if usStrategyIndex(code) && us != "" {
			due[code] = us
		}
	}
	return due
}

// tickGlobalIndices：海外与宏观指数每天补一次。以前只在首次回填和手动“补齐指数”时拉，平时停在原地，
// 数据健康显示停在几天前，首页隔夜美股（美股插件）却是最新的。北京时间 06:00–17:00 之间（美股已收盘、
// A 股每日同步之前）发现有指数落后于应有日期就补，失败 6 小时后再试；还没有任何海外指数时留给首次回填。
func (s *Scheduler) tickGlobalIndices(ctx context.Context, now time.Time) {
	if s.firstGlobals == nil || now.Hour() < 6 || now.Hour() >= 17 {
		return
	}
	st := s.runner.store
	if last, err := st.Setting(ctx, settingGlobalDailyTry); err != nil {
		return
	} else if t, err := time.Parse(time.RFC3339, last); err == nil && now.Sub(t) < globalDailyRetry {
		return
	}
	if InitInProgress(ctx, st) {
		return
	}
	dates, err := st.LatestIndexDates(ctx)
	if err != nil {
		return
	}
	us, through := GlobalUSIndexExpected(ctx, st, now), GlobalIndexExpected(now)
	seen, lagging := false, false
	for _, def := range ds.StrategyIndices() {
		if def.Global == nil || dates[def.Code] == "" {
			continue
		}
		seen = true
		expected := through // 无专用日历也要探查新日线，否则永远发现不了新收盘。
		if usStrategyIndex(def.Code) {
			expected = us
		}
		lagging = lagging || dates[def.Code] < expected
	}
	if !seen || !lagging {
		return
	}
	err = s.firstGlobals(ctx)
	if errors.Is(err, ErrBusy) || ctx.Err() != nil {
		return // 别的任务在跑：下一分钟再看
	}
	if err := st.SetSetting(ctx, settingGlobalDailyTry, now.Format(time.RFC3339)); err != nil {
		s.logf("调度：保存海外指数补齐时间失败：%v", err)
	}
	if err != nil {
		s.logf("调度：海外指数补齐未完成：%v", err)
	}
}

func (s *Scheduler) tickFirstBackfill(ctx context.Context, today string) {
	st := s.runner.store
	flag, err := st.Setting(ctx, SettingFirstBackfill)
	if err != nil || flag == "off" {
		return
	}
	for _, key := range []string{settingFastSuccess, settingStocksSuccess} {
		if date, err := st.Setting(ctx, key); err != nil || date != today {
			return
		}
	}
	for _, domain := range []struct {
		key     string
		missing func(context.Context) (bool, error)
		run     func(context.Context) error
	}{
		{"fundamentals", func(ctx context.Context) (bool, error) {
			codes, err := st.FundamentalCodes(ctx, "")
			return len(codes) == 0, err
		}, s.weeklyFundamentals},
		{"global-indices", func(ctx context.Context) (bool, error) {
			dates, err := st.LatestIndexDates(ctx)
			for _, def := range ds.StrategyIndices() {
				if def.Global != nil && dates[def.Code] != "" {
					return false, err
				}
			}
			return true, err
		}, s.firstGlobals},
	} {
		key := SettingFirstBackfill + "." + domain.key + ".done"
		if done, err := st.Setting(ctx, key); err != nil || done != "" {
			continue
		}
		cancelKey := key + ".canceled"
		if canceled, err := st.Setting(ctx, cancelKey); err != nil || canceled == today {
			continue
		}
		retryKey := key + ".retry"
		retryValue, retryErr := st.Setting(ctx, retryKey)
		if retryErr != nil {
			continue
		}
		retries := 0
		if date, count, ok := strings.Cut(retryValue, ":"); ok && date == today {
			retries, _ = strconv.Atoi(count)
		}
		totalKey := key + ".failures"
		totalValue, totalErr := st.Setting(ctx, totalKey)
		if totalErr != nil {
			continue
		}
		totalFailures, _ := strconv.Atoi(totalValue)
		if retries >= firstBackfillMaxRetries || totalFailures >= firstBackfillMaxTotalFailures {
			continue
		}
		if missing, err := domain.missing(ctx); err != nil || !missing {
			continue
		}
		runCtx, cancel := context.WithTimeout(ctx, s.firstBackfillTimeout)
		err := domain.run(runCtx)
		timedOut := errors.Is(runCtx.Err(), context.DeadlineExceeded)
		cancel()
		if ctx.Err() != nil || errors.Is(err, ErrBusy) {
			return
		}
		if timedOut && err == nil {
			err = context.DeadlineExceeded
		}
		if errors.Is(err, ErrJobCanceled) && !timedOut {
			if saveErr := st.SetSetting(ctx, cancelKey, today); saveErr != nil {
				s.logf("保存首次回填取消状态 %s：%v", domain.key, saveErr)
			}
			return
		}
		if err != nil {
			s.logf("首次回填 %s：%v", domain.key, err)
			settings := map[string]string{
				retryKey: today + ":" + strconv.Itoa(retries+1),
				totalKey: strconv.Itoa(totalFailures + 1),
			}
			if saveErr := st.SetSettings(ctx, settings); saveErr != nil {
				s.logf("保存首次回填重试状态 %s：%v", domain.key, saveErr)
			}
			continue
		}
		if err := st.SetSettings(ctx, map[string]string{key: today, retryKey: ""}); err != nil {
			s.logf("保存首次回填状态 %s：%v", domain.key, err)
		}
	}
}

// ResetFirstBackfillFailures clears the persisted automatic retry counters after
// a user manually retries a domain or changes the automatic backfill setting.
func ResetFirstBackfillFailures(ctx context.Context, st *store.Store, domains ...string) error {
	values := make(map[string]string, len(domains)*2)
	for _, domain := range domains {
		key := SettingFirstBackfill + "." + domain + ".done"
		values[key+".failures"] = ""
		values[key+".retry"] = ""
		values[key+".canceled"] = ""
	}
	if len(values) == 0 {
		return nil
	}
	return st.SetSettings(ctx, values)
}

func (s *Scheduler) tryFullStocks(ctx context.Context, date string) bool {
	st := s.runner.store
	value, err := st.Setting(ctx, settingFullStocksRetry)
	if err != nil {
		s.logf("调度：读取全市场同步重试状态失败：%v", err)
		return false
	}
	attempts, _ := strconv.Atoi(value)
	deadline := atShanghai(date, 22*time.Hour)
	if attempts >= fullStocksMaxAttempts || (attempts > 0 && s.now().After(deadline)) {
		return true
	}
	err = s.syncStocks(ctx)
	if errors.Is(err, ErrBusy) || ctx.Err() != nil {
		return false
	}
	if err == nil || errors.Is(err, ErrNoStockSource) || errors.Is(err, ErrJobCanceled) {
		settings := map[string]string{settingFullStocksDone: date}
		if err == nil {
			settings[settingStocksSuccess] = date
		}
		if saveErr := st.SetSettings(ctx, settings); saveErr != nil {
			s.logf("调度：保存全市场同步状态失败：%v", saveErr)
		}
		return !errors.Is(err, ErrJobCanceled)
	}
	s.logf("调度：全市场后台同步出错：%v", err)
	attempts++
	next := s.now().In(ds.Shanghai).Add(fullStocksRetryDelay)
	if next.After(deadline) {
		attempts = fullStocksMaxAttempts
	}
	settings := map[string]string{settingFullStocksRetry: strconv.Itoa(attempts)}
	if attempts < fullStocksMaxAttempts {
		settings[settingFullStocksDue] = next.Format(time.RFC3339Nano)
	}
	if err := st.SetSettings(ctx, settings); err != nil {
		s.logf("调度：保存全市场同步重试状态失败：%v", err)
	}
	return true
}

func atShanghai(date string, sinceMidnight time.Duration) time.Time {
	midnight, _ := time.ParseInLocation(time.DateOnly, date, ds.Shanghai)
	return midnight.Add(sinceMidnight)
}

// ParseHHMM 解析 "HH:MM" 为距当日 0 点的时长。
func ParseHHMM(s string) (time.Duration, bool) {
	h, m, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok {
		return 0, false
	}
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, false
	}
	return time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute, true
}

func (s *Scheduler) window(ctx context.Context) (start, deadline time.Duration) {
	start, deadline = s.Start, s.Deadline
	if s.runner == nil || s.runner.store == nil {
		return
	}
	return ScheduleWindow(ctx, s.runner.store, start, deadline)
}

// Window 返回当前生效的每日同步开始与截止时间（HH:MM，北京时间），启动日志用。
func (s *Scheduler) Window(ctx context.Context) (from, until string) {
	start, deadline := s.window(ctx)
	return FormatHHMM(start), FormatHHMM(deadline)
}

func FormatHHMM(d time.Duration) string {
	return fmt.Sprintf("%02d:%02d", int(d.Hours()), int(d.Minutes())%60)
}

func (s *Scheduler) tick(ctx context.Context) {
	now := s.now().In(ds.Shanghai)
	s.tickGlobalIndices(ctx, now)
	s.tickCoreRetry(ctx, now)
	if wd := now.Weekday(); wd == time.Saturday || wd == time.Sunday {
		s.tickWeekend(ctx, now)
		return
	}
	today := now.Format("2006-01-02")
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, ds.Shanghai)
	start, dl := s.window(ctx)
	if now.Before(midnight.Add(start)) {
		return
	}
	// 全市场任务自己会重算。若已补齐当天分数，在下一分钟直接推送，
	// 不要等半小时再请求一轮已成功的指标。真正的部分失败仍走原重试流程。
	rescored := false
	if s.awaitingBreadth == today {
		if done, _ := s.runner.store.Setting(ctx, settingStocksSuccess); done == today {
			have, degraded, err := s.complete(ctx, today)
			rescored = err == nil && have && !degraded
		}
	}
	if !rescored && now.Before(s.nextAttempt()) {
		return
	}
	if done, err := s.runner.store.Setting(ctx, SettingScheduleDone); err != nil || done >= today {
		if err != nil {
			s.logf("调度：读取状态失败：%v", err)
		}
		return
	}
	// 工作日休市（节假日）按交易日历跳过，不在 17:30–22:00 之间反复重试、也不在截止时发同步失败告警。
	// 日历读取失败时按工作日处理（与此前行为一致）。
	if open, err := s.runner.store.IsTradingDay(ctx, today); err != nil {
		s.logf("调度：读取交易日历失败，按交易日处理：%v", err)
	} else if !open {
		s.logf("调度：%s 休市，跳过每日同步", today)
		s.finish(ctx, today)
		return
	}
	if s.initCorePending != nil && s.initCorePending(ctx) {
		return // 首次初始化正在补核心指标，下一分钟再看
	}
	deadline := midnight.Add(dl)
	final := !now.Before(deadline) // 已到截止时间：本次之后不再重试

	syncFn := s.sync
	if s.fastPartialRetries(ctx, today) > 0 && s.syncCore != nil {
		syncFn = s.syncCore
	}
	var syncErr error
	if !rescored {
		syncErr = syncFn(ctx)
	}
	if !errors.Is(syncErr, ErrBusy) {
		s.awaitingBreadth = ""
	}
	if ctx.Err() != nil || s.runner.life.Closing() || errors.Is(syncErr, ErrShuttingDown) {
		return
	}
	// v7 W1：部分失败不是失败（照常排全市场同步、照常打分），但也不是“数据完整”：见下方按次数重试。
	var partialErr error
	if errors.Is(syncErr, ErrSyncPartial) {
		partialErr, syncErr = syncErr, nil
	}
	if errors.Is(syncErr, ErrJobCanceled) {
		s.finish(ctx, today)
		return
	}
	if err := syncErr; err != nil {
		if errors.Is(err, ErrBusy) {
			if cur := s.runner.Current(); now.Before(midnight.Add(max(dl, initBusyUntil))) && cur != nil && strings.HasPrefix(cur.Kind, "init-") {
				// 撞上首次初始化的一段：能分片的马上会让出来（见 Initializer.dailySyncDue），不能分片的等它做完，下一分钟就再试。
				s.logf("调度：首次初始化正在运行，下一分钟再试")
				s.retryAfter(ctx, now, deadline, initBusyRetry)
				return
			}
			s.logf("调度：已有任务在运行，%v 后重试", s.Retry)
		} else {
			s.logf("调度：同步出错：%v", err)
		}
		if !final {
			s.retryLater(ctx, now, deadline)
			return
		}
		// 截止时仍被其他任务占用（例如首次初始化的全市场回填）不是同步失败：数据由占用中的任务补齐，不发运维告警。
		if s.pusher != nil && !errors.Is(err, ErrBusy) {
			s.pusher.SendAlert(ctx, "sync-fail-"+today, "⚠【运维告警 · A 股每日同步失败】", []string{
				fmt.Sprintf("交易日 %s 已到达截止时间，同步仍失败：%v", today, err),
			})
		}
	}
	have, degraded, err := s.complete(ctx, today)
	if err != nil {
		s.logf("调度：检查数据完整性失败：%v", err)
		if final {
			s.finish(ctx, today)
		} else {
			s.retryLater(ctx, now, deadline)
		}
		return
	}
	if have && syncErr == nil {
		if err := s.runner.store.SetSetting(ctx, settingFastSuccess, today); err != nil {
			s.logf("调度：保存极速同步成功状态失败：%v", err)
		}
		if err := s.queueStocks(ctx, today); err != nil {
			s.logf("调度：无法安排全市场后台同步：%v", err)
		}
	}
	// v7 H2（Fable 建议的降级推送口径）：分数降级、但缺的维度只来自 T+1 发布的滞后数据（交投热度、两融杠杆）时，
	// 核心指标同步重试 FastPartialMaxRetries 次（约 19:00）后按降级推送，并写明缺哪个维度；
	// 缺的是当天直接进打分的输入时照旧等到 22:00。
	var backgroundRetry int
	var laggedMissing []string
	laggedOnly, pushDegraded := false, false
	if have && degraded && !final && s.laggedOnly != nil {
		laggedMissing, laggedOnly = s.laggedOnly(ctx, today)
	}
	if (partialErr != nil || laggedOnly) && have && !final {
		why := fmt.Sprint(partialErr)
		if laggedOnly {
			why = "分数降级，只缺滞后数据的维度（" + strings.Join(laggedMissing, "、") + "）"
		}
		switch n, ok := s.nextFastPartialRetry(ctx, today); {
		case !ok && laggedOnly:
			s.logf("调度：%s %s，核心指标重试 %d 次后按降级推送", today, why, FastPartialMaxRetries)
			pushDegraded = true
		case !ok:
			s.logf("调度：%s 重试 %d 次后仍%v，按已有数据继续", today, FastPartialMaxRetries, partialErr)
		case laggedOnly:
			s.logf("调度：%s %s；%v 后第 %d 次重试（最多 %d 次，之后按降级推送）", today, why, s.Retry, n, FastPartialMaxRetries)
			s.retryLater(ctx, now, deadline)
			return
		case partialAffectsScore(partialErr, degraded, s.runner.mkt):
			s.logf("调度：%s %v，影响今天的打分；%v 后第 %d 次重试（最多 %d 次）", today, partialErr, s.Retry, n, FastPartialMaxRetries)
			s.retryLater(ctx, now, deadline)
			return
		default:
			// 不进当天打分：照常推送收尾，缺的项由 tickCoreRetry 在后台按同一间隔、同一次数上限重试。
			backgroundRetry = n
		}
	}
	switch {
	case pushDegraded:
		// 推送里由 eventMessage / buildDailyMessage 按 engine.MissingDims 写明缺哪个维度。
	case have && !degraded && partialErr == nil:
		s.logf("调度：%s 数据完整", today)
	case have && !degraded:
		s.logf("调度：%s 数据基本完整（%v）", today, partialErr)
	case final && have:
		s.logf("调度：%s 截止时数据仍不完整（降级日），照常推送并注明", today)
	case final:
		s.logf("调度：截至 %s 没有 %s 的沪深300 数据，视为非交易日", midnight.Add(dl).Format("15:04"), today)
		s.finish(ctx, today)
		return
	default:
		if have && syncErr == nil && partialErr == nil {
			s.awaitingBreadth = today
		}
		s.logf("调度：%s 数据尚不完整，%v 后重试", today, s.Retry)
		s.retryLater(ctx, now, deadline)
		return
	}
	rep, err := s.dispatch(ctx)
	switch {
	case err != nil && !final: // 发送失败的消息未记录为已推送，重试时只补发它们
		s.logf("调度：推送出错，%v 后重试：%v", s.Retry, err)
		s.retryLater(ctx, now, deadline)
		return
	case err != nil:
		s.logf("调度：推送出错（已到截止时间，不再重试）：%v", err)
	case len(rep.Retrying) > 0:
		s.logf("调度：已推送 %d 条，%d 条没发出去、正在重试：%v", len(rep.Sent), len(rep.Retrying), rep.Retrying)
	case len(rep.Sent) > 0:
		s.logf("调度：已推送 %d 条：%v", len(rep.Sent), rep.Sent)
	case rep.Skipped != "":
		s.logf("调度：未推送（%s）", rep.Skipped)
	}
	// 推送失败时前台重试本身就会补核心，收尾后才交给后台。
	if backgroundRetry > 0 {
		s.queueCoreRetry(ctx, now, backgroundRetry)
	}
	s.finish(ctx, today)
}

func (s *Scheduler) tickWeekend(ctx context.Context, now time.Time) {
	if now.Hour() < 10 || s.runner == nil || s.runner.store == nil || !s.weekMu.TryLock() {
		return
	}
	defer s.weekMu.Unlock()
	if now.Before(s.nextWeekTry) {
		return
	}
	enabled, err := s.runner.store.Setting(ctx, SettingWeeklyFundamentals)
	if err != nil || enabled == "off" {
		return
	}
	year, week := now.ISOWeek()
	key := fmt.Sprintf("%04d-W%02d", year, week)
	if done, err := s.runner.store.Setting(ctx, settingWeeklyFundamentalsDone); err != nil || done == key {
		return
	}
	weeklyCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	if err := s.weeklyFundamentals(weeklyCtx); err != nil && (!errors.Is(err, ErrJobCanceled) || weeklyCtx.Err() != nil) {
		s.nextWeekTry = now.Add(time.Hour)
		s.logf("财报周检未完成：%v", err)
		return
	}
	if err := s.runner.store.SetSetting(ctx, settingWeeklyFundamentalsDone, key); err != nil {
		s.logf("财报周检未能保存完成日期：%v", err)
	}
}

// laggedOnlyDegrade：date 这一天的分数降级或温度没算出、缺的维度全是用到滞后数据的维度（engine.LaggedDims），
// 并且交投热度缺的时候当天的全市场成交额已经到了（不是当天输入没取到）。返回缺的维度名。
func (s *Scheduler) laggedOnlyDegrade(ctx context.Context, date string) ([]string, bool) {
	st := s.runner.store
	p, err := st.ActiveParams(ctx, s.now())
	if err != nil {
		return nil, false
	}
	days, err := st.Scores(ctx, s.runner.mkt.ID, p.Version(), date, date)
	// v7 H3：温度没算出（缺两维及以上）时同样适用——缺的全是滞后维度（交投热度、两融杠杆，流通市值与两融同源同限速、
	// 要缺就一起缺）也按 H2 口径约 19:00 推送；缺的里有当天输入的维度才等到 22:00。
	if err != nil || len(days) == 0 || !(days[0].Degraded || engine.NoScore(days[0])) {
		return nil, false
	}
	missing := engine.MissingDims(days[0], p.Weights)
	if len(missing) == 0 {
		return nil, false // 降级来自备用估值，不是缺维度
	}
	for k, name := range engine.DimNames {
		if !slices.Contains(missing, name) {
			continue
		}
		if !engine.LaggedDims[k] {
			return missing, false
		}
	}
	if slices.Contains(missing, engine.DimNames[0]) {
		cov, err := st.Coverage(ctx)
		if err != nil {
			return missing, false
		}
		amount := s.runner.mkt.Roles[market.RoleAmount]
		last := ""
		for _, c := range cov {
			if c.Metric == amount && c.Last > last {
				last = c.Last
			}
		}
		if last < date {
			return missing, false // 当天的成交额也没到：交投热度缺的是当天输入
		}
	}
	return missing, true
}

// queueCoreRetry：部分失败但不影响当天打分时，安排 Retry 之后在后台只同步一次核心指标（第 n 次重试）。
func (s *Scheduler) queueCoreRetry(ctx context.Context, now time.Time, n int) {
	due := now.Add(s.Retry)
	if due.After(s.coreRetryDeadline(ctx, now)) {
		// 没有下一次重试，清掉本轮到期记录，允许估值订正继续。
		_ = s.runner.store.SetSetting(ctx, settingCoreRetryDue, "")
		return
	}
	value := now.Format(time.DateOnly) + "|" + due.Format(time.RFC3339Nano)
	if err := s.runner.store.SetSetting(ctx, settingCoreRetryDue, value); err != nil {
		s.logf("调度：保存核心指标重试时间失败：%v", err)
		return
	}
	s.logf("调度：%s 极速同步部分失败，没取到的项不进今天的打分，照常推送；%v 后后台第 %d 次重试（最多 %d 次）", now.Format(time.DateOnly), s.Retry, n, FastPartialMaxRetries)
}

func (s *Scheduler) coreRetryDeadline(ctx context.Context, now time.Time) time.Time {
	_, deadline := s.window(ctx)
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, ds.Shanghai).Add(deadline)
}

// tickCoreRetry 在到点后只同步一次核心指标（不设极速预算）；仍部分失败且次数没用完就再排一次，过了配置的截止时间或换日后作废。
func (s *Scheduler) tickCoreRetry(ctx context.Context, now time.Time) {
	if s.syncCore == nil || s.runner == nil || s.runner.store == nil {
		return
	}
	st := s.runner.store
	v, err := st.Setting(ctx, settingCoreRetryDue)
	if err != nil || v == "" {
		return
	}
	today := now.Format(time.DateOnly)
	day, stamp, ok := strings.Cut(v, "|")
	if !ok && s.fastPartialRetries(ctx, today) > 0 {
		// 旧队列只存到期时间，用当天的重试计数确认原交易日。
		day, stamp = today, v
	}
	due, err := time.Parse(time.RFC3339Nano, stamp)
	deadline := s.coreRetryDeadline(ctx, now)
	if err != nil || day != today || due.In(ds.Shanghai).Format(time.DateOnly) != today || due.After(deadline) || now.After(deadline) {
		_ = st.SetSetting(ctx, settingCoreRetryDue, "")
		return
	}
	if now.Before(due) {
		return
	}
	open, err := st.IsTradingDay(ctx, today)
	if err != nil {
		return
	}
	if !open {
		_ = st.SetSetting(ctx, settingCoreRetryDue, "")
		return
	}
	// 兼容旧版同日同时留下前后台两路重试的情况，前台尚未收尾时只执行前台。
	if done, err := st.Setting(ctx, SettingScheduleDone); err != nil || done != today {
		if err == nil {
			_ = st.SetSetting(ctx, settingCoreRetryDue, "")
		}
		return
	}
	err = s.syncCore(ctx)
	if errors.Is(err, ErrBusy) || ctx.Err() != nil || s.runner.life.Closing() {
		return // 有别的任务在跑：下一分钟再看
	}
	if errors.Is(err, ErrSyncPartial) || errors.Is(err, context.DeadlineExceeded) {
		if n, ok := s.nextFastPartialRetry(ctx, today); ok {
			s.queueCoreRetry(ctx, now, n) // 直接更新到下次重试，不留可启动订正的空档。
			return
		}
		s.logf("调度：%s 核心指标后台重试 %d 次后仍%v，等下一个交易日的例行同步", today, FastPartialMaxRetries, err)
	}
	_ = st.SetSetting(ctx, settingCoreRetryDue, "")
}

// fastPartialRetries：今天因极速同步部分失败已经重试了几次。
func (s *Scheduler) fastPartialRetries(ctx context.Context, today string) int {
	v, err := s.runner.store.Setting(ctx, settingFastPartialRetry)
	if err != nil {
		return 0
	}
	if date, count, ok := strings.Cut(v, ":"); ok && date == today {
		n, _ := strconv.Atoi(count)
		return n
	}
	return 0
}

// syncStatusErr 把同步任务的结束状态换成调度看的错误：取消、失败、部分失败（ErrSyncPartial）。
func syncStatusErr(st *Status, err error) error {
	switch {
	case err != nil:
		return err
	case st.State == "canceled":
		return ErrJobCanceled
	case st.State == "failed":
		return errors.New(st.Kind + " 任务失败，详见数据页任务日志")
	case st.State == "partial":
		return &PartialSyncError{Failed: st.FailedMetrics}
	}
	return nil
}

// nextFastPartialRetry 记下今天极速同步部分失败后的又一次重试；返回这是第几次、还能不能再试。
func (s *Scheduler) nextFastPartialRetry(ctx context.Context, today string) (int, bool) {
	st := s.runner.store
	n := 0
	if v, err := st.Setting(ctx, settingFastPartialRetry); err == nil {
		if date, count, ok := strings.Cut(v, ":"); ok && date == today {
			n, _ = strconv.Atoi(count)
		}
	}
	if n >= FastPartialMaxRetries {
		return n, false
	}
	n++
	if err := st.SetSetting(ctx, settingFastPartialRetry, today+":"+strconv.Itoa(n)); err != nil {
		s.logf("调度：保存极速同步重试次数失败：%v", err)
	}
	return n, true
}

// retryLater 安排下一次尝试，不晚于截止时间（截止时刻还会再试最后一次）。
func (s *Scheduler) retryLater(ctx context.Context, now, deadline time.Time) {
	s.retryAfter(ctx, now, deadline, s.Retry)
}

func (s *Scheduler) retryAfter(ctx context.Context, now, deadline time.Time, d time.Duration) {
	due := now.Add(d)
	if due.After(deadline) {
		due = deadline
	}
	s.tryMu.Lock()
	s.nextTry = due
	s.tryMu.Unlock()
	if err := s.runner.store.SetSettings(ctx, map[string]string{settingDailyRetryDue: due.Format(time.RFC3339Nano), settingCoreRetryDue: "", settingAwaitingBreadth: s.awaitingBreadth}); err != nil {
		s.logf("调度：保存每日重试时间失败：%v", err)
	}
}

func (s *Scheduler) nextAttempt() time.Time {
	s.tryMu.Lock()
	defer s.tryMu.Unlock()
	return s.nextTry
}

// NextSync 返回今天的每日同步下一次在什么时候跑（到点后一分钟内开始）；今天已经处理完、或是周末时 ok=false。
// 工作日休市要等调度第一次检查才记为处理完，在那之前按会跑算。
func (s *Scheduler) NextSync(ctx context.Context) (at time.Time, ok bool) {
	now := s.now().In(ds.Shanghai)
	if wd := now.Weekday(); wd == time.Saturday || wd == time.Sunday {
		return time.Time{}, false
	}
	today := now.Format(time.DateOnly)
	if done, err := s.runner.store.Setting(ctx, SettingScheduleDone); err != nil || done >= today {
		return time.Time{}, false
	}
	start, _ := s.window(ctx)
	at = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, ds.Shanghai).Add(start)
	if next := s.nextAttempt(); next.After(at) {
		at = next
	}
	return at, true
}

func (s *Scheduler) finish(ctx context.Context, today string) {
	s.awaitingBreadth = ""
	if err := s.runner.store.SetSettings(ctx, map[string]string{SettingScheduleDone: today, settingDailyRetryDue: "", settingAwaitingBreadth: ""}); err != nil {
		s.logf("调度：保存状态失败：%v", err)
	}
}

// scoredToday 判断生效参数下是否已有 date 的得分，以及该日是否降级。
func (s *Scheduler) scoredToday(ctx context.Context, date string) (have, degraded bool, err error) {
	st := s.runner.store
	p, err := st.ActiveParams(ctx, s.now())
	if err != nil {
		return false, false, err
	}
	days, err := st.Scores(ctx, s.runner.mkt.ID, p.Version(), date, date)
	if err != nil || len(days) == 0 {
		return false, false, err
	}
	// v7 H3：温度没算出（缺两维及以上）不是“数据完整”：按缺当天输入处理，等重试到 22:00，截止时按降级推送并写明。
	return true, days[0].Degraded || engine.NoScore(days[0]), nil
}
