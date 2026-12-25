package store

import (
	"context"
	"database/sql"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/valuation"
)

// 选股预备（新装提速）：首次初始化在全市场日线回填之前，先给每只股票取最近一页日线，放进这里的两张临时表，
// 只给选股页“最新一天”的截面用。正式的 stock_bar、stock_daily_ext、stock_list 一行都不碰，
// 历史截面、回测、因子、广度、告警、留档都不读这里，它们在新装期间的表现和没有这一步时完全一样。
// 正式的日线和估值都做完后整张删掉，选股自动切回正式数据。
//
// 表在预备阶段第一次写入时才建，不在建库语句里：没有做过预备的库里没有它们，旧版程序打开时只是多两张不认识的表。
const (
	screenerPrepBarDDL = `CREATE TABLE IF NOT EXISTS init_recent_bar (
		code TEXT NOT NULL, d INTEGER NOT NULL, close DOUBLE, mult DOUBLE, amount DOUBLE, volume DOUBLE, PRIMARY KEY(code, d))`
	screenerPrepValDDL = `CREATE TABLE IF NOT EXISTS init_recent_val (
		code TEXT PRIMARY KEY, d INTEGER, pe_ttm DOUBLE, pb DOUBLE, total_mv DOUBLE, float_mv DOUBLE)`
	// settingScreenerPrep：临时表在不在（值是建表时间）。读之前先看它，不靠查表报不报错来判断。
	settingScreenerPrep = "screener.prep_at"
)

// ScreenerPrepActive 报告选股预备的临时表在不在。
func (s *Store) ScreenerPrepActive(ctx context.Context) bool {
	at, err := s.Setting(ctx, settingScreenerPrep)
	return err == nil && at != ""
}

// SaveScreenerPrepBars 把一批股票最近一段的日线（与同批取到的成交额、成交量）写进临时表；第一次写时建表。
func (s *Store) SaveScreenerPrepBars(ctx context.Context, bars map[string][]ds.StockBar, ext map[string][]ds.StockExt, now time.Time) error {
	var rows [][]any
	for code, list := range bars {
		byDate := make(map[string]ds.StockExt, len(ext[code]))
		for _, e := range ext[code] {
			byDate[e.Date] = e
		}
		for _, b := range list {
			e := byDate[b.Date]
			rows = append(rows, []any{code, dateInt(b.Date), b.Close, b.Mult, e.Amount, e.Volume})
		}
	}
	if len(rows) == 0 {
		return nil
	}
	if !s.ScreenerPrepActive(ctx) {
		err := s.writeDuckBatch(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, screenerPrepBarDDL); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, screenerPrepValDDL)
			return err
		})
		if err != nil {
			return err
		}
		if err := s.SetSetting(ctx, settingScreenerPrep, ts(now)); err != nil {
			return err
		}
	}
	return s.writeDuckBatch(ctx, func(tx *sql.Tx) error {
		return bulkUpsert(ctx, tx, `INSERT INTO init_recent_bar(code,d,close,mult,amount,volume) VALUES `,
			` ON CONFLICT(code,d) DO UPDATE SET close=excluded.close, mult=excluded.mult, amount=excluded.amount, volume=excluded.volume`, 6, rows, 600)
	})
}

// ScreenerPrepLast 返回临时表里每只股票的最后一个交易日（没有临时表时为空）。预备阶段据此续做、算当天估值。
func (s *Store) ScreenerPrepLast(ctx context.Context) (map[string]int, error) {
	if !s.ScreenerPrepActive(ctx) {
		return map[string]int{}, nil
	}
	return s.lastDaysSQL(ctx, `SELECT code, MAX(d) FROM init_recent_bar GROUP BY code`)
}

// LoadScreenerPrepValuationInputs 同 LoadValuationInputs，日线取自临时表：给选股预备算最新一天的市值、PE、PB。
func (s *Store) LoadScreenerPrepValuationInputs(ctx context.Context, codes []string, from map[string]int) (*ValuationInputs, error) {
	return s.loadValuationInputs(ctx, "init_recent_bar", codes, from)
}

// SaveScreenerPrepValuation 写入每只股票最新一天的估值（临时表，一只一行）。
func (s *Store) SaveScreenerPrepValuation(ctx context.Context, latest map[string]valuation.Row) error {
	rows := make([][]any, 0, len(latest))
	for code, r := range latest {
		rows = append(rows, []any{code, r.D, np(r.PETTM), np(r.PB), np(r.TotalMV), np(r.FloatMV)})
	}
	if len(rows) == 0 {
		return nil
	}
	return s.writeDuckBatch(ctx, func(tx *sql.Tx) error {
		return bulkUpsert(ctx, tx, `INSERT INTO init_recent_val(code,d,pe_ttm,pb,total_mv,float_mv) VALUES `,
			` ON CONFLICT(code) DO UPDATE SET d=excluded.d, pe_ttm=excluded.pe_ttm, pb=excluded.pb, total_mv=excluded.total_mv, float_mv=excluded.float_mv`, 6, rows, 600)
	})
}

// DropScreenerPrep 删掉临时表（正式的日线和估值都做完之后）。先清标记再删表：中途失败时最多留下两张没人读的表，
// 不会出现“标记还在、表没了”。
func (s *Store) DropScreenerPrep(ctx context.Context) error {
	if !s.ScreenerPrepActive(ctx) {
		return nil
	}
	if err := s.SetSetting(ctx, settingScreenerPrep, ""); err != nil {
		return err
	}
	return s.writeDuckBatch(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS init_recent_bar`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS init_recent_val`)
		return err
	})
}

// BuildScreenerPrepSnapshot 用临时表建选股页“最新一天”的截面：行的算法和正式快照是同一段代码，只是日线、成交和
// 当天估值取自临时表。近 5 年 PE / PB 分位一律为空（临时表只有一年多）。不落快照缓存。没有临时表时 ok=false。
func (s *Store) BuildScreenerPrepSnapshot(ctx context.Context) (rows []ScreenerRow, asOf string, ok bool, err error) {
	if !s.ScreenerPrepActive(ctx) {
		return nil, "", false, nil
	}
	rows, asOf, err = s.buildScreenerSnapshotFrom(ctx, "", false, true)
	return rows, asOf, err == nil && len(rows) > 0, err
}

// prepScreenerBars 取临时表里每只股票最新的 205 根日线（升序）与全表最后一个交易日。
func (s *Store) prepScreenerBars(ctx context.Context) (map[string][]screenerBar, int, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT code, d, close, mult FROM init_recent_bar ORDER BY code, d`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out, last := map[string][]screenerBar{}, 0
	for rows.Next() {
		var code string
		var b screenerBar
		if err := rows.Scan(&code, &b.d, &b.c, &b.m); err != nil {
			return nil, 0, err
		}
		out[code], last = append(out[code], b), max(last, b.d)
	}
	for code, list := range out {
		if len(list) > 205 {
			out[code] = list[len(list)-205:]
		}
	}
	return out, last, rows.Err()
}

// prepScreenerExts 取临时表里每只股票最新一天有成交的成交额、成交量，以及预备阶段算好的当天估值。
func (s *Store) prepScreenerExts(ctx context.Context) (map[string]screenerExt, error) {
	out := map[string]screenerExt{}
	rows, err := s.duckRead.QueryContext(ctx, `SELECT b.code, b.d, b.amount, b.volume FROM init_recent_bar b
		JOIN (SELECT code, MAX(d) AS d FROM init_recent_bar WHERE amount > 0 GROUP BY code) m ON m.code=b.code AND m.d=b.d`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var code string
		var e screenerExt
		if err := rows.Scan(&code, &e.amtD, &e.amount, &e.volume); err != nil {
			rows.Close()
			return nil, err
		}
		out[code] = e
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = s.duckRead.QueryContext(ctx, `SELECT code, d, pe_ttm, pb, total_mv, float_mv FROM init_recent_val`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var code string
		var v screenerExt
		if err := rows.Scan(&code, &v.valD, &v.pe, &v.pb, &v.totalMV, &v.floatMV); err != nil {
			return nil, err
		}
		e := out[code]
		e.valD, e.pe, e.pb, e.totalMV, e.floatMV = v.valD, v.pe, v.pb, v.totalMV, v.floatMV
		out[code] = e
	}
	return out, rows.Err()
}
