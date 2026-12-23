package store

import (
	"context"
	"database/sql"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
)

// fund_info 与 fund_watch 元数据存 SQLite (s.db)，净值序列 fund_nav 存 DuckDB (s.duck)。
const fundMetaSchema = `
CREATE TABLE IF NOT EXISTS fund_info (code TEXT PRIMARY KEY, name TEXT NOT NULL, type TEXT, updated_at TEXT) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS fund_watch (code TEXT PRIMARY KEY, added_at TEXT NOT NULL) WITHOUT ROWID;
`

func (s *Store) migrateFunds() error {
	_, err := s.db.Exec(fundMetaSchema)
	return err
}

func (s *Store) ReplaceFundInfo(ctx context.Context, funds []ds.FundInfo, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	st, err := tx.PrepareContext(ctx, `INSERT INTO fund_info(code,name,type,updated_at) VALUES(?,?,?,?)
		ON CONFLICT(code) DO UPDATE SET name=excluded.name, type=excluded.type, updated_at=excluded.updated_at`)
	if err != nil {
		return err
	}
	defer st.Close()
	for _, f := range funds {
		if _, err := st.ExecContext(ctx, f.Code, f.Name, f.Type, ts(now)); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.names.invalidate()
	return nil
}

func (s *Store) FundInfoCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fund_info`).Scan(&n)
	return n, err
}

func (s *Store) SearchFunds(ctx context.Context, q string, limit int) ([]ds.FundInfo, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return []ds.FundInfo{}, nil
	}
	like := "%" + strings.NewReplacer("%", "", "_", "").Replace(q) + "%"
	rows, err := s.db.QueryContext(ctx, `SELECT code, name, COALESCE(type,'') FROM fund_info
		WHERE code LIKE ? OR name LIKE ? ORDER BY (code LIKE ?) DESC, code LIMIT ?`, q+"%", like, q+"%", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ds.FundInfo{}
	for rows.Next() {
		var f ds.FundInfo
		if err := rows.Scan(&f.Code, &f.Name, &f.Type); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// WatchFund / UnwatchFund 维护自选场外基金，同时同步至统一自选表 stock_watch(kind='ofund')。
func (s *Store) WatchFund(ctx context.Context, code string, now time.Time) error {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO fund_watch(code,added_at) VALUES(?,?) ON CONFLICT(code) DO NOTHING`, code, ts(now)); err != nil {
		return err
	}
	_ = s.WatchStock(ctx, SecOFund, code, now)
	return nil
}

func (s *Store) UnwatchFund(ctx context.Context, code string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM fund_watch WHERE code=?`, code); err != nil {
		return err
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM stock_watch WHERE kind=? AND code=?`, SecOFund, code)
	return nil
}

type WatchedFund struct {
	ds.FundInfo
	First   string  `json:"first"`
	Last    string  `json:"last"`
	Count   int     `json:"count"`
	NAV     float64 `json:"nav"`
	AccNAV  float64 `json:"accNav"`
	AddedAt string  `json:"addedAt"`
}

func (s *Store) WatchedFunds(ctx context.Context) ([]WatchedFund, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT w.code, COALESCE(i.name,''), COALESCE(i.type,''), w.added_at
		FROM fund_watch w LEFT JOIN fund_info i ON i.code=w.code ORDER BY w.added_at`)
	if err != nil {
		return nil, err
	}
	out := []WatchedFund{}
	for rows.Next() {
		var f WatchedFund
		if err := rows.Scan(&f.Code, &f.Name, &f.Type, &f.AddedAt); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := range out {
		var first, last sql.NullInt64
		var cnt int
		_ = s.duckRead.QueryRowContext(ctx, `SELECT MIN(d), MAX(d), COUNT(*) FROM fund_nav WHERE code=?`, out[i].Code).Scan(&first, &last, &cnt)
		out[i].Count = cnt
		if first.Valid && first.Int64 > 0 {
			out[i].First = intDate(int(first.Int64))
			out[i].Last = intDate(int(last.Int64))
			_ = s.duckRead.QueryRowContext(ctx, `SELECT nav, acc_nav FROM fund_nav WHERE code=? ORDER BY d DESC LIMIT 1`, out[i].Code).Scan(&out[i].NAV, &out[i].AccNAV)
		}
	}
	return out, nil
}

func (s *Store) SaveFundNAV(ctx context.Context, code, source string, navs []ds.FundNAV) error {
	if len(navs) == 0 {
		return nil
	}
	dedup := make([]ds.FundNAV, 0, len(navs))
	pos := make(map[int]int, len(navs))
	for _, n := range navs {
		d := dateInt(n.Date)
		if idx, ok := pos[d]; ok {
			dedup[idx] = n
		} else {
			pos[d] = len(dedup)
			dedup = append(dedup, n)
		}
	}

	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()

	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	const chunk = 500
	for i := 0; i < len(dedup); i += chunk {
		part := dedup[i:min(i+chunk, len(dedup))]
		var sb strings.Builder
		sb.WriteString(`INSERT INTO fund_nav(code,d,nav,acc_nav,source) VALUES `)
		args := make([]any, 0, len(part)*5)
		for j, n := range part {
			if j > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(`(?,?,?,?,?)`)
			args = append(args, code, dateInt(n.Date), n.NAV, n.AccNAV, source)
		}
		sb.WriteString(` ON CONFLICT(code,d) DO UPDATE SET nav=excluded.nav, acc_nav=excluded.acc_nav, source=excluded.source`)
		if _, err := tx.ExecContext(ctx, sb.String(), args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) FundNAV(ctx context.Context, code string) ([]ds.FundNAV, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT d, nav, acc_nav FROM fund_nav WHERE code=? ORDER BY d`, code)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ds.FundNAV{}
	for rows.Next() {
		var d int
		var n ds.FundNAV
		if err := rows.Scan(&d, &n.NAV, &n.AccNAV); err != nil {
			return nil, err
		}
		n.Date = intDate(d)
		out = append(out, n)
	}
	return out, rows.Err()
}
