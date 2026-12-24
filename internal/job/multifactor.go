package job

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

// multiFactorSlots：容器内存限制低于 store.SmallContainerMemory（3GB）时，多因子回测全进程同一时刻只跑一次（网页回测、策略对比、卡片摘要、
// 选股回测、AI 工具都经过 RunMultiFactorBacktest）。每次回测要逐期从 DuckDB 读全市场截面，并发时内存叠加、还互相抢 CPU。
// 实测（2026-12-19，主实例数据副本，2GB / 1 CPU 容器）：编辑页同时发“回测 + 对比”两次多因子，要么 DuckDB 报
// Out of Memory（memory_limit 用满），要么两次都拖过 170 秒超时；排队后先到的一次约 82 秒完成，后到的接着跑。
// 不限内存或更大的容器（主实例 4GB）不排队、行为不变：那里预设回测、选股回测等后台任务单次可达 10 分钟，
// 排队会让网页上的回测等到超时。
// multiFactorSlots 为 nil 时不排队。
var multiFactorSlots = newMultiFactorSlots(store.ContainerMemoryLimit())

func newMultiFactorSlots(containerLimit int64) chan struct{} {
	if containerLimit > 0 && containerLimit < store.SmallContainerMemory {
		return make(chan struct{}, 1)
	}
	return nil
}

// ErrMultiFactorBusy：排队等到请求超时仍没轮到（前面还有一次多因子回测在跑），不是本次回测本身太慢。
var ErrMultiFactorBusy = errors.New("前面还有一次多因子回测在跑（小内存部署同一时刻只跑一次），排队超时，请稍后再试")

// acquireMultiFactorSlot 排队等待多因子回测的执行权；slots 为 nil 时直接放行。请求取消时立即放弃排队；
// 等到超时返回 ErrMultiFactorBusy。
func acquireMultiFactorSlot(ctx context.Context, slots chan struct{}) (func(), error) {
	if slots == nil {
		return func() {}, nil
	}
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, ErrMultiFactorBusy
		}
		return nil, ctx.Err()
	}
}

// RunMultiFactorBacktest 用本地数据运行多因子截面回测；交易日历与基准为沪深 300。小内存容器里同一时刻只跑一次（见 multiFactorSlots）。
func (r *Runner) RunMultiFactorBacktest(ctx context.Context, spec backtest.MultiFactorSpec) (backtest.MultiFactorResult, error) {
	return r.runMultiFactor(ctx, spec, nil)
}

// preparePresetScreens 在占用回测名额之前，把预设回测各决策日的筛选结果逐期算好并落库：这一步最慢，放在名额外面，
// 小内存容器里用户自己的回测不用等它。返回这次算出（或已经有）的期数与总期数；同一期重复调用直接用库里的结果。
func (r *Runner) preparePresetScreens(ctx context.Context, spec backtest.MultiFactorSpec) (done, total int, err error) {
	cal, bench, err := r.multiFactorCalendar(ctx)
	if err != nil {
		return 0, 0, err
	}
	days := backtest.DecisionDays(spec, cal, bench)
	src := r.store.MultiFactorSource(spec.From, spec.To)
	src.SaveScreens(presetScreenFilters())
	for _, d := range days {
		if _, err := src.ScreenCodes(ctx, d, *spec.Screen); err != nil {
			return done, len(days), err
		}
		done++
	}
	return done, len(days), nil
}

// runMultiFactor 同 RunMultiFactorBacktest；saved 里的筛选条件逐期结果落库复用（见 store.SaveScreens）。
func (r *Runner) runMultiFactor(ctx context.Context, spec backtest.MultiFactorSpec, saved []screen.Filter) (backtest.MultiFactorResult, error) {
	if err := spec.Validate(); err != nil {
		return backtest.MultiFactorResult{}, err
	}
	release, err := acquireMultiFactorSlot(ctx, multiFactorSlots)
	if err != nil {
		return backtest.MultiFactorResult{}, err
	}
	defer release()
	cal, bench, err := r.multiFactorCalendar(ctx)
	if err != nil {
		return backtest.MultiFactorResult{}, err
	}
	src := r.store.MultiFactorSource(spec.From, spec.To)
	src.SaveScreens(saved)
	return backtest.RunMultiFactor(ctx, src, spec, cal, bench)
}

func (r *Runner) multiFactorCalendar(ctx context.Context) ([]string, map[string]float64, error) {
	points, err := loadMetric(ctx, r.store, r.runtime(ctx).hub, r.mkt.Roles[market.RoleClose])
	if err != nil {
		return nil, nil, err
	}
	cal := make([]string, 0, len(points))
	bench := make(map[string]float64, len(points))
	for _, p := range points {
		cal = append(cal, p.Date)
		bench[p.Date] = p.Value
	}
	return cal, bench, nil
}

// MultiFactorProposal 是多因子方案最新一期的目标持仓与调仓预览。
type MultiFactorProposal struct {
	Plan     *RebalancePlan    `json:"plan"`
	Date     string            `json:"date"` // 决策日（最新已收盘交易日）
	Picks    []backtest.MFPick `json:"picks"`
	Universe int               `json:"universe"`
}

// maxSimBatch 与 validateSimOrders 的单批上限一致。
const maxSimBatch = 100

// PlanMultiFactor 用最新已收盘交易日的截面选股，生成把模拟账户调到目标持仓的委托预览，并预先做一次核心风控校验。
// ref.Key 为 mf:<id>：范围是归它名下的持仓加本期目标，资金上限按 ref.AllocPct。
func (r *Runner) PlanMultiFactor(ctx context.Context, accountID int64, spec backtest.MultiFactorSpec, ref StrategyRef, now time.Time) (*MultiFactorProposal, error) {
	p, err := r.planMultiFactor(ctx, accountID, spec, ref, now)
	if err != nil {
		return nil, err
	}
	if len(p.Plan.Orders) > 0 {
		if err := validateSimOrders(ctx, r.store, r.runtime(ctx).hub, r.mkt, accountID, slices.Clone(p.Plan.Orders), "strategy", now); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// ConfirmMultiFactor 重新计算预览并核对确认码，一致后经核心风控（含熔断）提交委托。
func (r *Runner) ConfirmMultiFactor(ctx context.Context, accountID int64, spec backtest.MultiFactorSpec, ref StrategyRef, token string, now time.Time) ([]int64, string, error) {
	unlock := r.store.LockSimOrders()
	defer unlock()
	p, err := r.planMultiFactor(ctx, accountID, spec, ref, now)
	if err != nil {
		return nil, "", err
	}
	if p.Plan.Confirmation(accountID, p.Date) != token {
		return nil, "", store.ErrSimProposalChanged
	}
	if len(p.Plan.Orders) == 0 {
		return []int64{}, p.Date, nil
	}
	ids, err := placeSimOrders(ctx, r.store, r.runtime(ctx).hub, r.mkt, accountID, p.Plan.Orders, "strategy", now, 0, "", ref.Key)
	return ids, p.Date, err
}

func (r *Runner) planMultiFactor(ctx context.Context, accountID int64, spec backtest.MultiFactorSpec, ref StrategyRef, now time.Time) (*MultiFactorProposal, error) {
	t, picks, universe, err := r.mfTarget(ctx, spec, now)
	if err != nil {
		return nil, err
	}
	plan, err := r.planTarget(ctx, accountID, t, ref, now)
	if err != nil {
		return nil, err
	}
	if len(plan.Orders) > maxSimBatch {
		return nil, fmt.Errorf("调仓需要 %d 笔委托，超过单批上限 %d 笔，请减少持股数量或先手动清理旧持仓", len(plan.Orders), maxSimBatch)
	}
	return &MultiFactorProposal{Plan: plan, Date: t.Date, Picks: picks, Universe: universe}, nil
}

// mfTarget 用最新已收盘交易日的截面选股，得出多因子方案的目标：范围是归它名下的持仓加本期目标。
func (r *Runner) mfTarget(ctx context.Context, spec backtest.MultiFactorSpec, now time.Time) (strategyTarget, []backtest.MFPick, int, error) {
	if spec.From == "" {
		spec.From = "2000-01-01" // 预览只用最新截面，区间仅为通过校验
	}
	if err := spec.Validate(); err != nil {
		return strategyTarget{}, nil, 0, err
	}
	cal, _, err := r.multiFactorCalendar(ctx)
	if err != nil {
		return strategyTarget{}, nil, 0, err
	}
	final := ds.LatestFinalDate(now)
	date := ""
	for i := len(cal) - 1; i >= 0; i-- {
		if cal[i] <= final {
			date = cal[i]
			break
		}
	}
	if date == "" {
		return strategyTarget{}, nil, 0, errors.New("本地还没有已收盘的交易日")
	}
	// 与回测同一入口：方案带选股筛选条件时，按最新截面同口径过滤股票池
	cross, err := backtest.MultiFactorCross(ctx, r.store.MultiFactorSource(date, date), spec, date)
	if err != nil {
		return strategyTarget{}, nil, 0, err
	}
	picks, universe, _ := backtest.SelectMultiFactor(cross, spec)
	if len(picks) == 0 {
		return strategyTarget{}, nil, 0, fmt.Errorf("%s 没有符合条件的股票，请放宽过滤条件或先同步行情", date)
	}
	targets := make([]sim.Target, 0, len(picks))
	for _, p := range picks {
		targets = append(targets, sim.Target{Code: p.Code, Weight: p.Weight})
	}
	return strategyTarget{Date: date, Targets: targets, OwnedScope: true, Note: fmt.Sprintf("按多因子方案最新截面（%s）调仓", date)}, picks, universe, nil
}

// mfDecisionDay 判断 day 是不是多因子方案的调仓决策日（与回测 multiFactorDecisions 同口径：每月 / 每周最后一个交易日；
// 双周取 ISO 偶数周的最后一个交易日）。下一个交易日按本地交易日历判断，未来日历没有同步时按工作日与内置休市日估算。
// 收盘跟随只在决策日出提案、记信号，避免每天按最新截面换股，和回测的调仓节奏不一致。
func (r *Runner) mfDecisionDay(ctx context.Context, spec backtest.MultiFactorSpec, day string) (bool, error) {
	d, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return false, err
	}
	next := ""
	for i := 1; i <= 20 && next == ""; i++ {
		c := d.AddDate(0, 0, i).Format(time.DateOnly)
		open, err := r.store.IsTradingDay(ctx, c)
		if err != nil {
			return false, err
		}
		if open {
			next = c
		}
	}
	if next == "" {
		return false, nil
	}
	key := func(s string) string {
		if spec.Rebalance == "" || spec.Rebalance == "monthly" {
			return s[:7]
		}
		t, _ := time.Parse(time.DateOnly, s)
		y, w := t.ISOWeek()
		return fmt.Sprintf("%d-%02d", y, w)
	}
	if key(day) == key(next) {
		return false, nil
	}
	if spec.Rebalance == "biweekly" {
		_, w := d.ISOWeek()
		return w%2 == 0, nil
	}
	return true, nil
}
