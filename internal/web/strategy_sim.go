package web

import (
	"encoding/json"
	"net/http"
	"strconv"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/job"
)

func (s *Server) simFromStrategy(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusNotFound, "账户不存在")
		return
	}
	var req struct {
		StrategyID int64                `json:"strategyId"`
		Spec       *backtest.CustomSpec `json:"spec"`
		Confirm    string               `json:"confirm"`
		// AllocPct 是资金上限（0–1，缺省 0.3）。StrategyKey 只作回显：能卖哪些持仓由服务端按 strategyId 生成的 key 决定。
		AllocPct    *float64 `json:"allocPct"`
		StrategyKey string   `json:"strategyKey"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || (req.StrategyID > 0) == (req.Spec != nil) {
		writeErr(w, http.StatusBadRequest, "请选择一个已保存策略或回测策略")
		return
	}
	alloc, ok := allocPctParam(req.AllocPct)
	if !ok {
		writeErr(w, http.StatusBadRequest, "资金上限须在 1%–100% 之间")
		return
	}
	ctx := r.Context()
	ref := job.StrategyRef{Name: "回测中的策略（未保存）", AllocPct: alloc}
	if req.StrategyID > 0 {
		items, err := s.store.ListCustomStrategies(ctx)
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		for _, item := range items {
			if item.ID == req.StrategyID {
				req.Spec = &item.Spec
				ref.Key, ref.Name = job.CustomStrategyKey(item.ID), item.Name
				break
			}
		}
		if req.Spec == nil {
			writeErr(w, http.StatusNotFound, "策略不存在")
			return
		}
	}
	now := s.now()
	if req.Confirm == "" {
		plan, date, err := s.runner.PlanFromStrategy(ctx, id, *req.Spec, ref, now)
		if s.simErr(w, err) {
			return
		}
		resp := planResponse(plan)
		resp["plan"], resp["date"], resp["confirm"], resp["names"] = plan, date, plan.Confirmation(id, date), s.planNames(ctx, plan)
		writeJSON(w, http.StatusOK, resp)
		return
	}
	ids, date, err := s.runner.ConfirmStrategyRebalance(ctx, id, *req.Spec, ref, req.Confirm, now)
	if s.simErr(w, err) {
		return
	}
	s.audit(ctx, "sim.order", strconv.FormatInt(id, 10), map[string]any{"source": "strategy", "count": len(ids), "strategyId": req.StrategyID,
		"strategyKey": ref.Key, "allocPct": alloc, "signalDate": date})
	writeJSON(w, http.StatusOK, map[string]any{"ids": ids})
}

// allocPctParam 解析资金上限：缺省 0.3；须在 (0, 1] 之间（不足 1% 视为无效）。
func allocPctParam(v *float64) (float64, bool) {
	if v == nil {
		return job.DefaultStrategyAllocPct, true
	}
	if !(*v >= 0.01 && *v <= 1) {
		return 0, false
	}
	return *v, true
}

// planResponse 把调仓预览的范围信息摊到响应顶层（方案 v6 §4.4 的返回结构）：scope、allocPct、protected、strategyName 等。
func planResponse(plan *job.RebalancePlan) map[string]any {
	resp := map[string]any{}
	if plan.Scope != nil {
		resp["scope"] = plan.Scope
	}
	if plan.StrategyName != "" || plan.StrategyKey != "" || plan.AllocPct > 0 {
		protected := plan.Protected
		if protected == nil {
			protected = []job.PlanHolding{}
		}
		resp["allocPct"], resp["budget"], resp["targetWeight"] = plan.AllocPct, plan.Budget, plan.TargetWeight
		resp["strategyKey"], resp["strategyName"], resp["buyOnly"], resp["protected"] = plan.StrategyKey, plan.StrategyName, plan.BuyOnly, protected
	}
	if plan.OutOfTarget != nil {
		resp["outOfTarget"] = plan.OutOfTarget
	}
	return resp
}
