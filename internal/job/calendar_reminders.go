package job

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/events"
	"market-thermometer/internal/store"
)

const reminderSwitch = "calendar.reminders.enabled"
const reminderStateKey = "calendar.reminders.state"

type CalendarDigest struct {
	At    time.Time `json:"at"`
	Lines []string  `json:"lines"`
}

type reminderState struct {
	Sequence uint64 `json:"sequence"`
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
	if err := e.st.SetSetting(ctx, reminderSwitch, value); err != nil {
		return err
	}
	if enabled {
		return e.recheckLocked(ctx)
	}
	return nil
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

// RecheckReminders 在启动、离线和当晚同步不完整时只补已知的临近事件。
// 本地日程缺失不代表改期，只有来源重新确认时才作差集。
func (e *EventSyncer) RecheckReminders(ctx context.Context) {
	e.reminderMu.Lock()
	defer e.reminderMu.Unlock()
	if err := e.recheckLocked(ctx); err != nil {
		e.logf("复查日历提醒失败：%v", err)
	}
}

func (e *EventSyncer) recheckLocked(ctx context.Context) error {
	on, err := e.st.Setting(ctx, reminderSwitch)
	if err != nil || on != "on" {
		return err
	}
	now := e.now().In(ds.Shanghai)
	rows, err := e.st.ReminderEvents(ctx, now.Format(time.DateOnly), now.AddDate(0, 0, 30).Format(time.DateOnly))
	if err != nil {
		return err
	}
	var items []events.Event
	for _, r := range rows {
		if r.ReportPeriod != "" {
			a := &events.Appointment{Period: r.ReportPeriod, Type: r.ReportType, Current: r.Date}
			name, _, ok := strings.Cut(r.Title, " 财报")
			if !ok {
				name = ""
			}
			items = append(items, events.Event{Kind: events.KindAppointment, Code: r.Code, Name: name, Date: r.Date, Appointment: a, Group: a.Period + ":" + a.Type})
			continue
		}
		name, group := r.ReminderName, r.ReminderGroup
		if name == "" {
			// 升级前尚无结构化字段，只取旧联网标题中的名称与末尾解禁类型。
			if prefix, _, ok := strings.Cut(r.Title, "限售解禁"); ok {
				name = strings.TrimSpace(prefix)
			}
			if i := strings.LastIndex(r.Title, "（"); group == "" && i >= 0 && strings.HasSuffix(r.Title, "）") {
				suffix := strings.TrimSuffix(r.Title[i+len("（"):], "）")
				if !strings.HasPrefix(suffix, "占原流通") && !strings.HasPrefix(suffix, "约 ") {
					group = suffix
				}
			}
		}
		items = append(items, events.Event{Code: r.Code, Date: r.Date, Kind: events.KindLockup, Group: group, Name: name})
	}
	return e.remindLocked(ctx, items, now, false)
}

func (e *EventSyncer) remind(ctx context.Context, items []events.Event, now time.Time, confirmed bool) error {
	e.reminderMu.Lock()
	defer e.reminderMu.Unlock()
	on, err := e.st.Setting(ctx, reminderSwitch)
	if err != nil || on != "on" {
		return err
	}
	return e.remindLocked(ctx, items, now.In(ds.Shanghai), confirmed)
}

func (e *EventSyncer) remindLocked(ctx context.Context, items []events.Event, now time.Time, confirmed bool) error {
	if len(items) == 0 {
		return nil
	}
	watched, _, err := eventScope(ctx, e.st, false)
	if err != nil {
		return err
	}
	state, err := e.reminderState(ctx)
	if err != nil {
		return err
	}
	today := now.Format(time.DateOnly)
	cutoff := now.AddDate(0, 0, -7).Format(time.DateOnly)
	cal, err := e.st.TradingCalendar(ctx, now.AddDate(0, 0, -30).Format(time.DateOnly), now.AddDate(0, 0, 30).Format(time.DateOnly))
	if err != nil {
		return err
	}
	groups := map[string]map[string]events.Event{}
	for _, ev := range items {
		if watched[ev.Code] != store.SecStock {
			continue
		}
		k := ev.Code + ":" + string(ev.Kind) + ":" + ev.Group
		if groups[k] == nil {
			groups[k] = map[string]events.Event{}
		}
		groups[k][ev.Date] = ev
	}
	var lines []calendarLine
	for k, dates := range groups {
		sent := state.Sent[k]
		var missing, added []string
		for _, old := range sent {
			if _, exists := dates[old]; !exists && old >= cutoff {
				missing = append(missing, old)
			}
		}
		for date := range dates {
			if date > today && !slices.Contains(sent, date) {
				added = append(added, date)
			}
		}
		for _, date := range added {
			ev := dates[date]
			label := ev.Kind.Label()
			if ev.Appointment != nil {
				label = ev.Appointment.Label() + "预约披露"
			} else if ev.Group != "" {
				label += "（" + ev.Group + "）"
			}
			if confirmed && len(missing) == 1 && len(added) == 1 {
				old := missing[0]
				label += "改至 " + date + "（原 " + old + "）"
				sent = slices.DeleteFunc(sent, func(d string) bool { return d == old })
			} else if reminderDue(cal, now, date) {
				label += " " + date
			} else {
				continue
			}
			sent = append(sent, date)
			line := strings.TrimSpace(strings.Join(strings.Fields(ev.Name), " ") + " " + ev.Code + " · " + label)
			lines = append(lines, calendarLine{Code: ev.Code, Date: date, Text: line})
			state.Sent[k] = sent
		}
	}
	if len(lines) == 0 {
		return nil
	}
	for k, sent := range state.Sent {
		state.Sent[k] = slices.DeleteFunc(sent, func(d string) bool { return d < cutoff })
		if len(state.Sent[k]) == 0 {
			delete(state.Sent, k)
		}
	}
	slices.SortFunc(lines, func(a, b calendarLine) int { return strings.Compare(a.Text, b.Text) })
	return e.commitDigest(ctx, state, lines, now)
}
