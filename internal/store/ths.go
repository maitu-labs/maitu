package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// T2：专题数据集（插件协议 v2 的 dataset_source，首个提供方是同花顺金融数据插件）落地到 mt.db。
// 涨停 / 跌停 / 炸板池与连板天梯共用 cn_limit_pool（kind 区分），涨停统计一天一行，异动原因按交易日与代码，
// 板块与成分单独两张表。数据量小（每天几百行），放 mt.db 不进分析库，两种构建引擎都只走 SQLite。
// 涨停原因、异动原因是第三方文本：入库前已由宿主按 schema 截断、去控制字符，读出后仍按不可信内容使用
// （前端纯文本渲染，进模型前包不可信分隔块）。可选字段缺失时存 NULL，读出为 nil，不补 0。
const thsSchema = `
CREATE TABLE IF NOT EXISTS cn_limit_pool (
  date TEXT NOT NULL,
  kind TEXT NOT NULL,
  code TEXT NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL DEFAULT '',
  first_time TEXT NOT NULL DEFAULT '',
  last_time TEXT NOT NULL DEFAULT '',
  seal_amount REAL,
  board_text TEXT NOT NULL DEFAULT '',
  board_cnt INTEGER,
  open_cnt INTEGER,
  change_pct REAL,
  price REAL,
  amount REAL,
  turnover REAL,
  float_mv REAL,
  source TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (date, kind, code)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS cn_limit_pool_code ON cn_limit_pool(code, date);
CREATE TABLE IF NOT EXISTS cn_limit_stats (
  date TEXT PRIMARY KEY,
  limit_up INTEGER,
  limit_down INTEGER,
  limit_break INTEGER,
  seal_rate REAL,
  promotion_rate REAL,
  max_board INTEGER,
  source TEXT NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS cn_anomaly (
  date TEXT NOT NULL,
  code TEXT NOT NULL,
  time TEXT NOT NULL DEFAULT '',
  tag TEXT NOT NULL DEFAULT '',
  name TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL,
  source TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (date, code, time, tag)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS cn_anomaly_code ON cn_anomaly(code, date);
CREATE TABLE IF NOT EXISTS ths_board (
  board_id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  category TEXT NOT NULL DEFAULT '',
  source TEXT NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS ths_board_member (
  board_id TEXT NOT NULL,
  code TEXT NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (board_id, code)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS ths_board_member_code ON ths_board_member(code);
`

func (s *Store) migrateThs() error {
	_, err := s.db.Exec(thsSchema)
	return err
}

// 涨跌停池的类别（cn_limit_pool.kind）。
const (
	LimitKindUp     = "up"     // 涨停池
	LimitKindDown   = "down"   // 跌停池
	LimitKindBreak  = "break"  // 炸板池
	LimitKindLadder = "ladder" // 连板天梯
)

// LimitPoolRow 是涨停 / 跌停 / 炸板池或连板天梯的一行。指针字段为 nil 表示数据源没给。
type LimitPoolRow struct {
	Date       string   `json:"date"`
	Kind       string   `json:"kind"`
	Code       string   `json:"code"`
	Name       string   `json:"name,omitempty"`
	Reason     string   `json:"reason,omitempty"` // 第三方文本
	FirstTime  string   `json:"firstTime,omitempty"`
	LastTime   string   `json:"lastTime,omitempty"`
	SealAmount *float64 `json:"sealAmount,omitempty"` // 元
	BoardText  string   `json:"boardText,omitempty"`  // 几天几板
	BoardCount *int64   `json:"boardCount,omitempty"`
	OpenCount  *int64   `json:"openCount,omitempty"`
	ChangePct  *float64 `json:"changePct,omitempty"` // %
	Price      *float64 `json:"price,omitempty"`
	Amount     *float64 `json:"amount,omitempty"`   // 元
	Turnover   *float64 `json:"turnover,omitempty"` // %
	FloatMv    *float64 `json:"floatMv,omitempty"`  // 元
	Source     string   `json:"source"`
	UpdatedAt  int64    `json:"updatedAt"`
}

// ReplaceLimitPool 用一次完整拉取的结果整体替换某天某类的池子（盘中股票会进出涨停池，只追加会留下已经开板的）。
// 单事务：失败时旧数据完整保留。rows 里日期不符的行与重复代码忽略（类别以参数为准）。
func (s *Store) ReplaceLimitPool(ctx context.Context, date, kind, source string, rows []LimitPoolRow, at int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM cn_limit_pool WHERE date=? AND kind=?`, date, kind); err != nil {
		return fmt.Errorf("cn_limit_pool 清理: %w", err)
	}
	vals := make([][]any, 0, len(rows))
	seen := map[string]bool{}
	for _, r := range rows {
		if r.Date != date || seen[r.Code] {
			continue
		}
		seen[r.Code] = true
		vals = append(vals, []any{date, kind, r.Code, r.Name, r.Reason, r.FirstTime, r.LastTime, nullF(r.SealAmount), r.BoardText,
			nullI(r.BoardCount), nullI(r.OpenCount), nullF(r.ChangePct), nullF(r.Price), nullF(r.Amount), nullF(r.Turnover), nullF(r.FloatMv), source, at})
	}
	if err := bulkUpsert(ctx, tx, `INSERT INTO cn_limit_pool(date,kind,code,name,reason,first_time,last_time,seal_amount,board_text,board_cnt,open_cnt,
		change_pct,price,amount,turnover,float_mv,source,updated_at) VALUES `, ``, 18, vals, sqliteBulkChunk); err != nil {
		return fmt.Errorf("cn_limit_pool: %w", err)
	}
	return tx.Commit()
}

const limitPoolCols = `date,kind,code,name,reason,first_time,last_time,seal_amount,board_text,board_cnt,open_cnt,change_pct,price,amount,turnover,float_mv,source,updated_at`

func scanLimitPool(rows *sql.Rows) ([]LimitPoolRow, error) {
	defer rows.Close()
	out := []LimitPoolRow{}
	for rows.Next() {
		var r LimitPoolRow
		var seal, chg, price, amount, turnover, fmv sql.NullFloat64
		var boards, opens sql.NullInt64
		if err := rows.Scan(&r.Date, &r.Kind, &r.Code, &r.Name, &r.Reason, &r.FirstTime, &r.LastTime, &seal, &r.BoardText, &boards, &opens,
			&chg, &price, &amount, &turnover, &fmv, &r.Source, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.SealAmount, r.ChangePct, r.Price, r.Amount, r.Turnover, r.FloatMv = ptrF(seal), ptrF(chg), ptrF(price), ptrF(amount), ptrF(turnover), ptrF(fmv)
		r.BoardCount, r.OpenCount = ptrI(boards), ptrI(opens)
		out = append(out, r)
	}
	return out, rows.Err()
}

// LimitPool 返回某个交易日的池子（kinds 为空取全部类别），按类别、首次封板时间排序。
func (s *Store) LimitPool(ctx context.Context, date string, kinds ...string) ([]LimitPoolRow, error) {
	q := `SELECT ` + limitPoolCols + ` FROM cn_limit_pool WHERE date=?`
	args := []any{date}
	if len(kinds) > 0 {
		q += ` AND kind IN (` + strings.TrimSuffix(strings.Repeat("?,", len(kinds)), ",") + `)`
		for _, k := range kinds {
			args = append(args, k)
		}
	}
	rows, err := s.readDB.QueryContext(ctx, q+` ORDER BY kind, first_time, code`, args...)
	if err != nil {
		return nil, err
	}
	return scanLimitPool(rows)
}

// LimitPoolForStock 返回某只股票 from（含）以来上过的池子，按日期升序。
func (s *Store) LimitPoolForStock(ctx context.Context, code, from string) ([]LimitPoolRow, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT `+limitPoolCols+` FROM cn_limit_pool WHERE code=? AND date>=? ORDER BY date, kind`, code, from)
	if err != nil {
		return nil, err
	}
	return scanLimitPool(rows)
}

// LimitStats 是一天的涨停强度与晋级统计。
type LimitStats struct {
	Date          string   `json:"date"`
	LimitUp       *int64   `json:"limitUp,omitempty"`
	LimitDown     *int64   `json:"limitDown,omitempty"`
	LimitBreak    *int64   `json:"limitBreak,omitempty"`
	SealRate      *float64 `json:"sealRate,omitempty"`      // 0–1
	PromotionRate *float64 `json:"promotionRate,omitempty"` // 0–1
	MaxBoard      *int64   `json:"maxBoard,omitempty"`
	Source        string   `json:"source"`
	UpdatedAt     int64    `json:"updatedAt"`
}

// UpsertLimitStats 写入（覆盖）若干天的统计。
func (s *Store) UpsertLimitStats(ctx context.Context, rows []LimitStats) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	vals := make([][]any, 0, len(rows))
	for _, r := range rows {
		vals = append(vals, []any{r.Date, nullI(r.LimitUp), nullI(r.LimitDown), nullI(r.LimitBreak), nullF(r.SealRate), nullF(r.PromotionRate), nullI(r.MaxBoard), r.Source, r.UpdatedAt})
	}
	if err := bulkUpsert(ctx, tx, `INSERT INTO cn_limit_stats(date,limit_up,limit_down,limit_break,seal_rate,promotion_rate,max_board,source,updated_at) VALUES `,
		` ON CONFLICT(date) DO UPDATE SET limit_up=excluded.limit_up, limit_down=excluded.limit_down, limit_break=excluded.limit_break,
		seal_rate=excluded.seal_rate, promotion_rate=excluded.promotion_rate, max_board=excluded.max_board, source=excluded.source, updated_at=excluded.updated_at`,
		9, vals, sqliteBulkChunk); err != nil {
		return fmt.Errorf("cn_limit_stats: %w", err)
	}
	return tx.Commit()
}

// LimitStatsOn 返回某天的统计；没有时 ok 为 false。
func (s *Store) LimitStatsOn(ctx context.Context, date string) (LimitStats, bool, error) {
	var r LimitStats
	var up, down, brk, maxB sql.NullInt64
	var seal, promo sql.NullFloat64
	err := s.readDB.QueryRowContext(ctx, `SELECT date,limit_up,limit_down,limit_break,seal_rate,promotion_rate,max_board,source,updated_at
		FROM cn_limit_stats WHERE date=?`, date).Scan(&r.Date, &up, &down, &brk, &seal, &promo, &maxB, &r.Source, &r.UpdatedAt)
	if err == sql.ErrNoRows {
		return LimitStats{}, false, nil
	}
	if err != nil {
		return LimitStats{}, false, err
	}
	r.LimitUp, r.LimitDown, r.LimitBreak, r.MaxBoard = ptrI(up), ptrI(down), ptrI(brk), ptrI(maxB)
	r.SealRate, r.PromotionRate = ptrF(seal), ptrF(promo)
	return r, true, nil
}

// Anomaly 是一条异动原因（第三方文本）。
type Anomaly struct {
	Date      string `json:"date"`
	Code      string `json:"code"`
	Time      string `json:"time,omitempty"`
	Tag       string `json:"tag,omitempty"`
	Name      string `json:"name,omitempty"`
	Reason    string `json:"reason"`
	Source    string `json:"source"`
	UpdatedAt int64  `json:"updatedAt"`
}

func anomalyVals(rows []Anomaly, source string, at int64) [][]any {
	vals := make([][]any, 0, len(rows))
	seen := map[string]bool{}
	for _, r := range rows {
		key := r.Date + "|" + r.Code + "|" + r.Time + "|" + r.Tag
		if seen[key] || r.Reason == "" {
			continue
		}
		seen[key] = true
		vals = append(vals, []any{r.Date, r.Code, r.Time, r.Tag, r.Name, r.Reason, source, at})
	}
	return vals
}

const anomalyUpsert = ` ON CONFLICT(date,code,time,tag) DO UPDATE SET name=excluded.name, reason=excluded.reason, source=excluded.source, updated_at=excluded.updated_at`

// ReplaceAnomaliesOn 用当日全市场的一次完整拉取整体替换这一天的异动原因（单事务）。
func (s *Store) ReplaceAnomaliesOn(ctx context.Context, date, source string, rows []Anomaly, at int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM cn_anomaly WHERE date=?`, date); err != nil {
		return fmt.Errorf("cn_anomaly 清理: %w", err)
	}
	kept := rows[:0:0]
	for _, r := range rows {
		if r.Date == date {
			kept = append(kept, r)
		}
	}
	if err := bulkUpsert(ctx, tx, `INSERT INTO cn_anomaly(date,code,time,tag,name,reason,source,updated_at) VALUES `, anomalyUpsert, 8, anomalyVals(kept, source, at), sqliteBulkChunk); err != nil {
		return fmt.Errorf("cn_anomaly: %w", err)
	}
	return tx.Commit()
}

// UpsertAnomalies 追加或更新异动原因（个股区间拉取用，不删除已有的）。
func (s *Store) UpsertAnomalies(ctx context.Context, source string, rows []Anomaly, at int64) error {
	vals := anomalyVals(rows, source, at)
	if len(vals) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := bulkUpsert(ctx, tx, `INSERT INTO cn_anomaly(date,code,time,tag,name,reason,source,updated_at) VALUES `, anomalyUpsert, 8, vals, sqliteBulkChunk); err != nil {
		return fmt.Errorf("cn_anomaly: %w", err)
	}
	return tx.Commit()
}

func scanAnomalies(rows *sql.Rows) ([]Anomaly, error) {
	defer rows.Close()
	out := []Anomaly{}
	for rows.Next() {
		var a Anomaly
		if err := rows.Scan(&a.Date, &a.Code, &a.Time, &a.Tag, &a.Name, &a.Reason, &a.Source, &a.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AnomaliesOn 返回某个交易日的异动原因（codes 为空取全部），按时间倒序。
func (s *Store) AnomaliesOn(ctx context.Context, date string, codes []string) ([]Anomaly, error) {
	q := `SELECT date,code,time,tag,name,reason,source,updated_at FROM cn_anomaly WHERE date=?`
	args := []any{date}
	if len(codes) > 0 {
		q += ` AND code IN (` + strings.TrimSuffix(strings.Repeat("?,", len(codes)), ",") + `)`
		for _, c := range codes {
			args = append(args, c)
		}
	}
	rows, err := s.readDB.QueryContext(ctx, q+` ORDER BY time DESC, code`, args...)
	if err != nil {
		return nil, err
	}
	return scanAnomalies(rows)
}

// AnomaliesForStock 返回某只股票 from（含）以来的异动原因，按日期、时间倒序，最多 limit 条。
func (s *Store) AnomaliesForStock(ctx context.Context, code, from string, limit int) ([]Anomaly, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.readDB.QueryContext(ctx, `SELECT date,code,time,tag,name,reason,source,updated_at FROM cn_anomaly
		WHERE code=? AND date>=? ORDER BY date DESC, time DESC LIMIT ?`, code, from, limit)
	if err != nil {
		return nil, err
	}
	return scanAnomalies(rows)
}

// ThsBoard 是一个专题数据集提供的板块（同花顺概念、行业、地域、风格）。
type ThsBoard struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Category  string `json:"category,omitempty"`
	Source    string `json:"source"`
	UpdatedAt int64  `json:"updatedAt"`
	Members   int    `json:"members,omitempty"`
}

// ThsBoardMember 是板块的一只成分股。
type ThsBoardMember struct {
	Code string `json:"code"`
	Name string `json:"name,omitempty"`
}

// ReplaceThsBoards 用一次完整的板块列表整体替换（列表里没有的板块连同成分一起删除）。
func (s *Store) ReplaceThsBoards(ctx context.Context, source string, boards []ThsBoard, at int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	vals := make([][]any, 0, len(boards))
	seen := map[string]bool{}
	for _, b := range boards {
		if b.ID == "" || seen[b.ID] {
			continue
		}
		seen[b.ID] = true
		vals = append(vals, []any{b.ID, b.Name, b.Category, source, at})
	}
	if err := bulkUpsert(ctx, tx, `INSERT INTO ths_board(board_id,name,category,source,updated_at) VALUES `,
		` ON CONFLICT(board_id) DO UPDATE SET name=excluded.name, category=excluded.category, source=excluded.source, updated_at=excluded.updated_at`,
		5, vals, sqliteBulkChunk); err != nil {
		return fmt.Errorf("ths_board: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ths_board WHERE updated_at<>?`, at); err != nil {
		return fmt.Errorf("ths_board 清理: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ths_board_member WHERE board_id NOT IN (SELECT board_id FROM ths_board)`); err != nil {
		return fmt.Errorf("ths_board_member 孤儿清理: %w", err)
	}
	return tx.Commit()
}

// ReplaceThsBoardMembers 整体替换一个板块的成分。
func (s *Store) ReplaceThsBoardMembers(ctx context.Context, boardID string, members []ThsBoardMember, at int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM ths_board_member WHERE board_id=?`, boardID); err != nil {
		return fmt.Errorf("ths_board_member 清理: %w", err)
	}
	vals := make([][]any, 0, len(members))
	seen := map[string]bool{}
	for _, m := range members {
		if seen[m.Code] {
			continue
		}
		seen[m.Code] = true
		vals = append(vals, []any{boardID, m.Code, m.Name, at})
	}
	if err := bulkUpsert(ctx, tx, `INSERT INTO ths_board_member(board_id,code,name,updated_at) VALUES `, ``, 4, vals, sqliteBulkChunk); err != nil {
		return fmt.Errorf("ths_board_member: %w", err)
	}
	return tx.Commit()
}

// ThsBoards 返回板块列表（category 为空取全部），带成分股数，按名称排序。
func (s *Store) ThsBoards(ctx context.Context, category string) ([]ThsBoard, error) {
	q := `SELECT b.board_id, b.name, b.category, b.source, b.updated_at, COUNT(m.code) FROM ths_board b
		LEFT JOIN ths_board_member m ON m.board_id=b.board_id`
	var args []any
	if category != "" {
		q += ` WHERE b.category=?`
		args = append(args, category)
	}
	rows, err := s.readDB.QueryContext(ctx, q+` GROUP BY b.board_id, b.name, b.category, b.source, b.updated_at ORDER BY b.name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ThsBoard{}
	for rows.Next() {
		var b ThsBoard
		if err := rows.Scan(&b.ID, &b.Name, &b.Category, &b.Source, &b.UpdatedAt, &b.Members); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ThsBoardMembers 返回一个板块的成分股（按代码升序）。
func (s *Store) ThsBoardMembers(ctx context.Context, boardID string) ([]ThsBoardMember, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT code, name FROM ths_board_member WHERE board_id=? ORDER BY code`, boardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ThsBoardMember{}
	for rows.Next() {
		var m ThsBoardMember
		if err := rows.Scan(&m.Code, &m.Name); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ThsStockBoards 返回一只股票所属的板块（category 为空取全部），按名称排序。
func (s *Store) ThsStockBoards(ctx context.Context, code, category string) ([]ThsBoard, error) {
	q := `SELECT b.board_id, b.name, b.category, b.source, b.updated_at FROM ths_board_member m JOIN ths_board b ON b.board_id=m.board_id WHERE m.code=?`
	args := []any{code}
	if category != "" {
		q += ` AND b.category=?`
		args = append(args, category)
	}
	rows, err := s.readDB.QueryContext(ctx, q+` ORDER BY b.name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ThsBoard{}
	for rows.Next() {
		var b ThsBoard
		if err := rows.Scan(&b.ID, &b.Name, &b.Category, &b.Source, &b.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func nullF(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullI(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func ptrF(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	x := v.Float64
	return &x
}

func ptrI(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	x := v.Int64
	return &x
}
