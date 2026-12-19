package job

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

func (r *Runner) SetSimFollow(ctx context.Context, accountID, strategyID int64, mode string, now time.Time) error {
	switch mode {
	case store.SimFollowOff:
		strategyID = 0
	case store.SimFollowProposal, store.SimFollowAuto:
		strategy, err := r.simFollowStrategy(ctx, strategyID)
		if err != nil {
			return err
		}
		if err := validateFollowTarget(strategy.Spec); err != nil {
			return err
		}
	default:
		return fmt.Errorf("跟随模式须为关闭、提案审批或自动模拟")
	}
	return r.store.SetSimFollow(ctx, accountID, strategyID, mode, now)
}

func validateFollowTarget(spec backtest.CustomSpec) error {
	if spec.Rotation == nil && spec.Target.IsCrypto() {
		return ErrCryptoNotTradable
	}
	if spec.Rotation != nil {
		for _, code := range append(slices.Clone(spec.Rotation.Universe), spec.Rotation.SafeAsset) {
			if code != "" && ds.KindOf(code) != ds.KindFund {
				return fmt.Errorf("轮动标的 %s 须使用对应的场内 ETF 才能跟随", code)
			}
		}
	} else if spec.Target.Kind == "" || spec.Target.Kind == "index" {
		code := strings.TrimSpace(spec.Target.Code)
		if code != "" && strategyIndexETFs[code] == "" {
			return fmt.Errorf("指数 %s 未配置模拟盘映射，请使用对应的场内 ETF", code)
		}
	} else if (spec.Target.Kind != "stock" && spec.Target.Kind != "fund") || ds.KindOf(spec.Target.Code) != spec.Target.Kind {
		return fmt.Errorf("跟随标的须为模拟盘支持的股票或场内 ETF")
	}
	return nil
}

func (r *Runner) simFollowStrategy(ctx context.Context, id int64) (store.CustomStrategyItem, error) {
	items, err := r.store.ListCustomStrategies(ctx)
	if err != nil {
		return store.CustomStrategyItem{}, err
	}
	for _, item := range items {
		if item.ID == id {
			return item, nil
		}
	}
	return store.CustomStrategyItem{}, fmt.Errorf("所选跟随策略不存在")
}

func (r *Runner) followSimAccounts(ctx context.Context, now time.Time) {
	local := now.In(ds.Shanghai)
	day := local.Format(time.DateOnly)
	if local.Weekday() == time.Saturday || local.Weekday() == time.Sunday || day != ds.LatestFinalDate(now) {
		return
	}
	accounts, err := r.store.SimAccounts(ctx)
	if err != nil || !slices.ContainsFunc(accounts, func(a store.SimAccount) bool { return a.FollowMode != store.SimFollowOff }) {
		return
	}
	// 已有当日指数正式收盘才运行，避免节假日或同步失败时使用旧信号。
	closes, err := loadMetric(ctx, r.store, r.runtime(ctx).hub, r.mkt.Roles[market.RoleClose])
	if err != nil || len(closes) == 0 || closes[len(closes)-1].Date != day {
		return
	}
	for _, a := range accounts {
		if ctx.Err() != nil {
			return
		}
		if a.FollowMode != store.SimFollowProposal && a.FollowMode != store.SimFollowAuto {
			continue
		}
		if err := r.followSimAccount(ctx, a, day, now); err != nil && !errors.Is(err, store.ErrSimProposalChanged) {
			r.logf("✗ 模拟账户 %s 跟随：%v", a.Name, err)
		}
	}
}

func (r *Runner) followSimAccount(ctx context.Context, account store.SimAccount, day string, now time.Time) error {
	unlock := r.store.LockSimOrders()
	defer unlock()
	proposal, err := r.store.DailySimProposal(ctx, account.ID, account.FollowStrategyID, day)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if proposal.ID != 0 && (proposal.Mode != store.SimFollowAuto || proposal.Status != "pending") {
		return nil
	}
	strategy, err := r.simFollowStrategy(ctx, account.FollowStrategyID)
	if err != nil {
		return err
	}
	plan, date, err := r.planFromStrategy(ctx, account.ID, strategy.Spec, followRef(strategy), now)
	if err != nil || date != day {
		return err
	}
	if proposal.ID == 0 {
		encoded, err := json.Marshal(plan)
		if err != nil {
			return err
		}
		status := "pending"
		if len(plan.Orders) == 0 {
			status = "no_orders"
		}
		proposal, err = r.store.SaveSimProposal(ctx, store.SimProposal{AccountID: account.ID, StrategyID: strategy.ID,
			SignalDate: day, Plan: encoded, Mode: account.FollowMode, Status: status}, now)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	if proposal.Mode != store.SimFollowAuto || proposal.Status != "pending" {
		return nil
	}
	if !sameSimProposal(plan, proposal) {
		return r.store.ResolveSimProposal(ctx, account.ID, proposal.ID, "superseded", "账户或策略调仓目标已变化", now)
	}
	ids, err := placeSimOrders(ctx, r.store, r.runtime(ctx).hub, r.mkt, account.ID, plan.Orders, "strategy", now, proposal.ID, strategy.SpecJSON, CustomStrategyKey(strategy.ID))
	if errors.Is(err, ErrSimRiskRejected) {
		return errors.Join(err, r.store.RejectAutoSimProposal(ctx, proposal, err.Error(), now))
	}
	if err != nil {
		return err
	}
	return r.store.AddAudit(ctx, "strategy", "sim.follow.submit", strconv.FormatInt(account.ID, 10),
		map[string]any{"strategyId": strategy.ID, "signalDate": day, "proposalId": proposal.ID, "count": len(ids)}, now)
}

func sameSimProposal(plan *RebalancePlan, proposal store.SimProposal) bool {
	var saved RebalancePlan
	return json.Unmarshal(proposal.Plan, &saved) == nil && slices.Equal(saved.Orders, plan.Orders) && slices.Equal(saved.Targets, plan.Targets)
}

func (r *Runner) ApproveSimProposal(ctx context.Context, accountID, id int64, now time.Time) ([]int64, error) {
	unlock := r.store.LockSimOrders()
	defer unlock()
	proposal, err := r.store.SimProposal(ctx, accountID, id)
	if err != nil {
		return nil, err
	}
	if proposal.Mode != store.SimFollowProposal || proposal.Status != "pending" {
		return nil, store.ErrSimProposalChanged
	}
	strategy, err := r.simFollowStrategy(ctx, proposal.StrategyID)
	if err != nil {
		return nil, err
	}
	plan, date, err := r.planFromStrategy(ctx, accountID, strategy.Spec, followRef(strategy), now)
	if err != nil {
		return nil, err
	}
	if date != proposal.SignalDate || !sameSimProposal(plan, proposal) {
		return nil, store.ErrSimProposalChanged
	}
	return placeSimOrders(ctx, r.store, r.runtime(ctx).hub, r.mkt, accountID, plan.Orders, "strategy", now, id, strategy.SpecJSON, CustomStrategyKey(strategy.ID))
}

// CustomStrategyKey 是已保存的自定义 / 轮动策略在委托上的标记（与策略注册表的 key 约定一致）。
func CustomStrategyKey(id int64) string { return "cs:" + strconv.FormatInt(id, 10) }

// MultiFactorKey 是多因子方案在委托上的标记。
func MultiFactorKey(id int64) string { return "mf:" + strconv.FormatInt(id, 10) }

// followRef：单策略跟随沿用“整个账户跟随”的资金规模（资金上限 100%），但同样只动策略范围内、归它名下的持仓。
func followRef(strategy store.CustomStrategyItem) StrategyRef {
	return StrategyRef{Key: CustomStrategyKey(strategy.ID), Name: strategy.Name, AllocPct: 1}
}

func (r *Runner) DismissSimProposal(ctx context.Context, accountID, id int64, now time.Time) error {
	unlock := r.store.LockSimOrders()
	defer unlock()
	p, err := r.store.SimProposal(ctx, accountID, id)
	if err != nil {
		return err
	}
	if p.Mode != store.SimFollowProposal || p.Status != "pending" {
		return store.ErrSimProposalChanged
	}
	return r.store.ResolveSimProposal(ctx, accountID, id, "dismissed", "用户忽略", now)
}
