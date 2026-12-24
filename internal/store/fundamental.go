package store

import (
	"context"
	"database/sql"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
)

func (s *Store) SaveFundamentals(ctx context.Context, items []ds.Fundamental, now time.Time) error {
	// 同批按主键 (code, report_date) 去重保留最后一条：多行 VALUES 同一语句内重复主键会报错。
	updated := ts(now)
	pos := make(map[[2]string]int, len(items))
	values := make([][]any, 0, len(items))
	for _, item := range items {
		row := []any{item.Code, item.ReportDate, item.Published, np(item.ROE), np(item.ProfitYoY), np(item.RevenueYoY), np(item.DivYieldTTM), np(item.DebtRatio), updated}
		key := [2]string{item.Code, item.ReportDate}
		if i, ok := pos[key]; ok {
			values[i] = row
			continue
		}
		pos[key] = len(values)
		values = append(values, row)
	}
	if err := s.writeDuckBatch(ctx, func(tx *sql.Tx) error {
		return bulkUpsert(ctx, tx, `INSERT INTO stock_fundamental(code,report_date,published_at,roe,net_profit_yoy,rev_yoy,div_yield_ttm,debt_ratio,updated_at) VALUES `,
			` ON CONFLICT(code,report_date) DO UPDATE SET published_at=excluded.published_at,
			roe=excluded.roe,net_profit_yoy=excluded.net_profit_yoy,rev_yoy=excluded.rev_yoy,
			div_yield_ttm=excluded.div_yield_ttm,debt_ratio=excluded.debt_ratio, updated_at=excluded.updated_at, source=''`, 9, values, duckBulkChunk)
	}); err != nil {
		return err
	}
	return s.bumpScreenerDataVersion(ctx, 0)
}

// writeDuckBatch 在投研主库写锁与单事务内执行一批写入。
func (s *Store) writeDuckBatch(ctx context.Context, fn func(*sql.Tx) error) error {
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// SaveCashDividends 写入现金分红。同一 (code, ex_date) 的「已确认」（带 report_date）记录取代未确认（report_date 为空）
// 记录：批内先归并，再批量删除库中被确认取代的未确认行、批量 upsert 确认行，
// 未确认行仅在库中不存在对应确认行时写入（与逐行写入的最终结果一致）。
func (s *Store) SaveCashDividends(ctx context.Context, items []ds.CashDividend) error {
	type exKey struct{ code, ex string }
	confirmed := map[exKey]bool{}
	for _, item := range items {
		if item.ReportDate != "" {
			confirmed[exKey{item.Code, item.ExDate}] = true
		}
	}
	confirmedPos := map[[3]string]int{}
	pendingPos := map[exKey]int{}
	var confirmedRows, pendingRows [][]any
	for _, item := range items {
		key := exKey{item.Code, item.ExDate}
		if item.ReportDate != "" {
			row := []any{item.Code, item.ExDate, item.ReportDate, item.CashPerShare}
			pk := [3]string{item.Code, item.ExDate, item.ReportDate}
			if i, ok := confirmedPos[pk]; ok {
				confirmedRows[i] = row
			} else {
				confirmedPos[pk] = len(confirmedRows)
				confirmedRows = append(confirmedRows, row)
			}
			continue
		}
		if confirmed[key] {
			continue // 同批已有确认记录
		}
		row := []any{item.Code, item.ExDate, item.CashPerShare}
		if i, ok := pendingPos[key]; ok {
			pendingRows[i] = row
		} else {
			pendingPos[key] = len(pendingRows)
			pendingRows = append(pendingRows, row)
		}
	}
	replaced := make([]any, 0, len(confirmed))
	for key := range confirmed {
		replaced = append(replaced, key.code+"|"+key.ex)
	}
	if err := s.writeDuckBatch(ctx, func(tx *sql.Tx) error {
		for start := 0; start < len(replaced); start += duckBulkChunk {
			part := replaced[start:min(start+duckBulkChunk, len(replaced))]
			if _, err := tx.ExecContext(ctx, `DELETE FROM stock_cash_dividend WHERE report_date='' AND code||'|'||ex_date IN (`+
				strings.TrimSuffix(strings.Repeat("?,", len(part)), ",")+`)`, part...); err != nil {
				return err
			}
		}
		if err := bulkUpsert(ctx, tx, `INSERT INTO stock_cash_dividend(code,ex_date,report_date,cash_per_share) VALUES `,
			` ON CONFLICT(code,ex_date,report_date) DO UPDATE SET cash_per_share=excluded.cash_per_share`, 4, confirmedRows, duckBulkChunk); err != nil {
			return err
		}
		prefix, suffix := pendingDividendUpsertSQL()
		return bulkUpsert(ctx, tx, prefix, suffix, 3, pendingRows, duckBulkChunk)
	}); err != nil {
		return err
	}
	return s.bumpScreenerDataVersion(ctx, 0)
}

// pendingDividendUpsertSQL 返回「未确认分红」批量写入语句的前后缀（中间由 bulkUpsert 填入 VALUES 元组）。
// DuckDB 保持原有的派生表列别名写法 (VALUES …) v(…)；SQLite 不支持该写法，改用等价的 CTE 列别名。
func pendingDividendUpsertSQL() (prefix, suffix string) {
	const body = ` WHERE NOT EXISTS (SELECT 1 FROM stock_cash_dividend d WHERE d.code=v.code AND d.ex_date=v.ex_date AND d.report_date <> '')
			ON CONFLICT(code,ex_date,report_date) DO UPDATE SET cash_per_share=excluded.cash_per_share`
	if duckDialect() {
		return `INSERT INTO stock_cash_dividend(code,ex_date,report_date,cash_per_share)
			SELECT v.code, v.ex_date, '', v.cash FROM (VALUES `,
			`) v(code, ex_date, cash)` + body
	}
	return `WITH v(code, ex_date, cash) AS (VALUES `,
		`) INSERT INTO stock_cash_dividend(code,ex_date,report_date,cash_per_share)
			SELECT v.code, v.ex_date, '', v.cash FROM v` + body
}

func (s *Store) FundamentalCodes(ctx context.Context, reportDate string) (map[string]bool, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT DISTINCT code FROM stock_fundamental WHERE (?='' OR report_date=?)`, reportDate, reportDate)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	codes := make(map[string]bool)
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return nil, err
		}
		codes[code] = true
	}
	return codes, rows.Err()
}

func (s *Store) LatestDividendDate(ctx context.Context) (string, error) {
	var date string
	err := s.duckRead.QueryRowContext(ctx, `SELECT coalesce(max(ex_date),'') FROM stock_cash_dividend`).Scan(&date)
	return date, err
}

func (s *Store) FundamentalsForStock(ctx context.Context, code string) ([]ds.Fundamental, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT code,report_date,published_at,roe,net_profit_yoy,rev_yoy,div_yield_ttm,debt_ratio FROM stock_fundamental
		WHERE code=? ORDER BY published_at,report_date`, code)
	if err != nil {
		return nil, err
	}
	return scanFundamentals(rows)
}

func (s *Store) fundamentalsAt(ctx context.Context, date string) (map[string]ds.Fundamental, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT code,report_date,published_at,roe,net_profit_yoy,rev_yoy,div_yield_ttm,debt_ratio FROM (
		SELECT *, ROW_NUMBER() OVER(PARTITION BY code ORDER BY report_date DESC) AS rn FROM stock_fundamental WHERE published_at < ?
	) q WHERE rn=1`, date)
	if err != nil {
		return nil, err
	}
	items, err := scanFundamentals(rows)
	if err != nil {
		return nil, err
	}
	out := map[string]ds.Fundamental{}
	for _, item := range items {
		out[item.Code] = item
	}
	return out, nil
}

func scanFundamentals(rows *sql.Rows) ([]ds.Fundamental, error) {
	defer rows.Close()
	var items []ds.Fundamental
	for rows.Next() {
		var row ds.Fundamental
		if err := rows.Scan(&row.Code, &row.ReportDate, &row.Published, &row.ROE, &row.ProfitYoY, &row.RevenueYoY, &row.DivYieldTTM, &row.DebtRatio); err != nil {
			return nil, err
		}
		items = append(items, row)
	}
	return items, rows.Err()
}

func (s *Store) CashDividendsForStock(ctx context.Context, code string) ([]ds.CashDividend, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT ex_date,cash_per_share FROM stock_cash_dividend WHERE code=? ORDER BY ex_date`, code)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []ds.CashDividend
	for rows.Next() {
		var row ds.CashDividend
		if err := rows.Scan(&row.ExDate, &row.CashPerShare); err != nil {
			return nil, err
		}
		items = append(items, row)
	}
	return items, rows.Err()
}

// migrateFundamentalSource 给 stock_fundamental 加来源列：” 为东财 / 导入（以它为准），'tdx' 为通达信专业财务数据推算
// （只补东财没有的报告期，东财同步到同一报告期时覆盖）。两种分析库引擎都支持 pragma_table_info 与 ADD COLUMN。
func (s *Store) migrateFundamentalSource() error {
	var count int
	if err := s.duck.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('stock_fundamental') WHERE name='source'`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	_, err := s.duck.Exec(`ALTER TABLE stock_fundamental ADD COLUMN source TEXT DEFAULT ''`) // DuckDB 不支持 ADD COLUMN 带 NOT NULL
	return err
}
