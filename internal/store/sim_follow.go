package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"market-thermometer/internal/sim"
)

// 跟随方式。v6 起一条绑定（sim_binding）一种方式：只记录（不出提案，只记信号）、提案审批、自动模拟；
// off 只用于旧接口 PUT /follow 表示“不跟随”。
const (
	SimFollowOff      = "off"
	SimFollowTrack    = "track"
	SimFollowProposal = "proposal"
	SimFollowAuto     = "auto_sim"
)

// SimBindingMax 是一个账户最多绑定的策略数（方案 v6 4.4）。
const SimBindingMax = 4

var ErrSimProposalChanged = errors.New("调仓提案或账户跟随设置已变化，请刷新后重试")

// ErrSimBindingInvalid 包装绑定校验失败（接口返回 400 并照原文说明）。
var ErrSimBindingInvalid = errors.New("策略跟踪设置无效")

const simProposalSchema = `
CREATE TABLE IF NOT EXISTS sim_proposal (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 account_id INTEGER NOT NULL REFERENCES sim_account(id) ON DELETE CASCADE,
 strategy_id INTEGER NOT NULL, signal_date TEXT NOT NULL, plan_json TEXT NOT NULL,
 mode TEXT NOT NULL, status TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL, resolved_at TEXT NOT NULL DEFAULT '',
 UNIQUE(account_id,strategy_id,signal_date)
);`

// sim_binding：账户 × 策略的跟踪关系（v6-W1b，方案 4.3），替代 sim_account.follow_strategy_id / follow_mode（旧列保留不删）。
// strategy_key 用注册表的 key（builtin:<slug> / cs:<id> / mf:<id> / thermo:<sid>）；alloc_pct 是资金上限（占账户总资产）。
const simBindingSchema = `
CREATE TABLE IF NOT EXISTS sim_binding (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 account_id INTEGER NOT NULL REFERENCES sim_account(id) ON DELETE CASCADE,
 strategy_key TEXT NOT NULL, alloc_pct REAL NOT NULL, mode TEXT NOT NULL,
 created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
 UNIQUE(account_id,strategy_key)
);`

func (s *Store) migrateSimFollow() error {
	for _, col := range []struct{ name, ddl string }{
		{"follow_strategy_id", "INTEGER NOT NULL DEFAULT 0"},
		{"follow_mode", "TEXT NOT NULL DEFAULT 'off'"},
	} {
		if err := s.addColumnIfMissing("sim_account", col.name, col.ddl); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(simProposalSchema); err != nil {
		return err
	}
	// v6-W1b：提案按策略 key 区分（同一账户同一天可以有多条策略各一份提案）；spec_version、check_status 记出提案时的策略版本与体检结论。
	for _, col := range []string{"strategy_key", "spec_version", "check_status"} {
		if err := s.addColumnIfMissing("sim_proposal", col, "TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`UPDATE sim_proposal SET strategy_key='cs:'||strategy_id WHERE strategy_key='' AND strategy_id>0`); err != nil {
		return err
	}
	if _, err := s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS sim_proposal_key_day ON sim_proposal(account_id,strategy_key,signal_date) WHERE strategy_key<>''`); err != nil {
		return err
	}
	if _, err := s.db.Exec(simBindingSchema); err != nil {
		return err
	}
	// migrated：从旧单策略跟随迁来、资金上限还是沿用的 100%（界面提示一次“可以调低”，改过上限后清掉）。
	if err := s.addColumnIfMissing("sim_binding", "migrated", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	return s.migrateFollowToBindings()
}

// migrateFollowToBindings 把开着跟随的旧账户迁成一条绑定（资金上限 100%，沿用原来“整个账户跟随”的规模，方式不变），
// 并在同一个事务里把旧列的方式置为 off：绑定表是唯一的事实来源，解绑后重启不会从旧列复活。可重复执行。
func (s *Store) migrateFollowToBindings() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := ts(time.Now())
	if _, err := tx.Exec(`INSERT OR IGNORE INTO sim_binding(account_id,strategy_key,alloc_pct,mode,created_at,updated_at,migrated)
		SELECT id,'cs:'||follow_strategy_id,1.0,follow_mode,?,?,1 FROM sim_account
		WHERE follow_strategy_id>0 AND follow_mode IN ('proposal','auto_sim')`, now, now); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE sim_account SET follow_mode='off' WHERE follow_mode<>'off'`); err != nil {
		return err
	}
	return tx.Commit()
}

// SimBinding 是一条策略跟踪绑定。
type SimBinding struct {
	ID          int64   `json:"id"`
	AccountID   int64   `json:"accountId"`
	StrategyKey string  `json:"strategyKey"`
	AllocPct    float64 `json:"allocPct"`
	Mode        string  `json:"mode"`
	CreatedAt   string  `json:"createdAt"`
	UpdatedAt   string  `json:"updatedAt"`
	// Migrated：从旧单策略跟随迁来，资金上限沿用 100%，还没改过。
	Migrated bool `json:"migrated"`
}

const simBindingColumns = `id,account_id,strategy_key,alloc_pct,mode,created_at,updated_at,migrated`

func scanSimBinding(row scanner) (SimBinding, error) {
	var b SimBinding
	err := row.Scan(&b.ID, &b.AccountID, &b.StrategyKey, &b.AllocPct, &b.Mode, &b.CreatedAt, &b.UpdatedAt, &b.Migrated)
	return b, err
}

func (s *Store) querySimBindings(ctx context.Context, where string, args ...any) ([]SimBinding, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+simBindingColumns+` FROM sim_binding `+where+` ORDER BY account_id,id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SimBinding{}
	for rows.Next() {
		b, err := scanSimBinding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// SimBindings 返回账户的全部绑定（按创建顺序）。
func (s *Store) SimBindings(ctx context.Context, accountID int64) ([]SimBinding, error) {
	return s.querySimBindings(ctx, `WHERE account_id=?`, accountID)
}

// AllSimBindings 返回全部账户的绑定（收盘跟随用）。
func (s *Store) AllSimBindings(ctx context.Context) ([]SimBinding, error) {
	return s.querySimBindings(ctx, ``)
}

// ValidSimBindingMode 校验绑定的方式。
func ValidSimBindingMode(mode string) bool {
	return mode == SimFollowTrack || mode == SimFollowProposal || mode == SimFollowAuto
}

// CheckSimBindings 做与策略无关的校验：最多 SimBindingMax 条、key 不重复、方式合法、资金上限 1%–100% 且合计不超过 100%。
func CheckSimBindings(list []SimBinding) error {
	if len(list) > SimBindingMax {
		return fmt.Errorf("%w：一个账户最多跟踪 %d 条策略", ErrSimBindingInvalid, SimBindingMax)
	}
	seen := map[string]bool{}
	total := 0.0
	for _, b := range list {
		if b.StrategyKey == "" || seen[b.StrategyKey] {
			return fmt.Errorf("%w：策略重复或为空", ErrSimBindingInvalid)
		}
		seen[b.StrategyKey] = true
		if !ValidSimBindingMode(b.Mode) {
			return fmt.Errorf("%w：方式须为只记录、提案审批或自动模拟", ErrSimBindingInvalid)
		}
		if !(b.AllocPct >= 0.01 && b.AllocPct <= 1) {
			return fmt.Errorf("%w：资金上限须在 1%%–100%% 之间", ErrSimBindingInvalid)
		}
		total += b.AllocPct
	}
	if total > 1+1e-9 {
		return fmt.Errorf("%w：资金上限合计 %.0f%%，超过 100%%，请先调低其他策略的上限", ErrSimBindingInvalid, total*100)
	}
	return nil
}

// ReplaceSimBindings 用 list 整体替换账户的绑定。被解绑、改了方式或资金上限的策略，它待确认的提案一并作废
// （“策略或账户设置变了就作废提案”）。返回替换后的绑定。
func (s *Store) ReplaceSimBindings(ctx context.Context, accountID int64, list []SimBinding, now time.Time) ([]SimBinding, error) {
	return s.ReplaceSimBindingsIfCurrent(ctx, accountID, list, now, nil)
}

// ReplaceSimBindingsIfCurrent 在同一事务内先核对打开页面时的绑定，避免误删后来新增的绑定及其提案。
// nil 兼容旧调用方，非 nil 的空切片表示打开时确实没有绑定。
func (s *Store) ReplaceSimBindingsIfCurrent(ctx context.Context, accountID int64, list []SimBinding, now time.Time, expected []SimBinding) ([]SimBinding, error) {
	if err := CheckSimBindings(list); err != nil {
		return nil, err
	}
	unlock := s.LockSimOrders()
	defer unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var account int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM sim_account WHERE id=?`, accountID).Scan(&account); err != nil {
		return nil, err
	}
	old := map[string]SimBinding{}
	rows, err := tx.QueryContext(ctx, `SELECT `+simBindingColumns+` FROM sim_binding WHERE account_id=?`, accountID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		b, err := scanSimBinding(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		old[b.StrategyKey] = b
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if expected != nil {
		snapshot := make(map[string]SimBinding, len(expected))
		for _, b := range expected {
			snapshot[b.StrategyKey] = b
		}
		if len(snapshot) != len(expected) || !maps.Equal(old, snapshot) {
			return nil, fmt.Errorf("%w：跟踪设置已变化，请刷新后重新确认", ErrSimBindingInvalid)
		}
	}
	keep := map[string]bool{}
	for _, b := range list {
		keep[b.StrategyKey] = true
		prev, existed := old[b.StrategyKey]
		if existed && prev.Mode == b.Mode && math.Abs(prev.AllocPct-b.AllocPct) < 1e-9 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO sim_binding(account_id,strategy_key,alloc_pct,mode,created_at,updated_at) VALUES(?,?,?,?,?,?)
			ON CONFLICT(account_id,strategy_key) DO UPDATE SET alloc_pct=excluded.alloc_pct, mode=excluded.mode, updated_at=excluded.updated_at,
				migrated=CASE WHEN abs(sim_binding.alloc_pct-excluded.alloc_pct)<1e-9 THEN sim_binding.migrated ELSE 0 END`,
			accountID, b.StrategyKey, b.AllocPct, b.Mode, ts(now), ts(now)); err != nil {
			return nil, err
		}
		if existed {
			if err := supersedePending(ctx, tx, accountID, b.StrategyKey, "策略的跟踪方式或资金上限已变化", now); err != nil {
				return nil, err
			}
		}
	}
	for key := range old {
		if keep[key] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sim_binding WHERE account_id=? AND strategy_key=?`, accountID, key); err != nil {
			return nil, err
		}
		if err := supersedePending(ctx, tx, accountID, key, "已停止跟踪这条策略", now); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.SimBindings(ctx, accountID)
}

func supersedePending(ctx context.Context, tx *sql.Tx, accountID int64, key, reason string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `UPDATE sim_proposal SET status='superseded',reason=?,resolved_at=? WHERE account_id=? AND strategy_key=? AND status='pending'`,
		reason, ts(now), accountID, key)
	return err
}

func (s *Store) RejectAutoSimProposal(ctx context.Context, proposal SimProposal, reason string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var resolved int64
	err = tx.QueryRowContext(ctx, `UPDATE sim_proposal SET status='rejected',reason=?,resolved_at=?
		WHERE id=? AND account_id=? AND mode='auto_sim' AND status='pending' RETURNING id`,
		reason, ts(now), proposal.ID, proposal.AccountID).Scan(&resolved)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrSimProposalChanged
	}
	if err != nil {
		return err
	}
	detail, err := json.Marshal(map[string]any{"strategyId": proposal.StrategyID, "strategyKey": proposal.StrategyKey, "signalDate": proposal.SignalDate, "proposalId": proposal.ID, "reason": reason})
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, insertAudit, ts(now), "strategy", "sim.follow.reject", strconv.FormatInt(proposal.AccountID, 10), string(detail)); err != nil {
		return err
	}
	return tx.Commit()
}

type SimProposal struct {
	ID          int64           `json:"id"`
	AccountID   int64           `json:"accountId"`
	StrategyID  int64           `json:"strategyId"`
	StrategyKey string          `json:"strategyKey"`
	SignalDate  string          `json:"signalDate"`
	Plan        json.RawMessage `json:"plan"`
	Mode        string          `json:"mode"`
	Status      string          `json:"status"`
	Reason      string          `json:"reason,omitempty"`
	CreatedAt   string          `json:"createdAt"`
	ResolvedAt  string          `json:"resolvedAt,omitempty"`
	SpecVersion string          `json:"specVersion,omitempty"`
	CheckStatus string          `json:"checkStatus,omitempty"`
}

const simProposalColumns = `id,account_id,strategy_id,strategy_key,signal_date,plan_json,mode,status,reason,created_at,resolved_at,spec_version,check_status`

func scanSimProposal(row scanner) (SimProposal, error) {
	var p SimProposal
	var plan string
	err := row.Scan(&p.ID, &p.AccountID, &p.StrategyID, &p.StrategyKey, &p.SignalDate, &plan, &p.Mode, &p.Status, &p.Reason, &p.CreatedAt, &p.ResolvedAt,
		&p.SpecVersion, &p.CheckStatus)
	p.Plan = json.RawMessage(plan)
	return p, err
}

// SetSimFollow 是旧接口 PUT /follow 的兼容层（单策略跟随）：只动 cs:<id> 绑定。mode=off 去掉账户的 cs: 绑定，
// 别的绑定保留；开启时用一条 cs:<id> 绑定（资金上限 100%）替换原来的 cs: 绑定——账户里还跟踪着别的策略时拒绝，
// 提示改用“策略跟踪”（新接口 PUT /bindings），免得旧接口把多策略跟踪整个清掉。
func (s *Store) SetSimFollow(ctx context.Context, accountID, strategyID int64, mode string, now time.Time) error {
	current, err := s.SimBindings(ctx, accountID)
	if err != nil {
		return err
	}
	var others []SimBinding
	for _, b := range current {
		if !strings.HasPrefix(b.StrategyKey, "cs:") {
			others = append(others, b)
		}
	}
	list := slices.Clone(others)
	if mode != SimFollowOff {
		if len(others) > 0 {
			return fmt.Errorf("%w：这个账户还跟踪着别的策略，请在持仓页“策略跟踪”里设置", ErrSimBindingInvalid)
		}
		var id int64
		if err := s.db.QueryRowContext(ctx, `SELECT id FROM custom_strategy WHERE id=?`, strategyID).Scan(&id); err != nil {
			return err
		}
		list = append(list, SimBinding{StrategyKey: "cs:" + strconv.FormatInt(strategyID, 10), AllocPct: 1, Mode: mode})
	}
	_, err = s.ReplaceSimBindings(ctx, accountID, list, now)
	return err
}

func (s *Store) SimProposals(ctx context.Context, accountID int64) ([]SimProposal, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+simProposalColumns+` FROM sim_proposal WHERE account_id=? ORDER BY signal_date DESC,id DESC LIMIT 50`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SimProposal{}
	for rows.Next() {
		p, err := scanSimProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PendingSimProposals 返回全部账户里等人审批的提案（提案审批方式、还没处理的），最新的在前。
// 与持仓页“今日待办”同一口径：web/src/pages/portfolio/portfolioModel.ts 的 todayTodo，改一处要一起改。
func (s *Store) PendingSimProposals(ctx context.Context) ([]SimProposal, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+simProposalColumns+` FROM sim_proposal WHERE mode='proposal' AND status='pending' ORDER BY signal_date DESC,id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SimProposal
	for rows.Next() {
		p, err := scanSimProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) SimProposal(ctx context.Context, accountID, id int64) (SimProposal, error) {
	return scanSimProposal(s.db.QueryRowContext(ctx, `SELECT `+simProposalColumns+` FROM sim_proposal WHERE account_id=? AND id=?`, accountID, id))
}

// LatestSimProposal 返回账户某条策略最近一个信号日的提案；没有时返回 sql.ErrNoRows。
func (s *Store) LatestSimProposal(ctx context.Context, accountID int64, strategyKey string) (SimProposal, error) {
	return scanSimProposal(s.db.QueryRowContext(ctx, `SELECT `+simProposalColumns+` FROM sim_proposal WHERE account_id=? AND strategy_key=?
		ORDER BY signal_date DESC, id DESC LIMIT 1`, accountID, strategyKey))
}

// DailySimProposal 返回账户某条策略某个信号日的提案；没有时返回 sql.ErrNoRows。
func (s *Store) DailySimProposal(ctx context.Context, accountID int64, strategyKey, day string) (SimProposal, error) {
	return scanSimProposal(s.db.QueryRowContext(ctx, `SELECT `+simProposalColumns+` FROM sim_proposal WHERE account_id=? AND strategy_key=? AND signal_date=?`, accountID, strategyKey, day))
}

// SaveSimProposal 为一条绑定保存当天的提案：绑定必须仍在、方式一致，否则不写（返回 sql.ErrNoRows）；同一账户同一策略同一天只有一份。
// strategy_id 对 cs:<id> 记策略 id（兼容旧行），其他 key 记 −绑定 id（旧唯一约束 account_id+strategy_id+signal_date 仍然成立）。
// 同一条策略更早的待确认提案作废。
// bindingModeMatches：提案的方式与绑定一致；自动模拟的绑定在策略不满足条件时当天改出“提案审批”，也算一致（两个占位符都是提案方式）。
const bindingModeMatches = `(b.mode=? OR (b.mode='auto_sim' AND ?='proposal'))`

func (s *Store) SaveSimProposal(ctx context.Context, p SimProposal, now time.Time) (SimProposal, error) {
	if p.StrategyKey == "" && p.StrategyID > 0 {
		p.StrategyKey = "cs:" + strconv.FormatInt(p.StrategyID, 10) // 旧调用方只给策略 id
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SimProposal{}, err
	}
	defer tx.Rollback()
	saved, err := scanSimProposal(tx.QueryRowContext(ctx, `INSERT INTO sim_proposal(account_id,strategy_id,strategy_key,signal_date,plan_json,mode,status,reason,created_at,resolved_at,spec_version,check_status)
		SELECT b.account_id, CASE WHEN b.strategy_key LIKE 'cs:%' THEN CAST(substr(b.strategy_key,4) AS INTEGER) ELSE -b.id END, b.strategy_key,
			?,?,?, ?,?,?, CASE WHEN ?='pending' THEN '' ELSE ? END, ?, ?
		FROM sim_binding b WHERE b.account_id=? AND b.strategy_key=? AND `+bindingModeMatches+` ON CONFLICT DO NOTHING RETURNING `+simProposalColumns,
		p.SignalDate, string(p.Plan), p.Mode, p.Status, p.Reason, ts(now), p.Status, ts(now), p.SpecVersion, p.CheckStatus, p.AccountID, p.StrategyKey, p.Mode, p.Mode))
	if err != nil {
		return SimProposal{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sim_proposal SET status='superseded',reason='已生成更新的收盘计划',resolved_at=?
		WHERE account_id=? AND strategy_key=? AND status='pending' AND signal_date<?`, ts(now), p.AccountID, p.StrategyKey, p.SignalDate); err != nil {
		return SimProposal{}, err
	}
	return saved, tx.Commit()
}

// ReplaceSimProposal 用重新评估的结果换掉当天还没处理的提案（待确认或无需调仓）。换一个新 id：
// 页面上还开着旧清单时，按旧 id 批准会落空，不会把没看过的新清单批掉。已处理的返回 ErrSimProposalChanged。
func (s *Store) ReplaceSimProposal(ctx context.Context, id int64, p SimProposal, now time.Time) (SimProposal, error) {
	resolved := ""
	if p.Status != "pending" {
		resolved = ts(now)
	}
	saved, err := scanSimProposal(s.db.QueryRowContext(ctx, `UPDATE sim_proposal SET id=(SELECT MAX(id)+1 FROM sim_proposal),
		plan_json=?,mode=?,status=?,reason=?,created_at=?,resolved_at=?,spec_version=?,check_status=?
		WHERE id=? AND account_id=? AND status IN ('pending','no_orders') RETURNING `+simProposalColumns,
		string(p.Plan), p.Mode, p.Status, p.Reason, ts(now), resolved, p.SpecVersion, p.CheckStatus, id, p.AccountID))
	if errors.Is(err, sql.ErrNoRows) {
		return SimProposal{}, ErrSimProposalChanged
	}
	return saved, err
}

// DemoteAutoSimProposal 把一份待提交的自动模拟提案改成待你确认的提案审批（策略当天不再满足自动模拟的条件时）。
func (s *Store) DemoteAutoSimProposal(ctx context.Context, accountID, id int64, reason string, now time.Time) error {
	res, err := s.db.ExecContext(ctx, `UPDATE sim_proposal SET mode='proposal', reason=? WHERE id=? AND account_id=? AND mode='auto_sim' AND status='pending'`,
		reason, id, accountID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrSimProposalChanged
	}
	return nil
}

func (s *Store) ResolveSimProposal(ctx context.Context, accountID, id int64, status, reason string, now time.Time) error {
	res, err := s.db.ExecContext(ctx, `UPDATE sim_proposal SET status=?,reason=?,resolved_at=? WHERE id=? AND account_id=? AND status='pending'`,
		status, reason, ts(now), id, accountID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrSimProposalChanged
	}
	return err
}

// SubmitSimProposal 在一个事务里把提案标为已提交并写入委托。条件（保留“策略或账户设置变了就作废”的语义）：
// 提案仍待确认、这条策略仍绑在账户上且方式没变、策略版本没变（specVersion 与出提案时一致；旧提案没有记版本时由调用方比对委托清单）。
func (s *Store) SubmitSimProposal(ctx context.Context, accountID, id int64, specVersion string, orders []sim.Order, now time.Time) ([]int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var resolved int64
	err = tx.QueryRowContext(ctx, `UPDATE sim_proposal SET status='submitted',resolved_at=? WHERE id=? AND account_id=? AND status='pending'
		AND EXISTS (SELECT 1 FROM sim_binding b WHERE b.account_id=sim_proposal.account_id AND b.strategy_key=sim_proposal.strategy_key
			AND (b.mode=sim_proposal.mode OR (b.mode='auto_sim' AND sim_proposal.mode='proposal')))
		AND (sim_proposal.spec_version='' OR sim_proposal.spec_version=?)
		RETURNING id`, ts(now), id, accountID, specVersion).Scan(&resolved)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrSimProposalChanged
	}
	if err != nil {
		return nil, err
	}
	ids, err := insertSimOrders(ctx, tx, accountID, orders, now)
	if err != nil {
		return nil, err
	}
	return ids, tx.Commit()
}
