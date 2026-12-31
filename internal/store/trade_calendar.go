package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

func (s *Store) migrateTradeCalendar() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS trade_calendar (trade_date TEXT PRIMARY KEY, is_open INTEGER NOT NULL, source TEXT NOT NULL, updated_at TEXT NOT NULL)`); err != nil {
		return err
	}
	// 清理早期内置日历留下的 2026 年前懒插入行只需执行一次；稳态下 Open 只读 meta，不再拿 SQLite 写锁。
	ctx := context.Background()
	done, err := s.Setting(ctx, tradeCalendarPurgeKey)
	if err != nil || done == "1" {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM trade_calendar WHERE source='builtin' AND trade_date < '2026-01-01'`); err != nil {
		return err
	}
	if err := setSetting(ctx, tx, tradeCalendarPurgeKey, "1"); err != nil {
		return err
	}
	return tx.Commit()
}

// tradeCalendarPurgeKey 是 meta 表中「2026 年前内置日历行已清理」的一次性标记。
const tradeCalendarPurgeKey = "trade_calendar.builtin_pre2026_purged_v1"

// TradingDaysBetween reads known open dates without filling or mutating the calendar.
func (s *Store) TradingDaysBetween(ctx context.Context, from, to string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT trade_date FROM trade_calendar WHERE is_open=1 AND trade_date>=? AND trade_date<=? ORDER BY trade_date`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var dates []string
	for rows.Next() {
		var date string
		if err := rows.Scan(&date); err != nil {
			return nil, err
		}
		dates = append(dates, date)
	}
	return dates, rows.Err()
}

var builtInClosures = map[string]struct{}{
	"2026-01-01": {}, "2026-02-16": {}, "2026-02-17": {}, "2026-02-18": {}, "2026-04-06": {}, "2026-05-01": {}, "2026-06-19": {}, "2026-09-25": {}, "2026-10-01": {}, "2026-10-02": {}, "2026-10-05": {}, "2026-10-06": {}, "2026-10-07": {},
	"2027-01-01": {}, "2027-02-08": {}, "2027-02-09": {}, "2027-02-10": {}, "2027-04-05": {}, "2027-05-03": {}, "2027-06-09": {}, "2027-09-15": {}, "2027-10-01": {}, "2027-10-04": {}, "2027-10-05": {}, "2027-10-06": {}, "2027-10-07": {},
}

func IsBuiltInClosure(date string) bool {
	_, ok := builtInClosures[date]
	return ok
}

// IsTradingDay 在日历缺失时会保存内置推算结果。只读调用方用 IsTradingDayReadOnly。
func (s *Store) IsTradingDay(ctx context.Context, date string) (bool, error) {
	return s.isTradingDay(ctx, date, true)
}

// IsTradingDayReadOnly 优先采用已有日历，缺失时只推算，不补写 trade_calendar。
func (s *Store) IsTradingDayReadOnly(ctx context.Context, date string) (bool, error) {
	return s.isTradingDay(ctx, date, false)
}

func (s *Store) isTradingDay(ctx context.Context, date string, persist bool) (bool, error) {
	var open int
	err := s.readDB.QueryRowContext(ctx, `SELECT is_open FROM trade_calendar WHERE trade_date=?`, date).Scan(&open)
	if err == nil {
		return open != 0, nil
	}
	if err != sql.ErrNoRows {
		return false, err
	}
	day, parseErr := time.Parse(time.DateOnly, date)
	if parseErr != nil {
		return false, parseErr
	}
	isOpen := TradingCalendar(nil).Open(day)
	if !persist {
		return isOpen, nil
	}
	_, err = s.db.ExecContext(ctx, `INSERT OR IGNORE INTO trade_calendar(trade_date,is_open,source,updated_at) VALUES(?,?,?,?)`, date, boolInt(isOpen), "builtin", time.Now().UTC().Format(time.RFC3339))
	return isOpen, err
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// CalendarDay 是官方交易日历中的一天。
type CalendarDay struct {
	Date string
	Open bool
}

// CalendarSourceOfficial 是深交所官方日历在 trade_calendar.source 中的标记（P10-A1）。
const CalendarSourceOfficial = "szse"

// ApplyOfficialCalendar 把一个完整自然月的官方日历写入 trade_calendar（P10-A1）。
// 先整体校验（非空、日期合法且不重复、同属一个自然月、天数完整），任一不符整月拒写，
// 已有的内置 / 懒插入行保持不变；校验通过后在单事务内 upsert，返回状态发生变化的天数。
func (s *Store) ApplyOfficialCalendar(ctx context.Context, days []CalendarDay, source string, now time.Time) (int, error) {
	if source == "" {
		return 0, fmt.Errorf("trade_calendar: 缺少来源")
	}
	if len(days) == 0 {
		return 0, fmt.Errorf("trade_calendar: 官方日历为空，拒绝写入")
	}
	seen := make(map[string]bool, len(days))
	var month string
	var first time.Time
	for _, d := range days {
		parsed, err := time.Parse(time.DateOnly, d.Date)
		if err != nil {
			return 0, fmt.Errorf("trade_calendar: 非法日期 %q，拒绝写入", d.Date)
		}
		if month == "" {
			month = d.Date[:7]
		} else if d.Date[:7] != month {
			return 0, fmt.Errorf("trade_calendar: 日历跨月（%s / %s），拒绝写入", month, d.Date[:7])
		}
		if seen[d.Date] {
			return 0, fmt.Errorf("trade_calendar: 日期 %s 重复，拒绝写入", d.Date)
		}
		seen[d.Date] = true
		first = time.Date(parsed.Year(), parsed.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	if want := first.AddDate(0, 1, -1).Day(); len(days) != want {
		return 0, fmt.Errorf("trade_calendar: %s 应有 %d 天，实际 %d 天，拒绝写入", month, want, len(days))
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	stamp := now.UTC().Format(time.RFC3339)
	changed := 0
	for _, d := range days {
		var prev sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT is_open FROM trade_calendar WHERE trade_date=?`, d.Date).Scan(&prev); err != nil && err != sql.ErrNoRows {
			return 0, err
		}
		if !prev.Valid || (prev.Int64 != 0) != d.Open {
			changed++
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO trade_calendar(trade_date,is_open,source,updated_at) VALUES(?,?,?,?)
			ON CONFLICT(trade_date) DO UPDATE SET is_open=excluded.is_open, source=excluded.source, updated_at=excluded.updated_at`,
			d.Date, boolInt(d.Open), source, stamp); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return changed, nil
}

// OfficialCalendarMonths 返回已由 source 完整覆盖的月份（YYYY-MM）。
func (s *Store) OfficialCalendarMonths(ctx context.Context, source string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT substr(trade_date,1,7) m, count(*) FROM trade_calendar WHERE source=? GROUP BY m`, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var m string
		var n int
		if err := rows.Scan(&m, &n); err != nil {
			return nil, err
		}
		if t, err := time.Parse("2006-01", m); err == nil && n == t.AddDate(0, 1, -1).Day() {
			out[m] = true
		}
	}
	return out, rows.Err()
}

// PrevTradingDay 返回 date 之前最近的交易日（只读：优先 trade_calendar 已知行，
// 缺失日按工作日 + 内置休市日推断，不写库）。最多回看 30 天。
func (s *Store) PrevTradingDay(ctx context.Context, date string) (string, error) {
	day, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return "", err
	}
	from := day.AddDate(0, 0, -30).Format(time.DateOnly)
	cal, err := s.TradingCalendar(ctx, from, date)
	if err != nil {
		return "", err
	}
	if prev := cal.Previous(date); prev != "" {
		return prev, nil
	}
	return "", fmt.Errorf("trade_calendar: %s 前 30 天内没有交易日", date)
}

// TradingCalendar 是只读的交易日历快照。缺失日期才按工作日和内置休市表推算。
type TradingCalendar map[string]bool

func (s *Store) TradingCalendar(ctx context.Context, from, to string) (TradingCalendar, error) {
	return s.readTradingCalendar(ctx, from, to, false)
}

// ConfirmedCalendar 用于核对相邻交易日。以前按工作日推算并保存的行不能证明当天确实开市。
func (s *Store) ConfirmedCalendar(ctx context.Context, from, to string) (TradingCalendar, error) {
	return s.readTradingCalendar(ctx, from, to, true)
}

func (s *Store) readTradingCalendar(ctx context.Context, from, to string, confirmed bool) (TradingCalendar, error) {
	query := "SELECT trade_date,is_open FROM trade_calendar WHERE trade_date>=? AND trade_date<=?"
	if confirmed {
		query += " AND source<>'builtin'"
	}
	rows, err := s.readDB.QueryContext(ctx, query, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	known := TradingCalendar{}
	for rows.Next() {
		var d string
		var open int
		if err := rows.Scan(&d, &open); err != nil {
			return nil, err
		}
		known[d] = open != 0
	}
	return known, rows.Err()
}

func (cal TradingCalendar) Open(day time.Time) bool {
	key := day.Format(time.DateOnly)
	if open, ok := cal[key]; ok {
		return open
	}
	return day.Weekday() != time.Saturday && day.Weekday() != time.Sunday && !IsBuiltInClosure(key)
}

func (cal TradingCalendar) Previous(date string) string {
	day, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return ""
	}
	for range 30 {
		day = day.AddDate(0, 0, -1)
		if cal.Open(day) {
			return day.Format(time.DateOnly)
		}
	}
	return ""
}

// TradingYearCalendar 供年度回测核对首末交易日。官方月历只覆盖近期，早年的元旦连休用
// 上证、深成指日线补判。要求参考日线跨过年界，且当天全市场无成交日线。
func (s *Store) TradingYearCalendar(ctx context.Context, from, to string) (TradingCalendar, error) {
	first, err := time.Parse(time.DateOnly, from)
	if err != nil {
		return nil, err
	}
	last, err := time.Parse(time.DateOnly, to)
	if err != nil {
		return nil, err
	}
	start := first.AddDate(-1, 0, 0).Format("2006") + "-12-01"
	end := last.AddDate(1, 0, 0).Format("2006") + "-01-31"
	cal, err := s.TradingCalendar(ctx, start, end)
	if err != nil {
		return nil, err
	}
	rows, err := s.duckRead.QueryContext(ctx, `SELECT MIN(date),MAX(date) FROM index_bar WHERE code IN (?,?)
		AND date BETWEEN ? AND ? AND substr(date,6,2) IN ('01','12') GROUP BY substr(date,1,7) ORDER BY MIN(date)`,
		offDayReferenceCodes[0], offDayReferenceCodes[1], start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var previous time.Time
	var gaps []string
	for rows.Next() {
		var firstDay, lastDay string
		if err := rows.Scan(&firstDay, &lastDay); err != nil {
			return nil, err
		}
		day, err := time.Parse(time.DateOnly, firstDay)
		if err != nil {
			return nil, err
		}
		if day.Month() == time.December {
			previous, err = time.Parse(time.DateOnly, lastDay)
			if err != nil {
				return nil, err
			}
		} else if previous.Year()+1 == day.Year() {
			for d := previous.AddDate(0, 0, 1); d.Before(day); d = d.AddDate(0, 0, 1) {
				key := d.Format(time.DateOnly)
				if _, known := cal[key]; !known && cal.Open(d) {
					gaps = append(gaps, key)
				}
			}
		}
	}
	if err := rows.Err(); err != nil || len(gaps) == 0 {
		return cal, err
	}
	traded, err := s.stockDaysWithBars(ctx, gaps)
	for _, d := range gaps {
		cal[d] = traded[d]
	}
	return cal, err
}
