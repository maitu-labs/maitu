package store

import (
	"context"
	"database/sql"
)

// 全市场日线的最早与最晚日期。DuckDB 直接查很快；普通版（SQLite）的主键以 code 开头，MIN(d) / MAX(d) 要读完整条一千多万行的索引，
// 磁盘慢时一次几十秒，所以写日线时在同一个事务里记到行情库的 market_meta。记在行情库而不是 mt.db：换库、恢复备份时两者不会对不上。

const (
	metaFirstBarDay = "stock_bar.first_day"
	metaLastBarDay  = "stock_bar.last_day"
)

// noteBarDaysTx 在写入日线的事务里更新最早、最晚日期。还没有记录时不写：那是旧库，由 barDays 第一次读取时补上。
func noteBarDaysTx(ctx context.Context, tx *sql.Tx, first, last int) error {
	if duckDialect() || last == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE market_meta SET value=? WHERE key=? AND value>?`, first, metaFirstBarDay, first); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE market_meta SET value=? WHERE key=? AND value<?`, last, metaLastBarDay, last)
	return err
}

// barDays 返回全市场日线的最早与最晚日期（YYYYMMDD），没有日线时都是 0。
func (s *Store) barDays(ctx context.Context) (first, last int, err error) {
	if !duckDialect() {
		err := s.duckRead.QueryRowContext(ctx, `SELECT a.value, b.value FROM market_meta a, market_meta b WHERE a.key=? AND b.key=?`, metaFirstBarDay, metaLastBarDay).Scan(&first, &last)
		if err != sql.ErrNoRows {
			return first, last, err
		}
	}
	var lo, hi sql.NullInt64
	if err := s.duckRead.QueryRowContext(ctx, `SELECT (`+sqlEdgeDay("MIN", "stock_bar", "")+`), (`+sqlEdgeDay("MAX", "stock_bar", "")+`)`).Scan(&lo, &hi); err != nil || !hi.Valid {
		return 0, 0, err
	}
	first, last = int(lo.Int64), int(hi.Int64)
	if !duckDialect() {
		s.saveBarDays(ctx)
	}
	return first, last, nil
}

// saveBarDays 给还没有记录的库补上最早、最晚日期。库正在写时跳过，下次读取再补，不让页面排队等写锁；
// 在写锁里重新查一遍，避免和刚写完的一批日线错开。
func (s *Store) saveBarDays(ctx context.Context) {
	if !s.duckWriteMu.TryLock() {
		return
	}
	defer s.duckWriteMu.Unlock()
	_, _ = s.duck.ExecContext(ctx, `INSERT INTO market_meta(key,value)
		SELECT '`+metaFirstBarDay+`', (`+sqlEdgeDay("MIN", "stock_bar", "")+`) UNION ALL SELECT '`+metaLastBarDay+`', (`+sqlEdgeDay("MAX", "stock_bar", "")+`)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`)
}
