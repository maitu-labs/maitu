package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// 多因子截面回测（P9-C4）：回测、方案保存与模拟盘调仓提案（预览 → 确认，强制经过 sim.Checkers 与熔断）。

// 用户点了在等的多因子计算（回测、策略对比）：小内存部署要排队，排队和计算分开计时。
// 前端对这两个接口的时限（web/src/api/timeouts.ts 的 QUEUED_TIMEOUT_MS）要大于两者之和，改这里时一起改；
// TestQueuedTimeoutsMatchFrontend 会核对。
var (
	multiFactorQueueLimit = 5 * time.Minute
	multiFactorRunLimit   = 170 * time.Second
)

func (s *Server) multiFactorBenchmark(w http.ResponseWriter, r *http.Request) {
	progress, err := s.runner.BacktestBenchmark(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if len(progress.Gaps) > 0 {
		var spec backtest.MultiFactorSpec
		q := r.URL.Query()
		if raw := q.Get("screener"); raw != "" {
			var req screenerBacktestRequest
			if json.Unmarshal([]byte(raw), &req) != nil {
				writeErr(w, http.StatusBadRequest, "选股条件格式无效")
				return
			}
			spec, _, _, _ = sbtSpec(req, progress.FullDay)
		} else if raw := q.Get("spec"); raw != "" && json.Unmarshal([]byte(raw), &spec) != nil {
			writeErr(w, http.StatusBadRequest, "多因子方案格式无效")
			return
		}
		progress, err = progress.ForMarket(r.Context(), s.store, spec)
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, progress)
}

func (s *Server) multiFactorBacktest(w http.ResponseWriter, r *http.Request) {
	var spec backtest.MultiFactorSpec
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&spec); err != nil {
		writeErr(w, http.StatusBadRequest, "多因子回测参数格式无效")
		return
	}
	ctx, cancel := job.WithComputeLimits(r.Context(), multiFactorQueueLimit, multiFactorRunLimit)
	defer cancel()
	began := time.Now()
	ctx, wait := job.WatchCompute(ctx)
	if run := r.URL.Query().Get("run"); run != "" && len(run) <= multiFactorRunMaxLen {
		multiFactorWaits.Store(run, wait)
		defer multiFactorWaits.Delete(run)
	}
	result, err := s.runner.RunMultiFactorBacktest(ctx, spec)
	if err != nil {
		if errors.Is(err, job.ErrComputeBusy) {
			writeErr(w, http.StatusGatewayTimeout, err.Error())
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			writeErr(w, http.StatusGatewayTimeout, "回测超时：请缩短区间或降低调仓频率")
			return
		}
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	sufficiency := multiFactorSufficiency(result)
	out := struct {
		backtest.MultiFactorResult
		History       *backtest.RelativeHistory `json:"history,omitempty"`
		PresetHistory *backtest.RelativeHistory `json:"presetHistory,omitempty"`
	}{MultiFactorResult: result}
	if sufficiency.Sufficient {
		out.History, err = job.MultiFactorHistory(ctx, s.store, result)
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		// 导出的逐年收益也不能跨过日历缺口。原始回测缓存保持不变。
		out.Yearly = make([]backtest.YearlyStat, 0, len(result.Yearly))
		for _, y := range out.History.Years {
			if !y.Missing {
				out.Yearly = append(out.Yearly, y.YearlyStat)
			}
		}
		if spec.PresetID != "" {
			if b, err := job.CachedPresetBacktest(ctx, s.store, spec.PresetID); err == nil {
				out.PresetHistory = b.ReplayHistory(result.Spec)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out, "elapsedMs": time.Since(began).Milliseconds(),
		"sufficient": sufficiency.Sufficient, "reason": sufficiency.Reason})
}

// multiFactorWaits 记着正在进行的多因子回测：页面给这次请求起的编号 → 排队情况。回测本身是一次长请求，排队时页面另外来问。
var multiFactorWaits sync.Map // string → *job.ComputeWait

const multiFactorRunMaxLen = 64

// GET /api/multifactor/backtest/wait?run=编号：这次回测是不是还在排队、前面在算什么、等了多久。
// 已经在算、已经结束或编号不认识时 queuedBehind 为空。
func (s *Server) multiFactorWait(w http.ResponseWriter, r *http.Request) {
	out := struct {
		QueuedBehind string `json:"queuedBehind"`
		WaitedSec    int    `json:"waitedSec"`
	}{}
	if v, ok := multiFactorWaits.Load(r.URL.Query().Get("run")); ok {
		behind, waited := v.(*job.ComputeWait).Queued()
		out.QueuedBehind, out.WaitedSec = behind, int(waited.Seconds())
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) multiFactorStrategies(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.MultiFactorStrategies(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) saveMultiFactorStrategy(w http.ResponseWriter, r *http.Request) {
	var req store.MultiFactorStrategy
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "方案格式无效")
		return
	}
	if err := req.Spec.Validate(); err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	saved, err := s.store.SaveMultiFactorStrategy(r.Context(), req, s.now())
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "方案不存在")
		return
	}
	if err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	s.audit(r.Context(), "multifactor.save", strconv.FormatInt(saved.ID, 10), map[string]any{"name": saved.Name})
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) deleteMultiFactorStrategy(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusNotFound, "方案不存在")
		return
	}
	if err := s.store.DeleteMultiFactorStrategy(r.Context(), id); errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "方案不存在")
		return
	} else if inUse := (*store.StrategyInUseError)(nil); errors.As(err, &inUse) {
		writeErr(w, http.StatusConflict, inUse.Message) // v6-W2：还在模拟盘里管着东西（跟随、待成交委托、名下持仓）不能删
		return
	} else if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r.Context(), "multifactor.delete", strconv.FormatInt(id, 10), nil)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// simFromMultiFactor 用已保存的多因子方案生成当期目标持仓调仓提案；带 confirm 时核对后下单。
func (s *Server) simFromMultiFactor(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusNotFound, "账户不存在")
		return
	}
	var req struct {
		StrategyID int64  `json:"strategyId"`
		Confirm    string `json:"confirm"`
		// AllocPct 是资金上限（0–1，缺省 0.3）。StrategyKey 只作回显：能卖哪些持仓由服务端按 mf:<id> 决定。
		AllocPct    *float64 `json:"allocPct"`
		StrategyKey string   `json:"strategyKey"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil || req.StrategyID <= 0 {
		writeErr(w, http.StatusBadRequest, "请选择一个已保存的多因子方案")
		return
	}
	alloc, ok := allocPctParam(req.AllocPct)
	if !ok {
		writeErr(w, http.StatusBadRequest, "资金上限须在 1%–100% 之间")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 170*time.Second)
	defer cancel()
	item, err := s.store.MultiFactorStrategy(ctx, req.StrategyID)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "多因子方案不存在")
		return
	} else if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	now := s.now()
	ref := job.StrategyRef{Key: job.MultiFactorKey(item.ID), Name: item.Name, AllocPct: alloc}
	if req.Confirm == "" {
		p, err := s.runner.PlanMultiFactor(ctx, id, item.Spec, ref, now)
		if s.simErr(w, err) {
			return
		}
		names := s.planNames(ctx, p.Plan)
		for code, name := range pickNames(p.Picks) {
			if name != "" {
				names[code] = name
			}
		}
		resp := planResponse(p.Plan)
		resp["plan"], resp["date"], resp["picks"], resp["universe"] = p.Plan, p.Date, p.Picks, p.Universe
		resp["confirm"], resp["names"] = p.Plan.Confirmation(id, p.Date), names
		writeJSON(w, http.StatusOK, resp)
		return
	}
	ids, date, err := s.runner.ConfirmMultiFactor(ctx, id, item.Spec, ref, req.Confirm, now)
	if s.simErr(w, err) {
		return
	}
	s.audit(ctx, "sim.order", strconv.FormatInt(id, 10), map[string]any{"source": "multifactor", "count": len(ids), "multifactorId": req.StrategyID,
		"strategyKey": ref.Key, "allocPct": alloc, "signalDate": date})
	writeJSON(w, http.StatusOK, map[string]any{"ids": ids, "date": date})
}

func pickNames(picks []backtest.MFPick) map[string]string {
	out := make(map[string]string, len(picks))
	for _, p := range picks {
		out[p.Code] = p.Name
	}
	return out
}
