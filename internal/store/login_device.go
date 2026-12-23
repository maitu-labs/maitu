package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// 登录成功过的设备：浏览器里存一个长期随机标识，库里只存它的哈希。
// 它只让这台设备登录时走优先名额，不能代替口令；改口令或“退出所有设备”时全部作废。
const loginDeviceSchema = `
CREATE TABLE IF NOT EXISTS login_device (
  token_hash TEXT PRIMARY KEY,
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  last_used_at TEXT NOT NULL,
  returned INTEGER NOT NULL DEFAULT 0,
  fails INTEGER NOT NULL DEFAULT 0
);
`

func (s *Store) migrateLoginDevice() error {
	_, err := s.db.Exec(loginDeviceSchema)
	return err
}

// LoginDeviceValid 判断设备标识是否存在且没过期。
func (s *Store) LoginDeviceValid(ctx context.Context, token string, now time.Time) (bool, error) {
	var exp string
	err := s.readDB.QueryRowContext(ctx, `SELECT expires_at FROM login_device WHERE token_hash=?`, hashToken(token)).Scan(&exp)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return exp > ts(now), nil
}

// RenewLoginDevice 在这台设备登录成功后顺延有效期并清零失败次数；标识不存在或已过期时返回 false。
func (s *Store) RenewLoginDevice(ctx context.Context, token string, now time.Time, ttl time.Duration) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE login_device SET expires_at=?, last_used_at=?, returned=1, fails=0 WHERE token_hash=? AND expires_at>?`,
		ts(now.Add(ttl)), ts(now), hashToken(token), ts(now))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// AddLoginDevice 登记一个新标识，清掉过期的，并把总数控制在 limit 以内。
// 先淘汰登录后再没带着标识回来过的，其次是最久没用的：不保存 Cookie 的脚本反复登录，挤不掉主人常用的设备。
func (s *Store) AddLoginDevice(ctx context.Context, token string, now time.Time, ttl time.Duration, limit int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	hash := hashToken(token)
	if _, err := tx.ExecContext(ctx, `DELETE FROM login_device WHERE expires_at<=?`, ts(now)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM login_device WHERE token_hash NOT IN (
		SELECT token_hash FROM login_device ORDER BY returned DESC, last_used_at DESC, rowid DESC LIMIT ?)`, limit-1); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO login_device(token_hash,created_at,expires_at,last_used_at) VALUES(?,?,?,?)`,
		hash, ts(now), ts(now.Add(ttl)), ts(now)); err != nil {
		return err
	}
	return tx.Commit()
}

// FailLoginDevice 记一次带着该标识的口令错误；从上次登录成功起累计到 limit 次就作废这个标识。
func (s *Store) FailLoginDevice(ctx context.Context, token string, limit int) error {
	hash := hashToken(token)
	if _, err := s.db.ExecContext(ctx, `UPDATE login_device SET fails=fails+1 WHERE token_hash=?`, hash); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM login_device WHERE token_hash=? AND fails>=?`, hash, limit)
	return err
}
