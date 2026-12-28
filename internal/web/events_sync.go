package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"market-thermometer/internal/datasource/events"
	"market-thermometer/internal/job"
)

// syncCorporateEvents：POST /api/events/sync（P10-A2，鉴权）。
// 请求体可选 {"scope":"watchlist"|"market","kinds":["earnings_forecast",...]}；默认自选 + 持仓、全部 6 类。
// 任一子源失败只体现在 kinds[].error，不影响其余子源；全部失败返回 502。
func (s *Server) syncCorporateEvents(w http.ResponseWriter, r *http.Request) {
	if s.opt.Events == nil {
		writeErr(w, http.StatusServiceUnavailable, "事件同步未启用")
		return
	}
	var req struct {
		Scope string   `json:"scope"`
		Kinds []string `json:"kinds"`
	}
	if r.ContentLength != 0 {
		if !decodeJSON(w, r, &req, 4<<10) {
			return
		}
	}
	if req.Scope != "" && req.Scope != job.EventScopeWatch && req.Scope != job.EventScopeMarket {
		writeErr(w, http.StatusBadRequest, "scope 只能是 watchlist 或 market")
		return
	}
	var kinds []events.Kind
	for _, raw := range req.Kinds {
		k, ok := events.ParseKind(raw)
		if !ok {
			writeErr(w, http.StatusBadRequest, "未知事件类型："+raw)
			return
		}
		kinds = append(kinds, k)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	rep, err := s.opt.Events.Sync(ctx, req.Scope, kinds)
	switch {
	case errors.Is(err, job.ErrEventSyncBusy):
		writeErr(w, http.StatusConflict, err.Error())
		return
	case errors.Is(err, job.ErrEventSyncCooldown):
		writeErr(w, http.StatusTooManyRequests, err.Error())
		return
	case err != nil && len(rep.Kinds) == 0:
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r.Context(), "events.sync", rep.Scope, map[string]any{"inserted": rep.Inserted, "codes": rep.Codes, "kinds": len(rep.Kinds)})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"code": http.StatusBadGateway, "error": err.Error(), "report": rep})
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) calendarReminders(w http.ResponseWriter, r *http.Request) {
	if s.opt.Events == nil {
		writeErr(w, http.StatusServiceUnavailable, "事件同步未启用")
		return
	}
	if r.Method == http.MethodPut {
		var req struct {
			Enabled *bool `json:"enabled"`
		}
		if !decodeJSON(w, r, &req, 1024) {
			return
		}
		if req.Enabled == nil {
			writeErr(w, http.StatusBadRequest, "缺少提醒开关")
			return
		}
		if err := s.opt.Events.SetReminders(r.Context(), *req.Enabled); err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
	}
	on, recent, err := s.opt.Events.Reminders(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": on, "recent": recent})
}
