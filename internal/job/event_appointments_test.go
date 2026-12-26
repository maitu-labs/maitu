package job

import (
	"context"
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

type appointmentFeed struct {
	row         events.Event
	empty, fail bool
	rechecks    int
}

func (f *appointmentFeed) Fetch(_ context.Context, kind events.Kind, q events.Query) ([]events.Event, error) {
	if f.fail {
		return nil, errors.New("残页")
	}
	if f.empty {
		return nil, nil
	}
	if q.Period != "" {
		if q.Period != "2026-09-30" || len(q.Codes) != 1 || q.Codes[0] != "600605" {
			return nil, errors.New("复查范围错误")
		}
		f.rechecks++
	} else if f.row.Date < q.From || f.row.Date > q.To {
		return nil, nil
	}
	return []events.Event{f.row}, nil
}

func TestAppointmentTimeline(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "appointment.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 10, 13, 18, 0, 0, 0, ds.Shanghai)
	if err = st.WatchStock(ctx, store.SecStock, "600605", now); err != nil {
		t.Fatal(err)
	}
	var days []store.CalendarDay
	for i := 1; i <= 31; i++ {
		d := time.Date(2026, 10, i, 0, 0, 0, 0, ds.Shanghai)
		days = append(days, store.CalendarDay{Date: d.Format(time.DateOnly), Open: d.Weekday() != time.Saturday && d.Weekday() != time.Sunday})
	}
	if _, err = st.ApplyOfficialCalendar(ctx, days, "test", now); err != nil {
		t.Fatal(err)
	}
	f := &appointmentFeed{}
	e := NewEventSyncer(st, f)
	e.now = func() time.Time { return now }
	e.cooldown = 0
	if err = e.SetReminders(ctx, true); err != nil {
		t.Fatal(err)
	}
	var logs []CalendarDigest
	e.BindReminders(nil, func(d CalendarDigest) { logs = append(logs, d) })
	run := func(date, actual, wantType, wantDay string, wantMsgs int, changes ...string) {
		t.Helper()
		a := &events.Appointment{Period: "2026-09-30", Type: "3", First: "2026-10-20", Current: date, Changes: changes, Actual: actual, Published: actual != ""}
		f.row = events.Event{Kind: events.KindAppointment, Name: "汇通能源", Code: "600605", Date: date, Title: "三季报 " + date + " " + actual, Group: "2026-09-30:3", Appointment: a}
		rep, err := e.Sync(ctx, EventScopeWatch, []events.Kind{events.KindAppointment})
		if (err != nil) != f.fail {
			t.Fatalf("同步: %+v %v", rep, err)
		}
		rows, err := st.CorporateEvents(ctx, nil, "2026-10-01", "2026-12-31")
		if err != nil || len(rows) != 1 || rows[0].Date != wantDay || rows[0].Type != wantType || len(logs) != wantMsgs {
			t.Fatalf("记录=%+v 消息=%+v err=%v", rows, logs, err)
		}
	}
	const first = "2026-10-20"
	const early = "2026-10-16"
	const late = "2026-11-20"
	run(first, "", "appointment", first, 0)
	run(early, "", "appointment", early, 1, early)
	run(first, "", "appointment", early, 1)
	f.empty = true
	run(first, "", "appointment", early, 1)
	f.empty = false
	f.fail = true
	run(first, "", "appointment", early, 1)
	f.fail = false
	run(late, "", "appointment", late, 2, early, late)
	if f.rechecks != 1 || !strings.Contains(logs[1].Lines[0], "改至") {
		t.Fatal(f.rechecks, logs)
	}
	run(late, "", "appointment", late, 2, early, late)
	run(early, early, "report_published", early, 2, early)
	run(first, "", "report_published", early, 2)
}

func TestAppointmentOldCheck(t *testing.T) {
	env, _, _ := calendarFixture(t)
	ctx := t.Context()
	if err := env.st.SetMeta(ctx, eventCheckKey+EventScopeWatch, `{"verified":true,"checkedAt":"2026-12-25T10:00:00Z","codes":{"301295":"stock"}}`); err != nil {
		t.Fatal(err)
	}
	got := CheckCNEvents(ctx, env.st, map[string]string{"301295": "stock"})
	if got.Verified || got.CheckedAt == "" {
		t.Fatalf("只查五类的旧记录应只展示时间：%+v", got)
	}
}

func TestAppointmentEnableFromCache(t *testing.T) {
	env, _, e := calendarFixture(t)
	ctx := t.Context()
	if _, _, err := env.st.SaveAppointments(ctx, []store.ReportAppointment{
		{Code: "301295", Period: "2026-12-31", Type: "4", Current: "2026-12-28", Title: "美硕科技 财报：2026 年报"},
		{Code: "301295", Period: "2026-09-30", Type: "3", Current: "2026-12-28", Actual: "2026-12-28", Published: true, Title: "美硕科技 财报：2026 三季报已披露"},
	}, env.now); err != nil {
		t.Fatal(err)
	}
	if err := e.SetReminders(ctx, true); err != nil {
		t.Fatal(err)
	}
	_, recent, err := e.Reminders(ctx)
	if err != nil || len(recent) != 1 || len(recent[0].Lines) != 1 || !strings.Contains(recent[0].Lines[0], "年报") {
		t.Fatalf("%+v %v", recent, err)
	}
}
