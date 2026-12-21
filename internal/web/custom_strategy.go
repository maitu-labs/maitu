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

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/plugin"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
)

func (s *Server) listCustomStrategies(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListCustomStrategies(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	plugs := []map[string]string{}
	for _, m := range plugin.All() {
		if m.Kind == plugin.KindStrategy && !m.Builtin {
			if p := ext.Get(m.ID()); p != nil && !p.Status().Disabled {
				plugs = append(plugs, map[string]string{"name": m.Name, "label": m.Label})
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":   items, // v6-W7：模板字段 templates 删掉了（内置策略在 /api/strategies）
		"plugins": plugs,
		"indices": ds.StrategyIndices(),
	})
}

func (s *Server) saveCustomStrategy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID          int64               `json:"id"`
		Name        string              `json:"name"`
		Description string              `json:"description"`
		Spec        backtest.CustomSpec `json:"spec"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if pid := r.PathValue("id"); pid != "" {
		id, err := strconv.ParseInt(pid, 10, 64)
		if err != nil || id <= 0 {
			writeErr(w, http.StatusBadRequest, "无效的策略 ID")
			return
		}
		req.ID = id
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len([]rune(req.Name)) > 40 {
		writeErr(w, http.StatusBadRequest, "策略名称须为 1–40 个字符")
		return
	}
	if err := backtest.ValidateCustomSpec(&req.Spec); err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	// v7-W5：旧接口不记来源（一律“我的”），模型产出的规则不能从这里绕过 AI 来源（见 strategy_ai_origin.go）。
	// 更新已有策略时，规则没变（只改名称、说明）或者这条本来就是 AI 来源的，不拦（Fable 评审 #148 建议）。
	if fp := customSpecFingerprint(req.Spec); !s.legacySpecUnchanged(r.Context(), req.ID, fp) {
		if _, ok := s.aiDraftSpecModel(r.Context(), fp); ok {
			writeErr(w, http.StatusConflict, errAIDraftSpecLegacy)
			return
		}
	}
	id, err := s.store.SaveCustomStrategy(r.Context(), store.CustomStrategyItem{
		ID:          req.ID,
		Name:        req.Name,
		Description: strings.TrimSpace(req.Description),
		Spec:        req.Spec,
	}, s.now())
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "策略不存在")
		return
	}
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r.Context(), "custom_strategy.save", strconv.FormatInt(id, 10), map[string]any{"name": req.Name})
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
}

func (s *Server) deleteCustomStrategy(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "无效的策略 ID")
		return
	}
	if err := s.store.DeleteCustomStrategy(r.Context(), id); errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "策略不存在")
		return
	} else if inUse := (*store.StrategyInUseError)(nil); errors.As(err, &inUse) {
		writeErr(w, http.StatusConflict, inUse.Message) // v6-W2：还在模拟盘里管着东西（跟随、待成交委托、名下持仓）不能删
		return
	} else if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r.Context(), "custom_strategy.delete", strconv.FormatInt(id, 10), nil)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) setCustomStrategyWatch(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "无效的策略 ID")
		return
	}
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Enabled == nil {
		writeErr(w, http.StatusBadRequest, "请指定监控状态")
		return
	}
	if *req.Enabled {
		items, err := s.store.ListCustomStrategies(r.Context())
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		for _, item := range items {
			if item.ID == id && item.Spec.Rotation == nil && item.Spec.Target.IsCrypto() {
				writeInternal(w, http.StatusBadRequest, job.ErrCryptoNoWatch)
				return
			}
		}
	}
	if err := s.store.SetCustomStrategyWatch(r.Context(), id, *req.Enabled); errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "策略不存在")
		return
	} else if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r.Context(), "custom_strategy.watch", strconv.FormatInt(id, 10), map[string]any{"enabled": *req.Enabled})
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": *req.Enabled})
}

func (s *Server) runCustomBacktest(w http.ResponseWriter, r *http.Request) {
	var spec backtest.CustomSpec
	if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if err := backtest.ValidateCustomSpec(&spec); err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	if spec.Rotation != nil {
		s.writeRotationBacktest(w, r, *spec.Rotation)
		return
	}
	start := time.Now()

	res, err := s.runner.RunCustomBacktest(r.Context(), spec, true)
	if err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	sufficiency := seriesSufficiency(res.Days, "标的")
	writeJSON(w, http.StatusOK, map[string]any{
		"result":     res,
		"elapsedMs":  time.Since(start).Milliseconds(),
		"sufficient": sufficiency.Sufficient,
		"reason":     sufficiency.Reason,
	})
}

func (s *Server) runRotationBacktest(w http.ResponseWriter, r *http.Request) {
	var spec backtest.RotationSpec
	if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
		writeErr(w, http.StatusBadRequest, "轮动策略参数无效")
		return
	}
	s.writeRotationBacktest(w, r, spec)
}

func (s *Server) scanCustomBacktest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Spec backtest.CustomSpec `json:"spec"`
		Axes []backtest.ScanAxis `json:"axes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "参数扫描请求无效")
		return
	}
	res, err := s.runner.ScanCustomBacktest(r.Context(), req.Spec, req.Axes)
	if err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) runStrategyDiagnostics(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Spec   backtest.CustomSpec        `json:"spec"`
		Config backtest.DiagnosticsConfig `json:"config"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "策略诊断请求无效")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	res, err := s.runner.RunStrategyDiagnostics(ctx, req.Spec, req.Config)
	if err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) writeRotationBacktest(w http.ResponseWriter, r *http.Request, spec backtest.RotationSpec) {
	res, err := s.runner.RunRotationBacktest(r.Context(), spec, true)
	if err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	// 嵌入式字段让 sufficient / reason 与结果字段平铺在同一层，前端结构不变。
	writeJSON(w, http.StatusOK, struct {
		backtest.RotationResult
		store.Sufficiency
	}{res, seriesSufficiency(len(res.Dates), "轮动池")})
}
