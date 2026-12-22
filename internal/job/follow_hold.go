package job

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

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
	Date        string `json:"date"`
	SpecVersion string `json:"specVersion"`
	Gap         string `json:"gap"`                // 缺什么，例如“分数缺「市场广度」维度”
	Decision    bool   `json:"decision,omitempty"` // 多因子：被拦的那天是调仓决策日，补评估时仍按决策日处理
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
func scoreGap(days []engine.Day, day string, weights [4]float64) string {
	n := len(days)
	if n == 0 || days[n-1].Date != day {
		return "分数没算出"
	}
	last := days[n-1]
	missing := engine.LatestMissingDims(days, weights)
	switch {
	case !last.Degraded && !engine.NoScore(last):
		return ""
	case len(missing) > 0:
		return "分数缺「" + strings.Join(missing, "、") + "」维度"
	case engine.NoScore(last):
		return "分数没算出"
	}
	return ""
}

// followGap 说明这条策略用到的数据在 day 收盘后缺什么；不缺或用不到时为空。day 为空取本地最近一个有沪深300 收盘的日子。
// 大盘择时用策略自己的参数打分，条件择时读首页在用参数的得分（和各自引擎用的是同一份）；
// 多因子不用温度，但和市场广度共用全市场日线：当天的广度没算出来说明日线没到齐，截面不能用。
func (r *Runner) followGap(ctx context.Context, def StrategyDef, day string) (string, error) {
	temperature := usesTemperature(def)
	if !temperature && def.Kind != registry.KindMultiFactor {
		return "", nil
	}
	if day == "" {
		closes, err := loadMetric(ctx, r.store, r.runtime(ctx).hub, r.mkt.Roles[market.RoleClose])
		if err != nil {
			return "", err
		}
		day = closes[len(closes)-1].Date
	}
	if def.Kind == registry.KindMultiFactor {
		cov, err := r.store.Coverage(ctx)
		if err != nil {
			return "", err
		}
		last := ""
		for _, c := range cov {
			if c.Metric == r.mkt.Roles[market.RoleBreadth] {
				last = max(last, c.Last)
			}
		}
		if last != "" && last < day { // 从没算过广度的库不判断
			return "全市场日线没到齐", nil
		}
		return "", nil
	}
	if def.Kind == registry.KindThermo {
		days, _, err := LoadDays(ctx, r.store, r.runtime(ctx).hub, r.mkt, *def.Params)
		if err != nil {
			return "", err
		}
		return scoreGap(days, day, def.Params.Weights), nil
	}
	p, err := r.store.ActiveParams(ctx, r.now())
	if err != nil {
		return "", err
	}
	days, err := r.store.Scores(ctx, r.mkt.ID, p.Version(), "", day)
	if err != nil {
		return "", err
	}
	return scoreGap(days, day, p.Weights), nil
}

// followClosed：day 的评估截止了没有（调度截止时间加上最后一次重试的时间）。
func (r *Runner) followClosed(ctx context.Context, day string, now time.Time) bool {
	_, deadline := scheduleWindow(ctx, r.store, defaultScheduleStart, defaultScheduleDeadline)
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
	bindings, err := r.store.AllSimBindings(ctx)
	if err != nil {
		return
	}
	for _, b := range bindings {
		var h followHold
		if ok, err := r.store.LoadJSON(ctx, followHoldKey(b.StrategyKey), &h); err == nil && ok && h.Date == day {
			r.followSimAccounts(ctx, now)
			break
		}
	}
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
	for _, item := range items {
		if item.WatchEnabled && usesTemperature(customStrategyDef(item)) {
			watcher.enqueue(now)
			return
		}
	}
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
}

// followHoldInfo 给出最近一个收盘日的拦截说明；没有被拦或已经是更早的事时返回 nil。
func (r *Runner) followHoldInfo(ctx context.Context, b store.SimBinding, specVersion string, now time.Time) (*FollowHoldInfo, error) {
	h, ok, err := loadFollowHold(ctx, r.store, b.StrategyKey, specVersion)
	if err != nil || !ok || h.Date != latestFinalTradingDay(ctx, r.store, now) {
		return nil, err
	}
	_, deadline := scheduleWindow(ctx, r.store, defaultScheduleStart, defaultScheduleDeadline)
	until := atShanghai(h.Date, deadline).Format("15:04")
	what := "出提案"
	if b.Mode == store.SimFollowTrack {
		what = "评估"
	}
	info := &FollowHoldInfo{Date: h.Date, Closed: r.followClosed(ctx, h.Date, now)}
	if !info.Closed {
		info.Text = "今天" + h.Gap + "，等补齐后再评估"
		info.Tip = fmt.Sprintf("这条策略用到缺的数据，按不完整的数据会算错仓位，所以先不评估；已有的待确认提案照旧保留。补齐后自动评估，最晚到 %s。", until)
		return info, nil
	}
	day := "今天"
	if shanghaiDate(now) != h.Date {
		day = h.Date[5:] + " "
	}
	info.Text = fmt.Sprintf("%s没%s：%s，到 %s 没补齐", day, what, h.Gap, until)
	info.Tip = "下一个交易日收盘后照常评估；已有的待确认提案照旧保留。"
	return info, nil
}

// scheduleWindow 读调度的开始与截止时间（距当日 0 点）；没设置或无效时用给的默认值。
func scheduleWindow(ctx context.Context, st *store.Store, start, deadline time.Duration) (time.Duration, time.Duration) {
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
