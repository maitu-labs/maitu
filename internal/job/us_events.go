package job

// v8-G3：美股财报日与分析师一致预期的同步（方案 v8 4.1 节第 4、5 条、4.2 节）。
//
//   - 来源是美股插件的 events.upcoming、estimates.snapshot（能力 events / estimates；插件 0.1.1 没声明时什么都不做，
//     页面上这两块本来就不出现，不算失败）。
//   - 每天一次，北京时间 17:00–20:00 之间跑（避开美股常规时段：插件进程同一时间只处理一个请求，别挡住盘中报价）；
//     从没同步过时（刚升级）不在常规时段就立即跑一次。-schedule=false 时不跑每日任务，只响应新加自选和看盘页的按需补取。
//   - 插件“先答缓存”：批量结果里的每个代码恰好落在 items / none / pending / failed 之一（G0 宿主校验后保证）。
//     items 写库（财报日先删这只今天以后的再写）；none 清掉；pending 先隔 30 秒、之后隔 5 分钟再问，最多 6 次，仍没取到记为失败；
//     failed 与整次调用失败（-32003 等）记原因和失败起始时间，旧数据保留，同样隔 5 分钟重试。
//   - 失败留痕：写进 intl_fetch_state（页面据此写“财报日暂时取不到（几点起失败）· 上次取到…”），并打日志。

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
)

const (
	settingUSEventsDone     = "us.events.done" // 已做过每日财报日同步的北京日期
	usEventsWindowFrom      = 17               // 每日任务的北京时间窗口 [17:00, 20:00)
	usEventsWindowTo        = 20
	usEventsRetryEvery      = 5 * time.Minute
	usEventsFirstRetry      = 30 * time.Second // 第一次重试：插件排队的一只约 6–10 秒取到，再问只读插件缓存，不打上游
	usEventsUnsupportedIdle = 10 * time.Minute // 插件还不支持时每日任务隔多久再看一次
	usEventsMaxRetries      = 6
	usEventsEnsureEvery     = 10 * time.Minute // 同一只按需补取的最小间隔
	usEventsCallTimeout     = 15 * time.Second // 插件先答缓存（单次 ≤3 秒），留足进程排队的余量
	usEventsPendingReason   = "插件半小时内一直没取到"
)

// USEarnings 是美股财报日与一致预期的同步器。用 (*USMarket).Earnings() 取，同一个 USMarket 只有一个。
type USEarnings struct {
	u     *USMarket
	every time.Duration // 循环检查间隔（零值 1 分钟）

	mu       sync.Mutex
	daily    bool                    // 是否跑每日任务（mt serve -schedule）
	retry    map[string]*usEarnRetry // dataset + ":" + 代码 → 待重试
	ensured  map[string]time.Time    // 按需补取的最近一次时间
	wake     chan struct{}           // 按需补取后叫醒循环（处理 pending 的重试）
	lastLog  map[string]string       // 同一只同一原因只打一次日志
	idleTill time.Time               // 插件不支持（0.1.1）时每日任务歇到这个时间（10 分钟后再看是否已升级）
	sem      chan struct{}           // 同一时间只有一轮在调插件
}

type usEarnRetry struct {
	attempts int
	next     time.Time
}

func newUSEarnings(u *USMarket) *USEarnings {
	return &USEarnings{u: u, retry: map[string]*usEarnRetry{}, ensured: map[string]time.Time{}, lastLog: map[string]string{},
		wake: make(chan struct{}, 1), sem: make(chan struct{}, 1)}
}

// Earnings 返回这个美股服务的财报日同步器（第一次调用时创建）。
func (u *USMarket) Earnings() *USEarnings {
	if u == nil {
		return nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.earnings == nil {
		u.earnings = newUSEarnings(u)
	}
	return u.earnings
}

// Run 每分钟检查一次：daily 为 true 时到点跑每日任务；任何时候都处理到期的重试。
func (e *USEarnings) Run(ctx context.Context, daily bool) {
	e.mu.Lock()
	e.daily = daily
	e.mu.Unlock()
	e.resumeRetries(ctx)
	every := e.every
	if every <= 0 {
		every = time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		e.RunOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-e.wake:
		}
	}
}

// RunOnce 做一轮：每日任务（到点时）与到期的重试。返回本轮问过插件的代码（测试用）。
func (e *USEarnings) RunOnce(ctx context.Context) []string {
	u := e.u
	src, _, ok := u.Source()
	if !ok || u.st == nil {
		return nil
	}
	now := u.now()
	var syms []string
	e.mu.Lock()
	daily, idle := e.daily, now.Before(e.idleTill)
	e.mu.Unlock()
	dailyRun := false
	markDone := func() { _ = u.st.SetSetting(ctx, settingUSEventsDone, now.In(ds.Shanghai).Format(time.DateOnly)) }
	if daily && !idle && e.dailyDue(ctx, now) {
		targets, err := e.targets(ctx)
		if err != nil {
			u.logf("美股财报日：读自选失败：%v", err)
		} else {
			syms, dailyRun = targets, true
		}
	}
	e.mu.Lock()
	due := map[string][]string{}
	for key, r := range e.retry {
		if !r.next.After(now) {
			dataset, sym, _ := strings.Cut(key, ":")
			due[dataset] = append(due[dataset], sym)
		}
	}
	e.mu.Unlock()
	if len(syms) == 0 && len(due) == 0 {
		if dailyRun {
			markDone() // 没有要同步的自选个股
		}
		return nil
	}
	asked, supported := e.fetch(ctx, src, syms, due)
	// 插件还不支持（0.1.1）时不写完成标记：每 10 分钟再看一次，今天之内升级到 0.2 就会同步，不用等到明天的窗口。
	if dailyRun && supported {
		markDone()
	} else if dailyRun {
		e.mu.Lock()
		e.idleTill = now.Add(usEventsUnsupportedIdle)
		e.mu.Unlock()
	}
	return asked
}

// dailyDue：今天（北京日期）还没跑过，且在 17:00–20:00 之间；从没跑过的不在美股常规时段就立即跑。
func (e *USEarnings) dailyDue(ctx context.Context, now time.Time) bool {
	bj := now.In(ds.Shanghai)
	done, _ := e.u.st.Setting(ctx, settingUSEventsDone)
	if done == bj.Format(time.DateOnly) {
		return false
	}
	if bj.Hour() >= usEventsWindowFrom && bj.Hour() < usEventsWindowTo {
		return true
	}
	if e.u.InRegularSession(ctx, now) {
		return false // 窗口外补跑也避开美股常规时段（插件进程同一时间只处理一个请求，别挡住盘中报价）
	}
	// 补跑：今天 17:00 以后错过了窗口（例如那时没开机），或者昨天整天都没跑（含从没跑过）——不在常规时段就跑一次。
	yesterday := bj.AddDate(0, 0, -1).Format(time.DateOnly)
	return bj.Hour() >= usEventsWindowTo || done == "" || done < yesterday
}

// targets 是每日任务覆盖的代码：美股自选里的个股（本地清单标为指数、ETF 的直接记“没有”，不问插件）。
func (e *USEarnings) targets(ctx context.Context) ([]string, error) {
	watched, err := e.u.st.IntlWatched(ctx, store.SecUS)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(watched))
	for _, w := range watched {
		if e.skipLocal(ctx, w.Code) || slices.Contains(out, w.Code) {
			continue
		}
		out = append(out, w.Code)
	}
	return out, nil
}

// skipLocal：本地清单里是指数或 ETF 的，财报日与一致预期本来就没有，直接记 none（清掉旧数据）不问插件。
func (e *USEarnings) skipLocal(ctx context.Context, sym string) bool {
	st := e.u.st
	sec, found, err := st.IntlSecurity(ctx, USMarketID, sym)
	if err != nil || !found || (sec.Type != ds.SecurityIndex && sec.Type != ds.SecurityETF) {
		return false
	}
	now := e.u.now()
	_, _ = st.ReplaceIntlEarnings(ctx, USMarketID, sym, market.USMeta.LocalDate(now), nil, now)
	_ = st.DeleteIntlEstimate(ctx, USMarketID, sym)
	_ = st.SetIntlFetchState(ctx, USMarketID, sym, store.IntlDatasetEvents, store.IntlFetchNone, "", "", now)
	_ = st.SetIntlFetchState(ctx, USMarketID, sym, store.IntlDatasetEstimates, store.IntlFetchNone, "", "", now)
	return true
}

// Ensure 按需补取一只（新加自选、看盘页打开一只从没同步过的个股）：同一只 10 分钟最多一次，在后台做，不阻塞调用方。
// 返回是否真的发起了补取。
func (e *USEarnings) Ensure(sym string) bool {
	if e == nil || e.u.st == nil {
		return false
	}
	if _, _, ok := e.u.Source(); !ok {
		return false
	}
	now := e.u.now()
	e.mu.Lock()
	if last, ok := e.ensured[sym]; ok && now.Sub(last) < usEventsEnsureEvery {
		e.mu.Unlock()
		return false
	}
	e.ensured[sym] = now
	if len(e.ensured) > 2000 {
		for k, t := range e.ensured {
			if now.Sub(t) > usEventsEnsureEvery {
				delete(e.ensured, k)
			}
		}
	}
	e.mu.Unlock()
	go func() {
		defer func() { // 插件适配器出错不能拖垮主进程（后台补取没有调用方能接住 panic）
			if r := recover(); r != nil {
				e.u.logf("美股财报日：补取 %s 时出错：%v", sym, r)
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 2*usEventsCallTimeout+5*time.Second)
		defer cancel()
		e.EnsureNow(ctx, sym)
	}()
	return true
}

// EnsureNow 同步地补取一只（Ensure 的后台部分，测试直接调）。
func (e *USEarnings) EnsureNow(ctx context.Context, sym string) {
	src, _, ok := e.u.Source()
	if !ok || e.skipLocal(ctx, sym) {
		return
	}
	e.fetch(ctx, src, []string{sym}, nil)
	select { // 有 pending 时让循环按重试节奏接着问
	case e.wake <- struct{}{}:
	default:
	}
}

// fetch 对 syms（两类都问）与 due（按类别到期的重试）调插件并写库，返回问过的代码，以及插件是否至少支持其中一类
// （两类都回 ErrNotSupported 时为 false：插件还是 0.1.1）。
func (e *USEarnings) fetch(ctx context.Context, src ds.MarketSource, syms []string, due map[string][]string) ([]string, bool) {
	select {
	case e.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, false
	}
	defer func() { <-e.sem }()
	merge := func(dataset string) []string {
		out := slices.Clone(syms)
		for _, s := range due[dataset] {
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
		return out
	}
	evSyms, esSyms := merge(store.IntlDatasetEvents), merge(store.IntlDatasetEstimates)
	batch := ds.MarketBatch(src)
	evOK, esOK := true, true
	for start := 0; start < len(evSyms); start += batch {
		chunk := evSyms[start:min(start+batch, len(evSyms))]
		cctx, cancel := context.WithTimeout(ctx, usEventsCallTimeout)
		res, err := src.Events(cctx, USMarketID, chunk)
		cancel()
		if errors.Is(err, ds.ErrNotSupported) {
			e.forget(store.IntlDatasetEvents, evSyms)
			evOK = false
			break
		}
		e.applyEvents(ctx, chunk, res, err)
	}
	for start := 0; start < len(esSyms); start += batch {
		chunk := esSyms[start:min(start+batch, len(esSyms))]
		cctx, cancel := context.WithTimeout(ctx, usEventsCallTimeout)
		res, err := src.Estimates(cctx, USMarketID, chunk)
		cancel()
		if errors.Is(err, ds.ErrNotSupported) {
			e.forget(store.IntlDatasetEstimates, esSyms)
			esOK = false
			break
		}
		e.applyEstimates(ctx, chunk, res, err)
	}
	asked := slices.Clone(evSyms)
	for _, s := range esSyms {
		if !slices.Contains(asked, s) {
			asked = append(asked, s)
		}
	}
	return asked, evOK || esOK
}

// applyEvents 把一批 events.upcoming 的结果写库。
func (e *USEarnings) applyEvents(ctx context.Context, chunk []string, res ds.MarketEvents, callErr error) {
	st, now := e.u.st, e.u.now()
	const dataset = store.IntlDatasetEvents
	if callErr != nil {
		reason := pluginErrReason(callErr)
		for _, sym := range chunk {
			e.fail(ctx, dataset, sym, reason, "", now)
		}
		return
	}
	today := market.USMeta.LocalDate(now)
	bySym := map[string][]ds.MarketEvent{}
	for _, it := range res.Items {
		bySym[it.Symbol] = append(bySym[it.Symbol], it)
	}
	for sym, items := range bySym {
		if _, err := st.ReplaceIntlEarnings(ctx, USMarketID, sym, today, items, now); err != nil {
			e.fail(ctx, dataset, sym, "写库失败："+err.Error(), "", now)
			continue
		}
		note := ""
		if reason := res.Dropped[sym]; reason != "" { // 部分条目不合法被丢：同步状态里留一笔（整只都被丢的在 Failed 里）
			note = "插件返回的部分条目不合法，已丢掉：" + reason
		}
		e.ok(ctx, dataset, sym, store.IntlFetchOK, note, now)
	}
	for _, sym := range res.None {
		if _, err := st.ReplaceIntlEarnings(ctx, USMarketID, sym, today, nil, now); err == nil {
			e.ok(ctx, dataset, sym, store.IntlFetchNone, "", now)
		}
	}
	for _, sym := range res.Pending {
		e.pending(ctx, dataset, sym, now)
	}
	for _, f := range res.Failed {
		e.fail(ctx, dataset, f.Symbol, f.Reason, f.At, now)
	}
}

// applyEstimates 把一批 estimates.snapshot 的结果写库。
func (e *USEarnings) applyEstimates(ctx context.Context, chunk []string, res ds.MarketEstimates, callErr error) {
	st, now := e.u.st, e.u.now()
	const dataset = store.IntlDatasetEstimates
	if callErr != nil {
		reason := pluginErrReason(callErr)
		for _, sym := range chunk {
			e.fail(ctx, dataset, sym, reason, "", now)
		}
		return
	}
	for _, it := range res.Items {
		if err := st.UpsertIntlEstimate(ctx, USMarketID, it, now); err != nil {
			e.fail(ctx, dataset, it.Symbol, "写库失败："+err.Error(), "", now)
			continue
		}
		e.ok(ctx, dataset, it.Symbol, store.IntlFetchOK, "", now)
	}
	for _, sym := range res.None {
		if err := st.DeleteIntlEstimate(ctx, USMarketID, sym); err == nil {
			e.ok(ctx, dataset, sym, store.IntlFetchNone, "", now)
		}
	}
	for _, sym := range res.Pending {
		e.pending(ctx, dataset, sym, now)
	}
	for _, f := range res.Failed {
		e.fail(ctx, dataset, f.Symbol, f.Reason, f.At, now)
	}
}

// ok：记成功（note 是附注，如部分条目被丢；空串清掉上次的附注），清掉重试。
func (e *USEarnings) ok(ctx context.Context, dataset, sym, status, note string, now time.Time) {
	_ = e.u.st.SetIntlFetchState(ctx, USMarketID, sym, dataset, status, note, "", now)
	key := dataset + ":" + sym
	e.mu.Lock()
	delete(e.retry, key)
	delete(e.lastLog, key)
	e.mu.Unlock()
}

// pending：沿用旧数据，隔 5 分钟再问；问满 6 次仍没取到记为失败（否则这只和“近期没有财报”长得一样）。
func (e *USEarnings) pending(ctx context.Context, dataset, sym string, now time.Time) {
	if !e.scheduleRetry(dataset, sym, now) {
		e.fail(ctx, dataset, sym, usEventsPendingReason, "", now)
		return
	}
	_ = e.u.st.SetIntlFetchState(ctx, USMarketID, sym, dataset, store.IntlFetchPending, "", "", now)
}

// fail：记原因与失败起始时间（旧数据保留），打一次日志，隔 5 分钟重试（最多 6 次，之后等下一次每日任务）。
func (e *USEarnings) fail(ctx context.Context, dataset, sym, reason, at string, now time.Time) {
	_ = e.u.st.SetIntlFetchState(ctx, USMarketID, sym, dataset, store.IntlFetchFailed, reason, at, now)
	key := dataset + ":" + sym
	e.mu.Lock()
	logged := e.lastLog[key] == reason
	e.lastLog[key] = reason
	e.mu.Unlock()
	if !logged {
		e.u.logf("美股%s：%s 取失败：%s", datasetName(dataset), sym, reason)
	}
	if reason != usEventsPendingReason {
		e.scheduleRetry(dataset, sym, now)
	}
}

// scheduleRetry 安排一次重试，返回是否还在次数之内（超过时清掉，不再排）。
func (e *USEarnings) scheduleRetry(dataset, sym string, now time.Time) bool {
	key := dataset + ":" + sym
	e.mu.Lock()
	defer e.mu.Unlock()
	r := e.retry[key]
	if r == nil {
		r = &usEarnRetry{}
		e.retry[key] = r
	}
	r.attempts++
	if r.attempts > usEventsMaxRetries {
		delete(e.retry, key)
		return false
	}
	delay := usEventsRetryEvery
	if r.attempts == 1 {
		delay = usEventsFirstRetry
	}
	r.next = now.Add(delay)
	return true
}

// forget：插件不支持这一类（0.1.1），清掉排着的重试，不记失败。
func (e *USEarnings) forget(dataset string, syms []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, s := range syms {
		delete(e.retry, dataset+":"+s)
	}
}

func datasetName(dataset string) string {
	if dataset == store.IntlDatasetEstimates {
		return "一致预期"
	}
	return "财报日"
}

// pluginErrReason 把插件调用的错误换成一句白话（进库、进页面，不含内部细节以外的东西）。
func pluginErrReason(err error) string {
	switch {
	case errors.Is(err, ext.ErrUpstreamDown):
		return "插件的上游暂时不可用"
	case errors.Is(err, ext.ErrRateLimited):
		return "插件的上游限流，稍后重试"
	case errors.Is(err, ext.ErrNotConfigured):
		return "美股插件未配置"
	case errors.Is(err, ext.ErrUnauthorized):
		return "美股插件未获授权"
	case errors.Is(err, context.DeadlineExceeded):
		return "美股插件超时没有回应"
	}
	msg := err.Error()
	if r := []rune(msg); len(r) > 120 {
		msg = string(r[:120]) + "…"
	}
	return fmt.Sprintf("美股插件返回错误：%s", msg)
}
