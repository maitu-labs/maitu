package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"path/filepath"
	"strings"
	"time"

	"market-thermometer/internal/config"
)

// app_config 保存数据库化的全部应用配置与登录口令哈希，使服务可以脱离 config.yaml 零配置启动。
func (s *Store) migrateAppConfig() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS app_config (
		key        TEXT PRIMARY KEY,
		value_json TEXT NOT NULL,
		source     TEXT NOT NULL DEFAULT 'db',
		updated_at TEXT NOT NULL
	)`)
	return err
}

// LoadAppConfig 读取持久化在数据库中的主配置；若尚无记录则 exists=false。
func (s *Store) LoadAppConfig(ctx context.Context) (cfg *config.Config, source, updatedAt string, exists bool, err error) {
	var raw string
	err = s.readDB.QueryRowContext(ctx, `SELECT value_json, source, updated_at FROM app_config WHERE key='main'`).Scan(&raw, &source, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", "", false, nil
	}
	if err != nil {
		return nil, "", "", false, err
	}
	cfg = &config.Config{}
	if err := json.Unmarshal([]byte(raw), cfg); err != nil {
		return nil, "", "", false, err
	}
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &rawFields); err == nil {
		if _, ok := rawFields["news"]; ok {
			cfg.MarkNewsConfigured()
		}
		if _, ok := rawFields["ai"]; !ok {
			cfg.AI = config.DefaultAI()
		}
	}
	if err := cfg.Normalize(); err != nil {
		return nil, "", "", false, err
	}
	if hash, herr := s.LoadAdminPasswordHash(ctx); herr == nil && hash != "" {
		cfg.AdminPasswordHash = hash
	}
	// 读取失败仍能启动；保留失败标记，避免保存时把故障当成未设置。
	if key, kerr := s.LoadAIAPIKey(ctx); kerr == nil {
		cfg.AI.APIKey = key
	} else {
		cfg.AI.APIKeyReadFailed = true
		log.Printf("读取 AI 密钥失败，暂停使用已存密钥")
	}
	return cfg, source, updatedAt, true, nil
}

// PeekListen 不打开整个库、只读地看一眼库里设置的监听地址；没有库、没有设置或读不出来时返回空字符串。
// 分析库转换期间正式的库还没打开，临时页面靠它决定监听哪里。
func PeekListen(ctx context.Context, path string) string {
	if exists, err := fileExists(path); isMemoryPath(path) || err != nil || !exists {
		return ""
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return ""
	}
	defer db.Close()
	var raw string
	var cfg struct {
		Listen string `json:"listen"`
	}
	if db.QueryRowContext(ctx, `SELECT value_json FROM app_config WHERE key='main'`).Scan(&raw) != nil || json.Unmarshal([]byte(raw), &cfg) != nil {
		return ""
	}
	return strings.TrimSpace(cfg.Listen)
}

// SaveAppConfig 将完整配置持久化到数据库（不含密码哈希，密码哈希由 SaveAdminPasswordHash 单独存储）。
// AI 密钥单独存放：cfg.AI.APIKey 非空时写入，为空时保留库中已有密钥（清空须用 SaveAppConfigWithAIKey）。
func (s *Store) SaveAppConfig(ctx context.Context, cfg *config.Config, source string, now time.Time) error {
	return s.saveAppConfig(ctx, cfg, source, now, false)
}

// SaveAppConfigKeepAIKey 只写主配置，不覆盖或删除独立密钥行。
func (s *Store) SaveAppConfigKeepAIKey(ctx context.Context, cfg *config.Config, source string, now time.Time) error {
	copy := *cfg
	copy.AI.APIKey = ""
	return s.SaveAppConfig(ctx, &copy, source, now)
}

// SaveAppConfigWithAIKey 与 SaveAppConfig 相同，但把 cfg.AI.APIKey 精确写入（为空即删除已存密钥），同一事务完成。
func (s *Store) SaveAppConfigWithAIKey(ctx context.Context, cfg *config.Config, source string, now time.Time) error {
	return s.saveAppConfig(ctx, cfg, source, now, true)
}

func (s *Store) saveAppConfig(ctx context.Context, cfg *config.Config, source string, now time.Time, exactKey bool) error {
	if err := cfg.Normalize(); err != nil {
		return err
	}
	if source == "" {
		source = "db"
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO app_config(key, value_json, source, updated_at) VALUES('main', ?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json, source=excluded.source, updated_at=excluded.updated_at`,
		string(b), source, ts(now)); err != nil {
		return err
	}
	switch key := cfg.AI.APIKey; {
	case key != "":
		raw, _ := json.Marshal(map[string]string{"apiKey": key})
		if _, err := tx.ExecContext(ctx, `INSERT INTO app_config(key, value_json, source, updated_at) VALUES('ai_secret', ?, 'db', ?)
			ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json, updated_at=excluded.updated_at`, string(raw), ts(now)); err != nil {
			return err
		}
	case exactKey:
		if _, err := tx.ExecContext(ctx, `DELETE FROM app_config WHERE key='ai_secret'`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LoadAIAPIKey 读取单独保存的 AI 密钥；未设置时返回空字符串。调用方不得把它写入日志或响应。
func (s *Store) LoadAIAPIKey(ctx context.Context) (string, error) {
	var raw string
	err := s.readDB.QueryRowContext(ctx, `SELECT value_json FROM app_config WHERE key='ai_secret'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var doc struct {
		APIKey string `json:"apiKey"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return "", errors.New("AI 密钥记录损坏")
	}
	return doc.APIKey, nil
}

// LoadAdminPasswordHash 读取库内保存的管理员 bcrypt 口令哈希；未设置时返回空字符串。
func (s *Store) LoadAdminPasswordHash(ctx context.Context) (string, error) {
	var raw string
	// 登录状态检查和首屏都要读它：走只读池，不排在等落盘的写入后面
	err := s.readDB.QueryRowContext(ctx, `SELECT value_json FROM app_config WHERE key='auth'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var doc struct {
		PasswordHash string `json:"passwordHash"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return "", err
	}
	return doc.PasswordHash, nil
}

// SaveAdminPasswordHash 保存管理员 bcrypt 口令哈希到数据库，并作废全部设备标识。
func (s *Store) SaveAdminPasswordHash(ctx context.Context, hash string, now time.Time) error {
	b, err := json.Marshal(map[string]string{"passwordHash": hash})
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO app_config(key, value_json, source, updated_at) VALUES('auth', ?, 'db', ?)
		ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json, updated_at=excluded.updated_at`,
		string(b), ts(now))
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM login_device`)
	return err
}

// SetAdminPasswordSession 写入口令哈希、撤销旧会话与设备标识并建立当前会话，全部在同一事务内完成。
// initialize 为 true 时只允许首次初始化，已存在口令时返回 sql.ErrNoRows。
func (s *Store) SetAdminPasswordSession(ctx context.Context, hash, token string, now time.Time, ttl time.Duration, initialize bool) error {
	b, err := json.Marshal(map[string]string{"passwordHash": hash})
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if initialize {
		result, err := tx.ExecContext(ctx, `INSERT INTO app_config(key,value_json,source,updated_at)
			SELECT 'auth', ?, 'db', ? WHERE NOT EXISTS (SELECT 1 FROM app_config WHERE key='auth')`, string(b), ts(now))
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil {
			return err
		} else if count == 0 {
			return sql.ErrNoRows
		}
	} else if _, err := tx.ExecContext(ctx, `INSERT INTO app_config(key,value_json,source,updated_at) VALUES('auth', ?, 'db', ?)
		ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=excluded.updated_at`, string(b), ts(now)); err != nil {
		return err
	}
	if err := deleteAllSessions(ctx, tx); err != nil {
		return err
	}
	if err := insertSession(ctx, tx, token, now, ttl); err != nil {
		return err
	}
	return tx.Commit()
}

// newsPerMinuteV7Key 标记“资讯每分钟上限的旧默认值 3 已迁移为不限制（0）”，只执行一次。
const newsPerMinuteV7Key = "config.news_per_minute_unlimited_v7"

// migrateNewsPerMinuteV7 是 v7 N1 的一次性迁移：news.notify.perMinute 的默认值从 3 改成 0（不限制）后，
// 已存过配置的实例里仍是旧默认 3（Normalized 不会改它），主人升级后看到的还是 3。这里把等于旧默认 3 的改成 0，其他值不动；
// 只执行一次（meta 里记标记），之后再手动选 3 不会被改回。直接改 JSON 里这一个字段，其余字段原样保留（数字按原文保留，不经 float64）。
func (s *Store) migrateNewsPerMinuteV7() error {
	ctx := context.Background()
	done, err := s.Setting(ctx, newsPerMinuteV7Key)
	if err != nil || done == "1" {
		return err
	}
	var raw string
	err = s.db.QueryRowContext(ctx, `SELECT value_json FROM app_config WHERE key='main'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return s.SetSetting(ctx, newsPerMinuteV7Key, "1")
	}
	if err != nil {
		return err
	}
	if next, changed := migrateNewsPerMinuteJSON(raw); changed {
		if _, err := s.db.ExecContext(ctx, `UPDATE app_config SET value_json=? WHERE key='main'`, next); err != nil {
			return err
		}
		log.Printf("config: 资讯“每分钟最多弹出”由旧默认 3 条改为不限制（v7 一次性迁移）")
	}
	return s.SetSetting(ctx, newsPerMinuteV7Key, "1")
}

// migrateNewsPerMinuteJSON 在主配置 JSON 里把 news.notify.perMinute == 3 改成 0；解析失败或不是 3 时原样返回。
func migrateNewsPerMinuteJSON(raw string) (string, bool) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return raw, false
	}
	news, _ := doc["news"].(map[string]any)
	notify, _ := news["notify"].(map[string]any)
	if v, ok := notify["perMinute"].(json.Number); !ok || v.String() != "3" {
		return raw, false
	}
	notify["perMinute"] = 0
	b, err := json.Marshal(doc)
	if err != nil {
		return raw, false
	}
	return string(b), true
}
