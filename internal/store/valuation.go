package store

import (
	"context"
	"database/sql"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/valuation"
)

// 个股估值原料与结果（V-D）：stock_share（股本变迁）、stock_fin_report（按报告期的财报摘要，带公告日）、
// fin_file（已入库的财报文件及其哈希，用于增量下载）；计算结果只写 stock_daily_ext 的估值四列。

const (
	shareKindRecord = 0 // 股本记录（变动后的绝对值）
	shareKindBonus  = 1 // 送转 / 配股除权事件（比例）
)

// SaveShareChanges 整体替换给定股票的股本记录（数据源每次给出完整记录）：先按主键 upsert，再删掉新记录里没有的旧行。
// 不用“先删后插”：DuckDB 同一事务里删除后再插入相同主键会报主键冲突。
func (s *Store) SaveShareChanges(ctx context.Context, shares map[string][]ds.ShareChange) error {
	if len(shares) == 0 {
		return nil
	}
	codes := make([]string, 0, len(shares))
	var rows [][]any
	for code, list := range shares {
		codes = append(codes, code)
		pos := map[[2]int]int{}
		for _, c := range list {
			d := dateInt(c.Date)
			if d == 0 {
				continue
			}
			var row []any
			kind := shareKindRecord
			switch {
			case c.Bonus > 0:
				kind = shareKindBonus
				row = []any{code, d, kind, nil, nil, c.Bonus}
			case c.Total > 0:
				row = []any{code, d, kind, c.Total, c.Float, nil}
			default:
				continue
			}
			key := [2]int{d, kind}
			if i, ok := pos[key]; ok { // 同一天同类多条：保留最后一条（变动后的最终值）
				rows[i] = row
				continue
			}
			pos[key] = len(rows)
			rows = append(rows, row)
		}
	}
	slices.Sort(codes)
	keep := make(map[shareKey]bool, len(rows))
	for _, r := range rows {
		keep[shareKey{r[0].(string), r[1].(int), r[2].(int)}] = true
	}
	err := s.writeDuckBatch(ctx, func(tx *sql.Tx) error {
		if err := bulkUpsert(ctx, tx, `INSERT INTO stock_share(code,d,kind,total_shares,float_shares,bonus) VALUES `,
			` ON CONFLICT(code,d,kind) DO UPDATE SET total_shares=excluded.total_shares, float_shares=excluded.float_shares, bonus=excluded.bonus`,
			6, rows, duckBulkChunk); err != nil {
			return err
		}
		var stale []shareKey
		for part := range slices.Chunk(codes, 400) {
			args := make([]any, len(part))
			for i, c := range part {
				args[i] = c
			}
			rs, err := tx.QueryContext(ctx, `SELECT code, d, kind FROM stock_share WHERE code IN (`+placeholders(len(part))+`)`, args...)
			if err != nil {
				return err
			}
			for rs.Next() {
				var k shareKey
				if err := rs.Scan(&k.code, &k.d, &k.kind); err != nil {
					rs.Close()
					return err
				}
				if !keep[k] {
					stale = append(stale, k)
				}
			}
			rs.Close()
			if err := rs.Err(); err != nil {
				return err
			}
		}
		for _, k := range stale { // 数据源撤掉的记录，很少见
			if _, err := tx.ExecContext(ctx, `DELETE FROM stock_share WHERE code=? AND d=? AND kind=?`, k.code, k.d, k.kind); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.shareGen.Add(1)
	}
	return err
}

// ShareGeneration 在股本提交成功后递增。
func (s *Store) ShareGeneration() uint64 { return s.shareGen.Load() }

type shareKey struct {
	code    string
	d, kind int
}

// ShareCodes 返回已有股本记录的股票。
func (s *Store) ShareCodes(ctx context.Context) (map[string]bool, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT DISTINCT code FROM stock_share`)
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

// FinFileState 是一个已入库财报文件的哈希与入库时间。
type FinFileState struct {
	Hash     string
	SyncedAt time.Time
}

// FinFiles 返回已入库的财报文件（文件名 → 哈希与入库时间）。
func (s *Store) FinFiles(ctx context.Context) (map[string]FinFileState, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT name, hash, synced_at FROM fin_file`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]FinFileState{}
	for rows.Next() {
		var n, h, at string
		if err := rows.Scan(&n, &h, &at); err != nil {
			return nil, err
		}
		t, _ := time.Parse(time.RFC3339, at)
		out[n] = FinFileState{Hash: h, SyncedAt: t}
	}
	return out, rows.Err()
}

// SaveFinFile 写入一个报告期文件的全部财报摘要（同一股票同一报告期覆盖），并记下文件哈希。
func (s *Store) SaveFinFile(ctx context.Context, f ds.FinFile, reports []ds.FinReport, now time.Time) error {
	pos := map[[2]any]int{}
	rows := make([][]any, 0, len(reports))
	for _, r := range reports {
		p := dateInt(r.Period)
		if p == 0 || r.Code == "" {
			continue
		}
		row := []any{r.Code, p, r.Published, np(r.NetProfitParent), np(r.EquityParent), np(r.TotalShares)}
		key := [2]any{r.Code, p}
		if i, ok := pos[key]; ok {
			rows[i] = row
			continue
		}
		pos[key] = len(rows)
		rows = append(rows, row)
	}
	funds := finFundamentalRows(reports, now)
	err := s.writeDuckBatch(ctx, func(tx *sql.Tx) error {
		if err := markReportChanges(ctx, tx, rows, dateInt(now.In(ds.Shanghai).Format(time.DateOnly))); err != nil {
			return err
		}
		// 财务指标：只补东财（source=''）没有的报告期；已是通达信来源的行随文件更新。
		if err := bulkUpsert(ctx, tx, `INSERT INTO stock_fundamental(code,report_date,published_at,roe,net_profit_yoy,rev_yoy,div_yield_ttm,debt_ratio,updated_at,source) VALUES `,
			` ON CONFLICT(code,report_date) DO UPDATE SET published_at=excluded.published_at, roe=excluded.roe,
			net_profit_yoy=excluded.net_profit_yoy, rev_yoy=excluded.rev_yoy, debt_ratio=excluded.debt_ratio, updated_at=excluded.updated_at
			WHERE COALESCE(stock_fundamental.source, '') = 'tdx'`, 10, funds, duckBulkChunk); err != nil {
			return err
		}
		if err := bulkUpsert(ctx, tx, `INSERT INTO stock_fin_report(code,period,published,np_parent,equity_parent,total_shares) VALUES `,
			` ON CONFLICT(code,period) DO UPDATE SET published=excluded.published, np_parent=excluded.np_parent,
			equity_parent=excluded.equity_parent, total_shares=excluded.total_shares`, 6, rows, duckBulkChunk); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO fin_file(name,period,hash,rows,synced_at) VALUES (?,?,?,?,?)
			ON CONFLICT(name) DO UPDATE SET period=excluded.period, hash=excluded.hash, rows=excluded.rows, synced_at=excluded.synced_at`,
			f.Name, f.Period, f.Hash, len(rows), ts(now))
		return err
	})
	if err != nil || len(funds) == 0 {
		return err
	}
	return s.bumpScreenerDataVersion(ctx, 0)
}

// finFundamentalRows 把财报摘要里的财务指标转成 stock_fundamental 行（来源 tdx）。公告日缺失时用法定披露截止日，
// 与估值计算同一口径（公告日当天不可用）。四项指标都没有的跳过。
func finFundamentalRows(reports []ds.FinReport, now time.Time) [][]any {
	pos := map[[2]string]int{}
	var out [][]any
	for _, r := range reports {
		if r.Code == "" || dateInt(r.Period) == 0 || (r.ROE == nil && r.ProfitYoY == nil && r.RevenueYoY == nil && r.DebtRatio == nil) {
			continue
		}
		pub := intDate(valuation.EffectiveDate(r.Period, r.Published))
		row := []any{r.Code, r.Period, pub, np(r.ROE), np(r.ProfitYoY), np(r.RevenueYoY), nil, np(r.DebtRatio), ts(now), "tdx"}
		key := [2]string{r.Code, r.Period}
		if i, ok := pos[key]; ok {
			out[i] = row
			continue
		}
		pos[key] = len(out)
		out = append(out, row)
	}
	return out
}

// FinReportStats 返回已入库财报的股票数与最新报告期。
func (s *Store) FinReportStats(ctx context.Context) (codes int, latest string, err error) {
	var p sql.NullInt64
	err = s.duckRead.QueryRowContext(ctx, `SELECT COUNT(DISTINCT code), MAX(period) FROM stock_fin_report`).Scan(&codes, &p)
	if p.Valid && p.Int64 > 0 {
		latest = intDate(int(p.Int64))
	}
	return
}

// ValuationTarget 是一只股票的估值进度：最后一根日线与最后一天有估值（总市值）的日期（YYYYMMDD，0 为没有）。
type ValuationTarget struct {
	Code             string
	LastBar, LastVal int
	LatestDay        int   // 已按本次版本单独计算的最新交易日，仍须重算历史
	DirtyAfter       int   // 实际可用日，次日起重算，0 为升级后全量
	Revision         int64 // 非零表示尚有未计算的财报
}

// ValuationTargets 返回 from 之后有日线的股票（只含 A 股，不含场内基金）及其估值进度，按代码排序。
func (s *Store) ValuationTargets(ctx context.Context, from string) ([]ValuationTarget, error) {
	var bars, vals map[string]int
	var err error
	if duckDialect() {
		if bars, err = s.lastBarDaysSQL(ctx, dateInt(from)); err == nil {
			vals, err = s.lastValuationDaysSQL(ctx)
		}
	} else if bars, err = s.sqliteScan().lastBarDays(ctx, dateInt(from)); err == nil {
		vals, err = s.sqliteScan().lastValuationDays(ctx, slices.Sorted(maps.Keys(bars)))
	}
	if err != nil {
		return nil, err
	}
	pending, err := s.duckRead.QueryContext(ctx, `SELECT code,after_day,revision,COALESCE(latest_day,0) FROM valuation_pending`)
	if err != nil {
		return nil, err
	}
	defer pending.Close()
	changed := map[string]ValuationTarget{}
	for pending.Next() {
		var t ValuationTarget
		if err := pending.Scan(&t.Code, &t.DirtyAfter, &t.Revision, &t.LatestDay); err != nil {
			return nil, err
		}
		changed[t.Code] = t
	}
	if err := pending.Err(); err != nil {
		return nil, err
	}
	maps.DeleteFunc(bars, func(code string, _ int) bool { return ds.KindOf(code) != ds.KindStock })
	out := make([]ValuationTarget, 0, len(bars))
	for c, d := range bars {
		t := changed[c]
		t.Code, t.LastBar, t.LastVal = c, d, vals[c]
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b ValuationTarget) int { return strings.Compare(a.Code, b.Code) })
	return out, nil
}

// lastValuationDaysSQL 返回每只证券最后一天有估值（总市值）的日期。
func (s *Store) lastValuationDaysSQL(ctx context.Context) (map[string]int, error) {
	return s.lastDaysSQL(ctx, `SELECT code, MAX(d) FROM stock_daily_ext WHERE total_mv IS NOT NULL GROUP BY code`)
}

// lastBarDaysSQL 返回 from（YYYYMMDD）起有日线的证券各自的最后一天。
func (s *Store) lastBarDaysSQL(ctx context.Context, from int) (map[string]int, error) {
	return s.lastDaysSQL(ctx, `SELECT code, MAX(d) FROM stock_bar WHERE d >= ? GROUP BY code`, from)
}

func (s *Store) lastDaysSQL(ctx context.Context, query string, args ...any) (map[string]int, error) {
	rows, err := s.duckRead.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var c string
		var d int
		if err := rows.Scan(&c, &d); err != nil {
			return nil, err
		}
		out[c] = d
	}
	return out, rows.Err()
}

// ValuationInputs 是一批股票的估值原料。
type ValuationInputs struct {
	Bars    map[string][]valuation.Bar
	Shares  map[string][]ds.ShareChange
	Reports map[string][]ds.FinReport
}

// LoadValuationInputs 读取一批股票 from（YYYYMMDD）起的不复权收盘价、全部股本记录与财报摘要。
func (s *Store) LoadValuationInputs(ctx context.Context, codes []string, from map[string]int) (*ValuationInputs, error) {
	out := &ValuationInputs{Bars: map[string][]valuation.Bar{}, Reports: map[string][]ds.FinReport{}}
	if len(codes) == 0 {
		return out, nil
	}
	args := make([]any, len(codes))
	minFrom := 0
	for i, c := range codes {
		args[i] = c
		if f := from[c]; i == 0 || f < minFrom {
			minFrom = f
		}
	}
	in := `code IN (` + placeholders(len(codes)) + `)`
	rows, err := s.duckRead.QueryContext(ctx, `SELECT code, d, close FROM stock_bar WHERE `+in+` AND d >= ? ORDER BY code, d`, append(slices.Clone(args), minFrom)...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var c string
		var b valuation.Bar
		if err := rows.Scan(&c, &b.D, &b.Close); err != nil {
			rows.Close()
			return nil, err
		}
		if b.D >= from[c] {
			out.Bars[c] = append(out.Bars[c], b)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out.Shares, err = s.loadShares(ctx, in, args...)
	if err != nil {
		return nil, err
	}
	rows, err = s.duckRead.QueryContext(ctx, `SELECT code,period,published,np_parent,equity_parent,total_shares,0 AS known_on
		FROM stock_fin_report f WHERE `+in+`
		AND NOT EXISTS(SELECT 1 FROM stock_fin_revision r WHERE r.code=f.code AND r.period=f.period)
		UNION ALL SELECT code,period,'',np_parent,equity_parent,total_shares,known_on FROM stock_fin_revision WHERE `+in+`
		ORDER BY code,period,known_on`, append(slices.Clone(args), args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c, pub string
		var p, known int
		var npv, eq, sh sql.NullFloat64
		if err := rows.Scan(&c, &p, &pub, &npv, &eq, &sh, &known); err != nil {
			return nil, err
		}
		out.Reports[c] = append(out.Reports[c], ds.FinReport{Code: c, Period: intDate(p), Published: pub, KnownOn: known,
			NetProfitParent: nptr(npv), EquityParent: nptr(eq), TotalShares: nptr(sh)})
	}
	return out, rows.Err()
}

// SaveValuation 写 stock_daily_ext 的估值四列（总市值、流通市值、PE(TTM)、PB）：已有行只更新这四列，空值照写为 NULL
// （例如转为亏损后 PE 清空），不动开高低与成交；没有扩展行的日子（日线来源不带扩展字段）插入只有估值的行。
// 返回写入的行数。
func (s *Store) SaveValuation(ctx context.Context, rows map[string][]valuation.Row) (int64, error) {
	return s.SaveComputedValuation(ctx, rows, nil)
}

// SaveComputedValuation 仅在估值落库成功时清理本次读取的版本，保留计算期间新到的财报。
func (s *Store) SaveComputedValuation(ctx context.Context, rows map[string][]valuation.Row, versions map[string]int64) (int64, error) {
	return s.saveValuation(ctx, rows, versions, nil)
}

// SaveLatestValuation 只推进最新截面，按版本保留历史重算任务。
func (s *Store) SaveLatestValuation(ctx context.Context, rows map[string][]valuation.Row, versions map[string]int64, resume map[string]int) (int64, error) {
	if resume == nil {
		resume = map[string]int{}
	}
	return s.saveValuation(ctx, rows, versions, resume)
}

func (s *Store) saveValuation(ctx context.Context, rows map[string][]valuation.Row, versions map[string]int64, resume map[string]int) (int64, error) {
	values := make([][]any, 0, 1024)
	for code, list := range rows {
		for _, r := range list {
			values = append(values, []any{code, r.D, np(r.PETTM), np(r.PB), np(r.TotalMV), np(r.FloatMV)})
		}
	}
	if len(values) == 0 {
		return 0, nil
	}
	var updated int64
	err := s.writeDuckBatch(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE IF NOT EXISTS valuation_stage (code TEXT, d INTEGER, pe DOUBLE, pb DOUBLE, tmv DOUBLE, fmv DOUBLE)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM valuation_stage`); err != nil {
			return err
		}
		if err := bulkUpsert(ctx, tx, `INSERT INTO valuation_stage(code,d,pe,pb,tmv,fmv) VALUES `, ``, 6, values, duckBulkChunk); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE stock_daily_ext SET pe_ttm=v.pe, pb=v.pb, total_mv=v.tmv, float_mv=v.fmv
			FROM valuation_stage v WHERE stock_daily_ext.code=v.code AND stock_daily_ext.d=v.d`)
		if err != nil {
			return err
		}
		updated, _ = res.RowsAffected()
		// 日线来源不带扩展字段（没有扩展行）的日子：只写估值，开高低与成交留空（读取时按“没有 OHLC”处理）。
		res, err = tx.ExecContext(ctx, `INSERT INTO stock_daily_ext(code,d,pe_ttm,pb,total_mv,float_mv)
			SELECT v.code, v.d, v.pe, v.pb, v.tmv, v.fmv FROM valuation_stage v
			WHERE v.tmv IS NOT NULL AND NOT EXISTS (SELECT 1 FROM stock_daily_ext e WHERE e.code=v.code AND e.d=v.d)`)
		if err != nil {
			return err
		}
		inserted, _ := res.RowsAffected()
		updated += inserted
		// 预写最新日时，把尚未补齐的区间留给正常增量流程。若期间又有财报入库，只提前起点，不覆盖新版本。
		if resume != nil {
			var pending [][]any
			for c, list := range rows {
				if d, ok := resume[c]; ok && len(list) > 0 {
					pending = append(pending, []any{c, d, 1})
				}
			}
			if err := queueValuation(ctx, tx, pending, false); err != nil {
				return err
			}
		}
		var conditions []string
		var args []any
		for c, list := range rows {
			if len(list) > 0 && versions[c] > 0 {
				conditions = append(conditions, "(code=? AND revision=?)")
				args = append(args, c, versions[c])
			}
		}
		if len(conditions) > 0 {
			stmt := `DELETE FROM valuation_pending WHERE `
			if resume != nil {
				stmt = `UPDATE valuation_pending SET latest_day=(SELECT MAX(d) FROM valuation_stage v WHERE v.code=valuation_pending.code) WHERE `
			}
			if _, err := tx.ExecContext(ctx, stmt+strings.Join(conditions, " OR "), args...); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM valuation_stage`)
		return err
	})
	if err != nil {
		return 0, err
	}
	minDay := math.MaxInt
	for _, v := range values {
		if d, ok := v[1].(int); ok {
			minDay = min(minDay, d)
		} else {
			minDay = 0
		}
	}
	return updated, s.bumpScreenerDataVersion(ctx, minDay)
}

// ValuationCoverage 是某个交易日的估值覆盖：当天有日线的 A 股里，有总市值、有 PB、有 PE 的各多少只。
type ValuationCoverage struct {
	Date               string
	Rebuilding         bool // 升级后历史重算尚未结束
	Stocks, MV, PB, PE int
	Latest             string // 最后一天有估值（总市值）的日期
	FinCodes           int    // 有财报的股票数
	FinLatest          string // 最新报告期
	ShareCodes         int    // 有股本记录的股票数
}

// monthsBefore 返回 date（YYYY-MM-DD）往前 n 个月的那一天（YYYYMMDD），跨年照常；日期无效时为 0。
func monthsBefore(date string, n int) int {
	t, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return 0
	}
	return dateInt(t.AddDate(0, -n, 0).Format(time.DateOnly))
}

// ValuationCoverageAt 统计 date 当天的估值覆盖。
func (s *Store) ValuationCoverageAt(ctx context.Context, date string) (ValuationCoverage, error) {
	rebuilding, err := s.ValuationHistoryPending(ctx)
	if err != nil {
		return ValuationCoverage{}, err
	}
	cov := ValuationCoverage{Date: date, Rebuilding: rebuilding}
	add := func(code string, mv, pb, pe bool) {
		if ds.KindOf(code) != ds.KindStock {
			return
		}
		cov.Stocks++
		if mv {
			cov.MV++
		}
		if pb {
			cov.PB++
		}
		if pe {
			cov.PE++
		}
	}
	if duckDialect() {
		rows, err := s.duckRead.QueryContext(ctx, `SELECT b.code, e.total_mv IS NOT NULL, e.pb IS NOT NULL, e.pe_ttm IS NOT NULL
			FROM stock_bar b LEFT JOIN stock_daily_ext e ON e.code=b.code AND e.d=b.d WHERE b.d=?`, dateInt(date))
		if err != nil {
			return cov, err
		}
		defer rows.Close()
		for rows.Next() {
			var c string
			var mv, pb, pe bool
			if err := rows.Scan(&c, &mv, &pb, &pe); err != nil {
				return cov, err
			}
			add(c, mv, pb, pe)
		}
		if err := rows.Err(); err != nil {
			return cov, err
		}
	} else if err := s.sqliteScan().valuationOn(ctx, dateInt(date), add); err != nil {
		return cov, err
	}
	var last sql.NullInt64
	// 先只看最近两个月，没有再查全部：基金没有估值，不加下界时每只都要翻完全部历史。
	from := monthsBefore(date, 2)
	if cov.MV > 0 { // 当天就有估值：最后一天不会早于它，只看这天以后的
		from = dateInt(date)
	}
	for _, since := range []int{from, 0} {
		if err := s.duckRead.QueryRowContext(ctx, sqlEdgeDay("MAX", "stock_daily_ext", "d>=? AND total_mv IS NOT NULL"), since).Scan(&last); err != nil {
			return cov, err
		}
		if last.Valid {
			break
		}
	}
	if last.Valid && last.Int64 > 0 {
		cov.Latest = intDate(int(last.Int64))
	}
	if cov.FinCodes, cov.FinLatest, err = s.FinReportStats(ctx); err != nil {
		return cov, err
	}
	err = s.duckRead.QueryRowContext(ctx, `SELECT COUNT(DISTINCT code) FROM stock_share`).Scan(&cov.ShareCodes)
	return cov, err
}

func (s *Store) loadShares(ctx context.Context, where string, args ...any) (map[string][]ds.ShareChange, error) {
	out := map[string][]ds.ShareChange{}
	rows, err := s.duckRead.QueryContext(ctx, `SELECT code, d, kind, total_shares, float_shares, bonus FROM stock_share WHERE `+where+` ORDER BY code, d, kind DESC`, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var c string
		var d, kind int
		var total, float, bonus sql.NullFloat64
		if err := rows.Scan(&c, &d, &kind, &total, &float, &bonus); err != nil {
			rows.Close()
			return nil, err
		}
		sc := ds.ShareChange{Date: intDate(d), Total: total.Float64, Float: float.Float64}
		if kind == shareKindBonus {
			sc = ds.ShareChange{Date: intDate(d), Bonus: bonus.Float64}
		}
		out[c] = append(out[c], sc)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ValuationHistoryPending 只统计可重算的 A 股，排除财报里有、行情库里没有的股票。
func (s *Store) ValuationHistoryPending(ctx context.Context) (bool, error) {
	pending, err := s.pendingValuationCodes(ctx)
	return len(pending) > 0, err
}

// pendingValuationCodes 是历史重算期间排名、分位显示和筛选共同的判据。
func (s *Store) pendingValuationCodes(ctx context.Context) (map[string]bool, error) {
	var queued bool
	if err := s.duckRead.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM valuation_pending WHERE after_day=0)`).Scan(&queued); err != nil || !queued {
		return nil, err
	}
	rows, err := s.duckRead.QueryContext(ctx, `SELECT p.code FROM valuation_pending p WHERE p.after_day=0
		AND EXISTS (SELECT 1 FROM stock_share h WHERE h.code=p.code)
		AND EXISTS (SELECT 1 FROM stock_bar b WHERE b.code=p.code AND b.d>=20150101)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pending := map[string]bool{}
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return nil, err
		}
		if ds.KindOf(code) == ds.KindStock {
			pending[code] = true
		}
	}
	return pending, rows.Err()
}

// 兼容已有待算记录但没有最新截面进度的库。
func (s *Store) migrateValuationLatestDay() error {
	var count int
	if err := s.duck.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('valuation_pending') WHERE name='latest_day'`).Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return nil
	}
	_, err := s.duck.Exec(`ALTER TABLE valuation_pending ADD COLUMN latest_day INTEGER DEFAULT 0`)
	return err
}
