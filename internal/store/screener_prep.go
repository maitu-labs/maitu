package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/valuation"
)

// 选股预备（新装提速）：全市场日线回填要一两个小时到几个小时，这期间选股页一直是“初始化中”。回填之前，任务层
// 先给每只股票取最近一页日线，当场算出选股截面里它的那一行（不落日线），全部取完、估值也算完之后，
// 把整份截面一次性存到这里。它是一份成品，不是原料：没有发布之前什么也读不到，不存在“写到一半被读到”。
//
// 存在正式快照的同一张表 screener_snapshot 里，as_of 带 prep: 前缀（prep:2026-12-25），正式快照的读、写、清空都不碰它。
// 只有选股页“最新一天”的截面会读它，并且只在它的日期仍是最新一个交易日、正式数据还建不出同一天的完整截面时才用。
const prepSnapshotPrefix = "prep:"

// PrepScreenerRow 由一只股票最近一页日线（升序，可以含 day 之后的）算出它在 day 这天截面里的那一行：
// 收盘、涨跌、波动、200 日均线与算法和正式快照同一段代码（screenerBaseRow），成交额取 day 当天的。
// 估值稍后用 ApplyPrepValuation 补；近 5 年分位、股息率不算（要完整历史）。volume 是 day 当天的成交量（算换手率用）。
func PrepScreenerRow(code string, bars []ds.StockBar, ext []ds.StockExt, day string) (row ScreenerRow, volume float64, ok bool) {
	buf := make([]screenerBar, 0, len(bars))
	for _, b := range bars {
		if b.Date <= day {
			buf = append(buf, screenerBar{d: dateInt(b.Date), c: b.Close, m: b.Mult})
		}
	}
	if len(buf) > 205 { // 和正式快照一样只用最新 205 根
		buf = buf[len(buf)-205:]
	}
	asOf, _ := time.Parse(time.DateOnly, day)
	if row, ok = screenerBaseRow(code, ds.KindStock, "", buf, asOf); !ok || row.Date != day {
		return row, 0, ok
	}
	for _, e := range ext {
		if e.Date == day && e.Amount > 0 {
			row.Amount = new(math.Round(e.Amount/1e4*10) / 10)
			volume = e.Volume
		}
	}
	return row, volume, true
}

// ApplyPrepValuation 把算好的当天估值填进这一行（取整口径同正式快照）；不是这一行日期的估值不填。
func ApplyPrepValuation(row *ScreenerRow, v valuation.Row, volume float64) {
	if intDate(v.D) != row.Date {
		return
	}
	if v.PETTM != nil {
		row.PETTM = new(math.Round(*v.PETTM*100) / 100)
	}
	if v.PB != nil {
		row.PB = new(math.Round(*v.PB*100) / 100)
	}
	if v.TotalMV != nil && *v.TotalMV > 0 {
		row.TotalMV = new(math.Round(*v.TotalMV/1e8*100) / 100)
	}
	if v.FloatMV != nil && *v.FloatMV > 0 && volume > 0 && row.Close > 0 {
		row.Turnover = new(math.Round(volume/(*v.FloatMV/row.Close)*1e4) / 100)
	}
}

// PublishPrepScreener 发布一份预备截面（整份替换，一个事务）：补上名称和财报指标（ROE、净利润同比、负债率，
// 取自正式的财报表，那是完整的）。股息率留空：送转后的折算要用正式的历史日线。
func (s *Store) PublishPrepScreener(ctx context.Context, day string, rows []ScreenerRow) error {
	items := make([]Security, len(rows))
	for i, r := range rows {
		items[i] = Security{Kind: SecStock, Code: r.Code}
	}
	names, err := s.SecurityNames(ctx, items)
	if err != nil {
		return err
	}
	fundamentals, err := s.fundamentalsAt(ctx, day)
	if err != nil {
		return err
	}
	values := make([][]any, 0, len(rows))
	for _, r := range rows {
		r.Name = names[SecStock+":"+r.Code]
		if f, ok := fundamentals[r.Code]; ok {
			r.ROE, r.ProfitYoY, r.DebtRatio = f.ROE, f.ProfitYoY, f.DebtRatio
		}
		r.DivYieldTTM, r.PEPct5Y, r.PBPct5Y = nil, nil, nil
		encoded, err := json.Marshal(r)
		if err != nil {
			return err
		}
		values = append(values, []any{prepSnapshotPrefix + day, r.Code, string(encoded)})
	}
	return s.writeDuckBatch(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM screener_snapshot WHERE as_of LIKE 'prep:%'`); err != nil {
			return err
		}
		return bulkUpsert(ctx, tx, `INSERT INTO screener_snapshot(as_of,code,row_json) VALUES `, ``, 3, values, duckBulkChunk)
	})
}

// PrepScreenerDay 只检查已发布的日期，首页不用解码整份选股截面。
func (s *Store) PrepScreenerDay(ctx context.Context) (string, error) {
	var asOf string
	err := s.duckRead.QueryRowContext(ctx, `SELECT COALESCE(MAX(as_of),'') FROM screener_snapshot WHERE as_of LIKE 'prep:%'`).Scan(&asOf)
	return strings.TrimPrefix(asOf, prepSnapshotPrefix), err
}

// LoadPrepScreener 读出已发布的预备截面和它的日期；没有时 ok=false。
func (s *Store) LoadPrepScreener(ctx context.Context) (out []ScreenerRow, day string, ok bool, err error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT as_of, row_json FROM screener_snapshot WHERE as_of LIKE 'prep:%' ORDER BY code`)
	if err != nil {
		return nil, "", false, err
	}
	defer rows.Close()
	for rows.Next() {
		var asOf, encoded string
		var row ScreenerRow
		if err := rows.Scan(&asOf, &encoded); err != nil {
			return nil, "", false, err
		}
		if err := json.Unmarshal([]byte(encoded), &row); err != nil {
			return nil, "", false, err
		}
		out, day = append(out, row), strings.TrimPrefix(asOf, prepSnapshotPrefix)
	}
	return out, day, len(out) > 0, rows.Err()
}

// ClearPrepScreener 删掉预备截面（过了它的日期，或正式数据已经能建出同一天的完整截面）。
func (s *Store) ClearPrepScreener(ctx context.Context) error {
	return s.writeDuckBatch(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM screener_snapshot WHERE as_of LIKE 'prep:%'`)
		return err
	})
}
