package store

// v8-G3（G3b）：intl_fetch_state 的临时副本。与 G3a（internal/store/intl_events.go）的表、常量、类型和函数签名完全相同，
// 两个 PR 谁后合入，谁删掉自己这份（G3b 删本文件与 store.go 里的 "intl-fetch-state-g3b" 一行）。
//
// intl_fetch_state 记每只证券每类数据（events / estimates / financials）最近一次取数的结果：
//   - ok / none：清掉原因和开始失败时间，last_ok_at=now（“查过了，本来就没有”也算一次成功的查询）；
//   - failed：原因截到 200 字；failed_since 只在由好变坏时写（at 为空串时用 now）；
//   - pending：状态记成 pending 并更新 checked_at（last_ok_at 不动）；原来是 failed 的仍是 failed（插件还在后台取，不把失败悄悄抹掉）。

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 取数状态（intl_fetch_state.status）。
const (
	IntlFetchOK      = "ok"
	IntlFetchNone    = "none"
	IntlFetchPending = "pending"
	IntlFetchFailed  = "failed"
)

// IntlFetchState 是 intl_fetch_state 的一行。时间都是 RFC3339 UTC 字符串，空串表示没有。
type IntlFetchState struct {
	Market      string `json:"market"`
	Symbol      string `json:"symbol"`
	Dataset     string `json:"dataset"`
	Status      string `json:"status"`
	Reason      string `json:"reason,omitempty"`
	FailedSince string `json:"failedSince,omitempty"`
	LastOKAt    string `json:"lastOkAt,omitempty"`
	CheckedAt   string `json:"checkedAt,omitempty"`
}

func (s *Store) migrateIntlFetchStateG3b() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS intl_fetch_state (
		market       TEXT NOT NULL,
		symbol       TEXT NOT NULL,
		dataset      TEXT NOT NULL,
		status       TEXT NOT NULL,
		reason       TEXT NOT NULL DEFAULT '',
		failed_since TEXT NOT NULL DEFAULT '',
		last_ok_at   TEXT NOT NULL DEFAULT '',
		checked_at   TEXT NOT NULL,
		PRIMARY KEY (market, symbol, dataset)
	)`)
	return err
}

// SetIntlFetchState 写一次取数结果（规则见文件头）。at 是失败时间（插件 failed[].at 原样，RFC3339；空串=用 now），只在 failed 时有意义；
// now 写 checked_at 和成功时间。
func (s *Store) SetIntlFetchState(ctx context.Context, market, symbol, dataset, status, reason, at string, now time.Time) error {
	if err := checkIntlKey(market, symbol); err != nil {
		return err
	}
	if dataset == "" || len(dataset) > 32 {
		return fmt.Errorf("dataset %q 不合法", dataset)
	}
	ts := now.UTC().Format(time.RFC3339)
	switch status {
	case IntlFetchOK, IntlFetchNone:
		_, err := s.db.ExecContext(ctx, `INSERT INTO intl_fetch_state(market,symbol,dataset,status,reason,failed_since,last_ok_at,checked_at)
			VALUES (?,?,?,?,'','',?,?)
			ON CONFLICT(market,symbol,dataset) DO UPDATE SET status=excluded.status, reason='', failed_since='',
			last_ok_at=excluded.last_ok_at, checked_at=excluded.checked_at`, market, symbol, dataset, status, ts, ts)
		return err
	case IntlFetchFailed:
		since := ts
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(at)); err == nil {
			since = t.UTC().Format(time.RFC3339)
		}
		_, err := s.db.ExecContext(ctx, `INSERT INTO intl_fetch_state(market,symbol,dataset,status,reason,failed_since,last_ok_at,checked_at)
			VALUES (?,?,?,'failed',?,?,'',?)
			ON CONFLICT(market,symbol,dataset) DO UPDATE SET status='failed', reason=excluded.reason,
			failed_since=CASE WHEN intl_fetch_state.status='failed' AND intl_fetch_state.failed_since<>'' THEN intl_fetch_state.failed_since ELSE excluded.failed_since END,
			checked_at=excluded.checked_at`, market, symbol, dataset, truncRunesG3b(reason, 200), since, ts)
		return err
	case IntlFetchPending:
		_, err := s.db.ExecContext(ctx, `INSERT INTO intl_fetch_state(market,symbol,dataset,status,reason,failed_since,last_ok_at,checked_at)
			VALUES (?,?,?,'pending','','','',?)
			ON CONFLICT(market,symbol,dataset) DO UPDATE SET
			status=CASE WHEN intl_fetch_state.status='failed' THEN intl_fetch_state.status ELSE excluded.status END, checked_at=excluded.checked_at`,
			market, symbol, dataset, ts)
		return err
	}
	return fmt.Errorf("取数状态 %q 不合法", status)
}

const intlFetchStateCols = `market,symbol,dataset,status,reason,failed_since,last_ok_at,checked_at`

func scanIntlFetchState(sc interface{ Scan(...any) error }) (IntlFetchState, error) {
	var st IntlFetchState
	err := sc.Scan(&st.Market, &st.Symbol, &st.Dataset, &st.Status, &st.Reason, &st.FailedSince, &st.LastOKAt, &st.CheckedAt)
	return st, err
}

// IntlFetchStateOf 返回一只证券某类数据的取数状态；没同步过时 found=false、err=nil。
func (s *Store) IntlFetchStateOf(ctx context.Context, market, symbol, dataset string) (IntlFetchState, bool, error) {
	st, err := scanIntlFetchState(s.readDB.QueryRowContext(ctx, `SELECT `+intlFetchStateCols+` FROM intl_fetch_state WHERE market=? AND symbol=? AND dataset=?`,
		market, symbol, dataset))
	if errors.Is(err, sql.ErrNoRows) {
		return IntlFetchState{}, false, nil
	}
	if err != nil {
		return IntlFetchState{}, false, err
	}
	return st, true, nil
}

// IntlFetchStates 返回 market 下某类数据的全部取数状态（键为代码）。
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

func truncRunesG3b(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
