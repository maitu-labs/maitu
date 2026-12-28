package job

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/store"
)

type calendarLine struct{ Key, Date, Text string }

type calendarPayload struct {
	notify.Message
	Scope []calendarLine `json:"scope"`
}

// 和站内批次在同一事务内登记。只准备队列行，不在同步线程发网络请求。
func (e *EventSyncer) commitDigest(ctx context.Context, state reminderState, lines []calendarLine, now time.Time) error {
	digest := CalendarDigest{At: now}
	payload := calendarPayload{Scope: lines}
	payload.Title = "自选与持仓 · 日历提醒"
	for i, line := range lines {
		digest.Lines = append(digest.Lines, line.Text)
		payload.Lines = append(payload.Lines, SanitizeNewsMarkdown(line.Text))
		payload.Scope[i].Text = ""
	}
	state.Sequence++
	state.Recent = append([]CalendarDigest{digest}, state.Recent...)
	state.Recent = state.Recent[:min(10, len(state.Recent))]
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	var rows []store.NotifyDelivery
	if e.pusher != nil {
		channels, err := e.pusher.enabledChannels(ctx)
		if err != nil {
			return err
		}
		payload.Link = e.pusher.siteLink("打开日历", "#/news?tab=calendar")
		body, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		for _, c := range channels {
			rows = append(rows, store.NotifyDelivery{Key: fmt.Sprintf("calendar:batch:%d", state.Sequence), Category: NotifyAlert, ChannelID: c.ID, ChannelName: c.Name, Title: payload.Title, Message: string(body), Status: store.DeliveryPending, CreatedAt: now.UnixMilli(), NextAt: now.UnixMilli(), ExpiresAt: now.Add(deliveryTTL[NotifyAlert]).UnixMilli()})
		}
	}
	if err := e.st.SaveCalendarDeliveries(ctx, reminderStateKey, string(raw), rows); err != nil {
		return err
	}
	if len(rows) > 0 {
		e.pusher.wakeDeliveries()
	}
	if e.publish != nil {
		e.publish(digest)
	}
	return nil
}

// 每次投递前重新取开关和持仓。只在本次发送时裁剪，不解析推送文案。
func (p *Pusher) filterCalendar(ctx context.Context, row *store.NotifyDelivery, now time.Time) (bool, error) {
	if !strings.HasPrefix(row.Key, "calendar:") {
		return true, nil
	}
	on, err := p.store.Setting(ctx, reminderSwitch)
	if err != nil || on != "on" {
		return false, err
	}
	schedule, err := calendarSchedule(ctx, p.store, now.In(ds.Shanghai))
	if err != nil {
		return false, err
	}
	var v calendarPayload
	if err := json.Unmarshal([]byte(row.Message), &v); err != nil {
		return false, err
	}
	if len(v.Scope) != len(v.Lines) {
		return false, nil
	}
	today := now.In(ds.Shanghai).Format(time.DateOnly)
	lines := v.Lines[:0]
	for i, k := range v.Scope {
		if current, ok := schedule[k.Key]; ok && current.Date == k.Date && k.Date > today {
			lines = append(lines, v.Lines[i])
		}
	}
	if len(lines) == 0 {
		return false, nil
	}
	v.Lines = lines
	body, err := json.Marshal(v.Message)
	row.Message = string(body)
	return true, err
}
