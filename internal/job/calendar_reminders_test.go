package job

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/events"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestCalendarReminderTradingDays(t *testing.T) {
	cal := store.TradingCalendar{"2026-09-28": true, "2026-09-29": true, "2026-09-30": true}
	for _, d := range []string{"01", "02", "05", "06", "07"} {
		cal["2026-10-"+d] = false
	}
	due := time.Date(2026, 9, 28, 15, 0, 0, 0, ds.Shanghai)
	if reminderDue(cal, due.Add(-time.Second), "2026-10-08") || !reminderDue(cal, due, "2026-10-08") || reminderDue(cal, due, "2026-09-28") {
		t.Fatal("应在长假前第三个交易日收盘后生效，过期不补")
	}
	delete(cal, "2026-10-06")
	if reminderDue(cal, due, "2026-10-08") {
		t.Fatal("日历缺失不猜日期")
	}
}

func TestCalendarReminderDigest(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "reminder.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, ds.Shanghai)
	var month []store.CalendarDay
	for d := 1; d <= 31; d++ {
		date := time.Date(2026, 12, d, 0, 0, 0, 0, ds.Shanghai)
		month = append(month, store.CalendarDay{Date: date.Format(time.DateOnly), Open: date.Weekday() != time.Saturday && date.Weekday() != time.Sunday})
	}
	if _, err = st.ApplyOfficialCalendar(ctx, month, "test", now); err != nil {
		t.Fatal(err)
	}
	if err = st.WatchStock(ctx, store.SecStock, "301295", now); err != nil {
		t.Fatal(err)
	}
	if _, err = st.SavePortfolio(ctx, store.Portfolio{Items: []store.PortfolioItem{{Kind: store.SecStock, Code: "301295"}, {Kind: store.SecStock, Code: "603004"}}}, now); err != nil {
		t.Fatal(err)
	}
	rows := []events.Event{
		{Kind: events.KindLockup, Name: "美硕科技", Code: "301295", Date: "2026-12-28", Title: "解禁"},
		{Kind: events.KindLockup, Name: "鼎龙科技", Code: "603004", Date: "2026-12-28", Title: "解禁"},
		{Kind: events.KindLockup, Name: "其他", Code: "000001", Date: "2026-12-28", Title: "解禁"},
		{Kind: events.KindLockup, Name: "美硕科技", Code: "301295", Date: "2026-12-24", Title: "已到期"},
	}
	fake := &fakeEvents{data: map[events.Kind][]events.Event{events.KindLockup: rows}}
	var logs []CalendarDigest
	run := func(want int, fail bool) {
		t.Helper()
		e := NewEventSyncer(st, fake)
		e.now = func() time.Time { return now }
		e.BindReminders(nil, func(d CalendarDigest) { logs = append(logs, d) })
		_, err := e.Sync(ctx, EventScopeMarket, []events.Kind{events.KindLockup})
		if (err != nil) != fail || len(logs) != want {
			t.Fatalf("消息=%+v err=%v", logs, err)
		}
	}
	run(0, false)
	e := NewEventSyncer(st, fake)
	e.now = func() time.Time { return now }
	e.BindReminders(nil, func(d CalendarDigest) { logs = append(logs, d) })
	if err = e.SetReminders(ctx, true); err != nil {
		t.Fatal(err)
	}
	run(1, false)
	if len(logs[0].Lines) != 2 || !strings.Contains(strings.Join(logs[0].Lines, " "), "美硕科技 301295") || !logs[0].At.Equal(now) {
		t.Fatal(logs)
	}
	rows[0].Title = "元数据变动"
	run(1, false)
	rows[0].Date = "2026-12-31"
	fake.fail = map[events.Kind]error{events.KindLockup: errors.New("半页")}
	run(1, true)
	fake.fail = nil
	run(2, false)
	run(2, false)
	if len(logs[1].Lines) != 1 || !strings.Contains(logs[1].Lines[0], "改至 2026-12-31（原 2026-12-28）") {
		t.Fatal(logs)
	}
	on, recent, err := e.Reminders(ctx)
	if err != nil || !on || len(recent) != 2 {
		t.Fatal(on, recent, err)
	}
	if err = e.SetReminders(ctx, false); err != nil {
		t.Fatal(err)
	}
	rows[0].Date = "2026-12-25"
	run(2, false)
}
