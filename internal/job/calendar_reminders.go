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
	Sequence uint64            `json:"sequence"`
	Dates    map[string]string `json:"dates"`
	Recent   []CalendarDigest  `json:"recent"`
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
	state := reminderState{Dates: map[string]string{}}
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

// 旧版把类型放在冒号后，新版放在数量和比例后的括号里。
func lockupLabel(title string) (name, group string) {
	name, rest, _ := strings.Cut(title, "限售解禁")
	name = strings.TrimSpace(name)
	if strings.HasPrefix(rest, "：") && !strings.HasPrefix(rest, "：预计新增流通 ") && !strings.HasPrefix(rest, "：解除限售 ") {
		group, _, _ = strings.Cut(rest[len("："):], "，实际可流通 ")
		group, _, _ = strings.Cut(group, "（约 ")
	} else if i := strings.LastIndex(rest, "（"); i >= 0 && strings.HasSuffix(rest, "）") && !strings.HasPrefix(rest[i:], "（占原流通") {
		group = strings.TrimSuffix(rest[i+len("（"):], "）")
	}
	return name, strings.TrimSpace(group)
}

// 入队、补查和每次外发共用已入库的有效日程。解禁按证券、日期和类型去重。
func calendarSchedule(ctx context.Context, st *store.Store, now time.Time) (map[string]calendarLine, error) {
	watched, _, err := eventScope(ctx, st, false)
	if err != nil {
		return nil, err
	}
	rows, err := st.ReminderEvents(ctx, now.AddDate(0, 0, 1).Format(time.DateOnly), now.AddDate(0, 0, 30).Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	out := map[string]calendarLine{}
	for _, r := range rows {
		if watched[r.Code] != store.SecStock {
			continue
		}
		var key, name, label string
		if r.ReportPeriod != "" {
			key = r.Code + ":report:" + r.ReportPeriod + ":" + r.ReportType
			name, _, _ = strings.Cut(r.Title, "财报：")
			label = (events.Appointment{Period: r.ReportPeriod, Type: r.ReportType}).Label() + "预约披露"
		} else {
			var group string
			name, group = lockupLabel(r.Title)
			key = r.Code + ":lockup:" + r.Date + ":" + group
			label = "限售解禁"
			if group != "" {
				label += "（" + group + "）"
			}
		}
		text := strings.TrimSpace(strings.Join(strings.Fields(name), " ") + " " + r.Code + " · " + label)
		out[key] = calendarLine{Key: key, Date: r.Date, Text: text}
	}
	return out, nil
}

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
	schedule, err := calendarSchedule(ctx, e.st, now)
	if err != nil || len(schedule) == 0 {
		return err
	}
	state, err := e.reminderState(ctx)
	if err != nil {
		return err
	}
	today := now.Format(time.DateOnly)
	until := now.AddDate(0, 0, 30).Format(time.DateOnly)
	cal, err := e.st.TradingCalendar(ctx, now.AddDate(0, 0, -30).Format(time.DateOnly), until)
	if err != nil {
		return err
	}
	var lines []calendarLine
	for key, line := range schedule {
		old := state.Dates[key]
		if line.Date <= today || line.Date > until || old == line.Date {
			continue
		}
		// 只有财报以报告期和类型为键，解禁换日后是新的普通提醒。
		if old != "" {
			line.Text += "改至 " + line.Date + "（原 " + old + "）"
		} else if reminderDue(cal, now, line.Date) {
			line.Text += " " + line.Date
		} else {
			continue
		}
		state.Dates[key] = line.Date
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return nil
	}
	for key, date := range state.Dates {
		if date <= today && schedule[key].Date == "" {
			delete(state.Dates, key)
		}
	}
	slices.SortFunc(lines, func(a, b calendarLine) int { return strings.Compare(a.Text, b.Text) })
	return e.commitDigest(ctx, state, lines, now)
}
