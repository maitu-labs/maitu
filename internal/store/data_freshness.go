package store

import (
	"context"
	"database/sql"
	"slices"

	ds "market-thermometer/internal/datasource"
)

type FreshStockCoverage struct {
	Latest  string
	Total   int
	Covered int
	Current int
}

func (s *Store) FreshStockCoverage(ctx context.Context, expected string) (FreshStockCoverage, error) {
	var out FreshStockCoverage
	var date sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT max(last_date), count(*),count(NULLIF(last_date,0)),
		coalesce(sum(CASE WHEN last_date>=? THEN 1 ELSE 0 END),0) FROM stock_list WHERE kind='stock' AND delisted=0`+notBeijingSQL, dateInt(expected)).
		Scan(&date, &out.Total, &out.Covered, &out.Current)
	if err != nil || !date.Valid || date.Int64 <= 0 {
		return out, err
	}
	day, err := s.marketCutoff(ctx, int(date.Int64))
	out.Latest = intDate(day)
	return out, err
}

type FreshFundamentalCoverage struct {
	Report   string
	First    string // 最早的报告期（历史从哪年起）
	Dividend string
	Covered  int
	Current  int
}

func (s *Store) FreshFundamentalCoverage(ctx context.Context, expected string) (FreshFundamentalCoverage, error) {
	var out FreshFundamentalCoverage
	err := s.duckRead.QueryRowContext(ctx, `SELECT coalesce(max(report_date),''), coalesce(min(report_date),''), (SELECT coalesce(max(ex_date),'') FROM stock_cash_dividend),
	 count(DISTINCT code), count(DISTINCT code) FILTER(WHERE report_date>=?) FROM stock_fundamental`, expected).
		Scan(&out.Report, &out.First, &out.Dividend, &out.Covered, &out.Current)
	return out, err
}

func (s *Store) LatestIndexDates(ctx context.Context) (map[string]string, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT code, max(date) FROM index_bar GROUP BY code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var code, date string
		if err := rows.Scan(&code, &date); err != nil {
			return nil, err
		}
		out[code] = date
	}
	return out, rows.Err()
}

// NameCoverage 返回证券清单内在市证券数，以及其中已有名称的数量（数据健康中心“证券清单与名称”）。
func (s *Store) NameCoverage(ctx context.Context) (listed, named int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT count(*), count(n.code) FROM stock_list l
		LEFT JOIN security_name n ON n.code=l.code WHERE l.delisted=0`).Scan(&listed, &named)
	return listed, named, err
}

// StockDayCounts 返回指定交易日各有多少只证券有日线（覆盖率骤降检查）；没有日线的日期计 0。
func (s *Store) StockDayCounts(ctx context.Context, dates ...string) (map[string]int, error) {
	out := make(map[string]int, len(dates))
	if !duckDialect() {
		return s.sqliteScan().dayCounts(ctx, dates)
	}
	for _, date := range dates {
		if date == "" {
			continue
		}
		var n int
		if err := s.duckRead.QueryRowContext(ctx, `SELECT count(*) FROM stock_bar WHERE d=?`, dateInt(date)).Scan(&n); err != nil {
			return nil, err
		}
		out[date] = n
	}
	return out, nil
}

// LatestMetricPoints 返回某指标某来源最近 n 个点（按日期升序），用于跳变检查。
func (s *Store) LatestMetricPoints(ctx context.Context, metric ds.MetricID, source string, n int) ([]ds.Point, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT trade_date, value FROM raw_metric WHERE metric=? AND source=?
		ORDER BY trade_date DESC LIMIT ?`, string(metric), source, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ds.Point
	for rows.Next() {
		var p ds.Point
		if err := rows.Scan(&p.Date, &p.Value); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	slices.Reverse(out)
	return out, rows.Err()
}

// LatestNewsTime 返回最新一条资讯的时间（Unix 毫秒）与资讯条数；没有资讯时为 0。
func (s *Store) LatestNewsTime(ctx context.Context) (latest int64, count int, err error) {
	var ts sql.NullInt64
	err = s.db.QueryRowContext(ctx, `SELECT max(ts), count(*) FROM news_item`).Scan(&ts, &count)
	return ts.Int64, count, err
}

// BoardCount 返回已同步的行业与概念板块数。
func (s *Store) BoardCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM board`).Scan(&n)
	return n, err
}
