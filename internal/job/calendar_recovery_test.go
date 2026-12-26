package job

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/events"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

func calendarFixture(t *testing.T) (*deliverEnv, *fakeEvents, *EventSyncer) {
	t.Helper()
	env := newDeliverEnv(t)
	env.now = time.Date(2026, 12, 24, 18, 0, 0, 0, ds.Shanghai)
	var days []store.CalendarDay
	for d := 1; d <= 31; d++ {
		date := time.Date(2026, 12, d, 0, 0, 0, 0, ds.Shanghai)
		days = append(days, store.CalendarDay{Date: date.Format(time.DateOnly), Open: date.Weekday() != time.Saturday && date.Weekday() != time.Sunday})
	}
	if _, err := env.st.ApplyOfficialCalendar(t.Context(), days, "test", env.now); err != nil {
		t.Fatal(err)
	}
	if err := env.st.WatchStock(t.Context(), store.SecStock, "301295", env.now); err != nil {
		t.Fatal(err)
	}
	f := &fakeEvents{data: map[events.Kind][]events.Event{events.KindLockup: {{Kind: events.KindLockup, Code: "301295", Name: "美硕科技", Date: "2026-12-28", Group: "首发", Title: "限售解禁（首发）"}}}}
	e := NewEventSyncer(env.st, f)
	e.now = func() time.Time { return env.now }
	e.BindReminders(env.p, nil)
	return env, f, e
}

func TestCalendarReminderEnableAndRestart(t *testing.T) {
	for _, restart := range []bool{false, true} {
		env, f, e := calendarFixture(t)
		ctx := t.Context()
		if _, err := e.Sync(ctx, "", []events.Kind{events.KindLockup}); err != nil {
			t.Fatal(err)
		}
		env.now = time.Date(2026, 12, 27, 19, 0, 0, 0, ds.Shanghai)
		if restart {
			if err := env.st.SetSetting(ctx, reminderSwitch, "on"); err != nil {
				t.Fatal(err)
			}
			f.fail = map[events.Kind]error{events.KindLockup: errors.New("不可用")}
			e = NewEventSyncer(env.st, f)
			e.now = func() time.Time { return env.now }
			e.runDaily(ctx)
		} else if err := e.SetReminders(ctx, true); err != nil {
			t.Fatal(err)
		}
		_, recent, err := e.Reminders(ctx)
		if err != nil || len(recent) != 1 || len(recent[0].Lines) != 1 {
			t.Fatalf("重启=%v: %+v %v", restart, recent, err)
		}
	}
}

func TestCalendarReminderRetryDaily(t *testing.T) {
	env, f, e := calendarFixture(t)
	ctx := t.Context()
	env.now = env.now.Add(-time.Minute)
	if _, err := e.Sync(ctx, "", []events.Kind{events.KindForecast}); err != nil {
		t.Fatal(err)
	}
	env.now = env.now.Add(2 * time.Minute)
	e.runDaily(ctx)
	env.now = env.now.Add(30 * time.Minute)
	f.fail = map[events.Kind]error{events.KindLockup: errors.New("不可用")}
	e.runDaily(ctx)
	n := len(f.calls)
	if n < 2 {
		t.Fatal("冷却被误认为完成")
	}
	env.now = env.now.Add(30 * time.Minute)
	f.fail = nil
	e.runDaily(ctx)
	if len(f.calls) <= n {
		t.Fatal("部分失败未重查")
	}
	n = len(f.calls)
	env.now = env.now.Add(30 * time.Minute)
	e.runDaily(ctx)
	if len(f.calls) != n {
		t.Fatal("完成后仍重复查询")
	}
}

func TestCalendarReminderBatchChanges(t *testing.T) {
	env, f, e := calendarFixture(t)
	ctx := t.Context()
	if err := e.SetReminders(ctx, true); err != nil {
		t.Fatal(err)
	}
	a := f.data[events.KindLockup][0]
	b, c := a, a
	b.Date = "2026-12-25"
	c.Group = "定增"
	c.Title = "限售解禁（定增）"
	f.data[events.KindLockup] = []events.Event{a, b, c}
	e.runDaily(ctx)
	_, recent, err := e.Reminders(ctx)
	if err != nil || len(recent) != 1 || len(recent[0].Lines) != 3 || recent[0].Lines[1] == recent[0].Lines[2] || recent[0].Lines[0] == recent[0].Lines[1] {
		t.Fatalf("批次重复 %+v", recent)
	}
	env.now = env.now.AddDate(0, 0, 1)
	f.data[events.KindLockup][1].Date = "2027-01-22"
	e.runDaily(ctx)
	_, recent, err = e.Reminders(ctx)
	if err != nil || len(recent) != 2 || len(recent[0].Lines) != 1 || !strings.Contains(recent[0].Lines[0], "改至 2027-01-22（原 2026-12-25）") {
		t.Fatalf("原日当天改期 %+v", recent)
	}
}

func TestCalendarReminderAtomicDelivery(t *testing.T) {
	env, f, e := calendarFixture(t)
	_, good := env.channel(t, "正常")
	_, retry := env.channel(t, "重试", errHTTP500)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := env.st.WatchStock(ctx, store.SecStock, "603004", env.now); err != nil {
		t.Fatal(err)
	}
	a := f.data[events.KindLockup][0]
	a.Code, a.Name = "603004", "鼎龙科技"
	f.data[events.KindLockup] = append(f.data[events.KindLockup], a)
	if err := e.SetReminders(ctx, true); err != nil {
		t.Fatal(err)
	}
	e.BindReminders(env.p, func(CalendarDigest) { cancel() })
	e.runDaily(ctx)
	if ctx.Err() == nil {
		t.Fatal("未发布站内提醒")
	}
	env.p = env.newPusher()
	if err := env.st.UnwatchStock(t.Context(), store.SecStock, "301295"); err != nil {
		t.Fatal(err)
	}
	env.drain(t)
	if received(good) != 1 {
		t.Fatal("站内发布时取消导致部分渠道没有入队")
	}
	scripts.Lock()
	lines := scripts.got[good][0].Lines
	scripts.Unlock()
	if len(lines) != 1 || !strings.Contains(lines[0], "603004") {
		t.Fatal(lines)
	}
	if err := e.SetReminders(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	env.now = env.now.Add(time.Minute)
	env.drain(t)
	if received(retry) != 0 {
		t.Fatal("关闭后仍重试")
	}
}

func TestCalendarReminderPendingOrder(t *testing.T) {
	env, _, e := calendarFixture(t)
	ctx := t.Context()
	if err := env.st.UnwatchStock(ctx, store.SecStock, "301295"); err != nil {
		t.Fatal(err)
	}
	id, err := env.st.CreateSimAccount(ctx, store.SimAccount{Name: "模拟账户", Cash: 100000, Start: "2026-12-24"}, env.now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = env.st.InsertSimOrders(ctx, id, []sim.Order{{Kind: store.SecStock, Code: "301295", Qty: 100, Side: sim.Buy, PlacedDate: "2026-12-24", Status: sim.StatusPending}}, env.now); err != nil {
		t.Fatal(err)
	}
	if err = e.SetReminders(ctx, true); err != nil {
		t.Fatal(err)
	}
	e.runDaily(ctx)
	_, recent, err := e.Reminders(ctx)
	if err != nil || len(recent) != 0 {
		t.Fatalf("只有待买单 %+v %v", recent, err)
	}
}
