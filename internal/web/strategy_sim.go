package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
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

// ---------- v6-W1b 多策略跟踪 ----------

type simBindingsResponse struct {
	Bindings   []job.BindingInfo `json:"bindings"`
	Max        int               `json:"max"`
	AllocUsed  float64           `json:"allocUsed"` // 已分配的资金上限合计
	NextEvalAt string            `json:"nextEvalAt"`
}

func (s *Server) writeSimBindings(w http.ResponseWriter, r *http.Request, id int64) {
	list, err := s.runner.SimBindingsView(r.Context(), id, s.now())
	if s.simErr(w, err) {
		return
	}
	resp := simBindingsResponse{Bindings: list, Max: store.SimBindingMax, NextEvalAt: job.NextEvalAt(r.Context(), s.store, s.now())}
	for _, b := range list {
		resp.AllocUsed += b.AllocPct
	}
	writeJSON(w, http.StatusOK, resp)
}

// GET /api/sim/accounts/{id}/bindings：账户跟踪的策略（资金上限、方式、名下市值、最近一次评估的目标、下次评估时间、上线表现、体检）。
func (s *Server) simBindings(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusNotFound, "账户不存在")
		return
	}
	if _, err := s.store.SimAccount(r.Context(), id); s.simErr(w, err) {
		return
	}
	s.writeSimBindings(w, r, id)
}

// PUT /api/sim/accounts/{id}/bindings：{bindings:[{strategyKey, allocPct, mode}]} 整体替换。至多 4 条、资金上限合计 ≤100%；
// AI 来源、体检未通过或当前版本未体检的策略不能新设为“自动模拟”（400 并写明原因）。
func (s *Server) putSimBindings(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusNotFound, "账户不存在")
		return
	}
	var req struct {
		Bindings []job.SimBindingInput `json:"bindings"`
	}
	// 请求体是 {bindings:[…]}；也接受直接给数组（评审脚本与旧调用方的写法）。
	var raw json.RawMessage
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&raw)
	if err == nil {
		if trimmed := strings.TrimSpace(string(raw)); strings.HasPrefix(trimmed, "[") {
			err = json.Unmarshal(raw, &req.Bindings)
			if err == nil && req.Bindings == nil {
				req.Bindings = []job.SimBindingInput{}
			}
		} else {
			err = json.Unmarshal(raw, &req)
		}
	}
	if err != nil || req.Bindings == nil {
		writeErr(w, http.StatusBadRequest, "策略跟踪设置格式无效")
		return
	}
	for i := range req.Bindings {
		req.Bindings[i].StrategyKey = strings.TrimSpace(req.Bindings[i].StrategyKey)
	}
	list, err := s.runner.SetSimBindings(r.Context(), id, req.Bindings, s.now())
	if s.simErr(w, err) {
		return
	}
	detail := make([]map[string]any, 0, len(list))
	for _, b := range list {
		detail = append(detail, map[string]any{"strategyKey": b.StrategyKey, "allocPct": b.AllocPct, "mode": b.Mode})
	}
	s.audit(r.Context(), "sim.binding.update", strconv.FormatInt(id, 10), map[string]any{"bindings": detail})
	s.writeSimBindings(w, r, id)
}

// POST /api/sim/accounts/{id}/bindings/{key}/preview：立即试算。按最近一个收盘算一次调仓清单，只预览：不生成提案、不记信号、不下单。
func (s *Server) previewSimBinding(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusNotFound, "账户不存在")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 170*time.Second)
	defer cancel()
	p, err := s.runner.PreviewSimBinding(ctx, id, r.PathValue("key"), s.now())
	if errors.Is(err, job.ErrValuationUnknown) {
		writeInternal(w, http.StatusConflict, err)
		return
	}
	if s.simErr(w, err) {
		return
	}
	checks := []string{}
	if len(p.Plan.Orders) > 0 {
		if checks, err = job.PreviewSimOrderChecks(ctx, s.store, s.hub, market.CN, id, p.Plan.Orders, "strategy", s.now()); s.simErr(w, err) {
			return
		}
	}
	resp := planResponse(p.Plan)
	resp["plan"], resp["date"], resp["nextEvalAt"], resp["checks"], resp["names"] = p.Plan, p.Date, p.NextEvalAt, checks, s.planNames(ctx, p.Plan)
	resp["checkStatus"], resp["autoBlocked"], resp["mode"], resp["gap"] = p.CheckStatus, p.AutoBlocked, p.Mode, p.Gap
	writeJSON(w, http.StatusOK, resp)
}
