package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	ds "market-thermometer/internal/datasource"
)

const pendingScreenerWrite = "screener.pending"

// ErrMarketChanging 表示数据还在变，不能把结果发布成当前版本。
var ErrMarketChanging = errors.New("行情数据正在更新，请稍后重算")

const screenerDataVersionKey = "screener.data_version"

// screenerHistoryKey：只有改动早于 screenerHistoryDays 天的数据时才加 1。每天的增量同步不会让很久以前的历史截面过时，
// 存下来的历史筛选结果（preset_screen.go）按它判断还能不能用。
const (
	screenerHistoryKey  = "screener.history_version"
	screenerHistoryDays = 30
)

// 行情写锁覆盖登记、行情事务、清单更新和版本发布。下一次写入合并未完成的登记，
// 不能让一次近期补数把上一次历史更正的登记清掉。登记值是本批最早日期。
func (s *Store) recoverScreenerWrite(ctx context.Context) error {
	raw, err := s.Setting(ctx, pendingScreenerWrite)
	if err != nil || raw == "" {
		return err
	}
	day, _ := strconv.Atoi(raw)
	return s.bumpScreenerDataVersion(ctx, day)
}

// writeMarketBatch 在写行情前持久登记。minDay=0 表示可能涉及全部历史，负数表示不影响选股。
// after 在行情提交后补元数据，即使失败也必须推进版本。
func (s *Store) writeMarketBatch(ctx context.Context, minDay int, fn func(*sql.Tx) error, after func() error) error {
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	lost := s.AnalyticsVersionLost()
	if minDay >= 0 {
		if lost {
			raw, err := s.Setting(ctx, pendingScreenerWrite)
			if err != nil {
				return err
			}
			previous, _ := strconv.Atoi(raw)
			minDay = min(minDay, previous)
		}
		if err := s.SetSetting(ctx, pendingScreenerWrite, strconv.Itoa(minDay)); err != nil {
			return err
		}
		s.versionLost.Store(true)
	}
	if err := fn(tx); err != nil {
		if minDay >= 0 && !lost { // 未提交，旧结果仍有效。
			if _, e := s.db.ExecContext(context.WithoutCancel(ctx), "DELETE FROM meta WHERE key=?", pendingScreenerWrite); e == nil {
				s.versionLost.Store(false)
			}
		}
		return err
	}
	if err := tx.Commit(); err != nil || minDay < 0 {
		return err
	}
	if after != nil {
		err = after()
	}
	if e := s.bumpScreenerDataVersion(ctx, minDay); e != nil {
		return errors.Join(err, fmt.Errorf("行情已写入，版本未更新: %w", e))
	}
	return err
}

// 行情已提交，发布版本不能跟着请求取消。版本与清除登记在同一个元库事务里。
func (s *Store) bumpScreenerDataVersion(ctx context.Context, minDay int) (err error) {
	defer func() { s.versionLost.Store(err != nil) }()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := advanceScreenerVersions(ctx, tx, minDay); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM meta WHERE key=?", pendingScreenerWrite); err != nil {
		return err
	}
	return tx.Commit()
}

func advanceScreenerVersions(ctx context.Context, tx *sql.Tx, minDay int) error {
	keys := []string{screenerDataVersionKey}
	if minDay < screenerHistoryBefore(time.Now()) {
		keys = append(keys, screenerHistoryKey)
	}
	for _, key := range keys {
		if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key,value) VALUES(?,'1') ON CONFLICT(key) DO UPDATE SET value=CAST(meta.value AS INTEGER)+1`, key); err != nil {
			return err
		}
	}
	return nil
}

// screenerHistoryBefore：早于这一天的数据算历史（YYYYMMDD）。
func screenerHistoryBefore(now time.Time) int {
	return dateInt(now.AddDate(0, 0, -screenerHistoryDays).Format(time.DateOnly))
}

func (s *Store) screenerHistoryVersion(ctx context.Context) (string, error) {
	return s.screenerVersion(ctx, screenerHistoryKey)
}

// screenerAlgoVersion 跟在数据版本后面组成快照版本：选股的计算口径变了（例如 v5-D 股息率 TTM 不再重复计入下一年同期）
// 时改它，升级后已存的快照自动作废、按新口径重算，不用等下一次数据同步。
const screenerAlgoVersion = "a4"

func (s *Store) screenerDataVersion(ctx context.Context) (string, error) {
	return s.screenerVersion(ctx, screenerDataVersionKey)
}

// 版本和登记用同一条查询读取。空版本只允许直算，不能读写缓存。
func (s *Store) screenerVersion(ctx context.Context, key string) (string, error) {
	var v string
	err := s.readDB.QueryRowContext(ctx, `SELECT COALESCE((SELECT value FROM meta WHERE key=?),'0')
		WHERE NOT EXISTS (SELECT 1 FROM meta WHERE key=?)`, key, pendingScreenerWrite).Scan(&v)
	if err == sql.ErrNoRows || s.AnalyticsVersionLost() {
		return "", nil
	}
	return v + "+" + screenerAlgoVersion, err
}

func (s *Store) AnalyticsVersionLost() bool { return s.versionLost.Load() }

// AnalyticsVersion 是选股、市场广度等全市场计算所依赖数据的版本，任何一次写入都会变。
func (s *Store) AnalyticsVersion(ctx context.Context) (string, error) {
	return s.screenerDataVersion(ctx)
}

// ScreenerBacktestVersion 同日补齐财报、估值或中证全收益后，旧回测也要失效。
func (s *Store) ScreenerBacktestVersion(ctx context.Context) (string, error) {
	v, err := s.AnalyticsVersion(ctx)
	if err != nil {
		return "", err
	}
	if v == "" {
		return "", ErrMarketChanging
	}
	var count int
	var fetched string
	err = s.duckRead.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(MAX(fetched_at),'') FROM raw_metric WHERE metric=? AND source='csindex'`, string(ds.CNHS300TRClose)).Scan(&count, &fetched)
	return v + "|" + strconv.Itoa(count) + "|" + fetched, err
}
