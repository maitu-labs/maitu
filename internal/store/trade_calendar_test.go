package store

import (
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store/storetest"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := storetest.Open(t, filepath.Join(t.TempDir(), "calendar.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestTradingYearCalendar(t *testing.T) {
	s, ctx := openTestStore(t), t.Context()
	if err := s.UpsertIndexBars(ctx, "000001", "fixture", []ds.IndexDailyBar{
		{Date: "2018-12-28", Close: 94}, {Date: "2019-01-02", Close: 95},
		{Date: "2021-12-30", Close: 98}, {Date: "2022-01-04", Close: 99},
		{Date: "2022-12-30", Close: 100}, {Date: "2023-01-03", Close: 101},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	cal, err := s.TradingYearCalendar(ctx, "2018-01-02", "2018-12-28")
	if err != nil || cal.Previous("2019-01-01") != "2018-12-28" {
		t.Fatalf("元旦连休包含上一自然年的最后一天 %+v %v", cal, err)
	}
	if err := s.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{"600519": {{Date: "2021-12-31", Close: 1400, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	cal, err = s.TradingYearCalendar(ctx, "2021-01-04", "2023-12-28")
	if err != nil || cal.Previous("2022-01-01") != "2021-12-31" {
		t.Fatalf("参考指数缺数但个股有成交，仍为交易日 %+v %v", cal, err)
	}
	if err != nil || cal.Open(time.Date(2023, 1, 2, 0, 0, 0, 0, time.UTC)) || cal.Previous("2024-01-01") != "2023-12-29" {
		t.Fatalf("应核对元旦连休和最后交易日 %+v %v", cal, err)
	}
	if _, err := s.db.Exec(`INSERT INTO trade_calendar VALUES('2023-01-02',1,'szse','')`); err != nil {
		t.Fatal(err)
	}
	if cal, err := s.TradingYearCalendar(ctx, "2023-01-03", "2023-12-31"); err != nil || !cal["2023-01-02"] {
		t.Fatalf("官方日历优先 %+v %v", cal, err)
	}
}

func TestIsTradingDayUsesBuiltInClosureAndPersistsResult(t *testing.T) {
	s := openTestStore(t)
	if open, err := s.IsTradingDay(t.Context(), "2026-10-01"); err != nil || open {
		t.Fatalf("holiday should be closed: %v, %v", open, err)
	}
	if open, err := s.IsTradingDay(t.Context(), "2026-10-08"); err != nil || !open {
		t.Fatalf("weekday should be open: %v, %v", open, err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM trade_calendar WHERE trade_date IN ('2026-10-01','2026-10-08')`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("calendar rows not persisted: %d, %v", count, err)
	}
}

func TestIsTradingDayReadOnly(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	for date, want := range map[string]bool{"2026-12-26": false, "2026-12-25": true, "2026-10-01": false} {
		if open, err := s.IsTradingDayReadOnly(ctx, date); err != nil || open != want {
			t.Fatalf("%s: open=%v, err=%v", date, open, err)
		}
	}
	if days, err := s.TradingCalendar(ctx, "", "2026-12-31"); err != nil || len(days) != 0 {
		t.Fatalf("只读推算不应补写日历: %v, %v", days, err)
	}
}

func TestTradingDaysBetweenReadsWithoutPersistingMissingDates(t *testing.T) {
	s := openTestStore(t)
	days, err := s.TradingDaysBetween(t.Context(), "2025-12-29", "2026-01-02")
	if err != nil {
		t.Fatal(err)
	}
	if len(days) != 0 {
		t.Fatalf("unexpected persisted trading days: %v", days)
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM trade_calendar`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("read populated %d calendar rows", count)
	}
}

func TestCorporateEventCSVRoundTrip(t *testing.T) {
	s := openTestStore(t)
	events := []CorporateEvent{{Kind: SecStock, Code: "600519", Type: "earnings", Date: "2026-12-15", Title: "年报披露", Source: "csv"}}
	if err := s.ImportCorporateEvents(t.Context(), events, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err := s.CorporateEvents(t.Context(), map[string]string{"stock:600519": SecStock}, "2026-12-01", "2026-12-31")
	if err != nil || len(got) != 1 || got[0].Title != "年报披露" {
		t.Fatalf("events=%+v err=%v", got, err)
	}
}

func TestCorporateEventImportCountReportsRowsWritten(t *testing.T) {
	s := openTestStore(t)
	count, err := s.ImportCorporateEventsCount(t.Context(), []CorporateEvent{
		{Kind: SecStock, Code: "600519", Type: "earnings", Date: "2026-12-15", Title: "年报披露", Source: "csv"},
		{Kind: "bad", Code: "sh600519", Type: "earnings", Date: "2026-12-15", Title: "无效", Source: "csv"},
	}, time.Now())
	if err != nil || count != 1 {
		t.Fatalf("imported=%d err=%v, want one written row", count, err)
	}
}

func febDays(open func(day int) bool) []CalendarDay {
	out := make([]CalendarDay, 0, 28)
	for d := 1; d <= 28; d++ {
		out = append(out, CalendarDay{Date: time.Date(2027, 2, d, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), Open: open(d)})
	}
	return out
}

func TestApplyOfficialCalendarP10(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	// 先懒插入一条内置行：2027-02-08 内置为休市
	if open, err := s.IsTradingDay(ctx, "2027-02-08"); err != nil || open {
		t.Fatalf("builtin closure: %v %v", open, err)
	}
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	// 缺日：拒写且不破坏已有行
	if _, err := s.ApplyOfficialCalendar(ctx, febDays(func(int) bool { return true })[:27], CalendarSourceOfficial, now); err == nil {
		t.Fatal("缺日应拒写")
	}
	// 重复：拒写
	dup := febDays(func(int) bool { return true })
	dup[1].Date = dup[0].Date
	if _, err := s.ApplyOfficialCalendar(ctx, dup, CalendarSourceOfficial, now); err == nil {
		t.Fatal("重复日期应拒写")
	}
	// 跨月：拒写
	cross := febDays(func(int) bool { return true })
	cross[27].Date = "2027-03-01"
	if _, err := s.ApplyOfficialCalendar(ctx, cross, CalendarSourceOfficial, now); err == nil {
		t.Fatal("跨月应拒写")
	}
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM trade_calendar WHERE source=?`, CalendarSourceOfficial).Scan(&n); err != nil || n != 0 {
		t.Fatalf("拒写后不应有官方行: %d %v", n, err)
	}
	if open, _ := s.IsTradingDay(ctx, "2027-02-08"); open {
		t.Fatal("拒写后内置行应保持")
	}
	// 完整月份：官方覆盖内置（假设官方 2027-02-08 开市，以官方为准）
	full := febDays(func(d int) bool {
		wd := time.Date(2027, 2, d, 0, 0, 0, 0, time.UTC).Weekday()
		return wd != time.Saturday && wd != time.Sunday && d != 9 && d != 10
	})
	changed, err := s.ApplyOfficialCalendar(ctx, full, CalendarSourceOfficial, now)
	if err != nil {
		t.Fatal(err)
	}
	if changed != 28 {
		// 只有 02-08 有旧行（且状态变化），其余 27 天是新行，合计 28
		t.Fatalf("changed=%d", changed)
	}
	if open, err := s.IsTradingDayReadOnly(ctx, "2027-02-08"); err != nil || !open {
		t.Fatalf("只读判断应优先使用官方日历: %v, %v", open, err)
	}
	if open, _ := s.IsTradingDay(ctx, "2027-02-08"); !open {
		t.Fatal("官方日历应覆盖内置行")
	}
	if open, _ := s.IsTradingDay(ctx, "2027-02-09"); open {
		t.Fatal("官方休市日应为休市")
	}
	months, err := s.OfficialCalendarMonths(ctx, CalendarSourceOfficial)
	if err != nil || !months["2027-02"] {
		t.Fatalf("months=%v err=%v", months, err)
	}
	// 幂等：再次写入无变化
	if changed, err := s.ApplyOfficialCalendar(ctx, full, CalendarSourceOfficial, now); err != nil || changed != 0 {
		t.Fatalf("idempotent changed=%d err=%v", changed, err)
	}
	// PrevTradingDay 跳过官方休市 02-09/02-10 与周末
	if prev, err := s.PrevTradingDay(ctx, "2027-02-11"); err != nil || prev != "2027-02-08" {
		t.Fatalf("prev=%s err=%v", prev, err)
	}
	if prev, err := s.PrevTradingDay(ctx, "2027-02-15"); err != nil || prev != "2027-02-12" {
		t.Fatalf("prev over weekend=%s err=%v", prev, err)
	}
	var rows int
	_ = s.db.QueryRow(`SELECT count(*) FROM trade_calendar`).Scan(&rows)
	if prev, err := s.PrevTradingDay(ctx, "2026-10-08"); err != nil || prev != "2026-09-30" {
		t.Fatalf("builtin prev=%s err=%v", prev, err)
	}
	var after int
	_ = s.db.QueryRow(`SELECT count(*) FROM trade_calendar`).Scan(&after)
	if after != rows {
		t.Fatal("PrevTradingDay 不应写库")
	}
}

func TestMigrateTradeCalendarPurgesPre2026BuiltinRowsOnce(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	if done, err := s.Setting(ctx, tradeCalendarPurgeKey); err != nil || done != "1" {
		t.Fatalf("Open 后应已记录一次性清理标记：%q %v", done, err)
	}
	insert := func() {
		t.Helper()
		if _, err := s.db.Exec(`INSERT OR REPLACE INTO trade_calendar(trade_date,is_open,source,updated_at) VALUES
			('2025-10-01',1,'builtin','x'),('2025-10-02',0,'szse','x'),('2026-10-08',1,'builtin','x')`); err != nil {
			t.Fatal(err)
		}
	}
	count := func() int {
		t.Helper()
		var n int
		if err := s.db.QueryRow(`SELECT count(*) FROM trade_calendar`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	insert()
	if err := s.migrateTradeCalendar(); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 3 {
		t.Fatalf("已清理过时稳态 Open 不应再执行 DELETE，剩余 %d 行", n)
	}
	if _, err := s.db.Exec(`DELETE FROM meta WHERE key=?`, tradeCalendarPurgeKey); err != nil {
		t.Fatal(err)
	}
	if err := s.migrateTradeCalendar(); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 2 {
		t.Fatalf("首次迁移应只删除 2026 年前的内置行，剩余 %d 行", n)
	}
	if done, err := s.Setting(ctx, tradeCalendarPurgeKey); err != nil || done != "1" {
		t.Fatalf("清理后应写回标记：%q %v", done, err)
	}
}
