package store

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
)

// market_calendar（mt.db）：非 A 股市场的交易日历（方案 8.6 / 8.8）。A 股继续用 trade_calendar，不迁移、不改表。
//   - market 为市场 ID（US 等，大写）；date 为交易所当地日期 YYYY-MM-DD；
//   - early_close 为提前收盘的当地钟点（如 "13:00"），正常收盘为 NULL；
//   - source 记录来源（rules 规则生成、manual 手动补的临时休市、插件名等）。
func (s *Store) migrateMarketCalendar() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS market_calendar (
		market      TEXT NOT NULL,
		date        TEXT NOT NULL,
		is_open     INTEGER NOT NULL,
		early_close TEXT,
		reason      TEXT NOT NULL DEFAULT '',
		source      TEXT NOT NULL,
		updated_at  TEXT NOT NULL,
		PRIMARY KEY (market, date)
	)`)
	return err
}

// MarketDay 是 market_calendar 的一行：日历口径与插件协议、宿主规则日历是同一个类型（ds.MarketDay，即 market.Day；
// EarlyClose 为提前收盘的当地钟点 HH:MM，Note 为白话原因，库里存在 reason 列），另加来源。
type MarketDay struct {
	ds.MarketDay
	Source string `json:"source"`
}

var (
	reMarketID   = regexp.MustCompile(`^[A-Z]{2,8}$`)
	reClockHHMM  = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)
	marketCalMax = 50 * 366
)

// market_calendar 的来源。
const (
	MarketCalendarRules  = "rules"  // 宿主按规则生成（market.NYSECalendar）
	MarketCalendarManual = "manual" // 手动补录的临时休市、特殊收盘；规则与插件同步都不覆盖它
)

// UpsertMarketCalendar 写入一个市场的日历（同一市场同一天以最后写入为准，但手动补录（source=manual）的行只有手动写入能覆盖）。
// 先整体校验，任一行不合法整批拒写。
func (s *Store) UpsertMarketCalendar(ctx context.Context, market string, days []ds.MarketDay, source string, now time.Time) error {
	market = strings.ToUpper(strings.TrimSpace(market))
	if !reMarketID.MatchString(market) || market == "CN" {
		return fmt.Errorf("market_calendar: 非法市场 %q（A 股用 trade_calendar）", market)
	}
	if source == "" {
		return fmt.Errorf("market_calendar: 缺少来源")
	}
	if len(days) == 0 {
		return nil
	}
	if len(days) > marketCalMax {
		return fmt.Errorf("market_calendar: 一次最多写入 %d 天", marketCalMax)
	}
	for _, d := range days {
		if _, err := time.Parse(time.DateOnly, d.Date); err != nil {
			return fmt.Errorf("market_calendar: 非法日期 %q，拒绝写入", d.Date)
		}
		if d.EarlyClose != "" && (!d.Open || !reClockHHMM.MatchString(d.EarlyClose)) {
			return fmt.Errorf("market_calendar: %s 的提前收盘 %q 不合法，拒绝写入", d.Date, d.EarlyClose)
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO market_calendar(market,date,is_open,early_close,reason,source,updated_at) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(market,date) DO UPDATE SET is_open=excluded.is_open, early_close=excluded.early_close, reason=excluded.reason,
		source=excluded.source, updated_at=excluded.updated_at
		WHERE market_calendar.source<>'manual' OR excluded.source='manual'`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	stamp := now.UTC().Format(time.RFC3339)
	for _, d := range days {
		var early any
		if d.EarlyClose != "" {
			early = d.EarlyClose
		}
		if _, err := stmt.ExecContext(ctx, market, d.Date, boolInt(d.Open), early, d.Note, source, stamp); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MarketCalendarDays 读一个市场 [from, to] 内已知的日历行（按日期升序，不补缺）。
func (s *Store) MarketCalendarDays(ctx context.Context, market, from, to string) ([]MarketDay, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT date,is_open,COALESCE(early_close,''),reason,source FROM market_calendar
		WHERE market=? AND date>=? AND date<=? ORDER BY date`, strings.ToUpper(market), from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MarketDay{}
	for rows.Next() {
		var d MarketDay
		var open int
		if err := rows.Scan(&d.Date, &open, &d.EarlyClose, &d.Note, &d.Source); err != nil {
			return nil, err
		}
		d.Open = open != 0
		out = append(out, d)
	}
	return out, rows.Err()
}

// MarketCalendarDay 读一个市场某一天；没有记录时 found 为 false。
func (s *Store) MarketCalendarDay(ctx context.Context, market, date string) (MarketDay, bool, error) {
	var d MarketDay
	var open int
	err := s.readDB.QueryRowContext(ctx, `SELECT date,is_open,COALESCE(early_close,''),reason,source FROM market_calendar WHERE market=? AND date=?`,
		strings.ToUpper(market), date).Scan(&d.Date, &open, &d.EarlyClose, &d.Note, &d.Source)
	if err == sql.ErrNoRows {
		return MarketDay{}, false, nil
	}
	if err != nil {
		return MarketDay{}, false, err
	}
	d.Open = open != 0
	return d, true, nil
}
