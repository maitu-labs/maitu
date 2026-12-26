package store

import (
	"context"
	"database/sql"
	"strconv"
	"time"

	ds "market-thermometer/internal/datasource"
)

const screenerDataVersionKey = "screener.data_version"

// screenerHistoryKey：只有改动早于 screenerHistoryDays 天的数据时才加 1。每天的增量同步不会让很久以前的历史截面过时，
// 存下来的历史筛选结果（preset_screen.go）按它判断还能不能用。
const (
	screenerHistoryKey  = "screener.history_version"
	screenerHistoryDays = 30
)

// bumpScreenerDataVersion 在行情库提交之后调用。两个库没法放进同一个事务，所以不跟着请求或同步任务取消：
// 数据已经写进去了，版本号没加的话，按版本缓存的结果（选股快照、因子研究）会一直是旧的。
// minDay 是这批数据里最早的日期（YYYYMMDD），说不清时传 0，按改动了历史处理。
func (s *Store) bumpScreenerDataVersion(ctx context.Context, minDay int) (err error) {
	// 没加上的话库已经变了而版本没变：记下来，按版本留着的结果先停用，下一次加上了再恢复
	defer func() { s.versionLost.Store(err != nil) }()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw string
	err = tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key=?`, screenerDataVersionKey).Scan(&raw)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	version, _ := strconv.ParseInt(raw, 10, 64)
	if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, screenerDataVersionKey, strconv.FormatInt(version+1, 10)); err != nil {
		return err
	}
	if minDay < screenerHistoryBefore(time.Now()) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key,value) VALUES(?,'1') ON CONFLICT(key) DO UPDATE SET value=CAST(meta.value AS INTEGER)+1`, screenerHistoryKey); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// screenerHistoryBefore：早于这一天的数据算历史（YYYYMMDD）。
func screenerHistoryBefore(now time.Time) int {
	return dateInt(now.AddDate(0, 0, -screenerHistoryDays).Format(time.DateOnly))
}

func (s *Store) screenerHistoryVersion(ctx context.Context) (string, error) {
	value := "0"
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key=?`, screenerHistoryKey).Scan(&value)
	if err == sql.ErrNoRows {
		err = nil
	}
	return value + "+" + screenerAlgoVersion, err
}

// screenerAlgoVersion 跟在数据版本后面组成快照版本：选股的计算口径变了（例如 v5-D 股息率 TTM 不再重复计入下一年同期）
// 时改它，升级后已存的快照自动作废、按新口径重算，不用等下一次数据同步。
const screenerAlgoVersion = "a5" // 看盘和选股统一估值窗口、同值计数和最低样本数

func (s *Store) screenerDataVersion(ctx context.Context) (string, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key=?`, screenerDataVersionKey).Scan(&value)
	if err == sql.ErrNoRows {
		return "0+" + screenerAlgoVersion, nil
	}
	return value + "+" + screenerAlgoVersion, err
}

// AnalyticsVersionLost 报告最近一次行情写入后版本号是不是没能加上；为 true 时不要按 AnalyticsVersion 复用算好的结果。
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
	var count int
	var fetched string
	err = s.duckRead.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(MAX(fetched_at),'') FROM raw_metric WHERE metric=? AND source='csindex'`, string(ds.CNHS300TRClose)).Scan(&count, &fetched)
	return v + "|" + strconv.Itoa(count) + "|" + fetched, err
}
