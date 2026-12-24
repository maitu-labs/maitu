package store

// v8-G3：美股财报日、分析师一致预期，以及每只每类数据的同步状态（方案 v8 4.2 节）。
//
//   - 全部放在 mt.db，和 A 股的 corporate_event 完全分开：读 corporate_event 的事件日历、首页原因标签、AI 与 MCP 工具
//     一行都不用改，也读不到美股财报。事件日历接口显式把 intl_event 并进来（internal/web/us_earnings.go）。
//   - 日期是交易所当地日期（美股为美东日期），不换算成北京日期。
//   - 缺的数值存 NULL，不拿 0 充数；estimated 三态：1 预估、0 已确认、NULL 插件没说（按“日期待确认”）。
//   - intl_fetch_state 记每只每类数据（events / estimates，G3b 的季度财务可复用）最近一次同步的结果，
//     取不到时页面据此写一行原因和失败起始时间（安全类信息不能悄悄隐藏，方案 0.4 节）。

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
)

// 同步状态（intl_fetch_state.status）。
const (
	IntlFetchOK      = "ok"      // 取到了（items）
	IntlFetchNone    = "none"    // 查过了，本来就没有（ETF、指数）
	IntlFetchPending = "pending" // 插件还没取到，已排进后台
	IntlFetchFailed  = "failed"  // 取失败
)

// 同步状态的数据类别（intl_fetch_state.dataset）。
const (
	IntlDatasetEvents    = "events"
	IntlDatasetEstimates = "estimates"
)

// IntlEvent 是 intl_event 的一行（目前只有财报 earnings）。
type IntlEvent struct {
	Market    string `json:"market"`
	Symbol    string `json:"symbol"`
	Type      string `json:"type"`
	Date      string `json:"date"`              // 交易所当地日期
	DateEnd   string `json:"dateEnd,omitempty"` // 预估区间的结束日
	Timing    string `json:"timing"`            // bmo | amc | ""
	Estimated *bool  `json:"estimated"`         // nil：插件没说，按“日期待确认”
	Source    string `json:"source"`
	AsOf      string `json:"asOf,omitempty"` // 插件从上游取到的时间（RFC3339 UTC）
	FetchedAt string `json:"fetchedAt"`      // 宿主写入时间（RFC3339 UTC）
}

// IntlEstimate 是 intl_estimate 的一行（每只一行）。金额是金额本身：EPS、营收预期按 Currency，目标价按 TargetCurrency。
type IntlEstimate struct {
	Market         string            `json:"market"`
	Symbol         string            `json:"symbol"`
	Period         string            `json:"period,omitempty"` // 预期对应的财季结束日
	EPS            *float64          `json:"epsEstimate"`
	Revenue        *float64          `json:"revenueEstimate"`
	Currency       string            `json:"currency,omitempty"`
	Ratings        *ds.MarketRatings `json:"ratings"`
	TargetMean     *float64          `json:"targetMean"`
	TargetHigh     *float64          `json:"targetHigh"`
	TargetLow      *float64          `json:"targetLow"`
	TargetCurrency string            `json:"targetCurrency,omitempty"`
	AsOf           string            `json:"asOf,omitempty"`
	Source         string            `json:"source"`
	FetchedAt      string            `json:"fetchedAt"`
}

// IntlFetchState 是 intl_fetch_state 的一行。
type IntlFetchState struct {
	Market      string `json:"market"`
	Symbol      string `json:"symbol"`
	Dataset     string `json:"dataset"`
	Status      string `json:"status"`
	Reason      string `json:"reason,omitempty"`      // 失败原因（白话）
	FailedSince string `json:"failedSince,omitempty"` // 这一轮连续失败从什么时候开始（RFC3339 UTC）；成功后清空
	LastOKAt    string `json:"lastOkAt,omitempty"`    // 最近一次成功（ok 或 none）的时间
	Note        string `json:"note,omitempty"`        // 成功时的附注（如“插件返回的部分条目不合法，已丢掉”）；下次成功时覆盖
	CheckedAt   string `json:"checkedAt"`             // 最近一次同步的时间
}

func (s *Store) migrateIntlEvents() error {
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS intl_event (
			market     TEXT NOT NULL,
			symbol     TEXT NOT NULL,
			event_type TEXT NOT NULL,
			event_date TEXT NOT NULL,
			date_end   TEXT NOT NULL DEFAULT '',
			timing     TEXT NOT NULL DEFAULT '',
			estimated  INTEGER,
			source     TEXT NOT NULL DEFAULT '',
			as_of      TEXT NOT NULL DEFAULT '',
			fetched_at TEXT NOT NULL,
			PRIMARY KEY (market, symbol, event_type, event_date)
		)`,
		`CREATE INDEX IF NOT EXISTS intl_event_date ON intl_event(market, event_date)`,
		`CREATE TABLE IF NOT EXISTS intl_estimate (
			market             TEXT NOT NULL,
			symbol             TEXT NOT NULL,
			period             TEXT NOT NULL DEFAULT '',
			eps_estimate       REAL,
			revenue_estimate   REAL,
			currency           TEXT NOT NULL DEFAULT '',
			rating_strong_buy  INTEGER,
			rating_buy         INTEGER,
			rating_hold        INTEGER,
			rating_sell        INTEGER,
			rating_strong_sell INTEGER,
			target_mean        REAL,
			target_high        REAL,
			target_low         REAL,
			target_currency    TEXT NOT NULL DEFAULT '',
			as_of              TEXT NOT NULL DEFAULT '',
			source             TEXT NOT NULL DEFAULT '',
			fetched_at         TEXT NOT NULL,
			PRIMARY KEY (market, symbol)
		)`,
		`CREATE TABLE IF NOT EXISTS intl_fetch_state (
			market       TEXT NOT NULL,
			symbol       TEXT NOT NULL,
			dataset      TEXT NOT NULL,
			status       TEXT NOT NULL,
			reason       TEXT NOT NULL DEFAULT '',
			failed_since TEXT NOT NULL DEFAULT '',
			last_ok_at   TEXT NOT NULL DEFAULT '',
			checked_at   TEXT NOT NULL,
			note         TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (market, symbol, dataset)
		)`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			return err
		}
	}
	// note 列是后加的（早一些的副本建表时没有）：缺就补上，可重复执行。
	var has int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('intl_fetch_state') WHERE name='note'`).Scan(&has); err != nil {
		return err
	}
	if has == 0 {
		if _, err := s.db.Exec(`ALTER TABLE intl_fetch_state ADD COLUMN note TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	return nil
}

func validDay(d string) bool {
	_, err := time.Parse(time.DateOnly, d)
	return err == nil
}

func nullFinite(v *float64) any {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return nil
	}
	return *v
}

func nullBool(v *bool) any {
	if v == nil {
		return nil
	}
	return boolInt(*v)
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// ReplaceIntlEarnings 同步一只证券的财报日：同一事务里先删它“还没过去”的财报行（日期或预估区间结束日不早于 from，
// from 是交易所当地“今天”），再写 events 里还没过去的那些（过去的财报日不入库）。预估区间已开始、还没结束的
// （如美东 01-26 至 01-30、今天 01-27）算没过去：照写、照删、照读，否则报价头与风险提示会和“近期没有财报”一样消失。预估日期改了以后旧的那一行不会残留；from 以前已入库的行保留（日历“含近 30 天”用）。
// 日期、时点不合法的条目跳过。返回写入条数。events 为空等于清掉未来的财报行（插件回 none）。
func (s *Store) ReplaceIntlEarnings(ctx context.Context, market, symbol, from string, events []ds.MarketEvent, now time.Time) (int, error) {
	if err := checkIntlKey(market, symbol); err != nil {
		return 0, err
	}
	if !validDay(from) {
		return 0, fmt.Errorf("intl: 非法日期 %q", from)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM intl_event WHERE market=? AND symbol=? AND event_type=? AND `+intlEventNotPast,
		market, symbol, ds.MarketEventEarnings, from, from); err != nil {
		return 0, err
	}
	n := 0
	for _, e := range events {
		if e.Symbol != symbol || e.Type != ds.MarketEventEarnings || !validDay(e.Date) {
			continue
		}
		if e.Timing != "" && e.Timing != ds.EarningsBeforeOpen && e.Timing != ds.EarningsAfterClose {
			continue
		}
		end := e.DateEnd
		if end != "" && (!validDay(end) || end <= e.Date) {
			end = ""
		}
		if e.Date < from && (end == "" || end < from) {
			continue // 已经过去（预估区间也已结束）
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO intl_event(market,symbol,event_type,event_date,date_end,timing,estimated,source,as_of,fetched_at)
			VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(market,symbol,event_type,event_date) DO UPDATE SET date_end=excluded.date_end,
			timing=excluded.timing, estimated=excluded.estimated, source=excluded.source, as_of=excluded.as_of, fetched_at=excluded.fetched_at`,
			market, symbol, e.Type, e.Date, end, e.Timing, nullBool(e.Estimated), clip(e.Source, 40), clip(e.AsOf, 40), ts(now)); err != nil {
			return 0, err
		}
		n++
	}
	return n, tx.Commit()
}

// intlEventNotPast：财报日或预估区间结束日不早于给定日期（两个占位符传同一个日期）。date_end 为空串时比较为假。
const intlEventNotPast = `(event_date>=? OR date_end>=?)`

const intlEventCols = `market,symbol,event_type,event_date,date_end,timing,estimated,source,as_of,fetched_at`

func scanIntlEvents(rows *sql.Rows) ([]IntlEvent, error) {
	defer rows.Close()
	out := []IntlEvent{}
	for rows.Next() {
		var e IntlEvent
		var est sql.NullInt64
		if err := rows.Scan(&e.Market, &e.Symbol, &e.Type, &e.Date, &e.DateEnd, &e.Timing, &est, &e.Source, &e.AsOf, &e.FetchedAt); err != nil {
			return nil, err
		}
		if est.Valid {
			v := est.Int64 != 0
			e.Estimated = &v
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// IntlEarnings 读一只证券还没过去的财报日（日期或预估区间结束日不早于 from），按日期升序。
func (s *Store) IntlEarnings(ctx context.Context, market, symbol, from string) ([]IntlEvent, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT `+intlEventCols+` FROM intl_event WHERE market=? AND symbol=? AND event_type=? AND `+intlEventNotPast+`
		ORDER BY event_date`, market, symbol, ds.MarketEventEarnings, from, from)
	if err != nil {
		return nil, err
	}
	return scanIntlEvents(rows)
}

// IntlEarningsBetween 读一组证券与 [from, to] 有交集的财报日（日期为交易所当地日期；预估区间跨过 from 的也算），按日期、代码升序。
// symbols 为空时返回空。
func (s *Store) IntlEarningsBetween(ctx context.Context, market string, symbols []string, from, to string) ([]IntlEvent, error) {
	if len(symbols) == 0 {
		return []IntlEvent{}, nil
	}
	if len(symbols) > 500 {
		symbols = symbols[:500]
	}
	args := []any{market, ds.MarketEventEarnings, from, from, to}
	for _, sym := range symbols {
		args = append(args, sym)
	}
	rows, err := s.readDB.QueryContext(ctx, `SELECT `+intlEventCols+` FROM intl_event WHERE market=? AND event_type=? AND `+intlEventNotPast+` AND event_date<=?
		AND symbol IN (`+strings.TrimSuffix(strings.Repeat("?,", len(symbols)), ",")+`) ORDER BY event_date, symbol`, args...)
	if err != nil {
		return nil, err
	}
	return scanIntlEvents(rows)
}

// UpsertIntlEstimate 写入一只证券的一致预期（整行替换）。非有限数值存 NULL。
func (s *Store) UpsertIntlEstimate(ctx context.Context, market string, e ds.MarketEstimate, now time.Time) error {
	if err := checkIntlKey(market, e.Symbol); err != nil {
		return err
	}
	period := e.Period
	if period != "" && !validDay(period) {
		period = ""
	}
	var r [5]any
	if e.Ratings != nil {
		r = [5]any{e.Ratings.StrongBuy, e.Ratings.Buy, e.Ratings.Hold, e.Ratings.Sell, e.Ratings.StrongSell}
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO intl_estimate(market,symbol,period,eps_estimate,revenue_estimate,currency,
		rating_strong_buy,rating_buy,rating_hold,rating_sell,rating_strong_sell,target_mean,target_high,target_low,target_currency,as_of,source,fetched_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(market,symbol) DO UPDATE SET period=excluded.period,
		eps_estimate=excluded.eps_estimate, revenue_estimate=excluded.revenue_estimate, currency=excluded.currency,
		rating_strong_buy=excluded.rating_strong_buy, rating_buy=excluded.rating_buy, rating_hold=excluded.rating_hold,
		rating_sell=excluded.rating_sell, rating_strong_sell=excluded.rating_strong_sell, target_mean=excluded.target_mean,
		target_high=excluded.target_high, target_low=excluded.target_low, target_currency=excluded.target_currency,
		as_of=excluded.as_of, source=excluded.source, fetched_at=excluded.fetched_at`,
		market, e.Symbol, period, nullFinite(e.EpsEstimate), nullFinite(e.RevenueEstimate), clip(strings.ToUpper(e.Currency), 8),
		r[0], r[1], r[2], r[3], r[4], nullFinite(e.TargetMean), nullFinite(e.TargetHigh), nullFinite(e.TargetLow),
		clip(strings.ToUpper(e.TargetCurrency), 8), clip(e.AsOf, 40), clip(e.Source, 40), ts(now))
	return err
}

// DeleteIntlEstimate 删掉一只证券的一致预期（插件回 none：本来就没有）。
func (s *Store) DeleteIntlEstimate(ctx context.Context, market, symbol string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM intl_estimate WHERE market=? AND symbol=?`, market, symbol)
	return err
}

// IntlEstimate 读一只证券的一致预期；没有记录时 found 为 false、err 为 nil。
func (s *Store) IntlEstimate(ctx context.Context, market, symbol string) (IntlEstimate, bool, error) {
	var e IntlEstimate
	var eps, rev, tm, th, tl sql.NullFloat64
	var r [5]sql.NullInt64
	err := s.readDB.QueryRowContext(ctx, `SELECT market,symbol,period,eps_estimate,revenue_estimate,currency,
		rating_strong_buy,rating_buy,rating_hold,rating_sell,rating_strong_sell,target_mean,target_high,target_low,target_currency,as_of,source,fetched_at
		FROM intl_estimate WHERE market=? AND symbol=?`, market, symbol).Scan(&e.Market, &e.Symbol, &e.Period, &eps, &rev, &e.Currency,
		&r[0], &r[1], &r[2], &r[3], &r[4], &tm, &th, &tl, &e.TargetCurrency, &e.AsOf, &e.Source, &e.FetchedAt)
	if err == sql.ErrNoRows {
		return IntlEstimate{}, false, nil
	}
	if err != nil {
		return IntlEstimate{}, false, err
	}
	f := func(v sql.NullFloat64) *float64 {
		if !v.Valid {
			return nil
		}
		x := v.Float64
		return &x
	}
	e.EPS, e.Revenue, e.TargetMean, e.TargetHigh, e.TargetLow = f(eps), f(rev), f(tm), f(th), f(tl)
	if r[0].Valid && r[1].Valid && r[2].Valid && r[3].Valid && r[4].Valid {
		e.Ratings = &ds.MarketRatings{StrongBuy: int(r[0].Int64), Buy: int(r[1].Int64), Hold: int(r[2].Int64), Sell: int(r[3].Int64), StrongSell: int(r[4].Int64)}
	}
	return e, true, nil
}

// SetIntlFetchState 记一次同步结果：
//   - ok / none：清掉失败原因与失败起始时间，记成功时间；reason 参数在这里当附注写进 note（空串清掉）；
//   - failed：写原因；失败起始时间只在“由好变坏”时写（at 为空用 now），连续失败保持第一次失败的时间；
//   - pending：只更新检查时间；原来是 failed 的保持 failed（重试还在路上，取不到的那一行不能先消失）。
func (s *Store) SetIntlFetchState(ctx context.Context, market, symbol, dataset, status, reason, at string, now time.Time) error {
	if err := checkIntlKey(market, symbol); err != nil {
		return err
	}
	stamp := ts(now)
	switch status {
	case IntlFetchOK, IntlFetchNone:
		_, err := s.db.ExecContext(ctx, `INSERT INTO intl_fetch_state(market,symbol,dataset,status,reason,failed_since,last_ok_at,checked_at,note)
			VALUES(?,?,?,?,'','',?,?,?) ON CONFLICT(market,symbol,dataset) DO UPDATE SET status=excluded.status, reason='', failed_since='',
			last_ok_at=excluded.last_ok_at, checked_at=excluded.checked_at, note=excluded.note`, market, symbol, dataset, status, stamp, stamp, clip(reason, 200))
		return err
	case IntlFetchFailed:
		if at == "" {
			at = stamp
		}
		_, err := s.db.ExecContext(ctx, `INSERT INTO intl_fetch_state(market,symbol,dataset,status,reason,failed_since,last_ok_at,checked_at)
			VALUES(?,?,?,?,?,?,'',?) ON CONFLICT(market,symbol,dataset) DO UPDATE SET status=excluded.status, reason=excluded.reason,
			failed_since=CASE WHEN intl_fetch_state.status=? AND intl_fetch_state.failed_since<>'' THEN intl_fetch_state.failed_since ELSE excluded.failed_since END,
			checked_at=excluded.checked_at`, market, symbol, dataset, status, clip(reason, 200), at, stamp, IntlFetchFailed)
		return err
	case IntlFetchPending:
		_, err := s.db.ExecContext(ctx, `INSERT INTO intl_fetch_state(market,symbol,dataset,status,reason,failed_since,last_ok_at,checked_at)
			VALUES(?,?,?,?,'','','',?) ON CONFLICT(market,symbol,dataset) DO UPDATE SET
			status=CASE WHEN intl_fetch_state.status=? THEN intl_fetch_state.status ELSE excluded.status END, checked_at=excluded.checked_at`,
			market, symbol, dataset, status, stamp, IntlFetchFailed)
		return err
	}
	return fmt.Errorf("intl: 未知同步状态 %q", status)
}

const intlFetchStateCols = `market,symbol,dataset,status,reason,failed_since,last_ok_at,checked_at,note`

func scanIntlFetchState(sc interface{ Scan(...any) error }) (IntlFetchState, error) {
	var st IntlFetchState
	err := sc.Scan(&st.Market, &st.Symbol, &st.Dataset, &st.Status, &st.Reason, &st.FailedSince, &st.LastOKAt, &st.CheckedAt, &st.Note)
	return st, err
}

// IntlFetchStateOf 读一只证券某类数据的同步状态；从没同步过时 found 为 false、err 为 nil。
func (s *Store) IntlFetchStateOf(ctx context.Context, market, symbol, dataset string) (IntlFetchState, bool, error) {
	st, err := scanIntlFetchState(s.readDB.QueryRowContext(ctx, `SELECT `+intlFetchStateCols+` FROM intl_fetch_state
		WHERE market=? AND symbol=? AND dataset=?`, market, symbol, dataset))
	if err == sql.ErrNoRows {
		return IntlFetchState{}, false, nil
	}
	if err != nil {
		return IntlFetchState{}, false, err
	}
	return st, true, nil
}

// IntlFetchStates 读一个市场某类数据的全部同步状态，键为代码。
func (s *Store) IntlFetchStates(ctx context.Context, market, dataset string) (map[string]IntlFetchState, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT `+intlFetchStateCols+` FROM intl_fetch_state WHERE market=? AND dataset=?`, market, dataset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]IntlFetchState{}
	for rows.Next() {
		st, err := scanIntlFetchState(rows)
		if err != nil {
			return nil, err
		}
		out[st.Symbol] = st
	}
	return out, rows.Err()
}
