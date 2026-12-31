package job

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"slices"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/strategy/registry"
)

// v7：当天分数降级或没算出时，用到温度的策略先不评估（不出提案、不记信号、不动已有的待确认提案），
// 补齐并重算分数后自动评估一次；到调度截止（默认 22:00）仍没补齐的当天不出，下一个交易日照常评估。
// “降级 / 没算出”的口径与 #161 一致：engine.Day.Degraded、engine.NoScore，缺哪一维按当前参数的权重算。

// followCloseGrace：截止时刻的最后一次重试要跑完才算“没补齐”（只同步核心指标的总时限是 coreSyncTimeout）。
const followCloseGrace = 10 * time.Minute

// followHold 是一条策略当天被拦下的记录（存在 app_config，按策略 key；评估成功后清掉）。
type followHold struct {
	Bindings    []store.SimBinding `json:"bindings,omitempty"` // 截止这次收盘评估的绑定快照，补评不能扩大范围。
	Date        string             `json:"date"`
	SpecVersion string             `json:"specVersion"`
	Gap         string             `json:"gap"`                // 缺什么，例如“分数缺「市场广度」维度”
	Decision    bool               `json:"decision,omitempty"` // 多因子：被拦的那天是调仓决策日，补评估时仍按决策日处理
	Long        string             `json:"long,omitempty"`     // 连续两个以上交易日取不到的维度，见 dataGap.Long
	Bars        bool               `json:"bars,omitempty"`     // 缺的数据要靠全市场日线补，见 dataGap.Bars
}

// dataGap 说明一条策略用到的数据当天缺什么；Text 为空表示不缺。
type dataGap struct {
	Text string // 例如“分数缺「市场广度」维度”
	Long string // 连续两个以上交易日取不到时非空，例如“「市场广度」连续 3 个交易日缺数据”
	Bars bool   // 缺市场广度或全市场日线：要等全市场日线同步
}

// followLongDays：同一维连续这么多个交易日取不到，就在策略跟踪里单独醒目提示。
const followLongDays = 2

// longGap 写出连续缺数的维度与天数；都不到 followLongDays 天时为空。
func longGap(names []string, days []int) string {
	var parts []string
	for i, name := range names {
		if days[i] >= followLongDays {
			parts = append(parts, fmt.Sprintf("「%s」连续 %d 个交易日", name, days[i]))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "、") + "缺数据"
}

func followHoldKey(key string) string { return "strategy_follow_hold:" + key }

// loadFollowHold 读一条策略当前版本的拦截记录；策略改过以后旧记录不算。
func loadFollowHold(ctx context.Context, st *store.Store, key, specVersion string) (followHold, bool, error) {
	var h followHold
	ok, err := st.LoadJSON(ctx, followHoldKey(key), &h)
	return h, ok && h.Date != "" && h.SpecVersion == specVersion, err
}

// usesTemperature 按策略定义判断目标仓位用不用综合温度（不按名字）：
// 大盘择时看持仓规则（只看估值的不用；分层持仓靠温度信号加减仓，步长为 0 时等于不用），条件择时看有没有“大盘温度”条件
// （“大盘估值分位”只用估值，不算），轮动和多因子不用。
func usesTemperature(def StrategyDef) bool {
	switch def.Kind {
	case registry.KindThermo:
		return def.Reference || (def.Params != nil && def.Params.Position.Rule != engine.PositionRuleValuation && def.Params.Position.Step != 0)
	case registry.KindRule:
		if def.Custom == nil || def.Custom.Plugin != "" {
			return false
		}
		for _, rule := range slices.Concat(def.Custom.BuyRules, def.Custom.SellRules) {
			if rule.Type == "thermo" {
				return true
			}
		}
	}
	return false
}

// scoreGap 说明 day 这天的综合温度缺什么；完整时为空。只有备用估值造成的降级不算：四个维度都在，温度本身是完整的。
func scoreGap(days []engine.Day, day string, weights [4]float64) dataGap {
	n := len(days)
	if n == 0 || days[n-1].Date != day {
		return dataGap{Text: "分数没算出"}
	}
	last := days[n-1]
	missing := engine.LatestMissingDims(days, weights)
	switch {
	case !last.Degraded && !engine.NoScore(last):
		return dataGap{}
	case len(missing) > 0:
		gap := dataGap{Text: "分数缺「" + strings.Join(missing, "、") + "」维度"}
		streaks := make([]int, len(missing))
		for i, name := range missing {
			k := slices.Index(engine.DimNames[:], name)
			for t := n - 1; t >= 0 && math.IsNaN(days[t].T[k]); t-- {
				streaks[i]++
			}
			gap.Bars = gap.Bars || k == breadthDim
		}
		gap.Long = longGap(missing, streaks)
		return gap
	case engine.NoScore(last):
		return dataGap{Text: "分数没算出"}
	}
	return dataGap{}
}

// breadthDim 是市场广度在 engine.DimNames 里的下标（它由全市场日线算出）。
const breadthDim = 2

// lastCloseDate 是本地最近一个有沪深300 收盘的日子。
func (r *Runner) lastCloseDate(ctx context.Context) (string, error) {
	closes, err := loadMetric(ctx, r.store, r.runtime(ctx).hub, r.mkt.Roles[market.RoleClose])
	if err != nil {
		return "", err
	}
	return closes[len(closes)-1].Date, nil
}

// waitsForData：这条策略会不会因为当天数据不完整而等待（用到综合温度，或多因子）。
func waitsForData(def StrategyDef) bool {
	return usesTemperature(def) || def.Kind == registry.KindMultiFactor
}

// followGap 说明这条策略用到的数据在 day 收盘后缺什么；不缺或用不到时 Text 为空。
// 大盘择时用策略自己的参数打分，条件择时读首页在用参数的得分（和各自引擎用的是同一份）；
// 多因子不用温度，但和市场广度共用全市场日线：当天的广度没算出来说明日线没到齐，截面不能用。
func (r *Runner) followGap(ctx context.Context, def StrategyDef, day string) (dataGap, error) {
	if !waitsForData(def) {
		return dataGap{}, nil
	}
	if def.Kind == registry.KindMultiFactor {
		cov, err := r.store.Coverage(ctx)
		if err != nil {
			return dataGap{}, err
		}
		last := ""
		for _, c := range cov {
			if c.Metric == r.mkt.Roles[market.RoleBreadth] {
				last = max(last, c.Last)
			}
		}
		// 广度只要求过半，调仓截面要全市场够数（见 store.FormalMarketDay）；不够时同样先等，不然 mfTarget 报错后这一期就漏了。
		needs := store.MarketNeeds{}
		if def.MF != nil {
			needs = MarketNeeds(*def.MF)
		}
		full, err := r.store.FormalMarketDay(ctx, needs, day)
		if errors.Is(err, store.ErrMarketFilling) {
			return dataGap{Text: err.Error(), Bars: true}, nil
		}
		if err != nil {
			return dataGap{}, err
		}
		if full != "" && (last == "" || full < last) {
			last = full
		}
		if last != "" && last < day { // 从没算过广度的库不判断
			days, err := r.store.TradingCalendar(ctx, last, day)
			if err != nil {
				return dataGap{}, err
			}
			behind := HealthCalendar{days}.daysAfter(last, day)
			return dataGap{Text: "全市场日线没到齐", Long: longGap([]string{"全市场日线"}, []int{behind}), Bars: true}, nil
		}
		return dataGap{}, nil
	}
	if def.Kind == registry.KindThermo {
		days, _, err := LoadDays(ctx, r.store, r.runtime(ctx).hub, r.mkt, *def.Params)
		if err != nil {
			return dataGap{}, err
		}
		return scoreGap(days, day, def.Params.Weights), nil
	}
	p, err := r.store.ActiveParamsReadOnly(ctx)
	if err != nil {
		return dataGap{}, err
	}
	days, err := r.store.Scores(ctx, r.mkt.ID, p.Version(), "", day)
	if err != nil {
		return dataGap{}, err
	}
	return scoreGap(days, day, p.Weights), nil
}

// followClosed：day 的评估截止了没有（调度截止时间加上最后一次重试的时间）。
func (r *Runner) followClosed(ctx context.Context, day string, now time.Time) bool {
	_, deadline := ScheduleWindow(ctx, r.store, DefaultScheduleStart, DefaultScheduleDeadline)
	return !now.Before(atShanghai(day, deadline+followCloseGrace))
}

// followAfterRescore 在同步以外的任务重算分数之后调用（全市场日线与广度补齐、补缺口等，它们不走 finishDailySync）：
// 今天有策略因缺数据被拦下就重新评估；开着收盘巡检、用到温度的策略也再巡检一次（巡检被拦时没有推送过）。
func (r *Runner) followAfterRescore(ctx context.Context) {
	now := r.now()
	day := dailySyncDate(now)
	if day == "" || ctx.Err() != nil {
		return
	}
	r.resumeHeldFollows(ctx, day, now)
	r.mu.Lock()
	watcher := r.strategyWatcher
	r.mu.Unlock()
	if watcher == nil {
		return
	}
	items, err := r.store.ListCustomStrategies(ctx)
	if err != nil {
		return
	}
	watchBars := false
	for _, item := range items {
		if !item.WatchEnabled {
			continue
		}
		if usesTemperature(customStrategyDef(item)) {
			watcher.enqueue(now)
			return
		}
		if item.Spec.Target.Kind == store.SecStock || item.Spec.Target.Kind == store.SecFund {
			watchBars = true
		}
	}
	// 队列串行处理，首轮巡检即使还没结束，消费时也能看到它记下的缺数策略。
	if watchBars {
		watcher.enqueueMissed(day)
	}
}

// resumeHeldFollows 只补当天仍在等待的跟踪策略。沿用收盘跟随的截止和去重规则。
func (r *Runner) resumeHeldFollows(ctx context.Context, day string, now time.Time) {
	if day != "" && ctx.Err() == nil && !r.followClosed(ctx, day, now) && r.hasFollowHold(ctx, day) {
		r.evaluateSimAccounts(ctx, now, true)
	}
}

// hasFollowHold：跟踪中的策略里有没有 day 这天被拦下、还没重新评估的。
func (r *Runner) hasFollowHold(ctx context.Context, day string) bool {
	bindings, err := r.store.AllSimBindings(ctx)
	if err != nil {
		return false
	}
	for _, b := range bindings {
		var h followHold
		if ok, err := r.store.LoadJSON(ctx, followHoldKey(b.StrategyKey), &h); err == nil && ok && h.Date == day && slices.Contains(h.Bindings, b) {
			return true
		}
	}
	return false
}

// followRecheckKind 是启动补评的任务名。
const followRecheckKind = "follow-recheck"

// RecheckHeldFollows 在服务启动时补一次检查：全市场任务补齐了当天的数据，但进程在重新评估之前退出，
// 而当天的每日同步又已经记为完成时，没有别的东西会再触发评估。
// 只看本地数据，不完整的照旧等；过了截止时间的不补（见 holdFollow）。
// 重算分数和评估占用任务槽，和同步互斥，不会把按旧数据算的分数写回去。已有任务在跑就跳过：同步完成后本来就会重新评估。
// 要在调度开始之前同步调用：补评只读本地、几秒做完，放到后台反而可能占着任务槽，让每日同步推迟 30 分钟。
// 收盘巡检只补今天还没发过信号的策略，交给巡检循环做（不占任务槽），不重复推送，也不触发盘后简报。
func (r *Runner) RecheckHeldFollows(ctx context.Context) {
	now := r.now()
	day := dailySyncDate(now)
	if day == "" || ctx.Err() != nil || r.followClosed(ctx, day, now) {
		return
	}
	items, err := r.store.ListCustomStrategies(ctx)
	if err != nil {
		log.Printf("启动检查：读取策略失败：%v", err)
		return
	}
	held := r.hasFollowHold(ctx, day)
	watch := slices.ContainsFunc(items, func(item store.CustomStrategyItem) bool { return missedWatch(item, day) })
	if !held && !watch {
		return
	}
	jobCtx, id, err := r.begin(ctx, followRecheckKind)
	if err != nil {
		log.Printf("启动检查：跳过，等正在运行的任务完成后重新评估：%v", err)
		return
	}
	state, detail := "done", "启动检查完成"
	// 也可能是在补齐之后、重算分数之前退出的：先按本地数据重算一次（幂等）。
	r.score(jobCtx, &state, &detail)
	if held && state == "done" {
		r.evaluateSimAccounts(jobCtx, now, true)
		if !r.hasFollowHold(jobCtx, day) {
			detail = "当天数据已补齐，等待中的策略已重新评估"
		}
	}
	status := r.finish(id, state, detail)
	log.Printf("启动检查：%s（%s）", detail, status.State)
	r.mu.Lock()
	watcher := r.strategyWatcher
	r.mu.Unlock()
	if watch && watcher != nil && status.State == "done" {
		watcher.enqueueMissed(day)
	}
}

// missedWatch：开着收盘巡检、用到温度、date 这天还没发过信号的策略。
func missedWatch(item store.CustomStrategyItem, date string) bool {
	return item.WatchEnabled && item.LastSignalDate != date && usesTemperature(customStrategyDef(item))
}

// customStrategyDef 只带判断数据依赖要用的字段。
func customStrategyDef(item store.CustomStrategyItem) StrategyDef {
	def := StrategyDef{Key: CustomStrategyKey(item.ID), Kind: registry.KindRule, Name: item.Name, Custom: &item.Spec}
	if item.Spec.Rotation != nil {
		def.Kind = registry.KindRotation
	}
	return def
}

// FollowHoldInfo 是“策略跟踪”里的一句话（Text）和它的悬停解释（Tip）。
type FollowHoldInfo struct {
	Date   string `json:"date"`
	Text   string `json:"text"`
	Tip    string `json:"tip"`
	Closed bool   `json:"closed"` // 已过截止：那天不出了
	// Long 非空时同一维已经连续两个以上交易日取不到（写明哪一维、几天），页面单独醒目提示。
	Long string `json:"long,omitempty"`
}

// followHoldLinger：新的收盘日出来（15:30）到当天例行同步评估之前，仍显示上一个收盘日的说明，不让提示中间消失几个小时。
const followHoldLinger = 150 * time.Minute

// followHoldInfo 给出最近一个收盘日的拦截说明；没有被拦或已经是更早的事时返回 nil。
func (r *Runner) followHoldInfo(ctx context.Context, b store.SimBinding, specVersion string, now time.Time) (*FollowHoldInfo, error) {
	h, ok, err := loadFollowHold(ctx, r.store, b.StrategyKey, specVersion)
	if err != nil || !ok || !slices.Contains(h.Bindings, b) || (h.Date != latestFinalTradingDay(ctx, r.store, now) && h.Date != latestFinalTradingDay(ctx, r.store, now.Add(-followHoldLinger))) {
		return nil, err
	}
	_, deadline := ScheduleWindow(ctx, r.store, DefaultScheduleStart, DefaultScheduleDeadline)
	until := atShanghai(h.Date, deadline).Format("15:04")
	what := "出提案"
	if b.Mode == store.SimFollowTrack {
		what = "评估"
	}
	info := &FollowHoldInfo{Date: h.Date, Closed: r.followClosed(ctx, h.Date, now), Long: h.Long}
	manual := ""
	if h.Bars {
		mode, err := r.store.Setting(ctx, SettingFullStocksMode)
		if err != nil {
			return nil, err
		}
		if mode == FullStocksManual {
			manual = "全市场个股同步设为“仅手动”，要手动同步一次才会评估。"
		}
	}
	if !info.Closed {
		info.Text = "今天" + h.Gap + "，等补齐后再评估"
		info.Tip = fmt.Sprintf("这条策略用到缺的数据，按不完整的数据会算错仓位，所以先不评估；已有的待确认提案照旧保留。补齐后自动评估，最晚到 %s。", until) + manual
		return info, nil
	}
	day := "今天"
	if shanghaiDate(now) != h.Date {
		day = h.Date[5:] + " "
	}
	info.Text = fmt.Sprintf("%s没%s：%s，到 %s 没补齐", day, what, h.Gap, until)
	info.Tip = "下一个交易日收盘后照常评估；已有的待确认提案照旧保留。" + manual
	return info, nil
}

// approveBlock 说明为什么现在不能核对这份提案（空表示可以核对）：最近一个收盘日的数据不完整、那天还没有新提案。
// 当天还在等补齐、过了截止没补齐、截止后才补齐，要等的东西不一样，分开写。
func (r *Runner) approveBlock(ctx context.Context, def StrategyDef, p store.SimProposal, now time.Time) (string, error) {
	if !waitsForData(def) {
		return "", nil
	}
	day, err := r.lastCloseDate(ctx)
	if err != nil {
		return "", err
	}
	gap, err := r.followGap(ctx, def, day)
	if err != nil {
		return "", err
	}
	hold, held, err := loadFollowHold(ctx, r.store, def.Key, def.SpecVersion)
	if err != nil {
		return "", err
	}
	held = held && hold.Date == day && p.SignalDate != day
	if gap.Text == "" && !held {
		return "", nil
	}
	if !r.followClosed(ctx, day, now) {
		if gap.Text == "" {
			return "今天的数据刚补齐，正在重新评估，请稍后看新提案；这份先保留", nil
		}
		return fmt.Sprintf("今天%s，暂时不能核对这份提案；补齐后会重新评估，以那时的提案为准，这份先保留", gap.Text), nil
	}
	next := "下一个交易日"
	if t, err := time.Parse(time.RFC3339, NextEvalAt(ctx, r.store, now)); err == nil {
		next = " " + t.In(ds.Shanghai).Format("01-02") + " "
	}
	if gap.Text == "" {
		return fmt.Sprintf("%s 的数据到截止后才补齐，那天没有重新评估，这份提案不能再核对；等%s收盘评估后的新提案", day[5:], next), nil
	}
	return fmt.Sprintf("%s 的%s，到截止没补齐，那天没有重新评估，这份提案不能再核对；等%s收盘评估后的新提案", day[5:], gap.Text, next), nil
}

// ScheduleWindow 读调度的开始与截止时间（距当日 0 点）；没设置或无效时用给的默认值。
func ScheduleWindow(ctx context.Context, st *store.Store, start, deadline time.Duration) (time.Duration, time.Duration) {
	if v, err := st.Setting(ctx, SettingScheduleStart); err == nil {
		if d, ok := ParseHHMM(v); ok {
			start = d
		}
	}
	if v, err := st.Setting(ctx, SettingScheduleDeadline); err == nil {
		if d, ok := ParseHHMM(v); ok && d > start {
			deadline = d
		}
	}
	return start, deadline
}
