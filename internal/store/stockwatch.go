package store

import (
	"context"
	"log"
	"time"
)

// StockWatch 是本地统一自选记录（涵盖股票 stock、场内基金 fund、场外公募基金 ofund）。
type StockWatch struct {
	Kind    string `json:"kind"` // stock | fund | ofund
	Code    string `json:"code"`
	Name    string `json:"name,omitempty"`
	AddedAt string `json:"addedAt"`
}

func (s *Store) migrateStockWatch() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS stock_watch (
		kind     TEXT NOT NULL,
		code     TEXT NOT NULL,
		added_at TEXT NOT NULL,
		PRIMARY KEY (kind, code)
	)`); err != nil {
		return err
	}
	// v4 P18：资讯“与我相关”按代码查自选（newsMineSQL），主键以 kind 打头用不上，补一个按代码的索引。
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS stock_watch_code ON stock_watch(code)`); err != nil {
		return err
	}
	// 旧版写两张表可能只成功一半。只补一次，之后以统一自选表为准。
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`INSERT INTO meta(key,value) VALUES('stock_watch.fund_backfill_v1','1') ON CONFLICT(key) DO NOTHING`)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	result, err = tx.Exec(`INSERT INTO stock_watch(kind, code, added_at)
 SELECT 'ofund', code, added_at FROM fund_watch WHERE TRUE ON CONFLICT(kind, code) DO NOTHING`)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n > 0 {
		log.Printf("从旧自选表补入 %d 只场外基金，旧版删除未同步的记录无法区分，请核对自选", n)
	}
	return nil
}

// StockWatched 返回 A 股自选（stock、fund、ofund）。美股自选（kind=us）不在这里：选股、广度、因子、首页“我的今天”、
// 资讯、提醒、AI 等 A 股调用方都读它，美股代码一律不进；美股自选见 IntlWatched。
func (s *Store) StockWatched(ctx context.Context) ([]StockWatch, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT w.kind, w.code,
		CASE WHEN w.kind='ofund' THEN COALESCE(f.name,'') ELSE COALESCE(n.name,'') END,
		w.added_at
		FROM stock_watch w
		LEFT JOIN security_name n ON n.code=w.code AND w.kind<>'ofund'
		LEFT JOIN fund_info f ON f.code=w.code AND w.kind='ofund'
		WHERE w.kind<>'us'
		ORDER BY w.added_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StockWatch{}
	for rows.Next() {
		var w StockWatch
		if err := rows.Scan(&w.Kind, &w.Code, &w.Name, &w.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) WatchStock(ctx context.Context, kind, code string, now time.Time) error {
	const q = `INSERT INTO stock_watch(kind, code, added_at) VALUES(?,?,?) ON CONFLICT(kind, code) DO UPDATE SET added_at=excluded.added_at`
	if kind != SecOFund {
		_, err := s.db.ExecContext(ctx, q, kind, code, ts(now))
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, q, kind, code, ts(now)); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO fund_watch(code,added_at) VALUES(?,?) ON CONFLICT(code) DO NOTHING`, code, ts(now)); err != nil {
		return err
	}
	return tx.Commit()
}

// WatchMarketStocks 批量加入股票与场内基金，并保留已有记录的加入时间。
func (s *Store) WatchMarketStocks(ctx context.Context, items []StockWatch, now time.Time) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO stock_watch(kind, code, added_at) VALUES(?,?,?) ON CONFLICT(kind, code) DO NOTHING`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	var added int64
	for _, item := range items {
		result, err := stmt.ExecContext(ctx, item.Kind, item.Code, ts(now))
		if err != nil {
			return 0, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		added += count
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return added, nil
}

func (s *Store) UnwatchStock(ctx context.Context, kind, code string) error {
	const q = `DELETE FROM stock_watch WHERE kind=? AND code=?`
	if kind != SecOFund {
		_, err := s.db.ExecContext(ctx, q, kind, code)
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, q, kind, code); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM fund_watch WHERE code=?`, code); err != nil {
		return err
	}
	return tx.Commit()
}

// IntlWatched 返回某个海外证券类别（目前只有美股 us）的自选，按加入时间倒序。名称在分析库的 intl_security 里，
// 不能跨库 JOIN，由调用方补；这里 Name 为空。
func (s *Store) IntlWatched(ctx context.Context, kind string) ([]StockWatch, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT kind, code, added_at FROM stock_watch WHERE kind=? ORDER BY added_at DESC`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StockWatch{}
	for rows.Next() {
		var w StockWatch
		if err := rows.Scan(&w.Kind, &w.Code, &w.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// MineStockCodes 合并自选、目标组合和模拟账户已成交净持仓。三路独立，读失败只跳过该来源。
// 同一股票在不同账户的数量不能相抵，待成交委托不算持仓。
func (s *Store) MineStockCodes(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	for _, query := range []string{
		`SELECT code FROM stock_watch WHERE kind='stock'`,
		`SELECT i.code FROM portfolio_item i JOIN portfolio p ON p.id=i.portfolio_id WHERE i.kind='stock'`,
		`SELECT o.code FROM sim_order o JOIN sim_account a ON a.id=o.account_id
		 WHERE o.kind='stock' AND o.status='filled' GROUP BY o.account_id, o.code
		 HAVING SUM(CASE o.side WHEN 'buy' THEN o.qty WHEN 'sell' THEN -o.qty ELSE 0 END)>0`,
	} {
		rows, err := s.readDB.QueryContext(ctx, query)
		if err != nil {
			continue
		}
		var codes []string
		for rows.Next() {
			var code string
			if err = rows.Scan(&code); err != nil {
				break
			}
			codes = append(codes, code)
		}
		rows.Close()
		if err == nil && rows.Err() == nil {
			for _, code := range codes {
				out[code] = true
			}
		}
	}
	return out
}
