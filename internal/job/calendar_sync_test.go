package job

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"market-thermometer/internal/datasource/szse"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

type fakeCalendar struct {
	calls int
	data  map[string][]szse.Day
	errs  map[string]error
}

func (f *fakeCalendar) Month(_ context.Context, y, m int) ([]szse.Day, error) {
	f.calls++
	key := time.Date(y, time.Month(m), 1, 0, 0, 0, 0, time.UTC).Format("2006-01")
	if err := f.errs[key]; err != nil {
		return nil, err
	}
	return f.data[key], nil
}

func monthDays(y int, m time.Month) []szse.Day {
	first := time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
	var out []szse.Day
	for d := first; d.Month() == m; d = d.AddDate(0, 0, 1) {
		out = append(out, szse.Day{Date: d.Format(time.DateOnly), Open: d.Weekday() != time.Saturday && d.Weekday() != time.Sunday})
	}
	return out
}

func TestCalendarSyncerP10(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "cal.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &fakeCalendar{
		data: map[string][]szse.Day{"2026-12": monthDays(2026, 12)},
		errs: map[string]error{"2027-01": szse.ErrNotPublished},
	}
	c := NewCalendarSyncer(st, fake)
	c.now = func() time.Time { return time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC) }
	var logs []string
	c.logf = func(f string, a ...any) { logs = append(logs, f) }
	res, err := c.SyncMonths(t.Context(), DefaultCalendarMonths(c.now()))
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || !res[0].Published || res[0].Days != 31 || res[1].Published || res[1].Error != "" {
		t.Fatalf("res=%+v", res)
	}
	months, _ := st.OfficialCalendarMonths(t.Context(), store.CalendarSourceOfficial)
	if !months["2026-12"] || months["2027-01"] {
		t.Fatalf("months=%v", months)
	}
	// 硬错误：其余月份照常同步，返回错误
	fake.errs["2026-12"] = errors.New("http 403")
	fake.errs["2027-01"] = nil
	fake.data["2027-01"] = monthDays(2027, 1)[:20] // 残缺：拒写
	res, err = c.SyncMonths(t.Context(), DefaultCalendarMonths(c.now()))
	if err == nil || res[0].Error == "" || res[1].Error == "" {
		t.Fatalf("want errors, res=%+v err=%v", res, err)
	}
	months, _ = st.OfficialCalendarMonths(t.Context(), store.CalendarSourceOfficial)
	if !months["2026-12"] || months["2027-01"] {
		t.Fatalf("失败不应破坏已有月份 months=%v", months)
	}
	// runOnce 每天最多一次
	fake.calls = 0
	c.runOnce(t.Context())
	c.runOnce(t.Context())
	if fake.calls != 2 {
		t.Fatalf("同一天只应同步一轮（2 个月），calls=%d", fake.calls)
	}
}
