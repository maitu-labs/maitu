package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"time"

	"market-thermometer/internal/screen"
)

// ScreenerRow 是本地 A 股 / 场内基金选股器的一只证券最新快照指标（基于 DuckDB 向量化全市场扫描计算）。
type ScreenerRow struct {
	Code           string             `json:"code"`
	Kind           string             `json:"kind"` // stock | fund
	Name           string             `json:"name"`
	Date           string             `json:"date"`
	Close          float64            `json:"close"`
	Ret1           *float64           `json:"ret1"`       // 当日涨跌幅（小数，除权已还原）；盘中由 Web 层换成实时涨跌，当天没有成交时为空
	Turnover       *float64           `json:"turnover"`   // 最近交易日换手率（%）＝ 成交量 ÷ 流通股本
	Ret20          *float64           `json:"ret20"`      // 近 20 交易日复权涨跌幅
	Ret60          *float64           `json:"ret60"`      // 近 60 交易日复权涨跌幅
	AboveMA200     *bool              `json:"aboveMa200"` // 复权收盘价是否站上 MA200
	DistMA200      *float64           `json:"distMa200"`  // 相对 MA200 偏离度（小数）
	PETTM          *float64           `json:"peTtm"`
	PB             *float64           `json:"pb"`
	ROE            *float64           `json:"roe"`
	DivYieldTTM    *float64           `json:"divYieldTtm"`
	ProfitYoY      *float64           `json:"profitYoY"`
	DebtRatio      *float64           `json:"debtRatio"`
	Vol20          *float64           `json:"vol20"`
	PEPct5Y        *float64           `json:"pePct5Y"` // 近 5 年 PE 历史分位（0–100）
	PBPct5Y        *float64           `json:"pbPct5Y"` // 近 5 年 PB 历史分位（0–100）
	TotalMV        *float64           `json:"totalMv"` // 总市值（亿元）
	Amount         *float64           `json:"amount"`  // 当日成交额（万元）
	Watched        bool               `json:"watched,omitempty"`
	Ret20Fwd       *float64           `json:"ret20Fwd,omitempty"`  // 历史截面回测：后验 20 交易日涨跌幅
	Ret60Fwd       *float64           `json:"ret60Fwd,omitempty"`  // 历史截面回测：后验 60 交易日涨跌幅
	Ret120Fwd      *float64           `json:"ret120Fwd,omitempty"` // 历史截面回测：后验 120 交易日涨跌幅
	CompositeScore *float64           `json:"compositeScore,omitempty"`
	FactorScores   map[string]float64 `json:"factorScores,omitempty"`
	// 以下由 Web 层按通达信主行业在请求时富集（不写入快照）：行业内 PE/PB 分位，有效样本 <5 时为 null。
	Industry      string   `json:"industry,omitempty"`
	IndustryCode  string   `json:"industryCode,omitempty"`
	IndustryPEPct *float64 `json:"industryPePct,omitempty"`
	IndustryPBPct *float64 `json:"industryPbPct,omitempty"`
	// 以下由 Web 层在请求时填写（不写入快照）：筛选用的不复权价格、它的时间、最近交易日有没有成交。
	Price   float64 `json:"price,omitempty"`
	PriceAt string  `json:"priceAt,omitempty"` // 实时价为 YYYY-MM-DD HH:MM:SS，收盘价为 YYYY-MM-DD
	NoTrade bool    `json:"noTrade,omitempty"` // 停牌或当天没有成交：Price 是更早那天（PriceAt）的收盘价
}

// EffectivePrice 是筛选、排序用的不复权价格：有实时价时用实时价，否则用最近收盘价。
func (r ScreenerRow) EffectivePrice() float64 {
	if r.Price > 0 {
		return r.Price
	}
	return r.Close
}

// BuildScreenerSnapshot 利用 DuckDB 窗口函数一次性扫描全市场最新 205 根日线及 5 年估值分位。
func (s *Store) BuildScreenerSnapshot(ctx context.Context) ([]ScreenerRow, string, error) {
	return s.BuildScreenerSnapshotAt(ctx, "")
}

// ScreenerNeedsLongHistory 报告筛选条件或排序是不是用到了要多年历史的字段（近 5 年 PE / PB 分位）。
func ScreenerNeedsLongHistory(f screen.Filter, sortKey string) bool {
	return f.PEPctMax != nil || f.PBPctMax != nil || sortKey == "pePct" || sortKey == "pbPct"
}

// CheckScreenerHistory：筛选或排序用到近 5 年分位、而长历史还没就绪时返回 HistoryPendingError。
// 这时分位一律是空的，照常筛会得到“0 只”，照常排是在一列空值上排，都不能当结论。
func (s *Store) CheckScreenerHistory(ctx context.Context, f screen.Filter, sortKey string) error {
	if !ScreenerNeedsLongHistory(f, sortKey) {
		return nil
	}
	return s.RequireLongHistory(ctx)
}

// BuildScreenerSnapshotAt 按指定历史交易日截面（asOfOverride 为空时取最新交易日）构建全市场无未来函数快照。
func (s *Store) BuildScreenerSnapshotAt(ctx context.Context, asOfOverride string) ([]ScreenerRow, string, error) {
	return s.buildScreenerSnapshot(ctx, asOfOverride, true)
}

// buildScreenerSnapshot 同 BuildScreenerSnapshotAt；withPct 为 false 时普通版不算近 5 年 PE / PB 分位（占大半时间），
// 只给筛选条件用不到分位的历史截面用。
func (s *Store) buildScreenerSnapshot(ctx context.Context, asOfOverride string, withPct bool) ([]ScreenerRow, string, error) {
	// 历史截面要用完整的历史日线和估值：长历史没就绪时只有一部分股票补齐了，在它们里面选出来的不是那天的全市场。
	// 选股页的历史截面、多因子与预设回测的逐期筛选、因子排名都从这里取数。
	if asOfOverride != "" {
		if err := s.RequireLongHistory(ctx); err != nil {
			return nil, "", err
		}
	}
	if asOfOverride == "" {
		if rows, asOf, ok, err := s.LoadScreenerSnapshot(ctx); err != nil || ok {
			return rows, asOf, err
		}
	}
	dataVersion, err := s.screenerDataVersion(ctx)
	if err != nil {
		return nil, "", err
	}
	var asOfInt int
	if asOfOverride != "" {
		reqD, err := s.marketCutoff(ctx, dateInt(asOfOverride))
		if err != nil {
			return nil, "", err
		}
		snapD, err := s.maxBarDay(ctx, reqD)
		if err != nil {
			return nil, "", err
		}
		if snapD == 0 {
			return []ScreenerRow{}, asOfOverride, nil
		}
		asOfInt = snapD
	} else {
		var maxD sql.NullInt64
		if err := s.db.QueryRowContext(ctx, `SELECT MAX(last_date) FROM stock_list WHERE delisted=0 AND last_date IS NOT NULL`).Scan(&maxD); err != nil {
			return nil, "", err
		}
		if !maxD.Valid || maxD.Int64 == 0 {
			return []ScreenerRow{}, "", nil
		}
		if asOfInt, err = s.marketCutoff(ctx, int(maxD.Int64)); err != nil {
			return nil, "", err
		}
	}
	asOf := intDate(asOfInt)

	qList := `SELECT l.code, l.kind, COALESCE(n.name, ''), COALESCE(l.last_date, 0)
		FROM stock_list l LEFT JOIN security_name n ON n.code=l.code
		WHERE l.delisted=0 AND l.last_date IS NOT NULL ORDER BY l.code`
	if asOfOverride != "" {
		// 历史截面回测包含后来退市的股票，杜绝幸存者偏差
		qList = `SELECT l.code, l.kind, COALESCE(n.name, ''), COALESCE(l.last_date, 0)
			FROM stock_list l LEFT JOIN security_name n ON n.code=l.code
			ORDER BY l.code`
	}
	rows, err := s.db.QueryContext(ctx, qList)
	if err != nil {
		return nil, "", err
	}
	type meta struct {
		code, kind, name string
		lastD            int
	}
	var metas []meta
	for rows.Next() {
		var m meta
		if err := rows.Scan(&m.code, &m.kind, &m.name, &m.lastD); err != nil {
			rows.Close()
			return nil, "", err
		}
		metas = append(metas, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	// 长历史没就绪时一律不出近 5 年分位：一年多的估值算出来的不是“5 年分位”。
	longHistory, err := s.LongHistoryState(ctx)
	if err != nil {
		return nil, "", err
	}
	if len(metas) == 0 {
		return []ScreenerRow{}, asOf, nil
	}

	codes := make([]string, len(metas))
	for i, m := range metas {
		codes[i] = m.code
	}
	barsByCode, err := s.screenerBars(ctx, codes, asOfInt)
	if err != nil {
		return nil, "", err
	}
	extByCode, err := s.screenerExts(ctx, codes, asOfInt, withPct || asOfOverride == "")
	if err != nil {
		return nil, "", err
	}

	fundamentals, err := s.fundamentalsAt(ctx, asOf)
	if err != nil {
		return nil, "", err
	}
	actions, err := s.loadCorpActions(ctx, dateInt(oneYearBefore(asOf)), asOfInt)
	if err != nil {
		return nil, "", err
	}
	asOfTime, _ := time.Parse(time.DateOnly, asOf)
	out := make([]ScreenerRow, 0, len(metas))
	for _, m := range metas {
		buf := barsByCode[m.code]
		n := len(buf)
		if n == 0 {
			continue
		}
		hfq := make([]float64, n)
		for i := range n {
			b := buf[i]
			if i == 0 {
				hfq[i] = b.c
			} else {
				prevC := buf[i-1].c
				if prevC > 0 && b.m > 0 {
					hfq[i] = hfq[i-1] * b.c * b.m / prevC
				} else {
					hfq[i] = hfq[i-1]
				}
			}
		}
		// 跳过在截面日之前已长期停牌/退市（离截面日超过 45 个自然日无日线）的标的；
		// 按真实日历天数计算，避免 20250102-20241231 这类跨年整数相减误杀。
		if staleDays(asOfTime, buf[n-1].d) > screenerMaxStaleDays {
			continue
		}
		row := ScreenerRow{Code: m.code, Kind: m.kind, Name: m.name, Date: intDate(buf[n-1].d), Close: buf[n-1].c}
		if f, ok := fundamentals[m.code]; ok {
			row.ROE, row.ProfitYoY, row.DebtRatio, row.DivYieldTTM = f.ROE, f.ProfitYoY, f.DebtRatio, f.DivYieldTTM
		}
		if cash := actions.CashTTM(m.code, asOf); cash > 0 && row.Close > 0 {
			row.DivYieldTTM = new(round4(100 * cash / row.Close))
		}
		lastH := hfq[n-1]
		if n > 1 && hfq[n-2] > 0 {
			row.Ret1 = new(round4(lastH/hfq[n-2] - 1))
		}
		if n > 20 && hfq[n-1-20] > 0 {
			v := round4(lastH/hfq[n-1-20] - 1)
			row.Ret20 = &v
			sum, squares := 0.0, 0.0
			for i := n - 20; i < n; i++ {
				daily := hfq[i]/hfq[i-1] - 1
				sum += daily
				squares += daily * daily
			}
			row.Vol20 = new(round4(math.Sqrt(max(0, squares/20-(sum/20)*(sum/20))*242) * 100))
		}
		if n > 60 && hfq[n-1-60] > 0 {
			v := round4(lastH/hfq[n-1-60] - 1)
			row.Ret60 = &v
		}
		if n >= 200 {
			sum := 0.0
			for i := n - 200; i < n; i++ {
				sum += hfq[i]
			}
			ma200 := sum / 200
			if ma200 > 0 {
				ab := lastH > ma200
				dist := round4(lastH/ma200 - 1)
				row.AboveMA200 = &ab
				row.DistMA200 = &dist
			}
		}
		if ea, ok := extByCode[m.code]; ok {
			if ea.amount.Valid && ea.amount.Float64 > 0 {
				v := math.Round(ea.amount.Float64/1e4*10) / 10
				row.Amount = &v
			}
			// 换手率只在最后一根日线当天有成交量时算；估值日之后有过除权就不算（流通股本可能变了）。
			if ea.volume.Float64 > 0 && ea.floatMV.Float64 > 0 && int(ea.amtD.Int64) == buf[n-1].d {
				valD, shares := int(ea.valD.Int64), 0.0
				for i := n - 1; i >= 0 && buf[i].d >= valD; i-- {
					if buf[i].d == valD && buf[i].c > 0 {
						shares = ea.floatMV.Float64 / buf[i].c
					} else if math.Abs(buf[i].m-1) > 1e-6 {
						break
					}
				}
				if shares > 0 {
					row.Turnover = new(math.Round(ea.volume.Float64/shares*1e4) / 100)
				}
			}
			if ea.pe.Valid {
				v := math.Round(ea.pe.Float64*100) / 100
				row.PETTM = &v
			}
			if ea.pb.Valid {
				v := math.Round(ea.pb.Float64*100) / 100
				row.PB = &v
			}
			if ea.totalMV.Valid && ea.totalMV.Float64 > 0 {
				v := math.Round(ea.totalMV.Float64/1e8*100) / 100
				row.TotalMV = &v
			}
			if longHistory.Pending {
				ea.peN, ea.pbN = 0, 0
			}
			if ea.pe.Valid && ea.pe.Float64 > 0 && ea.peN >= 60 {
				p := math.Round(float64(ea.peLE)/float64(ea.peN)*1000) / 10
				row.PEPct5Y = &p
			}
			if ea.pb.Valid && ea.pb.Float64 > 0 && ea.pbN >= 60 {
				p := math.Round(float64(ea.pbLE)/float64(ea.pbN)*1000) / 10
				row.PBPct5Y = &p
			}
		}
		out = append(out, row)
	}
	if asOfOverride == "" && len(out) > 0 {
		_ = s.saveScreenerSnapshot(ctx, asOf, out, dataVersion)
	}
	return out, asOf, nil
}

// maxBarDay 返回 stock_bar 里不晚于 upTo 的最大交易日；没有时为 0。
func (s *Store) maxBarDay(ctx context.Context, upTo int) (int, error) {
	if !duckDialect() {
		return s.sqliteScan().maxDay(ctx, upTo)
	}
	var d sql.NullInt64
	err := s.duckRead.QueryRowContext(ctx, `SELECT MAX(d) FROM stock_bar WHERE d <= ?`, upTo).Scan(&d)
	return int(d.Int64), err
}

// screenerBar 是选股快照用到的一根日线。
type screenerBar struct {
	d    int
	c, m float64
}

// screenerBars 取每只证券截至 asOf 的最新 205 根日线（升序，供链式复权）。codes 之外的证券可能也在结果里。
func (s *Store) screenerBars(ctx context.Context, codes []string, asOf int) (map[string][]screenerBar, error) {
	// 205 根日线不到一年；两年下界避免每个历史截面扫全部日线
	if !duckDialect() {
		return s.sqliteScan().recentBars(ctx, codes, asOf-20000, asOf, 205)
	}
	return s.screenerBarsSQL(ctx, asOf)
}

// screenerBarsSQL 用一条窗口查询取全市场（DuckDB 版的取法；测试里也用来核对逐只取数的结果）。
func (s *Store) screenerBarsSQL(ctx context.Context, asOf int) (map[string][]screenerBar, error) {
	rows, err := s.duckRead.QueryContext(ctx, `
		SELECT code, d, close, mult FROM (
			SELECT code, d, close, mult, ROW_NUMBER() OVER (PARTITION BY code ORDER BY d DESC) AS rn
			FROM stock_bar WHERE d <= ? AND d >= ?
		) t WHERE rn <= 205 ORDER BY code, d ASC`, asOf, asOf-20000)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]screenerBar{}
	for rows.Next() {
		var code string
		var b screenerBar
		if err := rows.Scan(&code, &b.d, &b.c, &b.m); err != nil {
			return nil, err
		}
		out[code] = append(out[code], b)
	}
	return out, rows.Err()
}

// screenerExt 是一只证券最近的估值、成交，以及近 5 年 PE / PB 历史分位计数。
type screenerExt struct {
	pe, pb, totalMV, amount sql.NullFloat64
	floatMV, volume         sql.NullFloat64
	valD, amtD              sql.NullInt64 // 估值、成交各自所在的交易日
	peLE, peN, pbLE, pbN    int
}

func (s *Store) screenerExts(ctx context.Context, codes []string, asOf int, withPct bool) (map[string]screenerExt, error) {
	if !duckDialect() {
		return s.sqliteScan().screenerExt(ctx, codes, asOf, withPct)
	}
	return s.screenerExtsSQL(ctx, asOf)
}

// screenerExtsSQL 用一条查询取全市场（用途同 screenerBarsSQL）。
func (s *Store) screenerExtsSQL(ctx context.Context, asOf int) (map[string]screenerExt, error) {
	// 只扫最近两年的扩展行找“最新”（快照本就跳过 45 天没有日线的证券），分位窗口只扫 7 年内且有估值的行：
	// 全市场估值回填后扩展表有上千万行估值，不加下界时每个历史截面（预设回测每期一次）要多花数秒。
	recent, window := asOf-20000, asOf-70000
	rows, err := s.duckRead.QueryContext(ctx, `
		WITH codes AS (
			SELECT DISTINCT code FROM stock_daily_ext WHERE d <= ? AND d >= ?
		),
		latest_val AS (
			SELECT code, d, pe_ttm, pb, total_mv, float_mv,
			       ROW_NUMBER() OVER (PARTITION BY code ORDER BY d DESC) AS rn
			FROM stock_daily_ext
			WHERE d <= ? AND d >= ? AND (pe_ttm IS NOT NULL OR pb IS NOT NULL OR total_mv IS NOT NULL)
		),
		lv1 AS (
			SELECT code, d, pe_ttm, pb, total_mv, float_mv FROM latest_val WHERE rn = 1
		),
		latest_amt AS (
			SELECT code, d, amount, volume,
			       ROW_NUMBER() OVER (PARTITION BY code ORDER BY d DESC) AS rn
			FROM stock_daily_ext
			WHERE d <= ? AND d >= ? AND amount > 0
		),
		la1 AS (
			SELECT code, d, amount, volume FROM latest_amt WHERE rn = 1
		),
		win5y AS (
			SELECT e.code,
			       COALESCE(SUM(CASE WHEN e.pe_ttm > 0 AND lv1.pe_ttm > 0 AND e.pe_ttm <= lv1.pe_ttm THEN 1 ELSE 0 END), 0) AS pe_le,
			       COALESCE(SUM(CASE WHEN e.pe_ttm > 0 THEN 1 ELSE 0 END), 0) AS pe_n,
			       COALESCE(SUM(CASE WHEN e.pb > 0 AND lv1.pb > 0 AND e.pb <= lv1.pb THEN 1 ELSE 0 END), 0) AS pb_le,
			       COALESCE(SUM(CASE WHEN e.pb > 0 THEN 1 ELSE 0 END), 0) AS pb_n
			FROM stock_daily_ext e
			JOIN lv1 ON lv1.code = e.code
			WHERE e.d >= ? AND e.d <= ? AND (e.pe_ttm > 0 OR e.pb > 0) AND e.d >= lv1.d - 50000 AND e.d <= lv1.d
			GROUP BY e.code
		)
		SELECT c.code, lv1.pe_ttm, lv1.pb, lv1.total_mv, la1.amount, lv1.float_mv, la1.volume, lv1.d, la1.d,
		       COALESCE(w.pe_le, 0), COALESCE(w.pe_n, 0), COALESCE(w.pb_le, 0), COALESCE(w.pb_n, 0)
		FROM codes c
		LEFT JOIN lv1 ON lv1.code = c.code
		LEFT JOIN la1 ON la1.code = c.code
		LEFT JOIN win5y w ON w.code = c.code
	`, asOf, recent, asOf, recent, asOf, recent, window, asOf)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]screenerExt{}
	for rows.Next() {
		var code string
		var e screenerExt
		if err := rows.Scan(&code, &e.pe, &e.pb, &e.totalMV, &e.amount, &e.floatMV, &e.volume, &e.valD, &e.amtD, &e.peLE, &e.peN, &e.pbLE, &e.pbN); err != nil {
			return nil, err
		}
		out[code] = e
	}
	return out, rows.Err()
}

func (s *Store) LoadScreenerSnapshot(ctx context.Context) ([]ScreenerRow, string, bool, error) {
	var asOf sql.NullString
	if err := s.duckRead.QueryRowContext(ctx, `SELECT max(as_of) FROM screener_snapshot`).Scan(&asOf); err != nil || !asOf.Valid || asOf.String == "" {
		return nil, "", false, err
	}
	version, err := s.screenerDataVersion(ctx)
	if err != nil {
		return nil, "", false, err
	}
	storedVersion, err := s.Setting(ctx, "screener.snapshot_version")
	if err != nil || storedVersion != version {
		return nil, asOf.String, false, err
	}
	storedRows, err := s.Setting(ctx, "screener.snapshot_rows")
	if err != nil {
		return nil, asOf.String, false, err
	}
	rows, err := s.duckRead.QueryContext(ctx, `SELECT row_json FROM screener_snapshot WHERE as_of=? ORDER BY code`, asOf.String)
	if err != nil {
		return nil, "", false, err
	}
	defer rows.Close()
	result := make([]ScreenerRow, 0)
	for rows.Next() {
		var encoded string
		var row ScreenerRow
		if err := rows.Scan(&encoded); err != nil {
			return nil, "", false, err
		}
		if err := json.Unmarshal([]byte(encoded), &row); err != nil {
			return nil, "", false, err
		}
		result = append(result, row)
	}
	if rows.Err() != nil {
		return nil, "", false, rows.Err()
	}
	if storedRows != strconv.Itoa(len(result)) {
		return nil, asOf.String, false, nil
	}
	return result, asOf.String, true, nil
}

func (s *Store) SaveScreenerSnapshot(ctx context.Context, asOf string, rows []ScreenerRow) error {
	version, err := s.screenerDataVersion(ctx)
	if err != nil {
		return err
	}
	return s.saveScreenerSnapshot(ctx, asOf, rows, version)
}

func (s *Store) saveScreenerSnapshot(ctx context.Context, asOf string, rows []ScreenerRow, version string) error {
	// 锁外完成 JSON 编码与按代码去重（同批重复保留最后一条），持锁期间只做分批多行写入。
	pos := make(map[string]int, len(rows))
	values := make([][]any, 0, len(rows))
	for _, row := range rows {
		encoded, err := json.Marshal(row)
		if err != nil {
			return err
		}
		item := []any{asOf, row.Code, string(encoded)}
		if i, ok := pos[row.Code]; ok {
			values[i] = item
			continue
		}
		pos[row.Code] = len(values)
		values = append(values, item)
	}
	if err := s.writeScreenerSnapshot(ctx, asOf, values); err != nil {
		return err
	}
	return s.SetSettings(ctx, map[string]string{"screener.snapshot_version": version, "screener.snapshot_rows": strconv.Itoa(len(values))})
}

func (s *Store) writeScreenerSnapshot(ctx context.Context, asOf string, values [][]any) error {
	if !s.duckWriteMu.TryLock() {
		return errors.New("行情库正在写入，跳过选股快照缓存")
	}
	defer s.duckWriteMu.Unlock()
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM screener_snapshot WHERE as_of<>?`, asOf); err != nil {
		return err
	}
	if err := bulkUpsert(ctx, tx, `INSERT INTO screener_snapshot(as_of,code,row_json) VALUES `,
		` ON CONFLICT(as_of,code) DO UPDATE SET row_json=excluded.row_json`, 3, values, duckBulkChunk); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ClearScreenerSnapshot(ctx context.Context) error {
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	_, err := s.duck.ExecContext(ctx, `DELETE FROM screener_snapshot`)
	return err
}

func round4(x float64) float64 { return math.Round(x*1e4) / 1e4 }

// screenerMaxStaleDays 为截面日与最后一根日线之间允许的最大自然日间隔。
const screenerMaxStaleDays = 45

// staleDays 返回 asOf 与 YYYYMMDD 日期之间的自然日差；无法解析时返回极大值。
func staleDays(asOf time.Time, d int) int {
	last, err := time.Parse(time.DateOnly, intDate(d))
	if err != nil || asOf.IsZero() {
		return math.MaxInt32
	}
	return int(asOf.Sub(last).Hours() / 24)
}

func oneYearBefore(date string) string {
	at, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return date
	}
	return at.AddDate(-1, 0, 0).Format(time.DateOnly)
}
