package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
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
//
// 判定休市日（任一成立）：
//   - 周六日；
//   - 交易日历表标了休市；
//   - 在上证指数、深证成指参考日线覆盖的区间内两边都没有日线，并且全市场个股日线（stock_bar）当天一行都没有。
//     两条参考日线来自同一来源、同一次同步，可能同时缺一天（实例停过几天、增量只补了最近几天）；
//     只要有任何股票当天有日线，就不当休市日，改报“参考指数日线缺这一天”（RefGaps）。
//     个股日线覆盖不到的更早年份，当天自然一行都没有，维持参考日线的判断。

// IndexOffDayMetrics 是按 A 股交易日历出数的核心指标（中证官网等来源写进 raw_metric 的指数日线）。
var IndexOffDayMetrics = []ds.MetricID{ds.CNHS300Close, ds.CNHS300TRClose, ds.CNHS300PE, ds.CNCSIAllAmount}

// offDayReferenceCodes：上证指数、深证成指的日线（腾讯 / 通达信）用来判断历史上哪天开市——两边都没有的工作日可能是休市日。
// 交易日历表只有近几个月的官方日历，历史上的节假日只能靠它们。
var offDayReferenceCodes = []string{"000001", "399001"}

// 休市日的判定依据。
const (
	OffDayWeekend   = "weekend"   // 周六日
	OffDayCalendar  = "calendar"  // 交易日历标了休市
	OffDayReference = "reference" // 参考指数日线与全市场个股日线当天都没有
)

// IndexOffDayRow 是一条落在非交易日的指数日线，带着原值（误删后可照审计记录补回）。
// Table 为 index_bar 时 Key 是指数代码，Value 是收盘价，Open/High/Low 是开高低（库里为空时为 nil）；
// 为 raw_metric 时 Key 是指标 id，Value 是指标值。
type IndexOffDayRow struct {
	Table  string   `json:"table"`
	Key    string   `json:"key"`
	Source string   `json:"source"`
	Date   string   `json:"date"`
	Value  float64  `json:"value"`
	Open   *float64 `json:"open,omitempty"`
	High   *float64 `json:"high,omitempty"`
	Low    *float64 `json:"low,omitempty"`
	Reason string   `json:"reason"`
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
	// RefGaps：参考指数日线两边都没有、但全市场个股日线当天有数据的日子（参考日线缺了这一天，不是休市日）；
	// RefGapRows 是指数日线里落在这些日子的行数（不删）。
	RefGaps    []string
	RefGapRows int
}

// offDayStockCache 缓存“某天全市场个股日线有没有数据”：每次检查只查参考日线判出的几天，
// 但纯 Go SQLite 模式下 stock_bar 没有按日期的索引，查一次要扫整张表，6 小时内不重查。
type offDayStockCache struct {
	mu   sync.Mutex
	at   time.Time
	days map[string]bool
}

const offDayStockTTL = 6 * time.Hour

// stockDaysWithBars 返回 dates 里全市场个股日线至少有一行的日子。
func (s *Store) stockDaysWithBars(ctx context.Context, dates []string) (map[string]bool, error) {
	c := &s.offDayStock
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.days == nil || time.Since(c.at) > offDayStockTTL {
		c.days, c.at = map[string]bool{}, time.Now()
	}
	var missing []any
	for _, d := range dates {
		if _, ok := c.days[d]; ok {
			continue
		}
		t, err := time.Parse(time.DateOnly, d)
		if err != nil {
			continue
		}
		n, _ := strconv.Atoi(t.Format("20060102"))
		missing = append(missing, n)
	}
	if len(missing) > 0 {
		rows, err := s.duckRead.QueryContext(ctx, `SELECT DISTINCT b.d FROM `+sqlByCode("stock_bar", "b")+` WHERE b.d IN (?`+strings.Repeat(",?", len(missing)-1)+`)`, missing...)
		if err != nil {
			return nil, err
		}
		found := map[int]bool{}
		for rows.Next() {
			var d int
			if err := rows.Scan(&d); err != nil {
				rows.Close()
				return nil, err
			}
			found[d] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		for _, v := range missing {
			n := v.(int)
			c.days[fmt.Sprintf("%04d-%02d-%02d", n/10000, n/100%100, n%100)] = found[n]
		}
	}
	out := map[string]bool{}
	for _, d := range dates {
		if c.days[d] {
			out[d] = true
		}
	}
	return out, nil
}

// FindIndexOffDays 找出 A 股指数日线里落在非交易日的行（判定见文件头）。只读。
func (s *Store) FindIndexOffDays(ctx context.Context) (IndexOffDayReport, error) {
	var rep IndexOffDayReport
	ref := map[string]bool{}
	args := make([]any, len(offDayReferenceCodes))
	for i, c := range offDayReferenceCodes {
		args[i] = c
	}
	rows, err := s.duckRead.QueryContext(ctx, `SELECT DISTINCT date FROM index_bar WHERE code IN (?`+strings.Repeat(",?", len(args)-1)+`)`, args...)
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

	reason := func(date string) string {
		t, err := time.Parse(time.DateOnly, date)
		if err != nil {
			return ""
		}
		switch {
		case t.Weekday() == time.Saturday || t.Weekday() == time.Sunday:
			return OffDayWeekend
		case closed[date]:
			return OffDayCalendar
		case rep.Reference && date >= rep.RefFirst && date <= rep.RefLast && !ref[date]:
			return OffDayReference
		}
		return ""
	}
	var cands []IndexOffDayRow
	if err := s.scanIndexOffDayRows(ctx, &rep.Checked, reason, &cands); err != nil {
		return rep, err
	}
	// 参考日线判出的日子再看全市场个股日线：当天有任何一只股票有日线，就不是休市日。
	var refDates []string
	for _, r := range cands {
		if r.Reason == OffDayReference && !slices.Contains(refDates, r.Date) {
			refDates = append(refDates, r.Date)
		}
	}
	traded := map[string]bool{}
	if len(refDates) > 0 {
		if traded, err = s.stockDaysWithBars(ctx, refDates); err != nil {
			return rep, err
		}
	}
	for _, r := range cands {
		if r.Reason == OffDayReference && traded[r.Date] {
			rep.RefGapRows++
			if !slices.Contains(rep.RefGaps, r.Date) {
				rep.RefGaps = append(rep.RefGaps, r.Date)
			}
			continue
		}
		rep.Rows = append(rep.Rows, r)
	}
	slices.Sort(rep.RefGaps)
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

// scanIndexOffDayRows 扫两张表，把 reason 非空的行（连同原值）放进 out。
func (s *Store) scanIndexOffDayRows(ctx context.Context, checked *int, reason func(string) string, out *[]IndexOffDayRow) error {
	bars, err := s.duckRead.QueryContext(ctx, `SELECT code, source, date, close, open, high, low FROM index_bar WHERE code NOT LIKE 'global:%'`)
	if err != nil {
		return err
	}
	for bars.Next() {
		var r IndexOffDayRow
		var open, high, low sql.NullFloat64
		if err := bars.Scan(&r.Key, &r.Source, &r.Date, &r.Value, &open, &high, &low); err != nil {
			bars.Close()
			return err
		}
		*checked++
		if r.Reason = reason(r.Date); r.Reason != "" {
			r.Table = "index_bar"
			r.Open, r.High, r.Low = nullFloatPtr(open), nullFloatPtr(high), nullFloatPtr(low)
			*out = append(*out, r)
		}
	}
	bars.Close()
	if err := bars.Err(); err != nil {
		return err
	}
	margs := make([]any, len(IndexOffDayMetrics))
	for i, m := range IndexOffDayMetrics {
		margs[i] = string(m)
	}
	metrics, err := s.duckRead.QueryContext(ctx, `SELECT metric, source, trade_date, value FROM raw_metric WHERE metric IN (?`+strings.Repeat(",?", len(margs)-1)+`)`, margs...)
	if err != nil {
		return err
	}
	defer metrics.Close()
	for metrics.Next() {
		var r IndexOffDayRow
		if err := metrics.Scan(&r.Key, &r.Source, &r.Date, &r.Value); err != nil {
			return err
		}
		*checked++
		if r.Reason = reason(r.Date); r.Reason != "" {
			r.Table = "raw_metric"
			*out = append(*out, r)
		}
	}
	return metrics.Err()
}

func nullFloatPtr(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	return &v.Float64
}

const hs300CalendarKey = "hs300.calendar_revision"

// HS300CalendarRevision 返回沪深 300 历史交易日历的修订次数。只清理非交易日时更新，
// 每天正常新增收盘价不影响预设回测原有的刷新周期。
func (s *Store) HS300CalendarRevision(ctx context.Context) (int64, error) {
	var rev int64
	err := s.duckRead.QueryRowContext(ctx, `SELECT value FROM market_meta WHERE key=?`, hs300CalendarKey).Scan(&rev)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return rev, err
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
	calendarChanged := false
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
		if n > 0 && r.Table == "raw_metric" && r.Key == string(ds.CNHS300Close) {
			calendarChanged = true
		}
	}
	if calendarChanged {
		if _, err := tx.ExecContext(ctx, `INSERT INTO market_meta(key,value) VALUES(?,1)
 ON CONFLICT(key) DO UPDATE SET value=market_meta.value+1`, hs300CalendarKey); err != nil {
			return 0, err
		}
	}
	return deleted, tx.Commit()
}
