package store

// v8-G3（G3b，方案 4.4）：美股季度财务（插件 financials.quarterly，东财美股 F10），存 mt.db。
//   - 每只证券、每个报告期、每种口径（Q 单季 / FY 全年）一行：同一报告期单季和全年并存（AAPL 2026-09-26 单季 1144.77 亿、
//     全年 4788.34 亿），主键带 period_type，全年不会盖掉单季；
//   - 金额是金额本身（不是“亿”），币种跟着数据走（中概股可能是 CNY）；同比、ROE、毛利率是百分数（11.7 表示 11.7%）；
//   - 缺的字段为 NULL，不用 0 冒充；
//   - 每次取到非空结果时整只替换（插件给的就是最近 N 期的完整口径）；插件答“没有”或取不到时保留上一次的行。
//
// 取数状态（ok / none / pending / failed、原因、上次成功时间）记在 intl_fetch_state（dataset='financials'），
// 与 G3a 的财报日、一致预期共用一张表（读写函数见 intl_fetch_state_g3b.go）。

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	ds "market-thermometer/internal/datasource"
)

// IntlFinancialsDataset 是季度财务在 intl_fetch_state 里的 dataset。
const IntlFinancialsDataset = "financials"

// IntlFinancial 是 intl_financial 的一行。
type IntlFinancial struct {
	ds.MarketFinancial
	FetchedAt string `json:"fetchedAt"` // RFC3339 UTC
}

func (s *Store) migrateIntlFinancials() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS intl_financial (
		market         TEXT NOT NULL,
		symbol         TEXT NOT NULL,
		period_end     TEXT NOT NULL,
		period_type    TEXT NOT NULL,
		revenue        REAL,
		revenue_yoy    REAL,
		net_income     REAL,
		net_income_yoy REAL,
		eps            REAL,
		roe            REAL,
		gross_margin   REAL,
		currency       TEXT NOT NULL,
		source         TEXT NOT NULL,
		fetched_at     TEXT NOT NULL,
		PRIMARY KEY (market, symbol, period_end, period_type)
	)`)
	return err
}

// ReplaceIntlFinancials 整只替换季度财务（同一事务里先删后写）。rows 为空时什么都不做（不把上一次的数据清掉）。
func (s *Store) ReplaceIntlFinancials(ctx context.Context, market, symbol string, rows []ds.MarketFinancial, fetchedAt time.Time) error {
	if err := checkIntlKey(market, symbol); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	at := fetchedAt.UTC().Format(time.RFC3339)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM intl_financial WHERE market=? AND symbol=?`, market, symbol); err != nil {
		return err
	}
	for _, f := range rows {
		if f.PeriodType != ds.PeriodQuarter && f.PeriodType != ds.PeriodFY {
			return fmt.Errorf("报告期类型 %q 不合法", f.PeriodType)
		}
		if _, err := time.Parse(time.DateOnly, f.PeriodEnd); err != nil {
			return fmt.Errorf("报告期 %q 不是 YYYY-MM-DD", f.PeriodEnd)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO intl_financial(market,symbol,period_end,period_type,revenue,revenue_yoy,net_income,net_income_yoy,eps,roe,gross_margin,currency,source,fetched_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(market,symbol,period_end,period_type) DO UPDATE SET revenue=excluded.revenue, revenue_yoy=excluded.revenue_yoy,
			net_income=excluded.net_income, net_income_yoy=excluded.net_income_yoy, eps=excluded.eps, roe=excluded.roe,
			gross_margin=excluded.gross_margin, currency=excluded.currency, source=excluded.source, fetched_at=excluded.fetched_at`,
			market, symbol, f.PeriodEnd, f.PeriodType, nullF(f.Revenue), nullF(f.RevenueYoY), nullF(f.NetIncome), nullF(f.NetIncomeYoY),
			nullF(f.EPS), nullF(f.ROE), nullF(f.GrossMargin), f.Currency, f.Source, at); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// IntlFinancials 返回一只证券的季度财务，按报告期从新到旧（同期单季在前）。
func (s *Store) IntlFinancials(ctx context.Context, market, symbol string) ([]IntlFinancial, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT period_end,period_type,revenue,revenue_yoy,net_income,net_income_yoy,eps,roe,gross_margin,currency,source,fetched_at
		FROM intl_financial WHERE market=? AND symbol=? ORDER BY period_end DESC, CASE period_type WHEN 'Q' THEN 0 ELSE 1 END`, market, symbol)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []IntlFinancial{}
	for rows.Next() {
		var f IntlFinancial
		var rev, revYoY, ni, niYoY, eps, roe, gm sql.NullFloat64
		if err := rows.Scan(&f.PeriodEnd, &f.PeriodType, &rev, &revYoY, &ni, &niYoY, &eps, &roe, &gm, &f.Currency, &f.Source, &f.FetchedAt); err != nil {
			return nil, err
		}
		f.Revenue, f.RevenueYoY, f.NetIncome, f.NetIncomeYoY = nptr(rev), nptr(revYoY), nptr(ni), nptr(niYoY)
		f.EPS, f.ROE, f.GrossMargin = nptr(eps), nptr(roe), nptr(gm)
		out = append(out, f)
	}
	return out, rows.Err()
}
