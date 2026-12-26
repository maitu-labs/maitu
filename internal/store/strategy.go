package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/sim"
)

// v6-W2 策略注册表的存储（docs/strategy.md）。
//
// 物理表不搬家：规则与轮动仍在 custom_strategy，多因子仍在 multifactor_strategy，温度计参数仍在 param_set。
// 这里只加四张表：
//   - strategy_thermo：用户温度计策略的稳定身份 sid → 当前这一版参数（param_set.version）；
//   - strategy_pref：任一策略（含内置）的隐藏状态；
//   - strategy_version：每次保存留一版，只追加；
//   - strategy_stat：策略库卡片上的回测摘要缓存，可随时重算。
//
// spec_version 一律是“规范化后的 spec JSON”的 sha256 前 12 位（温度计是 engine.Params.Version()），
// 不含首页在用参数；用到大盘温度的策略在读取时再拼上首页在用参数的版本（见 registry.SpecVersion）。

const strategyRegistrySchema = `
CREATE TABLE IF NOT EXISTS strategy_thermo (
  sid TEXT PRIMARY KEY, name TEXT NOT NULL, version TEXT NOT NULL,
  created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS strategy_pref (
  key TEXT PRIMARY KEY, hidden INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS strategy_version (
  key TEXT NOT NULL, spec_version TEXT NOT NULL, spec_json TEXT NOT NULL,
  note TEXT NOT NULL DEFAULT '', origin_json TEXT NOT NULL DEFAULT '{}', created_at TEXT NOT NULL,
  PRIMARY KEY(key, spec_version)
);
CREATE TRIGGER IF NOT EXISTS strategy_version_no_update BEFORE UPDATE ON strategy_version
BEGIN SELECT RAISE(ABORT, 'strategy_version is append-only'); END;
CREATE TRIGGER IF NOT EXISTS strategy_version_no_delete BEFORE DELETE ON strategy_version
BEGIN SELECT RAISE(ABORT, 'strategy_version is append-only'); END;
CREATE TABLE IF NOT EXISTS strategy_stat (
  key TEXT NOT NULL, spec_version TEXT NOT NULL, data_to TEXT NOT NULL DEFAULT '',
  backtest_json TEXT NOT NULL DEFAULT 'null', check_json TEXT NOT NULL DEFAULT 'null', computed_at TEXT NOT NULL,
  PRIMARY KEY(key, spec_version)
);
`

// 策略 key 的前缀（4.1 节）。
const (
	StrategyKeyBuiltin = "builtin:"
	StrategyKeyCustom  = "cs:"
	StrategyKeyMF      = "mf:"
	StrategyKeyThermo  = "thermo:"
)

// 策略来源。
const (
	StrategySourceBuiltin = "builtin"
	StrategySourceUser    = "user"
	StrategySourceAI      = "ai"
)

// ErrStrategyHome：删除首页在用的温度计策略。
var ErrStrategyHome = errors.New("这条策略是首页在用的大盘择时策略，请先把别的策略设为首页在用再删除")

func hashHex12(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:6])
}

// CustomSpecVersion 是规则 / 轮动策略的 spec_version：对 spec 重新编码后取哈希，与库里 spec_json 的字节排列无关。
// 注意：库里的 spec_json 不因此改写（sim_follow 按 spec_json 逐字节比对提案）。
func CustomSpecVersion(spec backtest.CustomSpec) string {
	b, _ := json.Marshal(spec)
	return hashHex12(b)
}

// MultiFactorSpecVersion 是多因子方案的 spec_version。
func MultiFactorSpecVersion(spec backtest.MultiFactorSpec) string {
	b, _ := json.Marshal(spec)
	return hashHex12(b)
}

// BuiltinThermoVersions 是内置温度计策略对应的参数版本：等于这些版本的 param_set 行显示为内置，不进“我的”。
func BuiltinThermoVersions() []string {
	return []string{engine.CalibratedParams().Version(), engine.LegacyCalibratedParams().Version()}
}

func isBuiltinThermoVersion(version string) bool {
	for _, v := range BuiltinThermoVersions() {
		if v == version {
			return true
		}
	}
	return false
}

func normalizeOrigin(origin json.RawMessage) string {
	if len(origin) == 0 || string(origin) == "null" {
		return "{}"
	}
	var probe map[string]any
	if json.Unmarshal(origin, &probe) != nil {
		return "{}"
	}
	b, _ := json.Marshal(probe)
	return string(b)
}

func (s *Store) migrateStrategyRegistry() error {
	if _, err := s.db.Exec(strategyRegistrySchema); err != nil {
		return err
	}
	ctx := context.Background()
	if err := s.syncCustomStrategyVersions(ctx); err != nil {
		return err
	}
	return s.syncThermoStrategies(ctx)
}

func (s *Store) migrateMultiFactorRegistry() error {
	for _, col := range []struct{ name, ddl string }{
		{"source", "TEXT NOT NULL DEFAULT 'user'"},
		{"origin_json", "TEXT NOT NULL DEFAULT '{}'"},
	} {
		if err := s.addColumnIfMissing("multifactor_strategy", col.name, col.ddl); err != nil {
			return err
		}
	}
	return s.syncMultiFactorVersions(context.Background())
}

// SyncStrategyRegistry 把旧写入口（/api/custom-strategies、/api/params、/api/multifactor/strategies、工作区恢复）
// 留下的差异补齐：缺 spec_version 的行补上并留一版，新出现的非内置参数集补一个温度计策略身份。可重复执行。
func (s *Store) SyncStrategyRegistry(ctx context.Context) error {
	if err := s.syncCustomStrategyVersions(ctx); err != nil {
		return err
	}
	if err := s.syncMultiFactorVersions(ctx); err != nil {
		return err
	}
	if err := s.syncThermoStrategies(ctx); err != nil {
		return err
	}
	// 旧接口删掉的策略留下的隐藏状态与缓存（多因子方案的 id 删除后可能复用，不能让新方案继承旧的隐藏状态）。
	for _, table := range []string{"strategy_pref", "strategy_stat"} {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM `+table+` WHERE
			(key LIKE 'cs:%' AND substr(key,4) NOT IN (SELECT CAST(id AS TEXT) FROM custom_strategy)) OR
			(key LIKE 'mf:%' AND substr(key,4) NOT IN (SELECT CAST(id AS TEXT) FROM multifactor_strategy)) OR
			(key LIKE 'thermo:%' AND substr(key,8) NOT IN (SELECT sid FROM strategy_thermo))`); err != nil {
			return err
		}
	}
	return nil
}

// registrySyncMarks 记每个 Store 上次对账后源表的指纹（*Store → string）。
var registrySyncMarks sync.Map

// strategySourceFingerprint 是对账涉及的源表的廉价指纹（只读连接池上一条查询）：行数、最大 id、最新更新时间、参数集版本列表。
func (s *Store) strategySourceFingerprint(ctx context.Context) (string, error) {
	var fp string
	err := s.readDB.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) || ':' || COALESCE(MAX(id),0) || ':' || COALESCE(MAX(updated_at),'') || ':' || COALESCE(SUM(spec_version=''),0) FROM custom_strategy) || '|' ||
		(SELECT COUNT(*) || ':' || COALESCE(MAX(id),0) || ':' || COALESCE(MAX(updated_at),'') FROM multifactor_strategy) || '|' ||
		(SELECT COUNT(*) || ':' || COALESCE(group_concat(version, ','),'') FROM (SELECT version FROM param_set ORDER BY version)) || '|' ||
		(SELECT COUNT(*) || ':' || COALESCE(group_concat(sid || '=' || version, ','),'') FROM (SELECT sid, version FROM strategy_thermo ORDER BY sid))`).Scan(&fp)
	return fp, err
}

// SyncStrategyRegistryIfChanged 是读接口用的对账：源表自上次对账后没有变化就跳过，不在 GET 里写库。
// 旧写入口改动了源表（新增、删除、修改策略或参数集）时指纹会变，才执行一次 SyncStrategyRegistry。
func (s *Store) SyncStrategyRegistryIfChanged(ctx context.Context) error {
	before, err := s.strategySourceFingerprint(ctx)
	if err != nil {
		return err
	}
	if last, ok := registrySyncMarks.Load(s); ok && last.(string) == before {
		return nil
	}
	if err := s.SyncStrategyRegistry(ctx); err != nil {
		return err
	}
	after, err := s.strategySourceFingerprint(ctx)
	if err != nil {
		return err
	}
	registrySyncMarks.Store(s, after)
	return nil
}

// ForgetStrategy 删除某条已删除策略的隐藏状态与摘要缓存（版本记录只追加，保留）。
func (s *Store) ForgetStrategy(ctx context.Context, key string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := deleteStrategyCacheTx(ctx, tx, key); err != nil {
		return err
	}
	return tx.Commit()
}

type execQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func appendStrategyVersion(ctx context.Context, q execQuerier, key, version, specJSON, note, origin string, now time.Time) (bool, error) {
	res, err := q.ExecContext(ctx, `INSERT INTO strategy_version(key,spec_version,spec_json,note,origin_json,created_at)
		VALUES(?,?,?,?,?,?) ON CONFLICT(key,spec_version) DO NOTHING`, key, version, specJSON, note, origin, ts(now))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) syncCustomStrategyVersions(ctx context.Context) error {
	type row struct {
		id                             int64
		spec, version, origin, created string
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, spec_json, spec_version, origin_json, created_at FROM custom_strategy`)
	if err != nil {
		return err
	}
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.spec, &r.version, &r.origin, &r.created); err != nil {
			rows.Close()
			return err
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range all {
		var spec backtest.CustomSpec
		if json.Unmarshal([]byte(r.spec), &spec) != nil {
			continue
		}
		version := CustomSpecVersion(spec)
		if version != r.version {
			if _, err := s.db.ExecContext(ctx, `UPDATE custom_strategy SET spec_version=? WHERE id=?`, version, r.id); err != nil {
				return err
			}
		}
		created, _ := time.Parse(time.RFC3339, r.created)
		if created.IsZero() {
			created = time.Now()
		}
		if _, err := appendStrategyVersion(ctx, s.db, StrategyKeyCustom+strconv.FormatInt(r.id, 10), version, r.spec, "", normalizeOrigin(json.RawMessage(r.origin)), created); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) syncMultiFactorVersions(ctx context.Context) error {
	items, err := s.MultiFactorStrategies(ctx)
	if err != nil {
		return err
	}
	metas, err := s.MultiFactorMetas(ctx)
	if err != nil {
		return err
	}
	for _, it := range items {
		b, _ := json.Marshal(it.Spec)
		created, _ := time.Parse(time.RFC3339, it.UpdatedAt)
		if created.IsZero() {
			created = time.Now()
		}
		if _, err := appendStrategyVersion(ctx, s.db, StrategyKeyMF+strconv.FormatInt(it.ID, 10), MultiFactorSpecVersion(it.Spec), string(b), "", normalizeOrigin(metas[it.ID].Origin), created); err != nil {
			return err
		}
	}
	return nil
}

// syncThermoStrategies 给“既不是内置默认值、也不是现有某条温度计策略的当前或历史版本”的参数集补一个稳定身份（sid 取当时的 version），
// 并清掉指向已删除参数集的身份（旧页面“删除方案”删掉的）。
func (s *Store) syncThermoStrategies(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM strategy_thermo WHERE version NOT IN (SELECT version FROM param_set)`); err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT version, COALESCE(name,''), params_json, COALESCE(created_at,'') FROM param_set
		WHERE version NOT IN (SELECT version FROM strategy_thermo)
 AND NOT EXISTS (SELECT 1 FROM meta WHERE key='workspace.param_only.'||param_set.version AND value=param_set.created_at)
		  AND version NOT IN (SELECT v.spec_version FROM strategy_version v JOIN strategy_thermo t ON v.key='thermo:'||t.sid)
		ORDER BY created_at, version`)
	if err != nil {
		return err
	}
	type row struct{ version, name, params, created string }
	var fresh []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.version, &r.name, &r.params, &r.created); err != nil {
			rows.Close()
			return err
		}
		if !isBuiltinThermoVersion(r.version) {
			fresh = append(fresh, r)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range fresh {
		name := strings.TrimSpace(r.name)
		if name == "" {
			name = "我的大盘择时 " + r.version[:min(6, len(r.version))]
		}
		created := r.created
		if created == "" {
			created = ts(time.Now())
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO strategy_thermo(sid,name,version,created_at,updated_at) VALUES(?,?,?,?,?) ON CONFLICT(sid) DO NOTHING`,
			r.version, name, r.version, created, created); err != nil {
			tx.Rollback()
			return err
		}
		at, _ := time.Parse(time.RFC3339, created)
		if at.IsZero() {
			at = time.Now()
		}
		if _, err := appendStrategyVersion(ctx, tx, StrategyKeyThermo+r.version, r.version, r.params, "", "{}", at); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// ---- 规则 / 轮动（custom_strategy 的新列） ----

// CustomStrategyMeta 是 custom_strategy 上 v6 新增的列。ListCustomStrategies 的返回保持不变，新列从这里读。
type CustomStrategyMeta struct {
	Source      string          `json:"source"`
	Origin      json.RawMessage `json:"origin"`
	SpecVersion string          `json:"specVersion"`
	TrackOnly   bool            `json:"trackOnly"` // 预留列，一直是 false；“只记录”看 sim_binding.mode=track（见 custom_strategy.go 迁移处的说明）
}

// CustomStrategyMetas 按 id 返回新列。
func (s *Store) CustomStrategyMetas(ctx context.Context) (map[int64]CustomStrategyMeta, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, source, origin_json, spec_version, track_only FROM custom_strategy`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]CustomStrategyMeta{}
	for rows.Next() {
		var id int64
		var m CustomStrategyMeta
		var origin string
		if err := rows.Scan(&id, &m.Source, &origin, &m.SpecVersion, &m.TrackOnly); err != nil {
			return nil, err
		}
		m.Origin = json.RawMessage(normalizeOrigin(json.RawMessage(origin)))
		out[id] = m
	}
	return out, rows.Err()
}

// CreateCustomStrategy 新建一条带来源的规则 / 轮动策略，同时留第一版。spec 须已通过 ValidateCustomSpec。
func (s *Store) CreateCustomStrategy(ctx context.Context, it CustomStrategyItem, source string, origin json.RawMessage, now time.Time) (int64, error) {
	b, err := json.Marshal(it.Spec)
	if err != nil {
		return 0, err
	}
	if source == "" {
		source = StrategySourceUser
	}
	originJSON := normalizeOrigin(origin)
	version := CustomSpecVersion(it.Spec)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO custom_strategy(name, description, spec_json, created_at, updated_at, source, origin_json, spec_version)
		VALUES(?,?,?,?,?,?,?,?)`, it.Name, it.Description, string(b), ts(now), ts(now), source, originJSON, version)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err := appendStrategyVersion(ctx, tx, StrategyKeyCustom+strconv.FormatInt(id, 10), version, string(b), "", originJSON, now); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// ---- 多因子（multifactor_strategy 的新列） ----

// MultiFactorMeta 是 multifactor_strategy 上 v6 新增的列。
type MultiFactorMeta struct {
	Source string          `json:"source"`
	Origin json.RawMessage `json:"origin"`
}

// MultiFactorMetas 按 id 返回新列。
func (s *Store) MultiFactorMetas(ctx context.Context) (map[int64]MultiFactorMeta, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, source, origin_json FROM multifactor_strategy`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]MultiFactorMeta{}
	for rows.Next() {
		var id int64
		var m MultiFactorMeta
		var origin string
		if err := rows.Scan(&id, &m.Source, &origin); err != nil {
			return nil, err
		}
		m.Origin = json.RawMessage(normalizeOrigin(json.RawMessage(origin)))
		out[id] = m
	}
	return out, rows.Err()
}

// SetMultiFactorOrigin 写入多因子方案的来源（新建 / 复制后调用），并留一版。
func (s *Store) SetMultiFactorOrigin(ctx context.Context, item MultiFactorStrategy, source string, origin json.RawMessage, note string, now time.Time) error {
	s.strategyEditMu.Lock()
	defer s.strategyEditMu.Unlock()
	if source == "" {
		source = StrategySourceUser
	}
	originJSON := normalizeOrigin(origin)
	if _, err := s.db.ExecContext(ctx, `UPDATE multifactor_strategy SET source=?, origin_json=? WHERE id=?`, source, originJSON, item.ID); err != nil {
		return err
	}
	_, err := s.AppendMultiFactorVersion(ctx, item, note, now)
	return err
}

// AppendMultiFactorVersion 给多因子方案的当前 spec 留一版（已有同版本时什么也不做）。
func (s *Store) AppendMultiFactorVersion(ctx context.Context, item MultiFactorStrategy, note string, now time.Time) (bool, error) {
	b, err := json.Marshal(item.Spec)
	if err != nil {
		return false, err
	}
	var origin string
	if err := s.db.QueryRowContext(ctx, `SELECT origin_json FROM multifactor_strategy WHERE id=?`, item.ID).Scan(&origin); err != nil {
		return false, err
	}
	return appendStrategyVersion(ctx, s.db, StrategyKeyMF+strconv.FormatInt(item.ID, 10), MultiFactorSpecVersion(item.Spec), string(b), note, normalizeOrigin(json.RawMessage(origin)), now)
}

// ---- 温度计（strategy_thermo） ----

// ThermoStrategy 是用户的一条温度计策略：稳定的 sid 指向当前这一版参数。
type ThermoStrategy struct {
	SID       string        `json:"sid"`
	Name      string        `json:"name"`
	Version   string        `json:"version"`
	Params    engine.Params `json:"params"`
	CreatedAt string        `json:"createdAt"`
	UpdatedAt string        `json:"updatedAt"`
}

// ThermoStrategies 返回全部用户温度计策略（新的在前）。
func (s *Store) ThermoStrategies(ctx context.Context) ([]ThermoStrategy, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.sid, t.name, t.version, p.params_json, t.created_at, t.updated_at
		FROM strategy_thermo t JOIN param_set p ON p.version=t.version ORDER BY t.updated_at DESC, t.sid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ThermoStrategy{}
	for rows.Next() {
		var t ThermoStrategy
		var js string
		if err := rows.Scan(&t.SID, &t.Name, &t.Version, &js, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		t.Params = engine.DefaultParams()
		if err := json.Unmarshal([]byte(js), &t.Params); err != nil {
			continue
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func newStrategySID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func upsertParamSetTx(ctx context.Context, tx *sql.Tx, name string, p engine.Params, now time.Time) (string, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO param_set(version,name,params_json,is_active,created_at) VALUES(?,?,?,0,?) ON CONFLICT(version) DO NOTHING`,
		p.Version(), name, string(b), ts(now))
	return string(b), err
}

// CreateThermoStrategy 新建一条用户温度计策略：参数存进 param_set（按哈希去重，不设为生效），并分配稳定的 sid。
func (s *Store) CreateThermoStrategy(ctx context.Context, name string, p engine.Params, origin json.RawMessage, now time.Time) (string, error) {
	defer s.bumpData()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	js, err := upsertParamSetTx(ctx, tx, name, p, now)
	if err != nil {
		return "", err
	}
	sid := newStrategySID()
	if _, err := tx.ExecContext(ctx, `INSERT INTO strategy_thermo(sid,name,version,created_at,updated_at) VALUES(?,?,?,?,?)`, sid, name, p.Version(), ts(now), ts(now)); err != nil {
		return "", err
	}
	if _, err := appendStrategyVersion(ctx, tx, StrategyKeyThermo+sid, p.Version(), js, "", normalizeOrigin(origin), now); err != nil {
		return "", err
	}
	return sid, tx.Commit()
}

// UpdateThermoStrategy 改名或换一版参数：新参数另存一行 param_set，sid 的指针移过去并留一版；首页在用的仍是旧版本，不自动切换。
func (s *Store) UpdateThermoStrategy(ctx context.Context, sid string, name *string, p *engine.Params, note string, now time.Time) (bool, error) {
	s.strategyEditMu.Lock()
	defer s.strategyEditMu.Unlock()
	defer s.bumpData()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var current, curName string
	if err := tx.QueryRowContext(ctx, `SELECT version, name FROM strategy_thermo WHERE sid=?`, sid).Scan(&current, &curName); err != nil {
		return false, err
	}
	if name != nil {
		curName = *name
	}
	changed := false
	if p != nil && p.Version() != current {
		js, err := upsertParamSetTx(ctx, tx, curName, *p, now)
		if err != nil {
			return false, err
		}
		current, changed = p.Version(), true
		if _, err := appendStrategyVersion(ctx, tx, StrategyKeyThermo+sid, current, js, note, "{}", now); err != nil {
			return false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE strategy_thermo SET name=?, version=?, updated_at=? WHERE sid=?`, curName, current, ts(now), sid); err != nil {
		return false, err
	}
	return changed, tx.Commit()
}

// DeleteThermoStrategy 删除温度计策略的身份；当前这一版参数不是生效方案、也没有别的策略指向时一并删除参数集。
// 历史版本留在 strategy_version（只追加），旧参数集行保留。
func (s *Store) DeleteThermoStrategy(ctx context.Context, sid string) error {
	s.strategyEditMu.Lock()
	defer s.strategyEditMu.Unlock()
	defer s.bumpData()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version string
	if err := tx.QueryRowContext(ctx, `SELECT version FROM strategy_thermo WHERE sid=?`, sid).Scan(&version); err != nil {
		return err
	}
	var active int
	_ = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(is_active),0) FROM param_set WHERE version=?`, version).Scan(&active)
	if active == 1 {
		return ErrStrategyHome
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM strategy_thermo WHERE sid=?`, sid); err != nil {
		return err
	}
	// 这条策略各版本的参数集一并删除（生效中的、或被别的温度计策略用到的除外），否则下次对账会把旧版本认成新策略。
	if _, err := tx.ExecContext(ctx, `DELETE FROM param_set WHERE is_active=0
		AND version IN (SELECT spec_version FROM strategy_version WHERE key=?)
		AND version NOT IN (SELECT version FROM strategy_thermo)
		AND version NOT IN (SELECT v.spec_version FROM strategy_version v JOIN strategy_thermo t ON v.key='thermo:'||t.sid)`, StrategyKeyThermo+sid); err != nil {
		return err
	}
	if err := deleteStrategyCacheTx(ctx, tx, StrategyKeyThermo+sid); err != nil {
		return err
	}
	return tx.Commit()
}

func deleteStrategyCacheTx(ctx context.Context, tx *sql.Tx, key string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM strategy_pref WHERE key=?`, key); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM strategy_stat WHERE key=?`, key)
	return err
}

// ---- 隐藏 ----

// SetStrategyHidden 记住用户对某条策略（含内置）的隐藏状态。
func (s *Store) SetStrategyHidden(ctx context.Context, key string, hidden bool, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO strategy_pref(key,hidden,updated_at) VALUES(?,?,?)
		ON CONFLICT(key) DO UPDATE SET hidden=excluded.hidden, updated_at=excluded.updated_at`, key, hidden, ts(now))
	return err
}

// HiddenStrategies 返回已隐藏的策略 key。
func (s *Store) HiddenStrategies(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key FROM strategy_pref WHERE hidden=1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		out[key] = true
	}
	return out, rows.Err()
}

// ---- 版本 ----

// StrategyVersion 是一次保存留下的一版。
type StrategyVersion struct {
	Key         string          `json:"key"`
	SpecVersion string          `json:"specVersion"`
	Spec        json.RawMessage `json:"spec"`
	Note        string          `json:"note"`
	Origin      json.RawMessage `json:"origin"`
	CreatedAt   string          `json:"createdAt"`
}

// AppendStrategyVersion 追加一版（同 key 同版本已存在时返回 false，不改旧行）。
func (s *Store) AppendStrategyVersion(ctx context.Context, key, specVersion string, spec json.RawMessage, note string, origin json.RawMessage, now time.Time) (bool, error) {
	return appendStrategyVersion(ctx, s.db, key, specVersion, string(spec), note, normalizeOrigin(origin), now)
}

// StrategyVersions 返回某条策略的全部版本（旧的在前）。since 非空时只取该时间及以后（多因子方案的 id 删除后可能复用）。
func (s *Store) StrategyVersions(ctx context.Context, key, since string) ([]StrategyVersion, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, spec_version, spec_json, note, origin_json, created_at FROM strategy_version
		WHERE key=? AND created_at>=? ORDER BY created_at, rowid`, key, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StrategyVersion{}
	for rows.Next() {
		var v StrategyVersion
		var spec, origin string
		if err := rows.Scan(&v.Key, &v.SpecVersion, &spec, &v.Note, &origin, &v.CreatedAt); err != nil {
			return nil, err
		}
		v.Spec, v.Origin = json.RawMessage(spec), json.RawMessage(normalizeOrigin(json.RawMessage(origin)))
		out = append(out, v)
	}
	return out, rows.Err()
}

// ---- 卡片摘要缓存 ----

// StrategyStat 是一条策略某个版本的回测摘要与体检结果缓存。
type StrategyStat struct {
	Stale       bool            `json:"-"` // 多因子同一方案的上次摘要，只供标日期展示
	Refresh     bool            `json:"-"` // 日常补数先保留旧结论，后台更新
	CheckStale  bool            `json:"-"` // 上次体检可能比摘要更早
	Outdated    bool            `json:"-"`
	Key         string          `json:"key"`
	SpecVersion string          `json:"specVersion"`
	DataTo      string          `json:"dataTo"`
	Backtest    json.RawMessage `json:"backtest"`
	Check       json.RawMessage `json:"check"`
	ComputedAt  string          `json:"computedAt"`

	SelectionVersion string `json:"-"` // 当前行业和 ST 名单，提交前与计算目标时比对
}

// 只给缓存键加计算版本，保持策略、跟踪与历史版本的标识不变。
// 旧版摘要和体检失效，自动跟踪的策略启动时重算，其余在访问策略库时重算。
const strategyStatPrefix = "v3:"

// 多因子单独隔离价格指数时代的摘要和体检，不改变策略版本或其他引擎的缓存。
func statPrefixFor(key string) string {
	if strings.HasPrefix(key, StrategyKeyMF) {
		return strategyStatPrefix + "tr:"
	}
	return strategyStatPrefix
}

// StrategyStats 返回某些 key 的全部缓存行（按 key 分组，新的在前）。
func (s *Store) StrategyStats(ctx context.Context, keys []string) (map[string][]StrategyStat, error) {
	out := map[string][]StrategyStat{}
	err := s.readStrategyStats(ctx, keys, func(st StrategyStat) {
		if !st.Outdated {
			out[st.Key] = append(out[st.Key], st)
		}
	})
	return out, err
}

// CurrentStrategyStats 只取指定参数版本。旧口径仅用于提示重算，不返回其成绩或体检结论。
func (s *Store) CurrentStrategyStats(ctx context.Context, versions map[string]string) (map[string]StrategyStat, error) {
	keys := make([]string, 0, len(versions))
	for k := range versions {
		keys = append(keys, k)
	}
	current := make(map[string]StrategyStat, len(keys))
	err := s.readStrategyStats(ctx, keys, func(st StrategyStat) {
		if versions[st.Key] != st.SpecVersion {
			// 内置模板升级会同时改变参数版本。只保留“算过旧版”的标记，
			// 不带出旧成绩，也不覆盖已找到的当前版本。
			if _, ok := current[st.Key]; !ok && strings.HasPrefix(st.Key, StrategyKeyBuiltin) {
				current[st.Key] = StrategyStat{Key: st.Key, Outdated: true}
			}
			return
		}
		if _, ok := current[st.Key]; !st.Outdated || !ok {
			current[st.Key] = st
		}
	})
	return current, err
}

func (s *Store) readStrategyStats(ctx context.Context, keys []string, visit func(StrategyStat)) error {
	if len(keys) == 0 {
		return nil
	}
	versions, err := s.MultiFactorCheckVersions(ctx, keys...)
	if err != nil && !errors.Is(err, ErrMarketChanging) {
		return err
	}
	args := make([]any, len(keys))
	for i, k := range keys {
		args[i] = k
	}
	rows, err := s.db.QueryContext(ctx, `SELECT key, spec_version, data_to, backtest_json, check_json, computed_at FROM strategy_stat
		WHERE key IN (?`+strings.Repeat(",?", len(keys)-1)+`) ORDER BY computed_at DESC`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var st StrategyStat
		var bt, ck string
		if err := rows.Scan(&st.Key, &st.SpecVersion, &st.DataTo, &bt, &ck, &st.ComputedAt); err != nil {
			return err
		}
		version, ok := strings.CutPrefix(st.SpecVersion, statPrefixFor(st.Key))
		if !ok {
			// 旧版和多因子价格指数版都需要重算。仅还原参数版本，避免复用旧摘要或体检。
			for _, prefix := range []string{"execution-v2:", "v2:", strategyStatPrefix} {
				if raw, found := strings.CutPrefix(st.SpecVersion, prefix); found {
					version = raw
					break
				}
			}
			visit(StrategyStat{Key: st.Key, SpecVersion: version, Outdated: true})
			continue
		}
		st.SpecVersion = version
		st.Backtest, st.Check = json.RawMessage(bt), json.RawMessage(ck)
		if strings.HasPrefix(st.Key, StrategyKeyMF) {
			dataVersion := versions[st.Key]
			history, _, _ := strings.Cut(dataVersion, "/")
			_, st.SelectionVersion, _ = strings.Cut(history, "~")
			var bt struct {
				DataVersion     string
				Available       bool
				EligiblePeriods *int
			}
			var check struct {
				Status, DataVersion         string
				EligiblePeriods, SampleDays int
			}
			_ = json.Unmarshal(st.Backtest, &bt)
			_ = json.Unmarshal(st.Check, &check)
			if bt.Available && bt.EligiblePeriods == nil {
				st.Backtest = json.RawMessage("null") // 旧摘要只检查了天数，不能判断胜负。
				bt.DataVersion = ""
			}
			st.Stale = history == "" || !strings.HasPrefix(bt.DataVersion, history+"/")
			insufficient := check.Status != backtest.CheckStatusUnsupported && backtest.MultiFactorSampleReason(1, check.EligiblePeriods, -1, check.SampleDays) != ""
			st.CheckStale = ck != "null" && (insufficient || history == "" || !strings.HasPrefix(check.DataVersion, history+"/"))
			st.Refresh = bt.DataVersion != dataVersion
		}
		// 海外补数不会推进 A 股数据日。按指数复核行数，补齐头部或尾段都让
		// 之前的摘要（包括缺数失败）失效，不影响策略版本和模拟盘依赖的体检。
		var summary struct {
			Benchmark string
			IndexRows map[string]int
		}
		if json.Unmarshal(st.Backtest, &summary) == nil {
			if _, ok := ds.LookupStrategyIndex(summary.Benchmark); ok && len(summary.IndexRows) == 0 {
				st.Backtest = json.RawMessage("null") // 旧版可能把缺失尾段算成零收益
			}
			for code, want := range summary.IndexRows {
				if _, ok := counts[code]; !ok {
					n, err := s.IndexRowCount(ctx, code)
					if err != nil {
						return err
					}
					counts[code] = n
				}
				if counts[code] != want {
					st.Backtest = json.RawMessage("null")
					break
				}
			}
		}
		visit(st)
	}
	return rows.Err()
}

func (s *Store) IndexRowCount(ctx context.Context, code string) (int, error) {
	var n int
	err := s.duckRead.QueryRowContext(ctx, `SELECT count(*) FROM index_bar WHERE code=?`, code).Scan(&n)
	return n, err
}

// SaveStrategyBacktestStat 写入回测摘要缓存（保留已有的体检结果，除非数据日期变了）。
func (s *Store) SaveStrategyBacktestStat(ctx context.Context, key, specVersion, dataTo string, backtest json.RawMessage, now time.Time) error {
	s.strategyEditMu.Lock()
	defer s.strategyEditMu.Unlock()
	if len(backtest) == 0 {
		backtest = json.RawMessage("null")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO strategy_stat(key,spec_version,data_to,backtest_json,check_json,computed_at) VALUES(?,?,?,?,'null',?)
		ON CONFLICT(key,spec_version) DO UPDATE SET backtest_json=excluded.backtest_json, computed_at=excluded.computed_at,
		check_json=CASE WHEN strategy_stat.data_to=excluded.data_to THEN strategy_stat.check_json ELSE 'null' END,
		data_to=excluded.data_to`, key, statPrefixFor(key)+specVersion, dataTo, string(backtest), ts(now))
	return err
}

// SaveStrategyCheckStat 写入体检结果缓存（W4a 的体检接口算完后调用）。
func (s *Store) SaveStrategyCheckStat(ctx context.Context, key, specVersion, dataTo string, check json.RawMessage, now time.Time) error {
	s.strategyEditMu.Lock()
	defer s.strategyEditMu.Unlock()
	if len(check) == 0 {
		check = json.RawMessage("null")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO strategy_stat(key,spec_version,data_to,backtest_json,check_json,computed_at) VALUES(?,?,?,'null',?,?)
		ON CONFLICT(key,spec_version) DO UPDATE SET check_json=excluded.check_json, computed_at=excluded.computed_at,
		backtest_json=CASE WHEN strategy_stat.data_to=excluded.data_to THEN strategy_stat.backtest_json ELSE 'null' END,
		data_to=excluded.data_to`, key, statPrefixFor(key)+specVersion, dataTo, string(check), ts(now))
	return err
}

// SaveStrategyStat 同时写入回测摘要与体检结果（卡片摘要任务按同一个数据日期一起算，v6-W4a）：
// 数据日期前进后任务重算，两份结果一起更新，体检不会因为回测摘要刷新而丢失。
func (s *Store) SaveStrategyStat(ctx context.Context, key, specVersion, dataTo string, backtest, check json.RawMessage, now time.Time) error {
	s.strategyEditMu.Lock()
	defer s.strategyEditMu.Unlock()
	if len(backtest) == 0 {
		backtest = json.RawMessage("null")
	}
	if len(check) == 0 {
		check = json.RawMessage("null")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO strategy_stat(key,spec_version,data_to,backtest_json,check_json,computed_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(key,spec_version) DO UPDATE SET backtest_json=excluded.backtest_json, check_json=excluded.check_json,
		data_to=excluded.data_to, computed_at=excluded.computed_at`, key, statPrefixFor(key)+specVersion, dataTo, string(backtest), string(check), ts(now))
	return err
}

// StrategyDataDate 是卡片摘要缓存的数据日期：全市场日线与沪深300 指数日线里较新的一天。日期变了，缓存就失效。
// ClearStrategyStats 清空策略库的回测与体检缓存。缓存只在规格版本或数据日期变化时重算；
// 改了历史数据但最新日期没变（例如清理指数日线里的非交易日行）时要调它，下次打开策略库按新数据重算。
func (s *Store) ClearStrategyStats(ctx context.Context) error {
	s.strategyEditMu.Lock()
	defer s.strategyEditMu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM strategy_stat`)
	return err
}

func (s *Store) StrategyDataDate(ctx context.Context) (string, error) {
	stats, err := s.StockStats(ctx)
	if err != nil {
		return "", err
	}
	out := stats.Last
	var idx sql.NullString
	if err := s.duckRead.QueryRowContext(ctx, `SELECT max(date) FROM index_bar WHERE code='000300'`).Scan(&idx); err != nil {
		return out, err
	}
	if idx.Valid && idx.String > out {
		out = idx.String
	}
	return out, nil
}

// ---- 模拟盘绑定（只读） ----

// StrategyBinding 是策略与模拟盘账户的绑定摘要。v6 之前一个账户只能跟随一条 custom_strategy（sim_account.follow_strategy_id）。
type StrategyBinding struct {
	Key         string  `json:"-"`
	AccountID   int64   `json:"accountId"`
	AccountName string  `json:"accountName"`
	AllocPct    float64 `json:"allocPct"`
	Mode        string  `json:"mode"`
}

// StrategyBindings 按策略 key 返回模拟盘绑定：读旧的跟随列；W1b 的 sim_binding 表存在时一并读取。
func (s *Store) StrategyBindings(ctx context.Context) (map[string][]StrategyBinding, error) {
	out := map[string][]StrategyBinding{}
	seen := map[string]bool{}
	add := func(b StrategyBinding) {
		id := b.Key + "|" + strconv.FormatInt(b.AccountID, 10)
		if !seen[id] {
			seen[id] = true
			out[b.Key] = append(out[b.Key], b)
		}
	}
	var hasBinding int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='sim_binding'`).Scan(&hasBinding)
	if hasBinding > 0 {
		rows, err := s.db.QueryContext(ctx, `SELECT b.strategy_key, b.account_id, a.name, b.alloc_pct, b.mode FROM sim_binding b JOIN sim_account a ON a.id=b.account_id ORDER BY b.account_id`)
		if err == nil {
			for rows.Next() {
				var b StrategyBinding
				if err := rows.Scan(&b.Key, &b.AccountID, &b.AccountName, &b.AllocPct, &b.Mode); err != nil {
					rows.Close()
					return nil, err
				}
				add(b)
			}
			rows.Close()
		}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT follow_strategy_id, id, name, follow_mode FROM sim_account WHERE follow_strategy_id>0 AND follow_mode<>'off' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var sid int64
		b := StrategyBinding{AllocPct: 1}
		if err := rows.Scan(&sid, &b.AccountID, &b.AccountName, &b.Mode); err != nil {
			return nil, err
		}
		b.Key = StrategyKeyCustom + strconv.FormatInt(sid, 10)
		add(b)
	}
	return out, rows.Err()
}

// StrategyInUseError：策略还在模拟盘里管着东西（开着跟随或绑定、有待成交的带标记委托、名下还有持仓），不能删除。
// Message 是给用户看的白话原因（写明账户和证券）。新旧两个删除入口都返回它，web 层转成 409。
type StrategyInUseError struct{ Message string }

func (e *StrategyInUseError) Error() string { return e.Message }

// StrategyHolding 是某条策略在某个模拟账户名下仍有的一只证券（持仓或待成交委托）。
type StrategyHolding struct {
	AccountID   int64   `json:"accountId"`
	AccountName string  `json:"accountName"`
	Kind        string  `json:"kind"`
	Code        string  `json:"code"`
	Qty         float64 `json:"qty"`
}

// StrategyOwnedHoldings 返回策略在各模拟账户名下仍持有的证券，与调仓同一口径（sim.StrategyHoldings：
// 带策略标记的已成交委托回放，按除权乘数折算，手工卖出后按比例压缩）。委托状态取库里最近一次回放的结果。
func (s *Store) StrategyOwnedHoldings(ctx context.Context, key string) ([]StrategyHolding, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT account_id FROM sim_order WHERE strategy_key=? AND status='filled' ORDER BY account_id`, key)
	if err != nil {
		return nil, err
	}
	var accounts []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		accounts = append(accounts, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []StrategyHolding{}
	for _, id := range accounts {
		acc, err := s.SimAccount(ctx, id)
		if err != nil {
			return nil, err
		}
		orders, err := s.SimOrders(ctx, id)
		if err != nil {
			return nil, err
		}
		// StrategyHoldings 只在有成交或除权的交易日上变化，日历取这两类日期即可，结果与完整交易日历相同。
		in := sim.Input{Start: acc.Start, Bars: map[string][]ds.StockBar{}}
		days := map[string]bool{}
		kinds := map[string]string{}
		for _, o := range orders {
			if o.Status == sim.StatusFilled && o.FillDate != "" {
				days[o.FillDate] = true
			}
			kinds[o.Code] = o.Kind
			if _, ok := in.Bars[o.Code]; ok {
				continue
			}
			bars, err := s.StockBars(ctx, o.Code, "")
			if err != nil {
				return nil, err
			}
			in.Bars[o.Code] = bars
			for _, b := range bars {
				if b.Mult > 0 && b.Mult != 1 {
					days[b.Date] = true
				}
			}
		}
		for d := range days {
			in.Calendar = append(in.Calendar, d)
		}
		slices.Sort(in.Calendar)
		owned := sim.StrategyHoldings(in, orders)[key]
		codes := make([]string, 0, len(owned))
		for code, qty := range owned {
			if qty > 1e-6 {
				codes = append(codes, code)
			}
		}
		slices.Sort(codes)
		for _, code := range codes {
			out = append(out, StrategyHolding{AccountID: id, AccountName: acc.Name, Kind: kinds[code], Code: code, Qty: owned[code]})
		}
	}
	return out, nil
}

// strategyPendingOrders 返回带这个策略标记、还没成交的委托（成交后同样会变成没人管的仓位）。
func (s *Store) strategyPendingOrders(ctx context.Context, key string) ([]StrategyHolding, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT o.account_id, a.name, o.kind, o.code, o.qty FROM sim_order o JOIN sim_account a ON a.id=o.account_id
		WHERE o.strategy_key=? AND o.status='pending' ORDER BY o.account_id, o.id`, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StrategyHolding{}
	for rows.Next() {
		var h StrategyHolding
		if err := rows.Scan(&h.AccountID, &h.AccountName, &h.Kind, &h.Code, &h.Qty); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// strategyFollowers 返回正在跟随或绑定这条策略的模拟账户名。customID 为 0 时只看 sim_binding（W1b，表存在时）。
func (s *Store) strategyFollowers(ctx context.Context, key string, customID int64) ([]string, error) {
	var names []string
	add := func(query string, args ...any) error {
		rows, err := s.db.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return err
			}
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		return rows.Err()
	}
	if customID > 0 {
		if err := add(`SELECT name FROM sim_account WHERE follow_strategy_id=? AND follow_mode<>'off' ORDER BY id`, customID); err != nil {
			return nil, err
		}
	}
	var hasBinding int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='sim_binding'`).Scan(&hasBinding)
	if hasBinding > 0 {
		if err := add(`SELECT a.name FROM sim_binding b JOIN sim_account a ON a.id=b.account_id WHERE b.strategy_key=? ORDER BY a.id`, key); err != nil {
			return nil, err
		}
	}
	return names, nil
}

func (s *Store) holdingLabels(ctx context.Context, list []StrategyHolding) (accounts, securities string) {
	secs := make([]Security, len(list))
	var accs, seen []string
	for i, h := range list {
		secs[i] = Security{Kind: h.Kind, Code: h.Code}
		if name := "「" + h.AccountName + "」"; !slices.Contains(accs, name) {
			accs = append(accs, name)
		}
	}
	names, _ := s.SecurityNames(ctx, secs)
	var labels []string
	for _, h := range list {
		label := h.Code
		if name := names[h.Kind+":"+h.Code]; name != "" {
			label = name + " " + h.Code
		}
		if slices.Contains(seen, label) {
			continue
		}
		seen = append(seen, label)
		if len(labels) == 3 {
			labels = append(labels, "等")
			break
		}
		labels = append(labels, label)
	}
	return strings.Join(accs, "、"), strings.Replace(strings.Join(labels, "、"), "、等", " 等", 1)
}

// StrategyInUse 检查策略是否还在模拟盘里管着东西；是则返回 *StrategyInUseError。
// 顺序：开着跟随或绑定 → 有待成交的带标记委托 → 名下还有持仓。
func (s *Store) StrategyInUse(ctx context.Context, key string, customID int64) error {
	followers, err := s.strategyFollowers(ctx, key, customID)
	if err != nil {
		return err
	}
	if len(followers) > 0 {
		return &StrategyInUseError{Message: "模拟盘账户「" + strings.Join(followers, "」、「") + "」正在跟踪这条策略，请先解除跟踪再删除"}
	}
	pending, err := s.strategyPendingOrders(ctx, key)
	if err != nil {
		return err
	}
	if len(pending) > 0 {
		accounts, securities := s.holdingLabels(ctx, pending)
		return &StrategyInUseError{Message: fmt.Sprintf("这条策略在模拟盘%s还有 %d 笔待成交的委托（%s），等成交或撤单后再删", accounts, len(pending), securities)}
	}
	owned, err := s.StrategyOwnedHoldings(ctx, key)
	if err != nil {
		return err
	}
	if len(owned) > 0 {
		accounts, securities := s.holdingLabels(ctx, owned)
		return &StrategyInUseError{Message: fmt.Sprintf("这条策略在模拟盘%s还管着 %d 只持仓（%s），先停止跟踪并卖出这些持仓再删", accounts, len(owned), securities)}
	}
	return nil
}
