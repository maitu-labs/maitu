package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"time"

	"market-thermometer/internal/backtest"
)

const customStrategySchema = `
CREATE TABLE IF NOT EXISTS custom_strategy (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  name        TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  spec_json   TEXT NOT NULL,
  created_at  TEXT NOT NULL,
  updated_at  TEXT NOT NULL
);
`

func (s *Store) migrateCustomStrategy() error {
	if _, err := s.db.Exec(customStrategySchema); err != nil {
		return err
	}
	for _, col := range []struct{ name, ddl string }{
		{"watch_enabled", "INTEGER NOT NULL DEFAULT 0"},
		{"last_signal_date", "TEXT NOT NULL DEFAULT ''"},
		{"last_signal_side", "TEXT NOT NULL DEFAULT ''"},
		{"last_signal_summary", "TEXT NOT NULL DEFAULT ''"},
		// v6-W2 策略注册表：来源、生成来历、spec 版本、只记录不下单（docs/strategy.md）
		{"source", "TEXT NOT NULL DEFAULT 'user'"},
		{"origin_json", "TEXT NOT NULL DEFAULT '{}'"},
		{"spec_version", "TEXT NOT NULL DEFAULT ''"},
		// track_only 是 v6 方案 4.3 预留的“只记录不下单”。W1b 起“只记录”是 sim_binding.mode=track（要选账户和资金上限），
		// 这一列没有任何读写入口，一直是 0。迁移只加不删，列和工作区备份里的字段保留，删除记入 v7（v6-W7 决定）。
		{"track_only", "INTEGER NOT NULL DEFAULT 0"},
	} {
		var present int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('custom_strategy') WHERE name=?`, col.name).Scan(&present); err != nil {
			return err
		}
		if present == 0 {
			if _, err := s.db.Exec(`ALTER TABLE custom_strategy ADD COLUMN ` + col.name + ` ` + col.ddl); err != nil {
				return err
			}
		}
	}
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS custom_strategy_signal (
		strategy_id INTEGER NOT NULL REFERENCES custom_strategy(id) ON DELETE CASCADE,
		date TEXT NOT NULL, side TEXT NOT NULL, summary TEXT NOT NULL, created_at TEXT NOT NULL,
		PRIMARY KEY(strategy_id, date, side)
	)`)
	if err != nil {
		return err
	}
	return s.migrateStrategyRegistry()
}

// CustomStrategyItem 是一条已保存的自定义可视化策略。
type CustomStrategyItem struct {
	ID                int64               `json:"id"`
	Name              string              `json:"name"`
	Description       string              `json:"description"`
	Spec              backtest.CustomSpec `json:"spec"`
	CreatedAt         string              `json:"createdAt"`
	UpdatedAt         string              `json:"updatedAt"`
	WatchEnabled      bool                `json:"watchEnabled"`
	LastSignalDate    string              `json:"lastSignalDate,omitempty"`
	LastSignalSide    string              `json:"lastSignalSide,omitempty"`
	LastSignalSummary string              `json:"lastSignalSummary,omitempty"`
	SpecJSON          string              `json:"-"`
}

func (s *Store) ListCustomStrategies(ctx context.Context) ([]CustomStrategyItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, description, spec_json, created_at, updated_at, watch_enabled,
		last_signal_date, last_signal_side, last_signal_summary FROM custom_strategy ORDER BY updated_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CustomStrategyItem{}
	for rows.Next() {
		var it CustomStrategyItem
		var js string
		if err := rows.Scan(&it.ID, &it.Name, &it.Description, &js, &it.CreatedAt, &it.UpdatedAt, &it.WatchEnabled,
			&it.LastSignalDate, &it.LastSignalSide, &it.LastSignalSummary); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(js), &it.Spec); err != nil {
			continue
		}
		it.SpecJSON = js
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) SetCustomStrategyWatch(ctx context.Context, id int64, enabled bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE custom_strategy SET watch_enabled=? WHERE id=?`, enabled, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	return sql.ErrNoRows
}

// RecordCustomStrategySignal 原子写入当天每个方向的首个信号，并更新列表摘要。
func (s *Store) RecordCustomStrategySignal(ctx context.Context, id int64, date, side, summary string, now time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO custom_strategy_signal(strategy_id,date,side,summary,created_at)
		SELECT id, ?, ?, ?, ? FROM custom_strategy WHERE id=? AND watch_enabled=1 ON CONFLICT DO NOTHING`, date, side, summary, ts(now), id)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE custom_strategy SET last_signal_date=?, last_signal_side=?, last_signal_summary=? WHERE id=? AND last_signal_date<=?`, date, side, summary, id, date)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// SaveCustomStrategy 新建或修改一条规则 / 轮动策略（旧接口 /api/custom-strategies 与 v6 的 /api/strategies 共用）。
// spec 变了就更新 spec_version 并在 strategy_version 里留一版。
func (s *Store) SaveCustomStrategy(ctx context.Context, it CustomStrategyItem, now time.Time) (int64, error) {
	return s.SaveCustomStrategyNote(ctx, it, "", now)
}

// SaveCustomStrategyNote 同 SaveCustomStrategy，note 写进新版本的备注。
func (s *Store) SaveCustomStrategyNote(ctx context.Context, it CustomStrategyItem, note string, now time.Time) (int64, error) {
	s.strategyEditMu.Lock()
	defer s.strategyEditMu.Unlock()
	b, err := json.Marshal(it.Spec)
	if err != nil {
		return 0, err
	}
	nowStr := ts(now)
	version := CustomSpecVersion(it.Spec)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	id := it.ID
	if id > 0 {
		res, err := tx.ExecContext(ctx, `UPDATE custom_strategy SET name=?, description=?, spec_json=?, spec_version=?, updated_at=? WHERE id=?`,
			it.Name, it.Description, string(b), version, nowStr, id)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return 0, sql.ErrNoRows
		}
	} else {
		res, err := tx.ExecContext(ctx, `INSERT INTO custom_strategy(name, description, spec_json, spec_version, created_at, updated_at) VALUES(?,?,?,?,?,?)`,
			it.Name, it.Description, string(b), version, nowStr, nowStr)
		if err != nil {
			return 0, err
		}
		if id, err = res.LastInsertId(); err != nil {
			return 0, err
		}
	}
	var origin string
	if err := tx.QueryRowContext(ctx, `SELECT origin_json FROM custom_strategy WHERE id=?`, id).Scan(&origin); err != nil {
		return 0, err
	}
	if _, err := appendStrategyVersion(ctx, tx, StrategyKeyCustom+strconv.FormatInt(id, 10), version, string(b), note, normalizeOrigin(json.RawMessage(origin)), now); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// DeleteCustomStrategy 删除规则 / 轮动策略。策略还在模拟盘里管着东西（开着跟随、有待成交的带标记委托、名下还有持仓）时
// 返回 *StrategyInUseError，不删除（新旧两个删除入口共用，v6-W2）。
func (s *Store) DeleteCustomStrategy(ctx context.Context, id int64) error {
	unlock := s.LockSimOrders() // 与下单、改跟随串行，检查和删除之间不会冒出新的带标记委托
	defer unlock()
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM custom_strategy WHERE id=?`, id).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return sql.ErrNoRows
	}
	if err := s.StrategyInUse(ctx, StrategyKeyCustom+strconv.FormatInt(id, 10), id); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM custom_strategy WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sim_account SET follow_strategy_id=0,follow_mode='off' WHERE follow_strategy_id=?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sim_proposal SET status='superseded',reason='跟随策略已删除',resolved_at=? WHERE strategy_id=? AND status='pending'`, ts(time.Now()), id); err != nil {
		return err
	}
	if err := deleteStrategyCacheTx(ctx, tx, StrategyKeyCustom+strconv.FormatInt(id, 10)); err != nil {
		return err
	}
	return tx.Commit()
}
