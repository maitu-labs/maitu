package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// T1：通达信 MAC 行业/概念板块与成分（个股→行业映射的优先来源，归因回退见 web.industryAttribution）。
// 迁移只新增、幂等；一轮同步成功后按「本轮结果」整体替换，中途失败旧数据完整保留。
const boardsSchema = `
CREATE TABLE IF NOT EXISTS board (
  code TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  kind TEXT NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS board_member (
  board_code TEXT NOT NULL,
  stock_code TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (board_code, stock_code)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS board_member_stock ON board_member(stock_code);
`

// v4 P4：行业三级。通达信 MAC 板块类型 7 是一级行业（约 30 个），类型 0 是二级（128 个，沿用 kind=industry），
// 类型 1 是三级（约 345 个，其中约 30 个与二级同码——不再细分的二级行业，只按二级保存一次）。
// 一级、三级用独立的 kind，原有按 kind=industry 读的地方（主行业、选股行业筛选、资讯行业分类、行业热力）口径不变；
// level / parent_code 两列只新增：概念 level=0，行业 1/2/3；parent_code 是上一级行业代码（按成分包含推导，推不出为空）。
const (
	BoardIndustryL1 = "industry_l1"
	BoardIndustryL3 = "industry_l3"
)

// BoardLevel 返回板块类别对应的行业层级（概念与未知类别为 0）。
func BoardLevel(kind string) int {
	switch kind {
	case BoardIndustryL1:
		return 1
	case BoardIndustry:
		return 2
	case BoardIndustryL3:
		return 3
	}
	return 0
}

// 板块类别。
const (
	BoardIndustry = "industry"
	BoardConcept  = "concept"
)

// Board 是一个行业或概念板块。
type Board struct {
	Code      string `json:"code"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	UpdatedAt int64  `json:"updatedAt"`
	// v4 P4：行业层级（1/2/3，概念为 0）与上一级行业代码；只有带层级的读取函数会填这两项。
	Level      int    `json:"level,omitempty"`
	ParentCode string `json:"parentCode,omitempty"`
}

func (s *Store) migrateBoards() error {
	if _, err := s.db.Exec(boardsSchema); err != nil {
		return err
	}
	// v4 P4：只新增两列并回填存量行业的层级（此前只同步过类型 0，即二级），幂等。
	for _, col := range []struct{ name, ddl string }{
		{"level", "INTEGER NOT NULL DEFAULT 0"},
		{"parent_code", "TEXT NOT NULL DEFAULT ''"},
	} {
		has, err := s.boardHasColumn(col.name)
		if err != nil {
			return err
		}
		if !has {
			if _, err := s.db.Exec(`ALTER TABLE board ADD COLUMN ` + col.name + ` ` + col.ddl); err != nil {
				return fmt.Errorf("board 加列 %s: %w", col.name, err)
			}
		}
	}
	_, err := s.db.Exec(`UPDATE board SET level=2 WHERE kind=? AND level=0`, BoardIndustry)
	return err
}

func (s *Store) boardHasColumn(name string) (bool, error) {
	rows, err := s.db.Query(`PRAGMA table_info(board)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notnull, pk int
		var colName, colType string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &colName, &colType, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if colName == name {
			return true, nil
		}
	}
	return false, rows.Err()
}

// BoardSyncResult 是一轮板块同步的写入载荷。
// 只有 SyncedBoards 里的板块做成员整体替换（失败板块保留旧成员）；
// 只有 CompleteKinds 里的类别删除本轮未出现的旧板块（列表失败的类别不动）。
type BoardSyncResult struct {
	Boards        []Board
	Members       map[string][]string
	SyncedBoards  []string
	CompleteKinds []string
	UpdatedAt     int64
}

// ReplaceBoardSync 单事务写入本轮结果：先 upsert 新板块与成员，再删除本轮未出现的旧成员
// （updated_at 早于本轮）与完整类别中已下市的板块。任何一步失败整体回滚，旧数据完整保留。
// 清理依赖本轮时间戳严格大于库中已有时间戳：两轮落在同一毫秒或系统时钟回拨时顺延到「已有最大值 + 1」。
func (s *Store) ReplaceBoardSync(ctx context.Context, res BoardSyncResult) error {
	s.strategyEditMu.Lock()
	defer s.strategyEditMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var prev sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MAX(m) FROM (SELECT MAX(updated_at) AS m FROM board UNION ALL SELECT MAX(updated_at) FROM board_member)`).Scan(&prev); err != nil {
		return fmt.Errorf("board 时间戳: %w", err)
	}
	if prev.Valid && prev.Int64 >= res.UpdatedAt {
		res.UpdatedAt = prev.Int64 + 1
	}
	// 多行 VALUES 分批写入（每批 sqliteBulkChunk 行），显著缩短 SQLite 写锁持有时间。
	boardRows := make([][]any, len(res.Boards))
	for i, b := range res.Boards {
		boardRows[i] = []any{b.Code, b.Name, b.Kind, res.UpdatedAt, BoardLevel(b.Kind), b.ParentCode}
	}
	// parent_code 为空（本轮没推上一级）时保留库里已有的值，不用空值覆盖。
	if err := bulkUpsert(ctx, tx, `INSERT INTO board(code,name,kind,updated_at,level,parent_code) VALUES `,
		` ON CONFLICT(code) DO UPDATE SET name=excluded.name, kind=excluded.kind, updated_at=excluded.updated_at, level=excluded.level,
		parent_code=CASE WHEN excluded.parent_code<>'' THEN excluded.parent_code ELSE board.parent_code END`, 6, boardRows, sqliteBulkChunk); err != nil {
		return fmt.Errorf("board: %w", err)
	}
	var memberRows [][]any
	for _, code := range res.SyncedBoards {
		for _, stock := range res.Members[code] {
			memberRows = append(memberRows, []any{code, stock, res.UpdatedAt})
		}
	}
	if err := bulkUpsert(ctx, tx, `INSERT INTO board_member(board_code,stock_code,updated_at) VALUES `,
		` ON CONFLICT(board_code,stock_code) DO UPDATE SET updated_at=excluded.updated_at`, 3, memberRows, sqliteBulkChunk); err != nil {
		return fmt.Errorf("board_member: %w", err)
	}
	for _, code := range res.SyncedBoards {
		if _, err := tx.ExecContext(ctx, `DELETE FROM board_member WHERE board_code=? AND updated_at<?`, code, res.UpdatedAt); err != nil {
			return fmt.Errorf("board_member 清理 %s: %w", code, err)
		}
	}
	for _, kind := range res.CompleteKinds {
		if _, err := tx.ExecContext(ctx, `DELETE FROM board WHERE kind=? AND updated_at<?`, kind, res.UpdatedAt); err != nil {
			return fmt.Errorf("board 清理 %s: %w", kind, err)
		}
	}
	if len(res.CompleteKinds) > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM board_member WHERE board_code NOT IN (SELECT code FROM board)`); err != nil {
			return fmt.Errorf("board_member 孤儿清理: %w", err)
		}
	}
	return tx.Commit()
}

// Boards 返回板块列表（kind 为空取全部），按代码升序。
func (s *Store) Boards(ctx context.Context, kind string) ([]Board, error) {
	q := `SELECT code, name, kind, updated_at FROM board`
	var args []any
	if kind != "" {
		q += ` WHERE kind=?`
		args = append(args, kind)
	}
	q += ` ORDER BY code`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Board{}
	for rows.Next() {
		var b Board
		if err := rows.Scan(&b.Code, &b.Name, &b.Kind, &b.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// BoardMembers 返回板块成分股代码（六位纯代码，升序）。
func (s *Store) BoardMembers(ctx context.Context, boardCode string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT stock_code FROM board_member WHERE board_code=? ORDER BY stock_code`, boardCode)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return nil, err
		}
		out = append(out, code)
	}
	return out, rows.Err()
}

// StockConcepts 返回个股所属的全部概念板块（按板块代码升序）。
func (s *Store) StockConcepts(ctx context.Context, stockCode string) ([]Board, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT b.code, b.name, b.kind, b.updated_at FROM board_member m
		JOIN board b ON b.code=m.board_code WHERE m.stock_code=? AND b.kind=? ORDER BY b.code`, stockCode, BoardConcept)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Board{}
	for rows.Next() {
		var b Board
		if err := rows.Scan(&b.Code, &b.Name, &b.Kind, &b.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// StockPrimaryIndustry 返回个股主行业。判定规则：所属二级行业（level=2，v4 P4 钉住口径：一级、三级行业不参与）中成分股数量最少的板块；
// 并列时取板块代码字典序最小。无行业映射返回 false。
func (s *Store) StockPrimaryIndustry(ctx context.Context, stockCode string) (Board, bool, error) {
	var b Board
	err := s.db.QueryRowContext(ctx, `SELECT b.code, b.name, b.kind, b.updated_at FROM board_member m
		JOIN board b ON b.code=m.board_code AND b.kind=? AND b.level=2
		WHERE m.stock_code=?
		ORDER BY (SELECT COUNT(*) FROM board_member m2 WHERE m2.board_code=b.code) ASC, b.code ASC
		LIMIT 1`, BoardIndustry, stockCode).Scan(&b.Code, &b.Name, &b.Kind, &b.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Board{}, false, nil
	}
	if err != nil {
		return Board{}, false, err
	}
	return b, true, nil
}

// StockPrimaryIndustries 批量返回个股主行业（归因用），规则与 StockPrimaryIndustry 一致。
func (s *Store) StockPrimaryIndustries(ctx context.Context, codes []string) (map[string]Board, error) {
	out := make(map[string]Board, len(codes))
	if len(codes) == 0 {
		return out, nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(codes)), ",")
	args := make([]any, 0, len(codes)+1)
	args = append(args, BoardIndustry)
	for _, c := range codes {
		args = append(args, c)
	}
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(`SELECT m.stock_code, b.code, b.name, b.updated_at,
		(SELECT COUNT(*) FROM board_member m2 WHERE m2.board_code=b.code) AS cnt
		FROM board_member m JOIN board b ON b.code=m.board_code AND b.kind=? AND b.level=2
		WHERE m.stock_code IN (%s)`, ph), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bestCnt := make(map[string]int, len(codes))
	for rows.Next() {
		var stock string
		var b Board
		var cnt int
		if err := rows.Scan(&stock, &b.Code, &b.Name, &b.UpdatedAt, &cnt); err != nil {
			return nil, err
		}
		b.Kind = BoardIndustry
		cur, ok := out[stock]
		if !ok || cnt < bestCnt[stock] || (cnt == bestCnt[stock] && b.Code < cur.Code) {
			out[stock] = b
			bestCnt[stock] = cnt
		}
	}
	return out, rows.Err()
}

// BoardStamp 返回板块表的版本戳（最新更新时间与板块数），用于判断内存索引是否需要重建。
func (s *Store) BoardStamp(ctx context.Context) (string, error) {
	var updated sql.NullInt64
	var n int
	if err := s.readDB.QueryRowContext(ctx, `SELECT max(updated_at), count(*) FROM board`).Scan(&updated, &n); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d/%d", updated.Int64, n), nil
}

// AllPrimaryIndustries 一次性返回全部个股的主行业（规则同 StockPrimaryIndustry），供选股器全市场富集。
func (s *Store) AllPrimaryIndustries(ctx context.Context) (map[string]Board, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT m.stock_code, b.code, b.name, b.updated_at, c.cnt
		FROM board_member m JOIN board b ON b.code=m.board_code AND b.kind=? AND b.level=2
		JOIN (SELECT board_code, COUNT(*) AS cnt FROM board_member GROUP BY board_code) c ON c.board_code=b.code`, BoardIndustry)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Board{}
	bestCnt := map[string]int{}
	for rows.Next() {
		var stock string
		var b Board
		var cnt int
		if err := rows.Scan(&stock, &b.Code, &b.Name, &b.UpdatedAt, &cnt); err != nil {
			return nil, err
		}
		b.Kind = BoardIndustry
		cur, ok := out[stock]
		if !ok || cnt < bestCnt[stock] || (cnt == bestCnt[stock] && b.Code < cur.Code) {
			out[stock] = b
			bestCnt[stock] = cnt
		}
	}
	return out, rows.Err()
}

// BoardWithCount 是带成分股数量的板块。
type BoardWithCount struct {
	Board
	Members int `json:"members"`
}

// BoardsWithCounts 返回板块列表及成分股数量（kind 为空取全部），按类别、名称排序。
func (s *Store) BoardsWithCounts(ctx context.Context, kind string) ([]BoardWithCount, error) {
	q := `SELECT b.code, b.name, b.kind, b.updated_at, (SELECT COUNT(*) FROM board_member m WHERE m.board_code=b.code) FROM board b`
	var args []any
	if kind != "" {
		q += ` WHERE b.kind=?`
		args = append(args, kind)
	}
	q += ` ORDER BY b.kind, b.name, b.code`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BoardWithCount{}
	for rows.Next() {
		var b BoardWithCount
		if err := rows.Scan(&b.Code, &b.Name, &b.Kind, &b.UpdatedAt, &b.Members); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// FindBoard 按代码或名称（精确匹配）查找板块；kind 为空不限类别。找不到返回 false。
func (s *Store) FindBoard(ctx context.Context, key, kind string) (Board, bool, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return Board{}, false, nil
	}
	q := `SELECT code, name, kind, updated_at FROM board WHERE (code=? OR name=?)`
	args := []any{key, key}
	if kind != "" {
		q += ` AND kind=?`
		args = append(args, kind)
	}
	var b Board
	err := s.db.QueryRowContext(ctx, q+` ORDER BY (code=?) DESC, code LIMIT 1`, append(args, key)...).Scan(&b.Code, &b.Name, &b.Kind, &b.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Board{}, false, nil
	}
	return b, err == nil, err
}
