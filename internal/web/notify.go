package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/store"
)

// 推送设置：渠道的敏感字段在响应中一律打码；提交打码值或空值表示保持原值。

type channelOut struct {
	store.NotifyChannel
	KindLabel string `json:"kindLabel"`
	Usable    bool   `json:"usable"` // 启用且能发（job.Pusher.ChannelUsable）；启用却为 false 时设置页标“发不出去”
}

func (s *Server) maskChannel(c store.NotifyChannel) channelOut {
	usable := s.pusher.ChannelUsable(c)
	k, ok := notify.Lookup(c.Kind)
	if !ok { // 插件已移除：不知道哪些字段敏感，全部隐藏
		c.Config = map[string]string{}
		return channelOut{c, c.Kind, usable}
	}
	c.Config = k.Mask(c.Config)
	return channelOut{c, k.Label, usable}
}

func (s *Server) notifyState(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	chs, err := s.store.NotifyChannels(ctx)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]channelOut, 0, len(chs))
	for _, c := range chs {
		out = append(out, s.maskChannel(c))
	}
	deliveries, err := s.store.RecentDeliveries(ctx, 30, s.now().Add(-24*time.Hour))
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	settings := map[string]string{}
	for _, k := range []string{job.SettingSignals, job.SettingSignalsSince, job.SettingDaily, job.SettingDailyBrief, job.SettingDailyBriefModel, job.SettingWeekly, job.SettingOpsAlerts, job.SettingLinks, job.SettingScheduleStart, job.SettingScheduleDeadline} {
		v, err := s.store.Setting(ctx, k)
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		settings[k] = v
	}
	schedStart := settings[job.SettingScheduleStart]
	if schedStart == "" {
		schedStart = "17:30"
	}
	schedDeadline := settings[job.SettingScheduleDeadline]
	if schedDeadline == "" {
		schedDeadline = "22:00"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kinds":            notify.Kinds(),
		"channels":         out,
		"deliveries":       deliveries,
		"signals":          settings[job.SettingSignals] == "on",
		"since":            settings[job.SettingSignalsSince],
		"daily":            settings[job.SettingDaily] == "on",
		"dailyBrief":       settings[job.SettingDailyBrief] == "on",
		"dailyBriefModel":  settings[job.SettingDailyBriefModel] == "on",
		"weekly":           settings[job.SettingWeekly] == "on",
		"opsAlerts":        settings[job.SettingOpsAlerts] == "on",
		"links":            settings[job.SettingLinks] != "off", // 默认开
		"scheduleStart":    schedStart,
		"scheduleDeadline": schedDeadline,
	})
}

// notifyStatus GET /api/notify/status：推送渠道可用情况与总开关，告警弹窗等处据此提示“只在页面打开时提醒”。
// 不含渠道配置；newsPush 是资讯推送开关（news.push.enabled），关着时资讯有渠道也不推。
func (s *Server) notifyStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.pusher.Status(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	cfg, err := s.currentConfig(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		job.NotifyStatus
		NewsPush bool `json:"newsPush"`
	}{st, cfg.News.Push.Enabled})
}

// notifyFailures GET /api/notify/failures：最近 24 小时最终没发出去的消息，页面据此在站内提示（同一渠道同一原因
// 只提示一次，由浏览器记住）；okAt 是各渠道最近一次发成功的时间，恢复后再坏会重新提示。
// 固定路径、不带参数，便于随 /api/bootstrap 预读。
func (s *Server) notifyFailures(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.FailedDeliveries(r.Context(), s.now().Add(-24*time.Hour), 20)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	okAt, err := s.store.LastDeliveredAt(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "okAt": okAt})
}

type channelReq struct {
	Kind    string            `json:"kind"`
	Name    string            `json:"name"`
	Config  map[string]string `json:"config"`
	Enabled bool              `json:"enabled"`
}

// saveChannel 处理新增（POST）与修改（PUT /{id}）。
func (s *Server) saveChannel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req channelReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	var old store.NotifyChannel
	if idText := r.PathValue("id"); idText != "" {
		id, err := strconv.ParseInt(idText, 10, 64)
		if err == nil {
			old, err = s.store.NotifyChannel(ctx, id)
		}
		if errors.Is(err, sql.ErrNoRows) || id <= 0 {
			writeErr(w, http.StatusNotFound, "渠道不存在")
			return
		}
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		if req.Kind != old.Kind {
			old.Config = nil // 换了渠道类型，旧密钥不能沿用
		}
	}
	k, ok := notify.Lookup(req.Kind)
	if !ok {
		writeErr(w, http.StatusBadRequest, "未知的推送渠道")
		return
	}
	cfg := k.Merge(old.Config, req.Config)
	if _, err := notify.Build(req.Kind, cfg, notify.Env{}); err != nil { // 校验必填项与 webhook 域名
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = k.Label
	}
	id, err := s.store.SaveNotifyChannel(ctx, store.NotifyChannel{ID: old.ID, Kind: req.Kind, Name: name, Config: cfg, Enabled: req.Enabled})
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	c, err := s.store.NotifyChannel(ctx, id)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(ctx, "notify.channel", strconv.FormatInt(id, 10), map[string]any{"kind": req.Kind, "name": name, "enabled": req.Enabled})
	writeJSON(w, http.StatusOK, s.maskChannel(c))
}

func (s *Server) channelByPath(w http.ResponseWriter, r *http.Request) (store.NotifyChannel, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var c store.NotifyChannel
	if err == nil {
		c, err = s.store.NotifyChannel(r.Context(), id)
	}
	switch {
	case err == nil:
		return c, true
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, strconv.ErrSyntax):
		writeErr(w, http.StatusNotFound, "渠道不存在")
	default:
		writeInternal(w, http.StatusInternalServerError, err)
	}
	return c, false
}

func (s *Server) deleteChannel(w http.ResponseWriter, r *http.Request) {
	c, ok := s.channelByPath(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteNotifyChannel(r.Context(), c.ID); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r.Context(), "notify.channel.delete", strconv.FormatInt(c.ID, 10), map[string]any{"kind": c.Kind})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// testChannel 向已保存的渠道发送一条测试消息（不受推送开关限制）。
func (s *Server) testChannel(w http.ResponseWriter, r *http.Request) {
	c, ok := s.channelByPath(w, r)
	if !ok {
		return
	}
	msg := notify.Message{
		Title: "【脉图投研 · 渠道连通测试】",
		Lines: []string{"这是一条测试消息，用于确认脉图投研推送渠道配置正确。", "发送时间：" + s.now().In(ds.Shanghai).Format("2006-01-02 15:04:05")},
	}
	res := s.pusher.DeliverTo(r.Context(), []store.NotifyChannel{c}, job.Outgoing{Key: fmt.Sprintf("test:%d:%d", c.ID, s.now().UnixNano()), Category: job.NotifyTest, Message: msg})[0]
	writeJSON(w, http.StatusOK, res)
}

// sendDailyTest 立即向所有已启用渠道试推一份最新交易日的收盘简报。
func (s *Server) sendDailyTest(w http.ResponseWriter, r *http.Request) {
	results, err := s.pusher.SendDailyNow(r.Context())
	if err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (s *Server) saveNotifySettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req struct {
		Signals          *bool   `json:"signals"`
		Daily            *bool   `json:"daily"`
		DailyBrief       *bool   `json:"dailyBrief"`
		DailyBriefModel  *bool   `json:"dailyBriefModel"`
		Weekly           *bool   `json:"weekly"`
		OpsAlerts        *bool   `json:"opsAlerts"`
		Links            *bool   `json:"links"`
		ScheduleStart    *string `json:"scheduleStart"`
		ScheduleDeadline *string `json:"scheduleDeadline"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	changes := map[string]any{}
	if req.Signals != nil {
		if err := s.pusher.SetSignals(ctx, *req.Signals); err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		changes["signals"] = *req.Signals
	}
	if req.Daily != nil {
		v := ""
		if *req.Daily {
			v = "on"
		}
		if err := s.store.SetSetting(ctx, job.SettingDaily, v); err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		changes["daily"] = *req.Daily
	}
	if req.Weekly != nil {
		v := ""
		if *req.Weekly {
			v = "on"
		}
		if err := s.store.SetSetting(ctx, job.SettingWeekly, v); err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		changes["weekly"] = *req.Weekly
	}
	for _, field := range []struct {
		name, key string
		value     *bool
	}{
		{"dailyBrief", job.SettingDailyBrief, req.DailyBrief}, {"dailyBriefModel", job.SettingDailyBriefModel, req.DailyBriefModel},
	} {
		if field.value == nil {
			continue
		}
		value := ""
		if *field.value {
			value = "on"
		}
		if err := s.store.SetSetting(ctx, field.key, value); err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		changes[field.name] = *field.value
	}
	if req.OpsAlerts != nil {
		v := ""
		if *req.OpsAlerts {
			v = "on"
		}
		if err := s.store.SetSetting(ctx, job.SettingOpsAlerts, v); err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		changes["opsAlerts"] = *req.OpsAlerts
	}
	if req.Links != nil {
		v := "off"
		if *req.Links {
			v = "on"
		}
		if err := s.store.SetSetting(ctx, job.SettingLinks, v); err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		changes["links"] = *req.Links
	}
	if req.ScheduleStart != nil || req.ScheduleDeadline != nil {
		stStr := "17:30"
		if v, err := s.store.Setting(ctx, job.SettingScheduleStart); err == nil && v != "" {
			stStr = v
		}
		dlStr := "22:00"
		if v, err := s.store.Setting(ctx, job.SettingScheduleDeadline); err == nil && v != "" {
			dlStr = v
		}
		if req.ScheduleStart != nil {
			stStr = strings.TrimSpace(*req.ScheduleStart)
		}
		if req.ScheduleDeadline != nil {
			dlStr = strings.TrimSpace(*req.ScheduleDeadline)
		}
		sd, ok1 := job.ParseHHMM(stStr)
		dd, ok2 := job.ParseHHMM(dlStr)
		if !ok1 || !ok2 || dd <= sd {
			writeErr(w, http.StatusBadRequest, "调度时间格式应为 HH:MM，且截止时间须晚于开始时间")
			return
		}
		if err := s.store.SetSetting(ctx, job.SettingScheduleStart, stStr); err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		if err := s.store.SetSetting(ctx, job.SettingScheduleDeadline, dlStr); err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		changes["scheduleStart"], changes["scheduleDeadline"] = stStr, dlStr
	}
	if len(changes) > 0 {
		s.audit(ctx, "notify.settings", "settings", changes)
	}
	s.notifyState(w, r)
}
