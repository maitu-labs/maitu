package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

func (s *Server) setSimFollow(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusNotFound, "账户不存在")
		return
	}
	var req struct {
		StrategyID int64  `json:"strategyId"`
		Mode       string `json:"mode"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "策略跟随参数无效")
		return
	}
	if s.simErr(w, s.runner.SetSimFollow(r.Context(), id, req.StrategyID, req.Mode, s.now())) {
		return
	}
	s.audit(r.Context(), "sim.follow.config", strconv.FormatInt(id, 10), map[string]any{"mode": req.Mode, "strategyId": req.StrategyID})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) simProposals(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusNotFound, "账户不存在")
		return
	}
	if _, err := s.store.SimAccount(r.Context(), id); s.simErr(w, err) {
		return
	}
	items, err := s.store.SimProposals(r.Context(), id)
	if s.simErr(w, err) {
		return
	}
	// v6-W1b：每份提案带策略名称（任意 key）与下一次收盘评估时间；旧字段照旧。
	var keys []string
	for _, p := range items {
		if p.StrategyKey != "" && !slices.Contains(keys, p.StrategyKey) {
			keys = append(keys, p.StrategyKey)
		}
	}
	names, err := job.StrategyKeyNames(r.Context(), s.store, keys)
	if s.simErr(w, err) {
		return
	}
	next := job.NextEvalAt(r.Context(), s.store, s.now())
	type proposalView struct {
		store.SimProposal
		StrategyName string `json:"strategyName"`
		NextEvalAt   string `json:"nextEvalAt"`
	}
	out := make([]proposalView, 0, len(items))
	for _, p := range items {
		out = append(out, proposalView{SimProposal: p, StrategyName: names[p.StrategyKey], NextEvalAt: next})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) approveSimProposal(w http.ResponseWriter, r *http.Request) {
	account, ok := pathID(r, "id")
	id, proposalOK := pathID(r, "proposal")
	if !ok || !proposalOK {
		writeErr(w, http.StatusNotFound, "提案不存在")
		return
	}
	ids, err := s.runner.ApproveSimProposal(r.Context(), account, id, s.now())
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "提案不存在")
		return
	}
	if s.simErr(w, err) {
		return
	}
	s.audit(r.Context(), "sim.follow.approve", strconv.FormatInt(account, 10), map[string]any{"proposalId": id, "count": len(ids)})
	writeJSON(w, http.StatusOK, map[string]any{"ids": ids})
}

func (s *Server) dismissSimProposal(w http.ResponseWriter, r *http.Request) {
	account, ok := pathID(r, "id")
	id, proposalOK := pathID(r, "proposal")
	if !ok || !proposalOK {
		writeErr(w, http.StatusNotFound, "提案不存在")
		return
	}
	err := s.runner.DismissSimProposal(r.Context(), account, id, s.now())
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "提案不存在")
		return
	}
	if s.simErr(w, err) {
		return
	}
	s.audit(r.Context(), "sim.follow.dismiss", strconv.FormatInt(account, 10), map[string]any{"proposalId": id})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) simAttribution(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusNotFound, "账户不存在")
		return
	}
	v, _, err := job.LoadSim(r.Context(), s.store, s.hub, market.CN, id, nil, s.now())
	if s.simErr(w, err) {
		return
	}
	items := make([]sim.HoldingAttribution, 0, len(v.State.Attribution))
	secs := make([]store.Security, 0, len(v.State.Attribution))
	for _, it := range v.State.Attribution {
		secs = append(secs, store.Security{Kind: it.Kind, Code: it.Code})
	}
	names := s.secNames(r.Context(), secs)
	for _, it := range v.State.Attribution {
		it.Name = names[it.Kind+":"+it.Code]
		items = append(items, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "asOf": v.State.AsOf, "equity": v.State.Equity, "initialCash": v.Account.Cash})
}
