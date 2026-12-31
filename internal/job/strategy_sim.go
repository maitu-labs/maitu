package job

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

var strategyIndexETFs = map[string]string{"000300": "510300"}

// IndexETF 返回指数在模拟盘里对应的场内 ETF，没有映射时返回空串。
// 估值雷达的“对应 ETF”链接（v7-W3）也读这一张表，前端不另写映射。
func IndexETF(code string) string { return strategyIndexETFs[code] }

// ErrCryptoNotTradable：加密策略只做历史回测与指标告警，不生成模拟盘委托（交易安全红线）。
var ErrCryptoNotTradable = errors.New("加密标的策略只支持历史回测与指标告警，不能生成模拟盘委托或跟单")

// ErrCryptoNoWatch：收盘巡检按 A 股交易日运行，加密 1d K 线按 UTC 日界收盘，日期对不上，暂不支持。
var ErrCryptoNoWatch = errors.New("加密标的策略暂不支持收盘巡检（巡检按 A 股交易日运行），请改用永续指标或价格告警")

// ErrCryptoNoCombo：加密策略 7×24 交易、按 365 天年化，与 A 股策略交易日历不同，暂不支持放入母组合。
var ErrCryptoNoCombo = errors.New("加密标的策略与 A 股策略的交易日历和年化口径不同，暂不支持放入母组合")

// DefaultStrategyAllocPct 是把策略放进模拟盘时缺省的资金上限（占账户总资产）。
const DefaultStrategyAllocPct = 0.3

// StrategyRef 标明一次按策略生成的调仓归谁、能用多少资金（方案 v6 §4.5）。
type StrategyRef struct {
	previewOnly bool // 仅用于跟踪试算
	proposal    bool // 生成跟踪提案
	// Key 由服务端按已保存的策略生成（cs:<id>、mf:<id>），决定能卖哪些持仓；空表示未保存的回测策略，只买不卖。
	Key      string
	Name     string
	AllocPct float64 // 资金上限 (0, 1]
}

func (r *Runner) ConfirmStrategyRebalance(ctx context.Context, id int64, spec backtest.CustomSpec, ref StrategyRef, token string, now time.Time) ([]int64, string, error) {
	unlock := r.store.LockSimOrders()
	defer unlock()
	plan, date, err := r.planFromStrategy(ctx, id, spec, ref, now)
	if err != nil {
		return nil, "", err
	}
	if plan.Confirmation(id, date) != token {
		return nil, "", store.ErrSimProposalChanged
	}
	if len(plan.Orders) == 0 {
		return []int64{}, date, nil
	}
	ids, err := placeSimOrders(ctx, r.store, r.runtime(ctx).hub, r.mkt, id, plan.Orders, "strategy", now, 0, "", ref.Key)
	return ids, date, err
}

// PlanFromStrategy 计算指定策略的最新目标仓位，并复用普通模拟盘风控校验。
func (r *Runner) PlanFromStrategy(ctx context.Context, id int64, spec backtest.CustomSpec, ref StrategyRef, now time.Time) (*RebalancePlan, string, error) {
	plan, date, err := r.planFromStrategy(ctx, id, spec, ref, now)
	if err != nil {
		return nil, "", err
	}
	if len(plan.Orders) > 0 {
		if err := validateSimOrders(ctx, r.store, r.runtime(ctx).hub, r.mkt, id, slices.Clone(plan.Orders), "strategy", now); err != nil {
			return nil, "", err
		}
	}
	return plan, date, nil
}

// strategyTarget 是一条策略在最近一个收盘的目标：目标权重（相对资金上限）、范围、信号日。
type strategyTarget struct {
	Date       string
	DataTo     string // 轮动期间行情会更新，目标仍沿用最近一次调仓决策
	Targets    []sim.Target
	Scope      []string // 范围（目标代码总在范围内）
	OwnedScope bool     // 多因子：名下的全部持仓都在范围内（换掉的旧持仓要卖）
	Note       string
}

// Weight 是目标仓位合计（相对资金上限）。
func (t strategyTarget) Weight() float64 {
	w := 0.0
	for _, x := range t.Targets {
		w += x.Weight
	}
	return w
}

// customTarget 计算条件择时 / 轮动策略在最近一个收盘的目标：范围是策略自己的标的（单标的或轮动的标的池加避险资产）。
func (r *Runner) customTarget(ctx context.Context, spec backtest.CustomSpec) (strategyTarget, error) {
	if spec.Rotation == nil && spec.Target.IsCrypto() {
		return strategyTarget{}, ErrCryptoNotTradable
	}
	var date, dataTo string
	var targets []sim.Target
	var scope []string
	if spec.Rotation != nil {
		for _, code := range append(slices.Clone(spec.Rotation.Universe), spec.Rotation.SafeAsset) {
			if code = strings.TrimSpace(code); code != "" && !slices.Contains(scope, code) {
				scope = append(scope, code)
			}
		}
		rotation := *spec.Rotation
		rotation.To = ""
		result, err := r.RunRotationBacktest(ctx, rotation, false)
		if err != nil {
			return strategyTarget{}, err
		}
		date = result.TargetDate
		if n := len(result.Dates); n > 0 {
			dataTo = result.Dates[n-1]
		}
		var codes []string
		for code := range result.Target {
			codes = append(codes, code)
		}
		slices.Sort(codes)
		for _, code := range codes {
			if ds.TradingKind(code) != ds.KindFund {
				return strategyTarget{}, fmt.Errorf("轮动目标 %s 为指数，请使用对应的场内 ETF 生成委托", code)
			}
			targets = append(targets, sim.Target{Code: code, Weight: result.Target[code]})
		}
	} else {
		spec.To, spec.Benchmark = "", ""
		var etf string
		if spec.Target.Kind == "" || spec.Target.Kind == "index" {
			code := strings.TrimSpace(spec.Target.Code)
			if code == "" {
				code = "000300"
			}
			etf = strategyIndexETFs[code]
			if etf == "" {
				return strategyTarget{}, fmt.Errorf("指数 %s 未配置模拟盘映射，请使用对应的场内 ETF 代码生成委托", code)
			}
		}
		result, err := r.RunCustomBacktest(ctx, spec, false)
		if err != nil {
			return strategyTarget{}, err
		}
		if len(result.Position) == 0 {
			return strategyTarget{}, fmt.Errorf("策略缺少有效的历史仓位")
		}
		code := result.Spec.Target.Code
		if etf != "" {
			code = etf
		}
		date = result.To
		weight, _ := result.CloseIntent()
		targets = []sim.Target{{Code: code, Weight: weight}}
		scope = []string{code}
	}
	if date == "" {
		return strategyTarget{}, fmt.Errorf("策略尚无目标仓位")
	}
	return strategyTarget{Date: date, DataTo: dataTo, Targets: targets, Scope: scope, Note: "按策略目标仓位调仓（" + date + "）"}, nil
}

// planTarget 按目标生成一个账户的调仓预览（范围、名下数量、资金上限见 PlanRebalance）。
func (r *Runner) planTarget(ctx context.Context, id int64, t strategyTarget, ref StrategyRef, now time.Time) (*RebalancePlan, error) {
	plan, err := PlanRebalance(ctx, r.store, r.runtime(ctx).hub, r.mkt, id, slices.Clone(t.Targets), t.Note, now,
		PlanOptions{Mode: PlanStrategy, Codes: t.Scope, OwnedInScope: t.OwnedScope, StrategyKey: ref.Key, StrategyName: ref.Name, AllocPct: ref.AllocPct, previewOnly: ref.previewOnly, proposal: ref.proposal})
	if err != nil {
		return nil, err
	}
	if plan.Orders == nil {
		plan.Orders = []sim.Order{}
	}
	return plan, nil
}

// planFromStrategy 生成按策略调仓的预览：只卖归它名下的数量，目标市值 = 总资产 × 资金上限 × 目标仓位。
func (r *Runner) planFromStrategy(ctx context.Context, id int64, spec backtest.CustomSpec, ref StrategyRef, now time.Time) (*RebalancePlan, string, error) {
	t, err := r.customTarget(ctx, spec)
	if err != nil {
		return nil, "", err
	}
	plan, err := r.planTarget(ctx, id, t, ref, now)
	if err != nil {
		return nil, "", err
	}
	return plan, t.Date, nil
}
