package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

func (s *Server) listPriceAlerts(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.PriceAlerts(r.Context(), false)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "告警规则读取失败")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) listAlertWatchStatuses(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.priceAlerts.WatchStatuses())
}

func (s *Server) savePriceAlert(w http.ResponseWriter, r *http.Request) {
	alert := store.PriceAlert{Enabled: true}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	if err := dec.Decode(&alert); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		writeErr(w, http.StatusBadRequest, "告警规则数据无效")
		return
	}
	alert.ID = 0
	if r.Method == http.MethodPut {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			writeErr(w, http.StatusBadRequest, "无效的告警 ID")
			return
		}
		alert.ID = id
	}
	if err := alert.Validate(); err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	if alert.Enabled && alert.Kind == "crypto" && !slices.Contains(s.opt.Crypto.Symbols(), alert.Code) {
		writeErr(w, http.StatusBadRequest, "请先在加密行情设置中添加这个交易对")
		return
	}
	if alert.Kind == "us" { // v8-G4：美股插件没装（或已停用）时不收新的启用规则；停用一条规则不受影响
		if alert.Enabled && !s.usInstalled() {
			writeErr(w, http.StatusBadRequest, "美股插件未运行，装好并启用美股插件后再设美股告警")
			return
		}
		if alert.Name == "" { // 名称没填时用美股清单里的中文名（规则表、推送都写“名称 代码”）
			if name := []rune(s.usInfos(r.Context(), []string{alert.Code})[alert.Code].Name); len(name) <= 80 {
				alert.Name = string(name)
			}
		}
	}
	saved, err := s.store.SavePriceAlert(r.Context(), alert, s.now())
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "告警不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "告警保存失败")
		return
	}
	s.priceAlerts.Reload()
	status := http.StatusOK
	if alert.ID == 0 {
		status = http.StatusCreated
	}
	writeJSON(w, status, saved)
}

func (s *Server) deletePriceAlert(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "无效的告警 ID")
		return
	}
	if err := s.store.DeletePriceAlert(r.Context(), id); errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "告警不存在")
		return
	} else if err != nil {
		writeErr(w, http.StatusInternalServerError, "告警删除失败")
		return
	}
	s.priceAlerts.Reload()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) listPriceAlertLogs(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 200 {
			writeErr(w, http.StatusBadRequest, "记录数量须为 1–200")
			return
		}
		limit = n
	}
	items, err := s.store.PriceAlertLogs(r.Context(), limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "告警记录读取失败")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) listCompositeAlerts(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.CompositeAlerts(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	perpReady := s.opt.Crypto != nil && s.opt.Crypto.PerpConfigured()
	for i := range items {
		items[i].DailyNote = items[i].DailyEvaluationNote()
		if items[i].HasPerpMetric() && !perpReady {
			items[i].DailyNote = "永续合约同步未启用：该规则不会触发（在系统设置 → 加密永续合约中开启）"
		}
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) saveCompositeAlert(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ID              int64                  `json:"id"`
		Name            string                 `json:"name"`
		Logic           string                 `json:"logic"`
		Conditions      []store.AlertCondition `json:"conditions"`
		Enabled         *bool                  `json:"enabled"`
		CooldownMin     int                    `json:"cooldownMin"`
		MuteStart       string                 `json:"muteStart"`
		MuteEnd         string                 `json:"muteEnd"`
		LastTriggeredAt int64                  `json:"lastTriggeredAt"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&request); err != nil {
		writeErr(w, http.StatusBadRequest, "复合告警数据无效")
		return
	}
	if r.Method == http.MethodPut {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			writeErr(w, http.StatusBadRequest, "无效的复合告警 ID")
			return
		}
		request.ID = id
	}
	alert := store.CompositeAlert{ID: request.ID, Name: request.Name, Logic: request.Logic, Conditions: request.Conditions, CooldownMin: request.CooldownMin, MuteStart: request.MuteStart, MuteEnd: request.MuteEnd, LastTriggeredAt: request.LastTriggeredAt, EnabledSet: request.Enabled != nil}
	if request.Enabled != nil {
		alert.Enabled = *request.Enabled
	} else if r.Method == http.MethodPost {
		alert.Enabled = true
	}
	if r.Method == http.MethodPut {
		alert.ID = request.ID
	}
	saved, err := s.store.SaveCompositeAlert(r.Context(), alert, s.now())
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "复合告警不存在")
		return
	}
	if err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	s.priceAlerts.Reload()
	action := "composite_alert.create"
	if alert.ID != 0 {
		action = "composite_alert.update"
	}
	s.audit(r.Context(), action, fmt.Sprint(saved.ID), map[string]any{"logic": saved.Logic, "conditions": len(saved.Conditions)})
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) deleteCompositeAlert(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "无效的复合告警 ID")
		return
	}
	if err := s.store.DeleteCompositeAlert(r.Context(), id); err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	s.audit(r.Context(), "composite_alert.delete", strconv.FormatInt(id, 10), nil)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- v8-G4：美股告警的监控状态与现价（规则表用；方案 4.8，0.4 节“告警监控状态取不到时写一行原因和上次取到的时间”） ----

// usAlertStaleAfter：常规时段内超过这么久没收到可评估的报价，规则表就写“美股报价暂时取不到”。
// 轮询间隔 15 秒（插件建议），引擎在开盘后 10 秒内订阅，3 分钟足够容下几次失败重试。
const usAlertStaleAfter = 3 * time.Minute

// usAlertWatchItem 是一只美股（有启用的美股告警规则）的监控状态。
type usAlertWatchItem struct {
	// State：paused（美股插件没装或已停用，规则不丢但不评估）/ closed（不在美股常规时段）/ stale（常规时段内取不到报价）/ watching。
	State   string       `json:"state"`
	Message string       `json:"message"`
	LastAt  int64        `json:"lastAt,omitempty"` // 上次收到可评估报价的时刻（Unix 毫秒，本进程内）
	Quote   *job.USQuote `json:"quote,omitempty"`  // 现价（与美股页同一份短缓存），没取到时不给
}

// usAlertWatchState 按插件、时段与最近一次收到报价的时刻给出状态和一句白话（纯函数，单测见 alerts_us_test.go）。
// open 是本时段开盘时刻（inSession 时有效）；nextOpen 是下一次开盘（北京时间显示，零值时不写）。
func usAlertWatchState(installed, inSession bool, open, now, last time.Time, nextOpen time.Time) (state, message string) {
	if !installed {
		return "paused", "已暂停：美股插件未运行"
	}
	if !inSession {
		if nextOpen.IsZero() {
			return "closed", "休市中，开盘后自动监控"
		}
		return "closed", "休市中，开盘后自动监控（北京 " + nextOpen.In(ds.Shanghai).Format("01-02 15:04") + "）"
	}
	ref := open
	if last.After(ref) {
		ref = last
	}
	if now.Sub(ref) <= usAlertStaleAfter {
		return "watching", "监控中"
	}
	if last.IsZero() || last.Before(open) {
		return "stale", "美股报价暂时取不到，本时段还没取到过"
	}
	return "stale", "美股报价暂时取不到 · 上次取到 北京 " + last.In(ds.Shanghai).Format("15:04")
}

// usNextOpen 返回 now 之后最近一次美股常规时段的开盘时刻（按美股日历，最多看 10 天）。
func (s *Server) usNextOpen(ctx context.Context, now time.Time) time.Time {
	m := &market.USMeta
	for i := range 10 {
		date := now.In(m.Location()).AddDate(0, 0, i).Format(time.DateOnly)
		for _, iv := range m.SessionsOn(s.usMarketDay(ctx, date)) {
			if iv.Open.After(now) {
				return iv.Open
			}
		}
	}
	return time.Time{}
}

// usAlertWatch：GET /api/alerts/us-watch。只读：列出有启用美股告警规则的代码各自的监控状态与现价（最多 50 只）。
// 没有美股规则时直接返回空，不碰插件；插件没装时不调用插件。
func (s *Server) usAlertWatch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rules, err := s.store.PriceAlerts(ctx, true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "告警规则读取失败")
		return
	}
	var codes []string
	for _, rule := range rules {
		if rule.Kind == "us" && !slices.Contains(codes, rule.Code) && len(codes) < 50 {
			codes = append(codes, rule.Code)
		}
	}
	items := make(map[string]usAlertWatchItem, len(codes))
	if len(codes) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	now := s.now()
	installed := s.usInstalled()
	var quotes map[string]job.USQuote
	if installed {
		quotes, _, _ = s.us.Quotes(ctx, codes) // 取不到时不给现价，状态仍照常给出
	}
	open, inSession := s.priceAlerts.USRegularOpen(ctx, now)
	var nextOpen time.Time
	if installed && !inSession {
		nextOpen = s.usNextOpen(ctx, now)
	}
	for _, code := range codes {
		last, _ := s.priceAlerts.USLastSample(code)
		item := usAlertWatchItem{}
		item.State, item.Message = usAlertWatchState(installed, inSession, open, now, last, nextOpen)
		if !last.IsZero() {
			item.LastAt = last.UnixMilli()
		}
		if q, ok := quotes[code]; ok && q.Price > 0 {
			item.Quote = &q
		}
		items[code] = item
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
