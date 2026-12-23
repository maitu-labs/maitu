package store

import (
	"context"
	"database/sql"
)

// mainStockCode 是沪深 A 股的代码过滤（60 / 68 / 00 / 30 开头），与首页全市场扫描的“沪深成交额”同口径：不含北交所、ETF 与 B 股。
const mainStockCode = `(code LIKE '60%' OR code LIKE '68%' OR code LIKE '00%' OR code LIKE '30%')`

// PrevDayStockAmount 返回 before（YYYYMMDD 整数日期，不含）之前最近一个交易日沪深 A 股的全天成交额合计（元）、该日（YYYYMMDD）
// 与合计里有成交额的股票只数。只数由调用方判断够不够代表全市场：全市场日线补齐前本地只有几只股票，合计不能当全市场用（v9 L13-C）。
// 给 v4 P8 首页市场带的“较上一交易日全天”兜底用（还没有上一交易日的分钟成交曲线时）。没有更早的日线时 day=0。
// 只读；SQL 只用两种分析库引擎都支持的语法（MAX、SUM、COUNT、COALESCE、LIKE）。
func (s *Store) PrevDayStockAmount(ctx context.Context, before int) (total float64, day, stocks int, err error) {
	var d sql.NullInt64
	if err := s.duckRead.QueryRowContext(ctx, sqlEdgeDay("MAX", "stock_daily_ext", "d<?"), before).Scan(&d); err != nil {
		return 0, 0, 0, err
	}
	if !d.Valid || d.Int64 <= 0 {
		return 0, 0, 0, nil
	}
	var sum sql.NullFloat64
	err = s.duckRead.QueryRowContext(ctx, `SELECT SUM(COALESCE(amount,0)), COUNT(CASE WHEN amount>0 THEN 1 END) FROM (
		SELECT e.code AS code, e.amount AS amount FROM `+sqlByCode("stock_daily_ext", "e")+` WHERE e.d=?) AS amounts WHERE `+mainStockCode, d.Int64).
		Scan(&sum, &stocks)
	if err != nil {
		return 0, 0, 0, err
	}
	return sum.Float64, int(d.Int64), stocks, nil
}

// ListedMainStocks 是证券清单里在市的沪深 A 股只数（判断本地日线合计能不能代表全市场时作分母）；清单还没取到时为 0。
func (s *Store) ListedMainStocks(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM stock_list WHERE kind='stock' AND delisted=0 AND `+mainStockCode).Scan(&n)
	return n, err
}
