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

func reminderMonth(t *testing.T, st *store.Store, now time.Time) {
	t.Helper()
	var days []store.CalendarDay
	for _, d := range monthDays(now.Year(), now.Month()) {
		days = append(days, store.CalendarDay{Date: d.Date, Open: d.Open})
	}
	if _, err := st.ApplyOfficialCalendar(t.Context(), days, "test", now); err != nil {
		t.Fatal(err)
	}
}

func calendarFixture(t *testing.T) (*deliverEnv, *fakeEvents, *EventSyncer) {
	t.Helper()
	env := newDeliverEnv(t)
	env.now = time.Date(2026, 12, 24, 18, 0, 0, 0, ds.Shanghai)
	reminderMonth(t, env.st, env.now)
	if err := env.st.WatchStock(t.Context(), store.SecStock, "301295", env.now); err != nil {
		t.Fatal(err)
	}
	f := &fakeEvents{data: map[events.Kind][]events.Event{events.KindLockup: {{Kind: events.KindLockup, Code: "301295", Name: "美硕科技", Date: "2026-12-28", Title: "限售解禁（首发）"}}}}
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
	b, c, far := a, a, a
	b.Date, c.Title, far.Date = "2026-12-25", "限售解禁（定增）", "2027-01-22"
	run := func(want int, rows ...events.Event) []string {
		t.Helper()
		f.data[events.KindLockup] = rows
		if _, err := e.Sync(ctx, "", []events.Kind{events.KindLockup}); err != nil {
			t.Fatal(err)
		}
		_, recent, err := e.Reminders(ctx)
		if err != nil || len(recent) != want {
			t.Fatalf("应有 %d 批，收到 %+v %v", want, recent, err)
		}
		env.now = env.now.Add(3 * time.Minute)
		return recent[0].Lines
	}
	if lines := run(1, a, b, c, far); len(lines) != 3 || !strings.Contains(strings.Join(lines, " "), "定增") {
		t.Fatal(lines)
	}
	run(1, a, c, far) // 撤下 25 日，远期同类批次不应被当成改期
	b.Date = "2026-12-31"
	run(1, a, b, c, far)
	env.now = env.now.AddDate(0, 0, 4)
	if lines := run(2, a, b, c, far); len(lines) != 1 || !strings.HasSuffix(lines[0], "（首发） 2026-12-31") {
		t.Fatal(lines)
	}
}

func TestCalendarReminderLegacy(t *testing.T) {
	env, _, e := calendarFixture(t)
	ctx := t.Context()
	old := store.CorporateEvent{Kind: store.SecStock, Code: "301295", Type: "lockup", Source: store.CorporateEventSource, Date: "2026-12-28", Title: "美硕科技 限售解禁：首发，实际可流通 7140 万股（约 17 亿元）"}
	if err := env.st.ImportCorporateEvents(ctx, []store.CorporateEvent{old}, env.now); err != nil {
		t.Fatal(err)
	}
	if err := e.SetReminders(ctx, true); err != nil {
		t.Fatal(err)
	}
	e.runDaily(ctx)
	_, recent, err := e.Reminders(ctx)
	if err != nil || len(recent) != 1 || len(recent[0].Lines) != 1 || !strings.Contains(recent[0].Lines[0], "限售解禁（首发）") {
		t.Fatal(recent, err)
	}
}

func TestCalendarReminderStaleDelivery(t *testing.T) {
	env, f, e := calendarFixture(t)
	ctx := t.Context()
	ch, id := env.channel(t, "重试", errHTTP500, errHTTP500, errHTTP500, errHTTP500)
	a := f.data[events.KindLockup][0]
	b := a
	b.Title = "限售解禁（定增）"
	f.data[events.KindLockup] = []events.Event{a, b}
	if err := e.SetReminders(ctx, true); err != nil {
		t.Fatal(err)
	}
	e.runDaily(ctx)
	for _, wait := range []int{0, 10, 30, 60} {
		env.now = env.now.Add(time.Duration(wait) * time.Second)
		env.drain(t)
	}
	if env.record(t, ch).Attempts != 4 {
		t.Fatal("未进入第四次重试")
	}
	env.now = env.now.Add(80 * time.Second)
	f.data[events.KindLockup][0].Date = "2027-01-22"
	if _, err := e.Sync(ctx, "", []events.Kind{events.KindLockup}); err != nil {
		t.Fatal(err)
	}
	env.now = env.now.Add(40 * time.Second)
	env.drain(t)
	scripts.Lock()
	defer scripts.Unlock()
	got := scripts.got[id]
	if len(got) != 1 || len(got[0].Lines) != 1 || !strings.Contains(got[0].Lines[0], "定增") {
		t.Fatalf("只应保留未改期的一行 %+v", got)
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
