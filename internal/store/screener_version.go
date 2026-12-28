package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const pendingScreenerWrite = "screener.pending."

// ErrMarketChanging 表示数据还在变，不能把结果发布成当前版本。
var ErrMarketChanging = errors.New("行情数据正在更新，请稍后重算")

const screenerDataVersionKey = "screener.data_version"

// screenerHistoryKey：只有改动早于 screenerHistoryDays 天的数据时才加 1。每天的增量同步不会让很久以前的历史截面过时，
// 存下来的历史筛选结果（preset_screen.go）按它判断还能不能用。
const (
	screenerHistoryKey  = "screener.history_version"
	screenerHistoryDays = 30
)

// 每个 Store 使用独立前缀。启动时只处理当时遗留的登记，之后只处理自己的。
func (s *Store) recoverScreenerWrite(ctx context.Context) error {
	s.pendingPrefix = rand.Text() + "."
	// 启动时没有在线写入竞争。遗留登记可能有多批，随开库处理完，不套单次在线发布时限。
	return s.publishScreenerVersion(ctx, -1, pendingScreenerWrite)
}

// 登记按可能受影响的最早日期，提交后按实际变化日期推进。初值为负表示先不登记，
// 若 fn 在事务内发现更正，仍要在行情对读者可见之前登记，才能在进程中断后恢复版本。
func (s *Store) writeMarketChanges(ctx context.Context, day *int, fn func(*sql.Tx) error, after func() error, changes ...outcomeChanges) error {
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	first := *day
	key := pendingScreenerWrite + s.pendingPrefix + rand.Text()
	registered := first >= 0
	if registered {
		if err := s.SetSetting(ctx, key, strconv.Itoa(first)); err != nil {
			return err
		}
	}
	// 回滚后只清本批登记。请求可能已取消，不能用原上下文清理。
	abort := func(cause error) error {
		_ = tx.Rollback()
		if !registered {
			return cause
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_, e := s.db.ExecContext(cleanup, "DELETE FROM meta WHERE key=?", key)
		if e != nil {
			s.versionLost.Store(true)
			return errors.Join(cause, e)
		}
		return cause // 补日线用 sql.ErrNoRows 表示没有新增。
	}
	if err := fn(tx); err != nil {
		return abort(err)
	}
	// 混合批次里的旧数据可能全都没变。提交前缩小登记，重启恢复时也按实际变化处理。
	// 日期放在开头，旧登记和 CAST(value AS INTEGER) 仍可用。更正范围必须在行情提交前持久化。
	value := strconv.Itoa(*day)
	if len(changes) > 0 && len(changes[0]) > 0 {
		raw, err := json.Marshal(changes[0])
		if err != nil {
			return abort(err)
		}
		value += "|" + string(raw)
	}
	if first != *day || strings.Contains(value, "|") {
		if err := s.SetSetting(ctx, key, value); err != nil {
			return abort(err)
		}
		registered = true
	}
	if err := ctx.Err(); err != nil {
		return abort(err)
	}
	if !registered {
		return tx.Commit()
	}
	if err := tx.Commit(); err != nil {
		if errors.Is(err, sql.ErrTxDone) || tx.Rollback() == nil {
			return abort(err)
		}
		// 驱动已收到提交请求，无法确认是否落库。仍在写锁内，按可能已提交发布。
		return errors.Join(err, s.bumpScreenerDataVersion(ctx, *day))
	}
	if after != nil {
		err = after()
	}
	if e := s.bumpScreenerDataVersion(ctx, *day); e != nil {
		return errors.Join(err, fmt.Errorf("行情已写入，版本未更新: %w", e))
	}
	return err
}

func (s *Store) bumpScreenerDataVersion(ctx context.Context, minDay int) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return s.publishScreenerVersion(ctx, minDay, pendingScreenerWrite+s.pendingPrefix)
}

// 行情已提交，发布版本不能跟着请求取消。版本与清除登记在同一个元库事务里。
func (s *Store) publishScreenerVersion(ctx context.Context, minDay int, prefix string) (err error) {
	defer func() { s.versionLost.Store(err != nil) }()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "DELETE FROM meta WHERE key GLOB ? RETURNING value", prefix+"*")
	if err != nil {
		return err
	}
	defer rows.Close()
	var corrections []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return err
		}
		date, raw, ok := strings.Cut(value, "|")
		if d, _ := strconv.Atoi(date); d >= 0 && (minDay < 0 || d < minDay) {
			minDay = d
		}
		if ok {
			corrections = append(corrections, raw)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := invalidateSignalOutcomes(ctx, tx, corrections); err != nil {
		return err
	}
	if err := advanceScreenerVersions(ctx, tx, minDay); err != nil {
		return err
	}
	return tx.Commit()
}

func advanceScreenerVersions(ctx context.Context, tx *sql.Tx, minDay int) error {
	if minDay < 0 {
		return nil
	}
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
const screenerAlgoVersion = "a5" // 看盘和选股统一估值窗口、同值计数和最低样本数

// CurrentScreenerAlgo 在行情写入、暂时读不到新版本号时也能核对上次回测的计算口径。
func CurrentScreenerAlgo(version string) bool {
	_, algo, _ := strings.Cut(version, "+")
	return algo == screenerAlgoVersion
}

func (s *Store) screenerDataVersion(ctx context.Context) (string, error) {
	return s.screenerVersion(ctx, screenerDataVersionKey)
}

// 版本和登记用同一条查询读取。空版本只允许直算，不能读写缓存。
func (s *Store) screenerVersion(ctx context.Context, key string) (string, error) {
	return s.readScreenerVersion(ctx, s.readDB, key)
}

func (s *Store) readScreenerVersion(ctx context.Context, db execQuerier, key string) (string, error) {
	var v string
	err := db.QueryRowContext(ctx, `SELECT COALESCE((SELECT value FROM meta WHERE key=?),'0')
		WHERE NOT EXISTS (SELECT 1 FROM meta WHERE key GLOB ?)`, key, pendingScreenerWrite+"*").Scan(&v)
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
	return v, nil
}

// MultiFactorDataVersion 的前半段决定旧结论能否继续展示和用于模拟，后半段只决定是否需要后台更新。
func (s *Store) MultiFactorDataVersion(ctx context.Context) (string, error) {
	rev, err := s.HS300CalendarRevision(ctx)
	if err != nil {
		return "", err
	}
	// 两段版本和登记必须来自同一次读取。否则中途登记的历史更正会被误当作近期写入。
	var history, latest string
	var pending bool
	err = s.readDB.QueryRowContext(ctx, `SELECT COALESCE((SELECT value FROM meta WHERE key=?),'0'),
		COALESCE((SELECT value FROM meta WHERE key=?),'0'), EXISTS (SELECT 1 FROM meta WHERE key GLOB ?)
		WHERE NOT EXISTS (SELECT 1 FROM meta WHERE key GLOB ? AND CAST(value AS INTEGER) BETWEEN 0 AND ?-1)`,
		screenerHistoryKey, screenerDataVersionKey, pendingScreenerWrite+"*", pendingScreenerWrite+"*",
		screenerHistoryBefore(time.Now())).Scan(&history, &latest, &pending)
	if err == sql.ErrNoRows {
		return "", ErrMarketChanging
	}
	if err != nil {
		return "", err
	}
	prefix := fmt.Sprintf("%s+%s+%d/", history, screenerAlgoVersion, rev)
	if pending || s.AnalyticsVersionLost() {
		return prefix, ErrMarketChanging
	}
	return prefix + latest + "+" + screenerAlgoVersion, nil
}
