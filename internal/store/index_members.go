package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// v4 P4：指数成分名单（沪深300、中证A500，供云图左栏范围过滤）。存 mt.db，按指数整体替换；
// 抓取失败不动旧名单（上一次成功的名单一直可用），失败原因记在 index_member_meta.last_error。
const indexMembersSchema = `
CREATE TABLE IF NOT EXISTS index_member (
  index_code TEXT NOT NULL,
  stock_code TEXT NOT NULL,
  PRIMARY KEY (index_code, stock_code)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS index_member_meta (
  index_code TEXT PRIMARY KEY,
  source TEXT NOT NULL DEFAULT '',
  count INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0,
  last_try INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT ''
);
`

func (s *Store) migrateIndexMembers() error {
	_, err := s.db.Exec(indexMembersSchema)
	return err
}

// IndexMemberMeta 是一份指数成分名单的状态。
type IndexMemberMeta struct {
	IndexCode string `json:"indexCode"`
	Source    string `json:"source"`    // csindex | eastmoney
	Count     int    `json:"count"`     // 名单只数
	UpdatedAt int64  `json:"updatedAt"` // 最近一次成功入库（Unix 毫秒），0 表示从未成功
	LastTry   int64  `json:"lastTry"`   // 最近一次尝试（Unix 毫秒）
	LastError string `json:"lastError"` // 最近一次尝试的失败原因；成功时为空
}

// ReplaceIndexMembers 单事务整体替换一个指数的成分名单并记录来源。
func (s *Store) ReplaceIndexMembers(ctx context.Context, indexCode, source string, codes []string, at int64) error {
	if len(codes) == 0 {
		return errors.New("成分名单为空")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM index_member WHERE index_code=?`, indexCode); err != nil {
		return err
	}
	rows := make([][]any, 0, len(codes))
	for _, c := range codes {
		rows = append(rows, []any{indexCode, c})
	}
	if err := bulkUpsert(ctx, tx, `INSERT INTO index_member(index_code,stock_code) VALUES `, ` ON CONFLICT DO NOTHING`, 2, rows, sqliteBulkChunk); err != nil {
		return fmt.Errorf("index_member: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO index_member_meta(index_code,source,count,updated_at,last_try,last_error) VALUES (?,?,?,?,?, '')
		ON CONFLICT(index_code) DO UPDATE SET source=excluded.source, count=excluded.count, updated_at=excluded.updated_at,
		last_try=excluded.last_try, last_error=''`, indexCode, source, len(codes), at, at); err != nil {
		return err
	}
	return tx.Commit()
}

// RecordIndexMemberFailure 记录一次失败的尝试（不动已有名单）。
func (s *Store) RecordIndexMemberFailure(ctx context.Context, indexCode, reason string, at int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO index_member_meta(index_code,last_try,last_error) VALUES (?,?,?)
		ON CONFLICT(index_code) DO UPDATE SET last_try=excluded.last_try, last_error=excluded.last_error`, indexCode, at, reason)
	return err
}

// IndexMembers 返回一个指数的成分名单（集合）与状态；从未尝试过时 meta.UpdatedAt 与 LastTry 都为 0。
func (s *Store) IndexMembers(ctx context.Context, indexCode string) (map[string]bool, IndexMemberMeta, error) {
	meta := IndexMemberMeta{IndexCode: indexCode}
	err := s.readDB.QueryRowContext(ctx, `SELECT source, count, updated_at, last_try, last_error FROM index_member_meta WHERE index_code=?`, indexCode).
		Scan(&meta.Source, &meta.Count, &meta.UpdatedAt, &meta.LastTry, &meta.LastError)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, meta, err
	}
	rows, err := s.readDB.QueryContext(ctx, `SELECT stock_code FROM index_member WHERE index_code=?`, indexCode)
	if err != nil {
		return nil, meta, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, meta, err
		}
		out[c] = true
	}
	return out, meta, rows.Err()
}
