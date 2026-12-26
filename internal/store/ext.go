package store

import (
	"context"
	"database/sql"

	ds "market-thermometer/internal/datasource"
)

// sanitizeStockDailyExt 修正历史扩展表中与不复权收盘价矛盾的高低价。
func (s *Store) sanitizeStockDailyExt() error {
	const name = "stock_daily_ext_ohlc_v1"
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	var applied int
	if err := s.duck.QueryRow(`SELECT COUNT(*) FROM analytical_migration WHERE name=?`, name).Scan(&applied); err != nil || applied > 0 {
		return err
	}
	tx, err := s.duck.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`WITH bounds AS (
		SELECT e.code, e.d,
			CASE WHEN e.open > b.close THEN e.open ELSE b.close END AS upper_price,
			CASE WHEN e.open > 0 AND e.open < b.close THEN e.open ELSE b.close END AS lower_price
		FROM stock_daily_ext e JOIN stock_bar b ON e.code=b.code AND e.d=b.d
		WHERE b.close > 0
	)
	UPDATE stock_daily_ext AS e SET
		high=CASE WHEN e.high < bounds.upper_price THEN bounds.upper_price ELSE e.high END,
		low=CASE WHEN e.low > bounds.lower_price AND e.low > 0 THEN bounds.lower_price ELSE e.low END
	FROM bounds WHERE e.code=bounds.code AND e.d=bounds.d AND
		(e.high < bounds.upper_price OR (e.low > bounds.lower_price AND e.low > 0))`)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO analytical_migration(name) VALUES (?)`, name); err != nil {
		return err
	}
	return tx.Commit()
}

func np(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

// stockExtBounds 共用写入与读取的价格边界，保留缺失的低价（0）。
func stockExtBounds() (string, string) {
	greatest, least := "GREATEST", "LEAST"
	if AnalyticalEngine != "duckdb" {
		greatest, least = "MAX", "MIN"
	}
	high := greatest + `(COALESCE(e.high,0),COALESCE(e.open,0),COALESCE(b.close,0))`
	low := `CASE WHEN e.low>0 THEN ` + least + `(e.low,
		CASE WHEN e.open>0 THEN e.open ELSE e.low END,
		CASE WHEN b.close>0 THEN b.close ELSE e.low END) ELSE COALESCE(e.low,0) END`
	return high, low
}

// SaveStockExt 写入扩展字段（DuckDB 列式表，同一天已有时覆盖，估值/市值为空保留原值）。
// 只写扩展、不动日线；与日线同批拉到的扩展字段请用 SaveStockBatch 一起提交。
func (s *Store) SaveStockExt(ctx context.Context, ext map[string][]ds.StockExt) error {
	return s.saveStockExt(ctx, ext, false)
}

// FillStockExtOHLC 只补“只有收盘价”的日子：本地有这一天的日线、扩展表里还没有开高低的才写，
// 已有开高低的不覆盖（盘后包写的精确成交量比日线接口按手取整的更准），本地没有日线的日子不写。
// 估值列沿用已有值。供补齐任务使用。
func (s *Store) FillStockExtOHLC(ctx context.Context, ext map[string][]ds.StockExt) error {
	return s.saveStockExt(ctx, ext, true)
}

func (s *Store) saveStockExt(ctx context.Context, ext map[string][]ds.StockExt, fillOnly bool) error {
	flat := flattenStockExt(ext)
	if len(flat) == 0 {
		return nil
	}
	minDay, _ := extRowsDateRange(flat)
	return s.writeMarketChanges(ctx, &minDay, func(tx *sql.Tx) error {
		minDay = -1
		return upsertStockExtTx(ctx, tx, flat, fillOnly, &minDay)
	}, nil)
}

type extRow struct {
	code string
	d    int
	e    ds.StockExt
}

// flattenStockExt 展平并去重（同一只同一天以后出现的为准）。
func flattenStockExt(ext map[string][]ds.StockExt) []extRow {
	var flat []extRow
	for code, rows := range ext {
		seen := make(map[int]int, len(rows))
		baseIdx := len(flat)
		for _, e := range rows {
			d := dateInt(e.Date)
			if pos, ok := seen[d]; ok {
				flat[baseIdx+pos] = extRow{code: code, d: d, e: e}
			} else {
				seen[d] = len(flat) - baseIdx
				flat = append(flat, extRow{code: code, d: d, e: e})
			}
		}
	}
	return flat
}

// positiveOrNil：来源不提供的成交额（例如腾讯日线）记为 NULL，不写 0，也不覆盖已有值。
func positiveOrNil(v float64) any {
	if v > 0 {
		return v
	}
	return nil
}

// upsertStockExtTx 在调用方的 DuckDB 事务里写入扩展字段：先批量写进临时表，再用一条语句联表 stock_bar
// （高低价防御修正要用收盘价）写入。逐块（每块几百行）联表时每条语句都要扫一遍千万行的日线，
// 一批 100 只、几十万行要好几分钟。
// fillOnly 时只写本地有日线、且还没有开高低的日子（见 FillStockExtOHLC）。
func upsertStockExtTx(ctx context.Context, tx *sql.Tx, flat []extRow, fillOnly bool, day *int) error {
	if len(flat) == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE IF NOT EXISTS ext_stage (code TEXT, d INTEGER, open DOUBLE, high DOUBLE, low DOUBLE,
		volume DOUBLE, amount DOUBLE, pe_ttm DOUBLE, pb DOUBLE, total_mv DOUBLE, float_mv DOUBLE)`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM ext_stage`); err != nil {
		return err
	}
	rows := make([][]any, len(flat))
	for i, r := range flat {
		rows[i] = []any{r.code, r.d, r.e.Open, r.e.High, r.e.Low, r.e.Volume, positiveOrNil(r.e.Amount),
			np(r.e.PETTM), np(r.e.PB), np(r.e.TotalMV), np(r.e.FloatMV)}
	}
	// 字面量写入（只有代码、日期与数字）：DuckDB 绑定几十万个参数要几分钟。
	if err := bulkInsertLiteral(ctx, tx, `INSERT INTO ext_stage(code,d,open,high,low,volume,amount,pe_ttm,pb,total_mv,float_mv) VALUES `, rows, 0); err != nil {
		return err
	}
	high, low := stockExtBounds()
	// LEFT JOIN 的 stock_bar（约 1,800 万行）先按本批的代码与日期范围过滤再联：DuckDB 把 LEFT JOIN 的右表建成哈希表，
	// 临时表一侧又没有可推到大表上的条件，直接联会把整张 stock_bar 建成哈希表。实测（2026-12-19，主实例数据副本，DuckDB 1.4.5，
	// memory_limit 819–900MB）：一只 ETF 补 14 天或全市场一天 7,382 行，这一条语句都要 7–8 秒、内存峰值 1.5–1.9GB，
	// 2GB 容器被系统杀掉；加过滤后 0.5 秒、100MB 以内。fillOnly 是内连接（DuckDB 会把小的临时表当哈希表），实测不受影响。
	lo, hi := extRowsDateRange(flat)
	from := `ext_stage e LEFT JOIN (SELECT code, d, close FROM stock_bar WHERE d BETWEEN ? AND ? AND code IN (SELECT code FROM ext_stage)) b
		ON b.code=e.code AND b.d=e.d WHERE TRUE`
	args := []any{lo, hi}
	if fillOnly {
		from = `ext_stage e JOIN stock_bar b ON b.code=e.code AND b.d=e.d
		WHERE NOT EXISTS (SELECT 1 FROM stock_daily_ext x WHERE x.code=e.code AND x.d=e.d AND x.high>0)`
		args = nil
	}
	if _, err := changedDays(ctx, tx, day, `INSERT INTO stock_daily_ext(code,d,open,high,low,volume,amount,pe_ttm,pb,total_mv,float_mv)
		SELECT e.code,e.d,e.open,`+high+`,`+low+`,e.volume,e.amount,e.pe_ttm,e.pb,e.total_mv,e.float_mv
		FROM `+from+`
		ON CONFLICT(code,d) DO UPDATE SET open=excluded.open, high=excluded.high, low=excluded.low,
		volume=excluded.volume, amount=COALESCE(excluded.amount, stock_daily_ext.amount),
		pe_ttm=COALESCE(excluded.pe_ttm, stock_daily_ext.pe_ttm), pb=COALESCE(excluded.pb, stock_daily_ext.pb),
		total_mv=COALESCE(excluded.total_mv, stock_daily_ext.total_mv), float_mv=COALESCE(excluded.float_mv, stock_daily_ext.float_mv)
		WHERE stock_daily_ext.open IS DISTINCT FROM excluded.open OR stock_daily_ext.high IS DISTINCT FROM excluded.high
		OR stock_daily_ext.low IS DISTINCT FROM excluded.low OR stock_daily_ext.volume IS DISTINCT FROM excluded.volume
		OR (excluded.amount IS NOT NULL AND stock_daily_ext.amount IS DISTINCT FROM excluded.amount)
		OR (excluded.pe_ttm IS NOT NULL AND stock_daily_ext.pe_ttm IS DISTINCT FROM excluded.pe_ttm)
		OR (excluded.pb IS NOT NULL AND stock_daily_ext.pb IS DISTINCT FROM excluded.pb)
		OR (excluded.total_mv IS NOT NULL AND stock_daily_ext.total_mv IS DISTINCT FROM excluded.total_mv)
		OR (excluded.float_mv IS NOT NULL AND stock_daily_ext.float_mv IS DISTINCT FROM excluded.float_mv)
		RETURNING d`, args...); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM ext_stage`)
	return err
}

// extRowsDateRange 返回本批扩展行的最早与最晚日期（YYYYMMDD 整数），用来过滤联表的大表。
func extRowsDateRange(flat []extRow) (int, int) {
	lo, hi := flat[0].d, flat[0].d
	for _, r := range flat[1:] {
		lo, hi = min(lo, r.d), max(hi, r.d)
	}
	return lo, hi
}

func (s *Store) StockExt(ctx context.Context, code string) ([]ds.StockExt, error) {
	return s.StockExtAfter(ctx, code, "")
}

// StockExtAfter 同 StockExt，只取 after（YYYY-MM-DD，不含；空串表示全部）之后的行。
func (s *Store) StockExtAfter(ctx context.Context, code, after string) ([]ds.StockExt, error) {
	high, low := stockExtBounds()
	// 只有估值、没有开高低的行（日线来源不带扩展字段，估值推算补的行）高价返回 0：调用方按“没有 OHLC”处理。
	rows, err := s.duckRead.QueryContext(ctx, `SELECT e.d,COALESCE(e.open,0),CASE WHEN e.open IS NULL AND e.high IS NULL THEN 0 ELSE `+high+` END,`+low+`,COALESCE(e.volume,0),COALESCE(e.amount,0),
		e.pe_ttm,e.pb,e.total_mv,e.float_mv FROM stock_daily_ext e LEFT JOIN stock_bar b ON b.code=e.code AND b.d=e.d
		WHERE e.code=? AND e.d>? ORDER BY e.d`, code, dateInt(after))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ds.StockExt
	for rows.Next() {
		var d int
		var e ds.StockExt
		var pe, pb, tmv, fmv sql.NullFloat64
		if err := rows.Scan(&d, &e.Open, &e.High, &e.Low, &e.Volume, &e.Amount, &pe, &pb, &tmv, &fmv); err != nil {
			return nil, err
		}
		e.Date = intDate(d)
		e.PETTM, e.PB, e.TotalMV, e.FloatMV = nptr(pe), nptr(pb), nptr(tmv), nptr(fmv)
		out = append(out, e)
	}
	return out, rows.Err()
}

func nptr(x sql.NullFloat64) *float64 {
	if !x.Valid {
		return nil
	}
	v := x.Float64
	return &v
}

func (s *Store) ExtStats(ctx context.Context) (codes, rows int, first, last string, err error) {
	var a, b sql.NullInt64
	err = s.duckRead.QueryRowContext(ctx, `SELECT COUNT(DISTINCT code), COUNT(*), MIN(d), MAX(d) FROM stock_daily_ext`).Scan(&codes, &rows, &a, &b)
	if a.Valid {
		first, last = intDate(int(a.Int64)), intDate(int(b.Int64))
	}
	return
}

// ExtCoveredFrom 返回估值扩展字段已覆盖到 from 之后首根日线的股票。只有开高低收、没有 PE / PB 的行
// （例如 tdx 日常同步写入的）不算覆盖，否则这些股票会被回填永久跳过。
func (s *Store) ExtCoveredFrom(ctx context.Context, from string) (map[string]bool, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT e.code
		FROM (SELECT code, MIN(d) AS m FROM stock_daily_ext WHERE pe_ttm IS NOT NULL OR pb IS NOT NULL GROUP BY code) e
		JOIN (SELECT code, MIN(d) AS mb FROM stock_bar WHERE d >= ? GROUP BY code) b ON e.code = b.code
		WHERE e.m <= b.mb`, dateInt(from))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out[c] = true
	}
	return out, rows.Err()
}

// StockKlineTail 先截日线再按日期对齐开高低量。只有更早日期有扩展数据时，仍需返回等长空列。
func (s *Store) StockKlineTail(ctx context.Context, code string, n int) ([]ds.StockBar, []ds.StockExt, error) {
	high, low := stockExtBounds()
	rows, err := s.duckRead.QueryContext(ctx, `SELECT b.d, b.close, COALESCE(e.open,0),
		CASE WHEN e.open IS NULL AND e.high IS NULL THEN 0 ELSE `+high+` END,`+low+`,COALESCE(e.volume,0),
		EXISTS (SELECT 1 FROM stock_daily_ext WHERE code=?)
		FROM (SELECT d, close FROM stock_bar WHERE code=? AND d>0 ORDER BY d DESC LIMIT ?) b
		LEFT JOIN stock_daily_ext e ON e.code=? AND e.d=b.d ORDER BY b.d`, code, code, n, code)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var bars []ds.StockBar
	var ext []ds.StockExt
	for rows.Next() {
		var d int
		var b ds.StockBar
		var e ds.StockExt
		var hasExt bool
		if err := rows.Scan(&d, &b.Close, &e.Open, &e.High, &e.Low, &e.Volume, &hasExt); err != nil {
			return nil, nil, err
		}
		b.Date = intDate(d)
		bars = append(bars, b)
		if hasExt {
			e.Date = b.Date
			ext = append(ext, e)
		}
	}
	return bars, ext, rows.Err()
}
