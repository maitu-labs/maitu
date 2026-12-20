package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
)

// A 股指数日线里的非交易日行（v6 尾项）。
//
// 中证官网 index-perf 在 startDate 是非交易日时会回一行“回显行”（日期是 startDate，其余字段等于下一个交易日），
// 早先按两年一段回填时把 2007、2009……2025 年的元旦写进了 raw_metric（沪深300 收盘价 / 全收益 / PE、中证全指成交额），
// 沪深300 的策略日线又会合并这条序列。解析层已经不再收这种行（csindex.ParsePerf），这里负责找出并清理库里已有的。
//
// 只看 A 股口径的指数日线：index_bar 里非 global: 开头的代码，加上中证官网提供的四个核心指标。
// 海外指数（global:*）和国债收益率（银行间市场调休的周末也开市）各有各的日历，不在这里查。

// IndexOffDayMetrics 是按 A 股交易日历出数的核心指标（中证官网等来源写进 raw_metric 的指数日线）。
var IndexOffDayMetrics = []ds.MetricID{ds.CNHS300Close, ds.CNHS300TRClose, ds.CNHS300PE, ds.CNCSIAllAmount}

// offDayReferenceCodes：上证指数、深证成指的日线（腾讯 / 通达信）用来判断历史上哪天开市——两边都没有的工作日就是休市日。
// 交易日历表只有近几个月的官方日历，历史上的节假日只能靠它们。
var offDayReferenceCodes = []string{"000001", "399001"}

// IndexOffDayRow 是一条落在非交易日的指数日线。Table 为 index_bar 时 Key 是指数代码；为 raw_metric 时 Key 是指标 id。
type IndexOffDayRow struct {
	Table  string
	Key    string
	Source string
	Date   string
}

// IndexOffDayGroup 按表、代码 / 指标、来源汇总。
type IndexOffDayGroup struct {
	Table  string
	Key    string
	Source string
	Dates  []string
}

// IndexOffDayReport 是一次检查的结果。
type IndexOffDayReport struct {
	Checked   int    // 检查过的行数
	RefFirst  string // 参考日线覆盖的区间（没有参考日线时为空，只按周末与交易日历判断）
	RefLast   string
	Rows      []IndexOffDayRow
	Groups    []IndexOffDayGroup
	Reference bool // 有没有可用的参考日线
}

// FindIndexOffDays 找出 A 股指数日线里落在非交易日的行。非交易日：周六日；交易日历表标了休市的日子；
// 在参考日线覆盖的区间内、上证指数与深证成指都没有日线的日子。只读。
func (s *Store) FindIndexOffDays(ctx context.Context) (IndexOffDayReport, error) {
	var rep IndexOffDayReport
	ref := map[string]bool{}
	args := make([]any, len(offDayReferenceCodes))
	for i, c := range offDayReferenceCodes {
		args[i] = c
	}
	rows, err := s.duck.QueryContext(ctx, `SELECT DISTINCT date FROM index_bar WHERE code IN (?`+strings.Repeat(",?", len(args)-1)+`)`, args...)
	if err != nil {
		return rep, err
	}
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			rows.Close()
			return rep, err
		}
		ref[d] = true
		if rep.RefFirst == "" || d < rep.RefFirst {
			rep.RefFirst = d
		}
		rep.RefLast = max(rep.RefLast, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return rep, err
	}
	// 参考日线太少（新装、只拉过最近几天）时不拿它判断，免得把没拉到的历史当成休市。
	rep.Reference = len(ref) >= 250
	if !rep.Reference {
		rep.RefFirst, rep.RefLast = "", ""
	}

	closed := map[string]bool{}
	crows, err := s.db.QueryContext(ctx, `SELECT trade_date FROM trade_calendar WHERE is_open=0`)
	if err != nil {
		return rep, err
	}
	for crows.Next() {
		var d string
		if err := crows.Scan(&d); err != nil {
			crows.Close()
			return rep, err
		}
		closed[d] = true
	}
	crows.Close()
	if err := crows.Err(); err != nil {
		return rep, err
	}

	offDay := func(date string) bool {
		t, err := time.Parse(time.DateOnly, date)
		if err != nil {
			return false
		}
		if wd := t.Weekday(); wd == time.Saturday || wd == time.Sunday {
			return true
		}
		if closed[date] {
			return true
		}
		return rep.Reference && date >= rep.RefFirst && date <= rep.RefLast && !ref[date]
	}
	scan := func(table, query string, qargs ...any) error {
		rows, err := s.duck.QueryContext(ctx, query, qargs...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r IndexOffDayRow
			if err := rows.Scan(&r.Key, &r.Source, &r.Date); err != nil {
				return err
			}
			rep.Checked++
			if offDay(r.Date) {
				r.Table = table
				rep.Rows = append(rep.Rows, r)
			}
		}
		return rows.Err()
	}
	if err := scan("index_bar", `SELECT code, source, date FROM index_bar WHERE code NOT LIKE 'global:%'`); err != nil {
		return rep, err
	}
	margs := make([]any, len(IndexOffDayMetrics))
	for i, m := range IndexOffDayMetrics {
		margs[i] = string(m)
	}
	if err := scan("raw_metric", `SELECT metric, source, trade_date FROM raw_metric WHERE metric IN (?`+strings.Repeat(",?", len(margs)-1)+`)`, margs...); err != nil {
		return rep, err
	}
	slices.SortFunc(rep.Rows, func(a, b IndexOffDayRow) int {
		return strings.Compare(a.Table+"\x00"+a.Key+"\x00"+a.Source+"\x00"+a.Date, b.Table+"\x00"+b.Key+"\x00"+b.Source+"\x00"+b.Date)
	})
	for _, r := range rep.Rows {
		if n := len(rep.Groups); n > 0 && rep.Groups[n-1].Table == r.Table && rep.Groups[n-1].Key == r.Key && rep.Groups[n-1].Source == r.Source {
			rep.Groups[n-1].Dates = append(rep.Groups[n-1].Dates, r.Date)
			continue
		}
		rep.Groups = append(rep.Groups, IndexOffDayGroup{Table: r.Table, Key: r.Key, Source: r.Source, Dates: []string{r.Date}})
	}
	return rep, nil
}

// DeleteIndexOffDays 删除给定的非交易日行（单事务），返回实际删除的行数。只接受 FindIndexOffDays 认得的两张表。
func (s *Store) DeleteIndexOffDays(ctx context.Context, rows []IndexOffDayRow) (int, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	defer s.bumpData()
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	deleted := 0
	for _, r := range rows {
		var q string
		switch r.Table {
		case "index_bar":
			q = `DELETE FROM index_bar WHERE code=? AND source=? AND date=?`
		case "raw_metric":
			q = `DELETE FROM raw_metric WHERE metric=? AND source=? AND trade_date=?`
		default:
			return 0, fmt.Errorf("index off-day: unknown table %q", r.Table)
		}
		res, err := tx.ExecContext(ctx, q, r.Key, r.Source, r.Date)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		deleted += int(n)
	}
	return deleted, tx.Commit()
}
