package job

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/events"
	"market-thermometer/internal/store"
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
	st := newDeliverEnv(t).st
	now := time.Date(2026, 10, 13, 18, 0, 0, 0, ds.Shanghai)
	if err := st.WatchStock(ctx, store.SecStock, "600605", now); err != nil {
		t.Fatal(err)
	}
	reminderMonth(t, st, now)
	f := &appointmentFeed{}
	e := NewEventSyncer(st, f)
	e.now = func() time.Time { return now }
	e.cooldown = 0
	if err := e.SetReminders(ctx, true); err != nil {
		t.Fatal(err)
	}
	var logs []CalendarDigest
	e.BindReminders(nil, func(d CalendarDigest) { logs = append(logs, d) })
	run := func(date, actual, wantType, wantDay string, wantMsgs int, changes ...string) {
		t.Helper()
		a := &events.Appointment{Period: "2026-09-30", Type: "3", First: "2026-10-20", Current: date, Changes: changes, Actual: actual, Published: actual != ""}
		f.row = events.Event{Kind: events.KindAppointment, Name: "汇通能源", Code: "600605", Date: date, Title: "财报：2026 三季报 " + date + " " + actual, Appointment: a}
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
	run(late, "", "appointment", late, 1, early, late)
	now = now.AddDate(0, 0, 8)
	e.RecheckReminders(ctx)
	if f.rechecks != 1 || len(logs) != 2 || !strings.Contains(logs[1].Lines[0], "改至") {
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

func TestAppointmentRewatchAfterOtherReminder(t *testing.T) {
	for _, age := range []int{0, 200, 201} {
		env, f, e := calendarFixture(t)
		ctx := t.Context()
		r := store.ReportAppointment{Code: "301295", Period: "2026-09-30", Type: "3", First: "2026-12-28", Current: "2026-12-28", Title: "美硕科技 财报：2026 三季报"}
		save := func() {
			t.Helper()
			if _, _, err := env.st.SaveAppointments(ctx, []store.ReportAppointment{r}, env.now); err != nil {
				t.Fatal(err)
			}
		}
		save()
		if err := e.SetReminders(ctx, true); err != nil {
			t.Fatal(err)
		}
		if err := env.st.UnwatchStock(ctx, store.SecStock, r.Code); err != nil {
			t.Fatal(err)
		}

		// 原预约日或更晚，另一只股票的解禁提醒触发已发记录清理。
		env.now = env.now.AddDate(0, 0, 4+age)
		reminderMonth(t, env.st, env.now)
		if err := env.st.WatchStock(ctx, store.SecStock, "603004", env.now); err != nil {
			t.Fatal(err)
		}
		f.data[events.KindLockup] = []events.Event{{Kind: events.KindLockup, Code: "603004", Name: "鼎龙科技", Title: "限售解禁（首发）", Date: env.now.AddDate(0, 0, 1).Format(time.DateOnly)}}
		if _, err := e.Sync(ctx, "", []events.Kind{events.KindLockup}); err != nil {
			t.Fatal(err)
		}
		r.Current = env.now.AddDate(0, 0, 15).Format(time.DateOnly)
		r.Changes = r.Current
		save()
		if err := env.st.WatchStock(ctx, store.SecStock, r.Code, env.now); err != nil {
			t.Fatal(err)
		}
		e.RecheckReminders(ctx)
		e.RecheckReminders(ctx)
		_, recent, err := e.Reminders(ctx)
		if err != nil || len(recent) < 2 || !strings.Contains(recent[len(recent)-2].Lines[0], "603004") {
			t.Fatalf("第 %d 天缺少其他股票的提醒：%+v %v", age, recent, err)
		}
		if age > 200 {
			if len(recent) != 2 {
				t.Fatalf("超过 200 天仍沿用原日期：%+v", recent)
			}
		} else if len(recent) != 3 || !strings.Contains(recent[0].Lines[0], "改至 "+r.Current+"（原 "+r.First+"）") {
			t.Fatalf("第 %d 天重新关注后的更正不符：%+v", age, recent)
		}
	}
}

func TestAppointmentReopenAndRetry(t *testing.T) {
	env, f, e := calendarFixture(t)
	ctx := t.Context()
	_, id := env.channel(t, "重试", errHTTP500, errHTTP500, errHTTP500, errHTTP500)
	e.cooldown = 0
	toggle := func(on bool) {
		t.Helper()
		if err := e.SetReminders(ctx, on); err != nil {
			t.Fatal(err)
		}
	}
	a := &events.Appointment{Period: "2026-09-30", Type: "3", First: "2026-12-28", Current: "2026-12-28"}
	syncReport := func() {
		t.Helper()
		f.data[events.KindAppointment] = []events.Event{
			{Kind: events.KindAppointment, Code: "301295", Name: "美硕科技", Title: "财报：2026 三季报", Date: a.Current, Appointment: a},
			{Kind: events.KindAppointment, Code: "301295", Name: "美硕科技", Title: "财报：2026 半年报", Date: a.First, Appointment: &events.Appointment{Period: "2026-06-30", Type: "2", Current: a.First, Published: true}},
		}
		if _, err := e.Sync(ctx, "", []events.Kind{events.KindAppointment}); err != nil {
			t.Fatal(err)
		}
	}
	syncReport()
	toggle(true) // 首次开启只补尚未披露的预约
	for _, wait := range []int{0, 10, 30, 60} {
		env.now = env.now.Add(time.Duration(wait) * time.Second)
		env.drain(t)
	}
	env.now = env.now.Add(80 * time.Second)
	toggle(false)
	a.Current = "2026-12-29"
	a.Changes = []string{a.Current}
	syncReport()
	toggle(true)
	a.Current = "2027-01-12"
	a.Changes = append(a.Changes, a.Current)
	syncReport()
	e.RecheckReminders(ctx)
	_, recent, err := e.Reminders(ctx)
	if err != nil || len(recent) != 3 || len(recent[2].Lines) != 1 || !strings.Contains(recent[2].Lines[0], "三季报") ||
		!strings.Contains(recent[1].Lines[0], "改至 2026-12-29（原 2026-12-28）") ||
		!strings.Contains(recent[0].Lines[0], "改至 2027-01-12（原 2026-12-29）") {
		t.Errorf("重开后应按上次通知日期依次更正 %+v %v", recent, err)
	}
	a.Actual, a.Published = "2026-12-25", true
	syncReport()
	env.now = env.now.Add(40 * time.Second)
	env.drain(t)
	if received(id) != 0 {
		t.Error("已披露的预约不应首发或重试")
	}
}
