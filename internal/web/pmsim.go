package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"market-thermometer/internal/job"
	"market-thermometer/internal/pmsim"
	"market-thermometer/internal/pmtrade"
	"market-thermometer/internal/store"
)

// ---- 预测市场模拟盘 ----

func (s *Server) configuredPMSim() *pmtrade.Sim {
	s.mu.RLock()
	broker, pm := s.pmSim, s.opt.PM
	s.mu.RUnlock()
	if !pm.Configured() {
		return nil
	}
	return broker
}

// 关闭行情后只回放本地账本，未结算持仓不尝试取价。
func (s *Server) readPMSim() (broker *pmtrade.Sim, readOnly bool) {
	if broker := s.configuredPMSim(); broker != nil {
		return broker, false
	}
	return pmtrade.NewSim(s.store, nil), true
}

func (s *Server) getPMSim(w http.ResponseWriter) *pmtrade.Sim {
	broker := s.configuredPMSim()
	if broker == nil {
		writeErr(w, http.StatusBadRequest, "预测市场行情未启用或不可用，模拟账户当前只读。请启用行情后再操作。")
		return nil
	}
	return broker
}

func (s *Server) pmSimState(w http.ResponseWriter, r *http.Request) {
	broker, readOnly := s.readPMSim()
	ctx := r.Context()
	accts, err := s.store.PMSimAccounts(ctx)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	views := []pmtrade.AccountView{}
	for _, a := range accts {
		v, err := broker.Account(ctx, a.ID)
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		v.Orders = nil // 列表只给汇总
		views = append(views, v)
	}
	halt, err := pmtrade.GlobalHalt(ctx, s.store)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": views, "readOnly": readOnly, "globalHalt": halt, "defaults": pmsim.DefaultParams()})
}

func (s *Server) createPMSimAccount(w http.ResponseWriter, r *http.Request) {
	if s.getPMSim(w) == nil {
		return
	}
	var req struct {
		Name   string        `json:"name"`
		Cash   float64       `json:"cash"`
		Params *pmsim.Params `json:"params"`
		Note   string        `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 60 || req.Cash <= 0 || req.Cash > 1e9 {
		writeErr(w, http.StatusBadRequest, "名称为 1–60 个字符，初始资金为正数")
		return
	}
	p := pmsim.DefaultParams()
	if req.Params != nil {
		p = *req.Params
	}
	if err := p.Validate(); err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	id, err := s.store.CreatePMSimAccount(r.Context(), store.PMSimAccount{Name: req.Name, Cash: req.Cash, Params: p, Note: req.Note}, s.now())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"id": id})
}

func (s *Server) pmSimAccount(w http.ResponseWriter, r *http.Request) {
	broker, readOnly := s.readPMSim()
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "账户 ID 无效")
		return
	}
	v, err := broker.Account(r.Context(), id)
	if errors.Is(err, pmtrade.ErrInvalid) {
		writeInternal(w, http.StatusNotFound, err)
		return
	} else if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if len(v.Orders) > 300 {
		v.Orders = v.Orders[:300]
	}
	writeJSON(w, http.StatusOK, struct {
		pmtrade.AccountView
		ReadOnly bool `json:"readOnly"`
	}{v, readOnly})
}

func (s *Server) setPMSimParams(w http.ResponseWriter, r *http.Request) {
	if s.getPMSim(w) == nil {
		return
	}
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "账户 ID 无效")
		return
	}
	var patch store.PMSimParamsPatch
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&patch); err != nil || patch == (store.PMSimParamsPatch{}) {
		writeErr(w, http.StatusBadRequest, "请提供要修改的风控参数")
		return
	}
	replace := r.Method == http.MethodPut
	p, err := s.store.UpdatePMSimParams(r.Context(), id, patch, replace)
	if errors.Is(err, store.ErrPMSimHaltConflict) {
		writeErr(w, http.StatusConflict, "旧版风控表单不能改变账户熔断状态，请刷新页面后重试")
		return
	}
	if errors.Is(err, store.ErrInvalidPMSimParams) {
		writeInternal(w, http.StatusBadRequest, err)
		return
	} else if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "账户不存在")
		return
	} else if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r.Context(), "pm.account.params", strconv.FormatInt(id, 10), map[string]any{
		"maxOrderUsd": p.MaxOrderUSD, "maxDailyUsd": p.MaxDailyUSD, "maxMarketUsd": p.MaxMarketUSD, "maxAssetUsd": p.MaxAssetUSD, "halted": p.Halted,
	})
	if replace {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "params": p})
}

func (s *Server) deletePMSimAccount(w http.ResponseWriter, r *http.Request) {
	if s.getPMSim(w) == nil {
		return
	}
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "账户 ID 无效")
		return
	}
	if err := s.store.DeletePMSimAccount(r.Context(), id); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r.Context(), "pm.account.delete", strconv.FormatInt(id, 10), nil)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// placePMSimOrder 下单（dryRun 为 true 时只试算）。风控拒单返回 200 与 status=rejected；请求无效返回 400。
func (s *Server) placePMSimOrder(w http.ResponseWriter, r *http.Request) {
	broker := s.getPMSim(w)
	if broker == nil {
		return
	}
	var req pmtrade.OrderReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !rePMSlug.MatchString(req.Slug) {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	req.Source = "manual" // 网页下单一律记为人工
	o, err := broker.Place(r.Context(), req)
	if errors.Is(err, pmtrade.ErrInvalid) {
		writeInternal(w, http.StatusBadRequest, err)
		return
	} else if err != nil {
		writeInternal(w, http.StatusBadGateway, err)
		return
	}
	s.audit(r.Context(), "pm.order", req.Slug, map[string]any{
		"account": req.Account, "side": req.Side, "outcome": req.Outcome, "status": o.Status, "shares": o.Fill.Shares, "gross": o.Fill.Gross, "reason": o.Reason,
	})
	writeJSON(w, http.StatusOK, o)
}

func (s *Server) setPMHalt(w http.ResponseWriter, r *http.Request) {
	var req struct {
		On bool `json:"on"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if err := pmtrade.SetGlobalHalt(r.Context(), s.store, req.On); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r.Context(), "pm.halt", "global", map[string]any{"on": req.On})
	if s.pusher != nil {
		state := "已解除"
		if req.On {
			state = "已开启（拒绝所有新委托）"
		}
		s.goBackground(func(ctx context.Context) {
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			s.pusher.SendAlert(ctx, "pm-halt-"+strconv.FormatBool(req.On), "🛑【风控告警 · Polymarket 全局熔断"+state+"】", []string{
				"操作来源：Web 控制台",
			})
		})
	}
	writeJSON(w, http.StatusOK, map[string]bool{"on": req.On})
}

// ---- 策略执行模式（shadow / hitl / auto_sim）与人工审批队列 ----

func (s *Server) pmExecGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, job.LoadPMExecConfig(r.Context(), s.store))
}

func (s *Server) pmExecSave(w http.ResponseWriter, r *http.Request) {
	cfg := job.DefaultPMExecConfig()
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	switch cfg.Mode {
	case "shadow", "hitl", "auto_sim":
	default:
		writeErr(w, http.StatusBadRequest, "模式须为 shadow / hitl / auto_sim")
		return
	}
	if cfg.Mode == "auto_sim" && cfg.AccountID <= 0 {
		writeErr(w, http.StatusBadRequest, "自动模拟盘模式必须绑定模拟账户")
		return
	}
	if cfg.OrderUSD <= 0 || cfg.OrderUSD > 10000 {
		writeErr(w, http.StatusBadRequest, "单笔金额须在 0–10000 之间")
		return
	}
	if err := s.store.SaveJSON(r.Context(), job.SettingPMExec, cfg); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r.Context(), "pm.exec", "config", map[string]any{
		"mode": cfg.Mode, "accountId": cfg.AccountID, "sizing": cfg.Sizing, "orderUsd": cfg.OrderUSD, "kSrc": cfg.KSrc, "minEdge": cfg.MinEdge,
	})
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) pmProposals(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.PMProposals(r.Context(), 100, s.now())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) pmProposalApprove(w http.ResponseWriter, r *http.Request) {
	broker := s.getPMSim(w)
	if broker == nil {
		return
	}
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "提案 ID 无效")
		return
	}
	var req struct {
		AccountID int64   `json:"accountId"`
		Amount    float64 `json:"amount"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	ctx := r.Context()
	prop, err := s.store.PMProposalByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "提案不存在")
		return
	} else if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if prop.Status != "pending" {
		writeErr(w, http.StatusConflict, "提案已处理："+prop.Status)
		return
	}
	if s.now().UnixMilli() >= prop.ExpiresAt {
		_ = s.store.ResolvePMProposal(ctx, id, "expired", 0, "已过确认时限")
		writeErr(w, http.StatusConflict, "提案已过期，请勿追单")
		return
	}
	acctID := req.AccountID
	if acctID <= 0 {
		acctID = prop.AccountID
	}
	if acctID <= 0 {
		writeErr(w, http.StatusBadRequest, "请指定要执行的模拟账户")
		return
	}
	amt := req.Amount
	if amt <= 0 {
		amt = prop.SuggestedUSD
	}
	o, err := broker.PlaceProposal(ctx, id, pmtrade.OrderReq{
		Account: acctID, Slug: prop.Slug, Cond: prop.Cond, Outcome: prop.Outcome,
		Side: pmsim.Buy, Amount: amt, Limit: prop.P, Source: "hitl:" + prop.Strategy,
	})
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusConflict, "提案已处理或过期")
		return
	}
	if err != nil {
		writeInternal(w, http.StatusBadGateway, err)
		return
	}
	s.audit(ctx, "pm.proposal.approve", strconv.FormatInt(id, 10), map[string]any{
		"slug": prop.Slug, "account": acctID, "orderId": o.ID, "status": o.Status, "gross": o.Fill.Gross, "reason": o.Reason,
	})
	writeJSON(w, http.StatusOK, map[string]any{"order": o})
}

func (s *Server) pmProposalReject(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "提案 ID 无效")
		return
	}
	if err := s.store.ResolvePMProposal(r.Context(), id, "rejected", 0, "人工拒绝"); errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusConflict, "提案不存在或已处理")
		return
	} else if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r.Context(), "pm.proposal.reject", strconv.FormatInt(id, 10), map[string]any{})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
