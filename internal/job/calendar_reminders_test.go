package job

import (
	"errors"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/events"
	"market-thermometer/internal/store"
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
	env, fake, e := calendarFixture(t)
	st, now := env.st, env.now
	if _, err := st.SavePortfolio(ctx, store.Portfolio{Items: []store.PortfolioItem{{Kind: store.SecStock, Code: "301295"}, {Kind: store.SecStock, Code: "603004"}}}, now); err != nil {
		t.Fatal(err)
	}
	rows := []events.Event{
		{Kind: events.KindLockup, Name: "美硕科技", Code: "301295", Date: "2026-12-28", Title: "限售解禁（首发）"},
		{Kind: events.KindLockup, Name: "鼎龙科技", Code: "603004", Date: "2026-12-28", Title: "限售解禁（首发）"},
		{Kind: events.KindLockup, Name: "其他", Code: "000001", Date: "2026-12-28", Title: "限售解禁（首发）"},
		{Kind: events.KindLockup, Name: "美硕科技", Code: "301295", Date: "2026-12-24", Title: "已到期"},
	}
	fake.data[events.KindLockup] = rows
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
	e.BindReminders(nil, func(d CalendarDigest) { logs = append(logs, d) })
	if err := e.SetReminders(ctx, true); err != nil {
		t.Fatal(err)
	}
	run(1, false)
	if len(logs[0].Lines) != 2 || !strings.Contains(strings.Join(logs[0].Lines, " "), "美硕科技 301295") || !logs[0].At.Equal(now) {
		t.Fatal(logs)
	}
	rows[0].Title = "限售解禁：预计新增流通 1,785 万股（占原流通 5%）（首发）"
	run(1, false)
	rows[0].Date = "2026-12-31"
	fake.fail = map[events.Kind]error{events.KindLockup: errors.New("半页")}
	run(1, true)
	fake.fail = nil
	run(1, false)
	if err := e.SetReminders(ctx, false); err != nil {
		t.Fatal(err)
	}
	rows[0].Date = "2026-12-25"
	run(1, false)
}
