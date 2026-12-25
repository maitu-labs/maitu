package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const pluginStoreSchema = `
CREATE TABLE IF NOT EXISTS plugin_source (
  id          TEXT PRIMARY KEY,
  name        TEXT NOT NULL,
  url         TEXT NOT NULL,
  builtin     INT NOT NULL DEFAULT 0,
  cached_json TEXT NOT NULL DEFAULT '',
  updated_at  TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS installed_plugin (
  id           TEXT PRIMARY KEY,
  source_id    TEXT NOT NULL,
  version      TEXT NOT NULL,
  install_dir  TEXT NOT NULL,
  runtime      TEXT NOT NULL,
  command_json TEXT NOT NULL,
  enabled      INT NOT NULL DEFAULT 1,
  config_json  TEXT NOT NULL DEFAULT '{}',
  installed_at TEXT NOT NULL,
  updated_at   TEXT NOT NULL
);
`

// P3：插件源固定公钥与防回放 serial、安装记录的上一个版本。只加列、不删列，幂等。
var pluginStoreColumns = []struct{ table, name, ddl string }{
	{"plugin_source", "pubkey", "TEXT NOT NULL DEFAULT ''"},              // 固定的 minisign 公钥（官方源用内置公钥，此列为空）
	{"plugin_source", "serial", "INTEGER NOT NULL DEFAULT 0"},            // 见过的最大索引 serial，拒绝更旧的索引
	{"plugin_source", "signed", "INTEGER NOT NULL DEFAULT 0"},            // 当前缓存的索引是否经过验签
	{"installed_plugin", "previous_version", "TEXT NOT NULL DEFAULT ''"}, // 上一个版本号（回滚目标）
	{"installed_plugin", "previous_dir", "TEXT NOT NULL DEFAULT ''"},     // 上一个版本的安装目录
}

func (s *Store) migratePlugins() error {
	if _, err := s.db.Exec(pluginStoreSchema); err != nil {
		return err
	}
	for _, col := range pluginStoreColumns {
		has, err := s.pluginTableHasColumn(col.table, col.name)
		if err != nil {
			return err
		}
		if !has {
			if _, err := s.db.Exec(`ALTER TABLE ` + col.table + ` ADD COLUMN ` + col.name + ` ` + col.ddl); err != nil {
				return fmt.Errorf("%s 加列 %s: %w", col.table, col.name, err)
			}
		}
	}
	return nil
}

func (s *Store) pluginTableHasColumn(table, name string) (bool, error) {
	rows, err := s.db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err != nil {
			return false, err
		}
		if col == name {
			return true, nil
		}
	}
	return false, rows.Err()
}

// PluginSourceRecord 是已登记的一个插件市场源（官方源或第三方 Git / HTTPS 源）。
type PluginSourceRecord struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	Builtin    bool   `json:"builtin"`
	CachedJSON string `json:"-"`
	UpdatedAt  string `json:"updatedAt"`
	// PubKey 是添加第三方源时固定的 minisign 公钥（base64 行，不是机密）；一旦固定，保存时空值不会冲掉它。
	PubKey string `json:"pubkey,omitempty"`
	// Serial 是该源见过的最大索引 serial（只增不减）。
	Serial int64 `json:"serial"`
	// Signed 表示当前缓存的索引经过验签。
	Signed bool `json:"signed"`
	// KeyID 由插件管理器按公钥计算后填写，只用于展示，不入库。
	KeyID string `json:"keyId,omitempty"`
}

func (s *Store) ListPluginSources(ctx context.Context) ([]PluginSourceRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, url, builtin, cached_json, updated_at, pubkey, serial, signed FROM plugin_source ORDER BY builtin DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PluginSourceRecord{}
	for rows.Next() {
		var r PluginSourceRecord
		var b, signed int
		if err := rows.Scan(&r.ID, &r.Name, &r.URL, &b, &r.CachedJSON, &r.UpdatedAt, &r.PubKey, &r.Serial, &signed); err != nil {
			return nil, err
		}
		r.Builtin = b != 0
		r.Signed = signed != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// SavePluginSource 新增或更新插件源。空的 cached_json / updated_at / pubkey 不覆盖已有值；
// serial 只增不减；signed 只随新的 cached_json 一起更新。
func (s *Store) SavePluginSource(ctx context.Context, r PluginSourceRecord) error {
	b, signed := 0, 0
	if r.Builtin {
		b = 1
	}
	if r.Signed {
		signed = 1
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO plugin_source(id, name, url, builtin, cached_json, updated_at, pubkey, serial, signed) VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, url=excluded.url, builtin=excluded.builtin,
		signed=CASE WHEN excluded.cached_json<>'' THEN excluded.signed ELSE plugin_source.signed END,
		cached_json=CASE WHEN excluded.cached_json<>'' THEN excluded.cached_json ELSE plugin_source.cached_json END,
		updated_at=CASE WHEN excluded.updated_at<>'' THEN excluded.updated_at ELSE plugin_source.updated_at END,
		pubkey=CASE WHEN excluded.pubkey<>'' THEN excluded.pubkey ELSE plugin_source.pubkey END,
		serial=CASE WHEN excluded.serial>plugin_source.serial THEN excluded.serial ELSE plugin_source.serial END`,
		r.ID, r.Name, r.URL, b, r.CachedJSON, r.UpdatedAt, r.PubKey, r.Serial, signed)
	return err
}

// RefreshPluginSource 仅当拉取期间原记录未变更时提交缓存。不能用新增路径复活已删除的源。
func (s *Store) RefreshPluginSource(ctx context.Context, old, next PluginSourceRecord) error {
	res, err := s.db.ExecContext(ctx, `UPDATE plugin_source SET name=?,cached_json=?,updated_at=?,serial=?,signed=?
 WHERE id=? AND name=? AND url=? AND builtin=? AND cached_json=? AND updated_at=? AND pubkey=? AND serial=? AND signed=?`,
		next.Name, next.CachedJSON, next.UpdatedAt, next.Serial, next.Signed,
		old.ID, old.Name, old.URL, old.Builtin, old.CachedJSON, old.UpdatedAt, old.PubKey, old.Serial, old.Signed)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("插件源已删除或变更，本次刷新未保存")
	}
	return nil
}

// ResetPluginSourceCache 清空插件源的缓存索引与签名状态（官方源地址变更时使用；serial 保留）。
func (s *Store) ResetPluginSourceCache(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE plugin_source SET cached_json='', signed=0, updated_at='' WHERE id=?`, id)
	return err
}

func (s *Store) DeletePluginSource(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM plugin_source WHERE id=? AND builtin=0`, id)
	return err
}

// InstalledPluginRecord 是本地已安装的一个独立插件记录。
type InstalledPluginRecord struct {
	ID          string            `json:"id"`
	SourceID    string            `json:"sourceId"`
	Version     string            `json:"version"`
	InstallDir  string            `json:"installDir"`
	Runtime     string            `json:"runtime"`
	Command     []string          `json:"command"`
	Enabled     bool              `json:"enabled"`
	Config      map[string]string `json:"config"`
	InstalledAt string            `json:"installedAt"`
	UpdatedAt   string            `json:"updatedAt"`
	// PreviousVersion / PreviousDir 是上一个版本（回滚目标）；为空表示没有可回滚的版本。
	PreviousVersion string `json:"previousVersion,omitempty"`
	PreviousDir     string `json:"previousDir,omitempty"`
}

const installedPluginCols = `id, source_id, version, install_dir, runtime, command_json, enabled, config_json, installed_at, updated_at, previous_version, previous_dir`

type rowScanner interface{ Scan(dest ...any) error }

func scanInstalledPlugin(sc rowScanner) (InstalledPluginRecord, error) {
	var r InstalledPluginRecord
	var cmdJS, cfgJS string
	var en int
	if err := sc.Scan(&r.ID, &r.SourceID, &r.Version, &r.InstallDir, &r.Runtime, &cmdJS, &en, &cfgJS, &r.InstalledAt, &r.UpdatedAt, &r.PreviousVersion, &r.PreviousDir); err != nil {
		return r, err
	}
	r.Enabled = en != 0
	_ = json.Unmarshal([]byte(cmdJS), &r.Command)
	r.Config = map[string]string{}
	_ = json.Unmarshal([]byte(cfgJS), &r.Config)
	return r, nil
}

func (s *Store) ListInstalledPlugins(ctx context.Context) ([]InstalledPluginRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+installedPluginCols+` FROM installed_plugin ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InstalledPluginRecord{}
	for rows.Next() {
		r, err := scanInstalledPlugin(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetInstalledPlugin(ctx context.Context, id string) (InstalledPluginRecord, bool, error) {
	r, err := scanInstalledPlugin(s.db.QueryRowContext(ctx, `SELECT `+installedPluginCols+` FROM installed_plugin WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	return r, true, nil
}

func (s *Store) SaveInstalledPlugin(ctx context.Context, r InstalledPluginRecord, now time.Time) error {
	cmdB, _ := json.Marshal(r.Command)
	if r.Config == nil {
		r.Config = map[string]string{}
	}
	cfgB, _ := json.Marshal(r.Config)
	en := 0
	if r.Enabled {
		en = 1
	}
	instAt := r.InstalledAt
	if instAt == "" {
		instAt = ts(now)
	}
	updAt := ts(now)
	_, err := s.db.ExecContext(ctx, `INSERT INTO installed_plugin(`+installedPluginCols+`)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET source_id=excluded.source_id, version=excluded.version, install_dir=excluded.install_dir,
		runtime=excluded.runtime, command_json=excluded.command_json, enabled=excluded.enabled, config_json=excluded.config_json, updated_at=excluded.updated_at,
		previous_version=excluded.previous_version, previous_dir=excluded.previous_dir`,
		r.ID, r.SourceID, r.Version, r.InstallDir, r.Runtime, string(cmdB), en, string(cfgB), instAt, updAt, r.PreviousVersion, r.PreviousDir)
	return err
}

func (s *Store) DeleteInstalledPlugin(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM installed_plugin WHERE id=?`, id)
	return err
}

// DefaultUIModules 返回可选模块的默认启用状态（极简开箱，进阶模块按需开启）。
// 这是唯一的默认值来源：前端 web/src/moduleCatalog.ts 的 defaultOn 必须与它逐键一致（有测试核对）。
func DefaultUIModules() map[string]bool {
	return map[string]bool{
		"backtest":    true,  // 策略回测
		"portfolio":   false, // 组合与定投（可选）
		"sim":         false, // 模拟交易（可选）
		"notes":       false, // 研究笔记（可选）
		"crypto":      false, // 加密行情（装插件或手动开启）
		"predict":     false, // Polymarket 预测（装插件或手动开启）
		"tdxUnusual":  true,  // 首页盘中异动卡片
		"tdxTopBoard": true,  // 首页涨跌排行卡片
	}
}

func (s *Store) UIModules(ctx context.Context) (map[string]bool, error) {
	out := DefaultUIModules()
	var saved map[string]bool
	if ok, err := s.LoadJSON(ctx, "ui.modules", &saved); err != nil {
		return out, err
	} else if ok {
		for k, v := range saved {
			out[k] = v
		}
	}
	return out, nil
}

func (s *Store) SaveUIModules(ctx context.Context, mods map[string]bool) error {
	cur, _ := s.UIModules(ctx)
	for k, v := range mods {
		cur[k] = v
	}
	return s.SaveJSON(ctx, "ui.modules", cur)
}
