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
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

// multiFactorSlots 让全进程同一时刻只跑一次多因子回测（网页回测、策略对比、卡片摘要、选股回测、AI 工具都经过这里）。
// 每次回测要逐期从 DuckDB 读全市场截面，并发时内存叠加、还互相抢 CPU。实测（2026-12-19，主实例数据副本，
// 2GB / 1 CPU 容器）：编辑页同时发“回测 + 对比”两次多因子，要么 DuckDB 报 Out of Memory（memory_limit 用满），
// 要么两次都拖过 170 秒超时；排队后先到的一次约 85 秒完成，后到的接着跑。
var multiFactorSlots = make(chan struct{}, 1)

// acquireMultiFactorSlot 排队等待多因子回测的执行权；请求取消或超时时立即放弃排队。
func acquireMultiFactorSlot(ctx context.Context) (func(), error) {
	select {
	case multiFactorSlots <- struct{}{}:
		return func() { <-multiFactorSlots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// RunMultiFactorBacktest 用本地数据运行多因子截面回测；交易日历与基准为沪深 300。同一时刻只跑一次，其余排队（见 multiFactorSlots）。
func (r *Runner) RunMultiFactorBacktest(ctx context.Context, spec backtest.MultiFactorSpec) (backtest.MultiFactorResult, error) {
	if err := spec.Validate(); err != nil {
		return backtest.MultiFactorResult{}, err
	}
	release, err := acquireMultiFactorSlot(ctx)
	if err != nil {
		return backtest.MultiFactorResult{}, err
	}
	defer release()
	cal, bench, err := r.multiFactorCalendar(ctx)
	if err != nil {
		return backtest.MultiFactorResult{}, err
	}
	return backtest.RunMultiFactor(ctx, r.store.MultiFactorSource(spec.From, spec.To), spec, cal, bench)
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
	if spec.From == "" {
		spec.From = "2000-01-01" // 预览只用最新截面，区间仅为通过校验
	}
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	cal, _, err := r.multiFactorCalendar(ctx)
	if err != nil {
		return nil, err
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
		return nil, errors.New("本地还没有已收盘的交易日")
	}
	// 与回测同一入口：方案带选股筛选条件时，按最新截面同口径过滤股票池
	cross, err := backtest.MultiFactorCross(ctx, r.store.MultiFactorSource(date, date), spec, date)
	if err != nil {
		return nil, err
	}
	picks, universe, _ := backtest.SelectMultiFactor(cross, spec)
	if len(picks) == 0 {
		return nil, fmt.Errorf("%s 没有符合条件的股票，请放宽过滤条件或先同步行情", date)
	}
	targets := make([]sim.Target, 0, len(picks))
	for _, p := range picks {
		targets = append(targets, sim.Target{Code: p.Code, Weight: p.Weight})
	}
	plan, err := PlanRebalance(ctx, r.store, r.runtime(ctx).hub, r.mkt, accountID, targets, fmt.Sprintf("按多因子方案最新截面（%s）调仓", date), now,
		PlanOptions{Mode: PlanStrategy, OwnedInScope: true, StrategyKey: ref.Key, StrategyName: ref.Name, AllocPct: ref.AllocPct})
	if err != nil {
		return nil, err
	}
	if plan.Orders == nil {
		plan.Orders = []sim.Order{}
	}
	if len(plan.Orders) > maxSimBatch {
		return nil, fmt.Errorf("调仓需要 %d 笔委托，超过单批上限 %d 笔，请减少持股数量或先手动清理旧持仓", len(plan.Orders), maxSimBatch)
	}
	return &MultiFactorProposal{Plan: plan, Date: date, Picks: picks, Universe: universe}, nil
}
