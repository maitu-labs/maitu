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

// RunMultiFactorBacktest 用本地数据运行多因子截面回测；沪深 300 交易日历，对照中证发布的全收益实值。小内存容器里和因子研究共用一个名额，
// 同一时刻只算一份（见 compute_gate.go）。
func (r *Runner) RunMultiFactorBacktest(ctx context.Context, spec backtest.MultiFactorSpec) (backtest.MultiFactorResult, error) {
	var saved []screen.Filter
	if spec.PresetID != "" { // 内置方案和后台重算共用已存下的逐期结果
		saved = presetScreenFilters()
	}
	return r.runMultiFactor(ctx, spec, saved)
}

// multiFactorTask 是多因子类计算的排队任务；ctx 带 BackgroundCompute 标记时按后台任务排。
func multiFactorTask(ctx context.Context, label string) *ComputeTask {
	t := &ComputeTask{gate: heavyGate, label: label, background: isBackgroundCompute(ctx)}
	if w, ok := ctx.Value(computeWaitKey{}).(*ComputeWait); ok {
		w.Watch(t)
	}
	return t
}

// presetScreenBlock 是后台准备内置方案时几期共用一遍取数：越多越省，但一块算完才落库，中途让路或超时要重算这一块。
const presetScreenBlock = 12

// preparePresetScreens 在回测之前，把预设回测各决策日的筛选结果逐期算好并落库。这一步最慢，每一期单独排一次队：
// 小内存容器里不和别的计算叠着占内存，用户点了什么就让路，算好的期数留着。返回这次算出（或已经有）的期数与总期数；同一期重复调用直接用库里的结果。
func (r *Runner) preparePresetScreens(ctx context.Context, spec backtest.MultiFactorSpec) (done, total int, err error) {
	cal, bench, err := r.multiFactorBacktestCalendar(ctx, spec)
	if err != nil {
		return 0, 0, err
	}
	days := backtest.DecisionDays(spec, cal, bench)
	var src *store.MultiFactorSource
	for i, d := range days {
		if err := multiFactorTask(ctx, "选股预设回测").Run(ctx, func(ctx context.Context) error {
			// 每块轮到时新建数据源：块与块之间可能隔很久，要用当时的数据和版本；中途让路、重算时也从新的开始
			if i%presetScreenBlock == 0 {
				src = r.store.MultiFactorSource(spec.From, spec.To)
				src.SaveScreens(presetScreenFilters())
				src.Plan(days[i:min(i+presetScreenBlock, len(days))])
			}
			_, err := src.ScreenCodes(ctx, d, *spec.Screen)
			return err
		}); err != nil {
			return done, len(days), err
		}
		done++
	}
	return done, len(days), nil
}

// runMultiFactor 同 RunMultiFactorBacktest；saved 里的筛选条件逐期结果落库复用（见 store.SaveScreens）。
// 参数和数据都没变时直接返回上次的结果（multifactor_cache.go），不排队；同一组参数同时来几个请求时只算一份。
func (r *Runner) runMultiFactor(ctx context.Context, spec backtest.MultiFactorSpec, saved []screen.Filter) (backtest.MultiFactorResult, error) {
	if err := spec.Validate(); err != nil {
		return backtest.MultiFactorResult{}, err
	}
	fresh, _ := ctx.Value(freshMultiFactorKey{}).(bool)
	for {
		key, cacheable := r.multiFactorResultKey(ctx, spec)
		if !cacheable {
			return r.computeMultiFactor(ctx, spec, saved, fresh)
		}
		if !fresh {
			if out, ok := r.mfResults.get(key); ok {
				return out, nil
			}
		}
		// 已经有同参请求在算：等它算完再回头取结果。各等各的，谁取消都只退出自己；
		// 领头的那个取消或失败时没有结果可取，下一轮由等着的接手自己算。
		done, leader := r.mfResults.join(key)
		if !leader {
			if w, ok := ctx.Value(computeWaitKey{}).(*ComputeWait); ok {
				w.watchShared(done)
			}
			select {
			case <-done:
				fresh = false
				continue
			case <-ctx.Done():
				return backtest.MultiFactorResult{}, computeStopped(ctx)
			}
		}
		defer r.mfResults.leave(key) // 计算中途 panic 也要放行等着的请求
		return r.computeMultiFactor(ctx, spec, saved, fresh)
	}
}

// computeMultiFactor 排队并计算一次回测，能存的结果存下来。
func (r *Runner) computeMultiFactor(ctx context.Context, spec backtest.MultiFactorSpec, saved []screen.Filter, fresh bool) (backtest.MultiFactorResult, error) {
	var out backtest.MultiFactorResult
	err := multiFactorTask(ctx, "多因子回测").Run(ctx, func(ctx context.Context) error {
		// 轮到之后再取一次键：排队时同一组参数可能已经有人算完，也以这一刻的数据版本为准
		key, cacheable := r.multiFactorResultKey(ctx, spec)
		if cacheable && !fresh {
			if cached, ok := r.mfResults.get(key); ok {
				out = cached
				return nil
			}
		}
		for attempt := 0; ; attempt++ {
			cal, bench, err := r.multiFactorBacktestCalendar(ctx, spec)
			if err != nil {
				return err
			}
			src := r.store.MultiFactorSource(spec.From, spec.To)
			src.SaveScreens(saved)
			if out, err = backtest.RunMultiFactor(ctx, src, spec, cal, bench); err != nil {
				return err
			}
			if r.mfResults.computed != nil {
				r.mfResults.computed()
			}
			// 回测是逐期读库的：算的过程中行情、财报或清单变了，前几期和后几期用的就不是同一份数据。
			// 算完再核对一次版本，变了重算一遍；再次变化时拒绝发布混用两个版本的结果
			after, still := r.multiFactorResultKey(ctx, spec)
			if after != "" && after == key {
				// 名额还没放手就存好：排在后面的同参请求轮到时一定看得到
				if cacheable && still {
					r.mfResults.put(key, out)
				}
				return nil
			}
			if attempt > 0 || after == "" {
				if ctx.Err() != nil {
					return context.Cause(ctx)
				}
				return store.ErrMarketChanging
			}
			key, cacheable = after, still
		}
	})
	if err != nil {
		return backtest.MultiFactorResult{}, err
	}
	return out, nil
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

// multiFactorBacktestCalendar 是回测用的交易日历：只到全市场日线够数的那一天。指数当天的点位先到、股票还没同步完时，
// 按当天那几只选股会把整期换错。
func (r *Runner) multiFactorBacktestCalendar(ctx context.Context, spec backtest.MultiFactorSpec) ([]string, map[string]float64, error) {
	cal, _, err := r.multiFactorCalendar(ctx)
	if err != nil {
		return nil, nil, err
	}
	full, err := r.store.FullMarketDay(ctx)
	if err != nil {
		return nil, nil, err
	}
	if full != "" {
		cal = slices.DeleteFunc(cal, func(d string) bool { return d > full })
	}
	// 日历不能随全收益缺值缩短，尤其不能跳过成交日或退回价格外推的估计值。
	bench, err := totalReturnCloses(ctx, r.store, spec.From, spec.To)
	if err != nil {
		return nil, nil, err
	}
	for _, d := range cal {
		if d >= spec.From && (spec.To == "" || d <= spec.To) && !(bench[d] > 0) {
			return nil, nil, fmt.Errorf("%s 缺少 %s 的中证实值，暂不能比较", backtest.MultiFactorBenchmark, d)
		}
	}
	return cal, bench, nil
}

func totalReturnCloses(ctx context.Context, st *store.Store, from, to string) (map[string]float64, error) {
	pts, err := st.Series(ctx, ds.CNHS300TRClose, "csindex", from, to)
	if err != nil {
		return nil, err
	}
	out := make(map[string]float64, len(pts))
	for _, p := range pts {
		out[p.Date] = p.Value
	}
	return out, nil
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
	// 要下单的不退回上一天：当天日线不够数时直接说明，免得按只到了几只的截面换仓。
	if full, err := r.store.FullMarketDay(ctx); err != nil {
		return strategyTarget{}, nil, 0, err
	} else if full != "" && full < date {
		return strategyTarget{}, nil, 0, fmt.Errorf("%s 的全市场日线还没同步完（完整的到 %s），同步做完后再试", date, full)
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
