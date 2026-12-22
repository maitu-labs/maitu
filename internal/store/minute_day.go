package store

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"io"
	"time"
)

// minute_day_cache（mt.db）：历史某一天的分时（日 K 双击弹出的当天分时卡片）。
// 已经收盘的历史日期数据不会再变，取到后按 (market, code, date) 存一份 gzip 压缩的 JSON，下次直接读。
//   - market：cn（A 股）、crypto（加密）、us（美股，code 为美股代码）；code：A 股为 "stock:600519"、"index:sh000001"，加密为 "binance:BTCUSDT"；
//   - body：压缩后的完整响应（240 点约 3 KB、1440 点约 15 KB）；
//   - used_at：最近一次读写的 Unix 秒，超出容量时按它淘汰最久没看的。
//
// 容量上限按市场分开（MinuteDayCacheCap：A 股 3000 行约 10 MB；加密每行约 15 KB，600 行约 9 MB；美股 1500 行约 8 MB），
// 写入时该市场超限即删到上限；当天（盘中）的数据不入库。
func (s *Store) migrateMinuteDayCache() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS minute_day_cache (
		market     TEXT NOT NULL,
		code       TEXT NOT NULL,
		date       TEXT NOT NULL,
		body       BLOB NOT NULL,
		fetched_at TEXT NOT NULL,
		used_at    INTEGER NOT NULL,
		PRIMARY KEY (market, code, date)
	)`)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_minute_day_cache_used ON minute_day_cache(market, used_at)`)
	return err
}

// MinuteDayCacheCap 是历史分时缓存每个市场的最多行数（未列出的市场按 cn）。
var MinuteDayCacheCap = map[string]int{"cn": 3000, "crypto": 600, "us": 1500}

func minuteDayCap(market string) int {
	if n, ok := MinuteDayCacheCap[market]; ok {
		return n
	}
	return MinuteDayCacheCap["cn"]
}

// minuteDayTouchEvery：读命中时 used_at 至少隔这么久才更新一次，避免每次查看都写库。
const minuteDayTouchEvery = time.Hour

// MinuteDayCached 读一条历史分时缓存（解压后的 JSON）；没有时返回 nil, nil。
func (s *Store) MinuteDayCached(ctx context.Context, market, code, date string, now time.Time) ([]byte, error) {
	var body []byte
	var used int64
	err := s.readDB.QueryRowContext(ctx, `SELECT body, used_at FROM minute_day_cache WHERE market=? AND code=? AND date=?`, market, code, date).Scan(&body, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out, err := gunzip(body)
	if err != nil {
		// 坏行直接删掉，按未命中处理（下次重新取）。
		_, _ = s.db.ExecContext(ctx, `DELETE FROM minute_day_cache WHERE market=? AND code=? AND date=?`, market, code, date)
		return nil, nil
	}
	if now.Unix()-used >= int64(minuteDayTouchEvery/time.Second) {
		_, _ = s.db.ExecContext(ctx, `UPDATE minute_day_cache SET used_at=? WHERE market=? AND code=? AND date=?`, now.Unix(), market, code, date)
	}
	return out, nil
}

// SaveMinuteDay 写入（覆盖）一条历史分时缓存，并把该市场的行数裁到上限以内（淘汰该市场里最久没看的）。
func (s *Store) SaveMinuteDay(ctx context.Context, market, code, date string, body []byte, now time.Time) error {
	return s.saveMinuteDay(ctx, market, code, date, body, now, minuteDayCap(market))
}

func (s *Store) saveMinuteDay(ctx context.Context, market, code, date string, body []byte, now time.Time, capRows int) error {
	z, err := gzipBytes(body)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO minute_day_cache(market, code, date, body, fetched_at, used_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(market, code, date) DO UPDATE SET body=excluded.body, fetched_at=excluded.fetched_at, used_at=excluded.used_at`,
		market, code, date, z, now.UTC().Format(time.RFC3339), now.Unix()); err != nil {
		return err
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM minute_day_cache WHERE market=?`, market).Scan(&n); err != nil {
		return err
	}
	if n > capRows {
		if _, err := tx.ExecContext(ctx, `DELETE FROM minute_day_cache WHERE rowid IN (SELECT rowid FROM minute_day_cache WHERE market=? ORDER BY used_at, rowid LIMIT ?)`, market, n-capRows); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MinuteDayCacheRows 返回历史分时缓存的行数（测试与存储概览用）。
func (s *Store) MinuteDayCacheRows(ctx context.Context) (int, error) {
	var n int
	err := s.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM minute_day_cache`).Scan(&n)
	return n, err
}

func gzipBytes(b []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func gunzip(b []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return io.ReadAll(io.LimitReader(zr, 8<<20))
}
