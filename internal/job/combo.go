package job

import (
	"context"
	"fmt"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/store"
)

type ComboSelection struct {
	StrategyID int64  `json:"strategyId"`
	Thermo     string `json:"thermo"`
}

func (r *Runner) RunComboBacktest(ctx context.Context, selections []ComboSelection, weights []float64, rebalance string, period backtest.ComboPeriod) (backtest.ComboResult, error) {
	if len(selections) < 2 || len(selections) > 6 {
		return backtest.ComboResult{}, fmt.Errorf("请选择 2–6 条子策略")
	}
	if err := period.Validate(); err != nil {
		return backtest.ComboResult{}, err
	}
	seen := map[ComboSelection]bool{}
	var saved map[int64]store.CustomStrategyItem
	var thermo backtest.Result
	var members []backtest.ComboMember
	for _, selection := range selections {
		if err := ctx.Err(); err != nil {
			return backtest.ComboResult{}, err
		}
		if seen[selection] || selection.StrategyID < 0 || (selection.Thermo != "") == (selection.StrategyID > 0) {
			return backtest.ComboResult{}, fmt.Errorf("每一行请选择一种不同的子策略")
		}
		seen[selection] = true
		if selection.StrategyID > 0 {
			if saved == nil {
				items, err := r.store.ListCustomStrategies(ctx)
				if err != nil {
					return backtest.ComboResult{}, err
				}
				saved = make(map[int64]store.CustomStrategyItem, len(items))
				for _, item := range items {
					saved[item.ID] = item
				}
			}
			item, ok := saved[selection.StrategyID]
			if !ok {
				return backtest.ComboResult{}, fmt.Errorf("已保存策略 #%d 不存在", selection.StrategyID)
			}
			if item.Spec.Rotation == nil && item.Spec.Target.IsCrypto() {
				return backtest.ComboResult{}, fmt.Errorf("%s：%w", item.Name, ErrCryptoNoCombo)
			}
			member, err := r.savedComboMember(ctx, item)
			if err != nil {
				return backtest.ComboResult{}, fmt.Errorf("%s：%w", item.Name, err)
			}
			members = append(members, member)
			continue
		}
		if thermo.Dates == nil {
			p, err := r.store.ActiveParams(ctx, r.now())
			if err != nil {
				return backtest.ComboResult{}, err
			}
			days, _, err := LoadDaysHistory(ctx, r.store, r.runtime(ctx).hub, r.mkt, p)
			if err != nil {
				return backtest.ComboResult{}, err
			}
			_, events := engine.RunSignals(days, p.SignalRules())
			cfg := backtest.DefaultConfig()
			cfg.Position = p.Position
			// 温度计子策略的交易成本与母组合一致（旧版本固定为 0，会高估温度计子策略）
			cfg.CostBps = period.CostBps
			thermo = backtest.Run(days, events, cfg)
		}
		found := false
		for _, strategy := range thermo.Strategies {
			if strategy.Name == selection.Thermo {
				members = append(members, backtest.ComboMember{Name: strategy.Label, Dates: thermo.Dates, Equity: strategy.Equity})
				found = true
				break
			}
		}
		if !found {
			return backtest.ComboResult{}, fmt.Errorf("所选大盘温度策略没有可用净值")
		}
	}
	return backtest.RunStrategyComboPeriod(members, weights, rebalance, period)
}

func (r *Runner) savedComboMember(ctx context.Context, item store.CustomStrategyItem) (backtest.ComboMember, error) {
	if item.Spec.Rotation != nil {
		res, err := r.RunRotationBacktest(ctx, *item.Spec.Rotation, false)
		return backtest.ComboMember{Name: item.Name, Dates: res.Dates, Equity: res.Equity}, err
	}
	res, err := r.RunCustomBacktest(ctx, item.Spec, false)
	// 沿用子策略自己的无风险利率（选了十年国债时 res.Spec.BondYields 已加载）
	return backtest.ComboMember{Name: item.Name, Dates: res.Dates, Equity: res.Equity, BondYields: res.Spec.BondYields}, err
}
