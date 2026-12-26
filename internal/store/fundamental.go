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
	if len(items) == 0 {
		return nil
	}
	day := 0
	return s.writeMarketChanges(ctx, &day, func(tx *sql.Tx) error {
		day = -1
		if err := earlierPublication(ctx, tx, values, false, &day); err != nil {
			return err
		}
		return bulkUpsert(ctx, tx, `INSERT INTO stock_fundamental(code,report_date,published_at,roe,net_profit_yoy,rev_yoy,div_yield_ttm,debt_ratio,updated_at) VALUES `,
			` ON CONFLICT(code,report_date) DO UPDATE SET published_at=excluded.published_at,
			roe=excluded.roe,net_profit_yoy=excluded.net_profit_yoy,rev_yoy=excluded.rev_yoy,
			div_yield_ttm=excluded.div_yield_ttm,debt_ratio=excluded.debt_ratio, updated_at=excluded.updated_at, source='' WHERE `+fundamentalChange, 9, values, duckBulkChunk, &day)
	}, nil)
}

// RETURNING 只能拿到新公告日。公告日后移时，从旧公告日起的截面也会变化。
func earlierPublication(ctx context.Context, tx *sql.Tx, values [][]any, tdx bool, day *int) error {
	dates := make([][]any, len(values))
	for i, v := range values {
		dates[i] = v[:3]
	}
	filter := ""
	if tdx {
		filter = " AND f.source='tdx'"
	}
	return bulkUpsert(ctx, tx, `WITH incoming(code,period,pub) AS (VALUES `,
		`) SELECT CAST(REPLACE(COALESCE(NULLIF(f.published_at,''),f.report_date),'-','') AS INTEGER)
        FROM stock_fundamental f JOIN incoming i ON f.code=i.code AND f.report_date=i.period
        WHERE COALESCE(NULLIF(f.published_at,''),f.report_date)<COALESCE(NULLIF(i.pub,''),i.period)`+filter,
		3, dates, duckBulkChunk, day)
}

// 财报以公布日为准，刷新抓取时间不影响历史。
const fundamentalChange = `(
	stock_fundamental.published_at IS DISTINCT FROM excluded.published_at
	OR stock_fundamental.roe IS DISTINCT FROM excluded.roe OR stock_fundamental.net_profit_yoy IS DISTINCT FROM excluded.net_profit_yoy
	OR stock_fundamental.rev_yoy IS DISTINCT FROM excluded.rev_yoy OR stock_fundamental.debt_ratio IS DISTINCT FROM excluded.debt_ratio
	OR stock_fundamental.div_yield_ttm IS DISTINCT FROM excluded.div_yield_ttm OR stock_fundamental.source IS DISTINCT FROM excluded.source)
	RETURNING CAST(REPLACE(COALESCE(NULLIF(published_at,''),report_date),'-','') AS INTEGER)`

// writeDuckBatch 在投研主库写锁与单事务内执行一批写入。
func (s *Store) writeDuckBatch(ctx context.Context, fn func(*sql.Tx) error) error {
	day := -1
	return s.writeMarketChanges(ctx, &day, fn, nil)
}

// SaveCashDividends 按除息日去重。已有正式报告的分红不再写入未确认值。
// 日线源会重复附带历年分红，只把实际变化的除息日计入历史版本。
func (s *Store) SaveCashDividends(ctx context.Context, items []ds.CashDividend) error {
	if len(items) == 0 {
		return nil
	}
	type key struct{ code, ex, report string }
	values := map[key]float64{}
	codes := map[string]bool{}
	confirmed := map[key]bool{}
	for _, d := range items {
		codes[d.Code] = true
		values[key{d.Code, d.ExDate, d.ReportDate}] = d.CashPerShare
		if d.ReportDate != "" {
			confirmed[key{d.Code, d.ExDate, ""}] = true
		}
	}
	for k := range confirmed {
		delete(values, k)
	}
	day := 0
	return s.writeMarketChanges(ctx, &day, func(tx *sql.Tx) error {
		args := make([]any, 0, len(codes))
		for code := range codes {
			args = append(args, code)
		}
		rows, err := tx.QueryContext(ctx, `SELECT code,ex_date,report_date,cash_per_share FROM stock_cash_dividend WHERE code IN (?`+strings.Repeat(",?", len(args)-1)+")", args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		var replaced []any
		day = -1
		note := func(ex string) {
			if d := dateInt(ex); day < 0 || d < day {
				day = d
			}
		}
		for rows.Next() {
			var k key
			var cash float64
			if err := rows.Scan(&k.code, &k.ex, &k.report, &cash); err != nil {
				return err
			}
			if k.report != "" {
				delete(values, key{k.code, k.ex, ""})
			} else if confirmed[k] {
				replaced = append(replaced, k.code+"|"+k.ex)
				note(k.ex)
			}
			if v, ok := values[k]; ok && cash == v {
				delete(values, k)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for start := 0; start < len(replaced); start += duckBulkChunk {
			part := replaced[start:min(start+duckBulkChunk, len(replaced))]
			if _, err := tx.ExecContext(ctx, `DELETE FROM stock_cash_dividend WHERE report_date='' AND code||'|'||ex_date IN (`+
				strings.TrimSuffix(strings.Repeat("?,", len(part)), ",")+`)`, part...); err != nil {
				return err
			}
		}
		changed := make([][]any, 0, len(values))
		for k, cash := range values {
			note(k.ex)
			changed = append(changed, []any{k.code, k.ex, k.report, cash})
		}
		return bulkUpsert(ctx, tx, `INSERT INTO stock_cash_dividend(code,ex_date,report_date,cash_per_share) VALUES `,
			` ON CONFLICT(code,ex_date,report_date) DO UPDATE SET cash_per_share=excluded.cash_per_share`, 4, changed, duckBulkChunk)
	}, nil)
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
