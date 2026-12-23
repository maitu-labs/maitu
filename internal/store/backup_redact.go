package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"market-thermometer/internal/config"
)

// BackupMetaRedactedTo 生成剔除密钥的元数据库备份（Web 下载默认使用）：
//   - 删除 app_config 中的 ai_secret 行（AI 密钥）；
//   - 清空 notify_channel（推送渠道的 Webhook / Token）、web_session（会话令牌哈希）、login_device（设备标识哈希）与 api_token（远程 MCP 令牌哈希）；
//   - 去掉主配置 httpProxy 中的用户名与口令；
//   - 置空 *.options、plugins[].config、插件市场安装记录与插件设置中键名像密钥的字段（与 /api/config 掩码同一判断）。
//
// 删除与改写在 secure_delete 下进行并再次 VACUUM，保证原值不残留在空闲页中。
func (s *Store) BackupMetaRedactedTo(ctx context.Context, dstFile string) error {
	if err := s.BackupMetaTo(ctx, dstFile); err != nil {
		return err
	}
	return redactMetaBackup(ctx, dstFile)
}

func redactMetaBackup(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=secure_delete(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, stmt := range []string{
		`DELETE FROM app_config WHERE key='ai_secret'`,
		`DELETE FROM notify_channel`,
		`UPDATE notify_delivery SET status='failed', error='备份里不含推送渠道', message='' WHERE status<>'sent' AND status<>'failed'`,
		`UPDATE notify_delivery SET detail=NULL`,
		`DELETE FROM web_session`,
		`DELETE FROM login_device`,
		`DELETE FROM api_token`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil && !isNoSuchTable(err) {
			return err
		}
	}
	if err := stripBackupMainConfig(ctx, db); err != nil {
		return err
	}
	if err := stripBackupPluginConfigs(ctx, db); err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `VACUUM`)
	return err
}

// blankSecretValues 把键名像密钥（与 /api/config 掩码同一判断 config.IsSecretKey）的非空字符串值置空，返回是否有改动。
func blankSecretValues(m map[string]any) bool {
	changed := false
	for k, v := range m {
		if s, ok := v.(string); ok && s != "" && config.IsSecretKey(k) {
			m[k] = ""
			changed = true
		}
	}
	return changed
}

// stripBackupMainConfig 处理主配置：去掉 httpProxy 凭据，置空 *.options 与 plugins[].config 中的密钥字段。
func stripBackupMainConfig(ctx context.Context, db *sql.DB) error {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT value_json FROM app_config WHERE key='main'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || isNoSuchTable(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil // 损坏的配置行原样保留，交由恢复后的启动流程处理
	}
	changed := false
	if proxy, _ := doc["httpProxy"].(string); proxy != "" {
		if clean := config.StripURLUserinfo(proxy); clean != proxy {
			doc["httpProxy"] = clean
			changed = true
		}
	}
	for _, section := range []string{"sources", "stocks", "crypto"} {
		sec, _ := doc[section].(map[string]any)
		opts, _ := sec["options"].(map[string]any)
		for _, o := range opts {
			if m, ok := o.(map[string]any); ok && blankSecretValues(m) {
				changed = true
			}
		}
	}
	plugins, _ := doc["plugins"].([]any)
	for _, p := range plugins {
		pm, _ := p.(map[string]any)
		if m, ok := pm["config"].(map[string]any); ok && blankSecretValues(m) {
			changed = true
		}
	}
	if !changed {
		return nil
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `UPDATE app_config SET value_json=? WHERE key='main'`, string(b))
	return err
}

// stripBackupPluginConfigs 置空插件市场安装记录（installed_plugin.config_json）与插件设置（meta 中 plugin:*）里的密钥字段。
func stripBackupPluginConfigs(ctx context.Context, db *sql.DB) error {
	if err := rewriteJSONRows(ctx, db, `SELECT id, config_json FROM installed_plugin`, `UPDATE installed_plugin SET config_json=? WHERE id=?`,
		func(doc map[string]any) bool { return blankSecretValues(doc) }); err != nil {
		return err
	}
	return rewriteJSONRows(ctx, db, `SELECT key, value FROM meta WHERE key LIKE 'plugin:%'`, `UPDATE meta SET value=? WHERE key=?`,
		func(doc map[string]any) bool {
			m, ok := doc["config"].(map[string]any)
			return ok && blankSecretValues(m)
		})
}

// rewriteJSONRows 逐行读取 (id, json)，由 edit 修改后写回；无法解析的行原样保留。
func rewriteJSONRows(ctx context.Context, db *sql.DB, query, update string, edit func(map[string]any) bool) error {
	rows, err := db.QueryContext(ctx, query)
	if isNoSuchTable(err) {
		return nil
	}
	if err != nil {
		return err
	}
	type row struct{ id, value string }
	var pending []row
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return err
		}
		var doc map[string]any
		if json.Unmarshal([]byte(raw), &doc) != nil || !edit(doc) {
			continue
		}
		b, err := json.Marshal(doc)
		if err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, row{id, string(b)})
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range pending {
		if _, err := db.ExecContext(ctx, update, r.value, r.id); err != nil {
			return err
		}
	}
	return nil
}

func isNoSuchTable(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no such table")
}
