package job

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/events"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/store"
)

const reminderSwitch = "calendar.reminders.enabled"
const reminderStateKey = "calendar.reminders.state"

type CalendarDigest struct {
	At    time.Time `json:"at"`
	Lines []string  `json:"lines"`
}

type reminderState struct {
	// 每个代码和事件类型可有多个生效日。标题、名称和价格不参与去重。
	Sent   map[string][]string `json:"sent"`
	Recent []CalendarDigest    `json:"recent"`
}

func (e *EventSyncer) BindReminders(p *Pusher, publish func(CalendarDigest)) {
	e.reminderMu.Lock()
	defer e.reminderMu.Unlock()
	e.pusher, e.publish = p, publish
}

func (e *EventSyncer) SetReminders(ctx context.Context, enabled bool) error {
	e.reminderMu.Lock()
	defer e.reminderMu.Unlock()
	value := "off"
	if enabled {
		value = "on"
	}
	return e.st.SetSetting(ctx, reminderSwitch, value)
}

func (e *EventSyncer) reminderState(ctx context.Context) (reminderState, error) {
	state := reminderState{Sent: map[string][]string{}}
	raw, err := e.st.Setting(ctx, reminderStateKey)
	if err == nil && raw != "" {
		err = json.Unmarshal([]byte(raw), &state)
	}
	return state, err
}

func (e *EventSyncer) Reminders(ctx context.Context) (bool, []CalendarDigest, error) {
	on, err := e.st.Setting(ctx, reminderSwitch)
	if err != nil {
		return false, nil, err
	}
	state, err := e.reminderState(ctx)
	return on == "on", state.Recent, err
}

// 只数本地已知交易日。日历缺页时不猜收盘日，周末休市不依赖外部数据。
func reminderDue(cal store.TradingCalendar, now time.Time, date string) bool {
	d, err := time.ParseInLocation(time.DateOnly, date, ds.Shanghai)
	if err != nil || date <= now.Format(time.DateOnly) {
		return false
	}
	left := 3
	for left > 0 {
		d = d.AddDate(0, 0, -1)
		if d.After(now.AddDate(0, 0, 30)) {
			return false
		}
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		open, ok := cal[d.Format(time.DateOnly)]
		if !ok {
			return false
		}
		if open {
			left--
		}
	}
	return !now.Before(d.Add(15 * time.Hour))
}

func (e *EventSyncer) remind(ctx context.Context, items []events.Event, now time.Time) error {
	e.reminderMu.Lock()
	defer e.reminderMu.Unlock()
	on, err := e.st.Setting(ctx, reminderSwitch)
	if err != nil || on != "on" {
		return err
	}
	watched, err := WatchCodes(ctx, e.st)
	if err != nil {
		return err
	}
	state, err := e.reminderState(ctx)
	if err != nil {
		return err
	}
	now = now.In(ds.Shanghai)
	today := now.Format(time.DateOnly)
	cal, err := e.st.TradingCalendar(ctx, now.AddDate(0, 0, -30).Format(time.DateOnly), now.AddDate(0, 0, 30).Format(time.DateOnly))
	if err != nil {
		return err
	}
	for k, dates := range state.Sent {
		state.Sent[k] = slices.DeleteFunc(dates, func(d string) bool { return d <= today })
		if len(state.Sent[k]) == 0 {
			delete(state.Sent, k)
		}
	}
	groups := map[string]map[string]events.Event{}
	for _, ev := range items {
		if watched[ev.Code] != store.SecStock || ev.Date <= today {
			continue
		}
		k := ev.Code + ":" + string(ev.Kind) + ":" + ev.Group
		if groups[k] == nil {
			groups[k] = map[string]events.Event{}
		}
		groups[k][ev.Date] = ev
	}
	var lines []string
	for k, dates := range groups {
		for date, ev := range dates {
			sent := state.Sent[k]
			if slices.Contains(sent, date) {
				continue
			}
			label := ev.Kind.Label()
			if ev.Appointment != nil {
				label = ev.Appointment.Label() + "预约披露"
			}
			// 仅一对一改期才更正，不能把同类的另一批解禁认作改期。
			if len(sent) == 1 && len(dates) == 1 {
				label += "改至 " + date + "（原 " + sent[0] + "）"
				state.Sent[k] = []string{date}
			} else if reminderDue(cal, now, date) {
				label += " " + date
				state.Sent[k] = append(sent, date)
			} else {
				continue
			}
			lines = append(lines, strings.TrimSpace(strings.Join(strings.Fields(ev.Name), " ")+" "+ev.Code+" · "+label))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	slices.Sort(lines)
	digest := CalendarDigest{At: now, Lines: lines}
	state.Recent = append([]CalendarDigest{digest}, state.Recent...)
	state.Recent = state.Recent[:min(10, len(state.Recent))]
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err = e.st.SetSetting(ctx, reminderStateKey, string(raw)); err != nil {
		return err
	}
	if e.publish != nil {
		e.publish(digest)
	}
	if e.pusher == nil {
		return nil
	}
	out := slices.Clone(lines)
	for i := range out {
		out[i] = SanitizeNewsMarkdown(out[i])
	}
	return e.pusher.Enqueue(ctx, Outgoing{Key: fmt.Sprintf("calendar:%d", now.UnixNano()), Category: NotifyAlert, At: now, Message: notify.Message{
		Title: "自选与持仓 · 日历提醒", Lines: out, Link: e.pusher.siteLink("打开日历", "#/news?tab=calendar"),
	}})
}
