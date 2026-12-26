package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"time"

	"market-thermometer/internal/sim"
)

// 模拟交易：账户只记初始资金与交易参数；委托是唯一的事实记录（持仓与资金由回放得到）。
// 委托只新增与更新状态，不删除（删除账户时一并删除）。
const simSchema = `
CREATE TABLE IF NOT EXISTS sim_account (
  id INTEGER PRIMARY KEY, name TEXT NOT NULL, cash REAL NOT NULL, start_date TEXT NOT NULL,
  params_json TEXT NOT NULL, note TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS sim_order (
  id INTEGER PRIMARY KEY, account_id INTEGER NOT NULL, code TEXT NOT NULL, kind TEXT NOT NULL, side TEXT NOT NULL,
  qty REAL NOT NULL, placed_date TEXT NOT NULL, source TEXT NOT NULL, note TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL, fill_date TEXT NOT NULL DEFAULT '', fill_price REAL NOT NULL DEFAULT 0,
  amount REAL NOT NULL DEFAULT 0, fee REAL NOT NULL DEFAULT 0, reason TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS sim_order_account ON sim_order(account_id, id);
`

func (s *Store) migrateSim() error {
	if _, err := s.db.Exec(simSchema); err != nil {
		return err
	}
	for _, col := range []string{"review_tags", "review_note"} {
		var present int
		if err := s.db.QueryRow(`SELECT count(*) FROM pragma_table_info('sim_order') WHERE name=?`, col).Scan(&present); err != nil {
			return err
		}
		if present == 0 {
			if _, err := s.db.Exec(`ALTER TABLE sim_order ADD COLUMN ` + col + ` TEXT NOT NULL DEFAULT ''`); err != nil {
				return err
			}
		}
	}
	// v6：按策略生成的委托记下策略 key（cs:<id>、mf:<id> 等），策略名下的持仓由它回放得出；历史行留空（算作手工）。
	var present int
	if err := s.db.QueryRow(`SELECT count(*) FROM pragma_table_info('sim_order') WHERE name='strategy_key'`).Scan(&present); err != nil {
		return err
	}
	if present == 0 {
		if _, err := s.db.Exec(`ALTER TABLE sim_order ADD COLUMN strategy_key TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if err := s.migrateSimFollow(); err != nil {
		return err
	}
	return s.BackfillSimStrategyKeys(context.Background())
}

// BackfillSimStrategyKeys 把升级前由跟随提案提交的委托归到对应策略名下（可重复执行，只更新标记为空的行）。
//
// 升级前的委托没有 strategy_key，跟随策略买入的持仓会算成手工：策略转空仓时一股不卖、看多时又再买一份。
// SubmitSimProposal 在同一个事务里用同一个时间写提案的 resolved_at 和委托的 created_at，所以按
// “同一账户、提案已提交、resolved_at = created_at、委托来源 strategy、代码在提案的委托清单里”对回提案，
// 写 cs:<提案的 strategy_id>。对回的是“当时哪条策略下的单”，换过跟随策略的账户也对。
// 一次性“带入模拟盘”的历史委托没有提案，保持手工。
func (s *Store) BackfillSimStrategyKeys(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT o.id, o.code, COALESCE(NULLIF(p.strategy_key,''),'cs:'||p.strategy_id), p.plan_json FROM sim_order o
		JOIN sim_proposal p ON p.account_id=o.account_id AND p.status='submitted' AND p.resolved_at=o.created_at
		WHERE o.source='strategy' AND o.strategy_key='' ORDER BY o.id`)
	if err != nil {
		return err
	}
	type match struct {
		id  int64
		key string
	}
	var matches []match
	for rows.Next() {
		var id int64
		var code, key, planJSON string
		if err := rows.Scan(&id, &code, &key, &planJSON); err != nil {
			rows.Close()
			return err
		}
		var plan struct {
			Orders []sim.Order `json:"orders"`
		}
		if json.Unmarshal([]byte(planJSON), &plan) != nil || !slices.ContainsFunc(plan.Orders, func(o sim.Order) bool { return o.Code == code }) {
			continue // 同一秒里别的来源的委托：不在这份提案的清单里，不认领
		}
		matches = append(matches, match{id, key})
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(matches) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, m := range matches {
		if _, err := tx.ExecContext(ctx, `UPDATE sim_order SET strategy_key=? WHERE id=? AND strategy_key=''`, m.key, m.id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const simAccountColumns = `id, name, cash, start_date, params_json, note, created_at, follow_strategy_id, follow_mode`

// SimAccount 是一个模拟账户。
type SimAccount struct {
	ID               int64      `json:"id"`
	Name             string     `json:"name"`
	Cash             float64    `json:"cash"`  // 初始资金
	Start            string     `json:"start"` // 起始日：只回放不早于它的交易日
	Params           sim.Params `json:"params"`
	Note             string     `json:"note"`
	CreatedAt        string     `json:"createdAt"`
	FollowStrategyID int64      `json:"followStrategyId"`
	FollowMode       string     `json:"followMode"`
}

// SimAccounts 返回全部模拟账户。
func (s *Store) SimAccounts(ctx context.Context) ([]SimAccount, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+simAccountColumns+` FROM sim_account ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SimAccount{}
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

type scanner interface{ Scan(dest ...any) error }

func scanAccount(r scanner) (SimAccount, error) {
	var a SimAccount
	var js string
	if err := r.Scan(&a.ID, &a.Name, &a.Cash, &a.Start, &js, &a.Note, &a.CreatedAt, &a.FollowStrategyID, &a.FollowMode); err != nil {
		return a, err
	}
	a.Params = sim.DefaultParams()
	return a, json.Unmarshal([]byte(js), &a.Params)
}

// SimAccount 读取一个账户；不存在时返回 sql.ErrNoRows。
func (s *Store) SimAccount(ctx context.Context, id int64) (SimAccount, error) {
	return scanAccount(s.db.QueryRowContext(ctx, `SELECT `+simAccountColumns+` FROM sim_account WHERE id=?`, id))
}

// CreateSimAccount 新建账户，返回 ID。
func (s *Store) CreateSimAccount(ctx context.Context, a SimAccount, now time.Time) (int64, error) {
	js, err := json.Marshal(a.Params)
	if err != nil {
		return 0, err
	}
	r, err := s.db.ExecContext(ctx, `INSERT INTO sim_account(name,cash,start_date,params_json,note,created_at) VALUES(?,?,?,?,?,?)`,
		a.Name, a.Cash, a.Start, string(js), a.Note, ts(now))
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

// DeleteSimAccount 删除账户及其全部委托。
func (s *Store) DeleteSimAccount(ctx context.Context, id int64) error {
	unlock := s.LockSimOrders()
	defer unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, table := range []string{"sim_order", "sim_proposal", "sim_binding"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE account_id=?`, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sim_account WHERE id=?`, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.refreshNewsMineHeldAfter(ctx, nil) // v7 N2b：删账户后它的持仓不再算
	return nil
}

// SimOrders 返回账户的全部委托（按 ID 升序）。
func (s *Store) SimOrders(ctx context.Context, accountID int64) ([]sim.Order, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, code, kind, side, qty, placed_date, source, note, status, fill_date, fill_price, amount, fee, reason, review_tags, review_note, strategy_key
		FROM sim_order WHERE account_id=? ORDER BY id`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []sim.Order{}
	for rows.Next() {
		var o sim.Order
		if err := rows.Scan(&o.ID, &o.Code, &o.Kind, &o.Side, &o.Qty, &o.PlacedDate, &o.Source, &o.Note, &o.Status,
			&o.FillDate, &o.FillPrice, &o.Amount, &o.Fee, &o.Reason, &o.ReviewTags, &o.ReviewNote, &o.StrategyKey); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *Store) UpdateSimOrderReview(ctx context.Context, accountID, orderID int64, tags, note *string) error {
	r, err := s.db.ExecContext(ctx, `UPDATE sim_order SET review_tags=coalesce(?,review_tags), review_note=coalesce(?,review_note)
		WHERE account_id=? AND id=? AND status='filled'`, tags, note, accountID, orderID)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}

// InsertSimOrders 在一个事务里新增一批委托（状态为待成交），返回分配的 ID。
func (s *Store) InsertSimOrders(ctx context.Context, accountID int64, orders []sim.Order, now time.Time) ([]int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var account int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM sim_account WHERE id=?`, accountID).Scan(&account); err != nil {
		return nil, err
	}
	ids, err := insertSimOrders(ctx, tx, accountID, orders, now)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.refreshNewsMineHeldAfter(ctx, nil) // v7 N2b：持仓变了，重算资讯“与我相关”
	return ids, nil
}

// LockStrategyEdit 只在落库和提交前复核时持有。需要两把锁时先取模拟委托锁，策略计算不占编辑锁。
func (s *Store) LockStrategyEdit() func() {
	s.strategyEditMu.Lock()
	return s.strategyEditMu.Unlock
}

func (s *Store) LockSimOrders() func() {
	s.simOrdersMu.Lock()
	return s.simOrdersMu.Unlock
}

func insertSimOrders(ctx context.Context, tx *sql.Tx, accountID int64, orders []sim.Order, now time.Time) ([]int64, error) {
	ids := make([]int64, 0, len(orders))
	for _, o := range orders {
		r, err := tx.ExecContext(ctx, `INSERT INTO sim_order(account_id,code,kind,side,qty,placed_date,source,note,status,strategy_key,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, accountID, o.Code, o.Kind, o.Side, o.Qty, o.PlacedDate, o.Source, o.Note, sim.StatusPending, o.StrategyKey, ts(now), ts(now))
		if err != nil {
			return nil, err
		}
		id, err := r.LastInsertId()
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// UpdateSimOrders 保存撮合结果（只更新仍为待成交的委托，已有结果不会被改写）。
func (s *Store) UpdateSimOrders(ctx context.Context, orders []sim.Order, now time.Time) error {
	if len(orders) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	st, err := tx.PrepareContext(ctx, `UPDATE sim_order SET status=?, fill_date=?, fill_price=?, amount=?, fee=?, reason=?, updated_at=?
		WHERE id=? AND status='pending'`)
	if err != nil {
		return err
	}
	defer st.Close()
	for _, o := range orders {
		if _, err := st.ExecContext(ctx, o.Status, o.FillDate, o.FillPrice, o.Amount, o.Fee, o.Reason, ts(now), o.ID); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.refreshNewsMineHeldAfter(ctx, nil) // v7 N2b：成交、废单都会改变持仓
	return nil
}

// CancelSimOrder 撤销一笔待成交委托；已有结果的委托不能撤销（返回 sql.ErrNoRows）。
func (s *Store) CancelSimOrder(ctx context.Context, accountID, orderID int64, now time.Time) error {
	unlock := s.LockSimOrders()
	defer unlock()
	r, err := s.db.ExecContext(ctx, `UPDATE sim_order SET status=?, reason='用户撤单', updated_at=? WHERE id=? AND account_id=? AND status='pending'`,
		sim.StatusCanceled, ts(now), orderID, accountID)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	s.refreshNewsMineHeldAfter(ctx, nil) // v7 N2b：撤掉的待买入不再算持有
	return nil
}

const simRiskKey = "sim:risk"

// SimRiskRules 读取模拟盘全局风控规则；没有保存过时返回零值（不限制）。
func (s *Store) SimRiskRules(ctx context.Context) (sim.RiskRules, error) {
	var r sim.RiskRules
	_, err := s.LoadJSON(ctx, simRiskKey, &r)
	return r.Normalize(), err
}

// SaveSimRiskRules 保存模拟盘全局风控规则（含熔断状态）。
func (s *Store) SaveSimRiskRules(ctx context.Context, r sim.RiskRules) error {
	return s.SaveJSON(ctx, simRiskKey, r.Normalize())
}

// SimHeldCodes 返回全部模拟账户当前持有或待买入的证券（code → kind）。按委托净成交数量估算
// （待成交买单算作即将持有，待成交卖单不扣减），供事件同步与“持仓相关”事件日历圈定范围。
func (s *Store) SimHeldCodes(ctx context.Context) (map[string]string, error) {
	return s.SimPositionCodes(ctx, true)
}

// SimPositionCodes 提醒只看已成交的净持仓，日历还包括待买入。
func (s *Store) SimPositionCodes(ctx context.Context, includePending bool) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT code, kind FROM sim_order WHERE (status='filled' OR (? AND status='pending'))
		GROUP BY account_id, code, kind
		HAVING SUM(CASE WHEN side='buy' THEN qty WHEN status='filled' THEN -qty ELSE 0 END) > 0`, includePending)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var code, kind string
		if err := rows.Scan(&code, &kind); err != nil {
			return nil, err
		}
		out[code] = kind
	}
	return out, rows.Err()
}
