package store

import (
	"context"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
)

func (s *Store) migrateIndexOHLC() error {
	for _, name := range []string{"open", "high", "low"} {
		var count int
		if err := s.duck.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('index_bar') WHERE name=?`, name).Scan(&count); err != nil {
			return err
		}
		if count == 0 {
			if _, err := s.duck.Exec(`ALTER TABLE index_bar ADD COLUMN ` + name + ` DOUBLE`); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) UpsertIndexBars(ctx context.Context, code, source string, bars []ds.IndexDailyBar, updatedAt time.Time) error {
	valid := make(map[string]ds.IndexDailyBar, len(bars))
	for _, bar := range bars {
		if _, err := time.Parse(time.DateOnly, bar.Date); err == nil && bar.Close > 0 {
			valid[bar.Date] = bar
		}
	}
	if len(valid) == 0 {
		return nil
	}
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const chunk = 400
	parts := make([]string, 0, chunk)
	args := make([]any, 0, chunk*8)
	updated := ts(updatedAt)
	flush := func() error {
		if len(parts) == 0 {
			return nil
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO index_bar(code,date,close,open,high,low,source,updated_at) VALUES `+strings.Join(parts, ",")+
			` ON CONFLICT(code,date) DO UPDATE SET close=excluded.close, source=excluded.source, updated_at=excluded.updated_at,
			open=COALESCE(excluded.open, CASE WHEN index_bar.close=excluded.close THEN index_bar.open END),
			high=COALESCE(excluded.high, CASE WHEN index_bar.close=excluded.close THEN index_bar.high END),
			low=COALESCE(excluded.low, CASE WHEN index_bar.close=excluded.close THEN index_bar.low END)`, args...)
		parts, args = parts[:0], args[:0]
		return err
	}
	for date, bar := range valid {
		parts = append(parts, "(?,?,?,?,?,?,?,?)")
		var open, high, low any
		if bar.HasRange() {
			high, low = bar.High, bar.Low
			if bar.Open > 0 {
				open = bar.Open
			}
		}
		args = append(args, code, date, bar.Close, open, high, low, source, updated)
		if len(parts) == chunk {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := flush(); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) IndexBars(ctx context.Context, code, from, to string) ([]ds.IndexDailyBar, string, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT date,close,COALESCE(open,0),COALESCE(high,0),COALESCE(low,0),source
		FROM index_bar WHERE code=? AND date BETWEEN ? AND ? ORDER BY date`, code, from, to)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var bars []ds.IndexDailyBar
	var source string
	for rows.Next() {
		var bar ds.IndexDailyBar
		if err := rows.Scan(&bar.Date, &bar.Close, &bar.Open, &bar.High, &bar.Low, &source); err != nil {
			return nil, "", err
		}
		bars = append(bars, bar)
	}
	return bars, source, rows.Err()
}
