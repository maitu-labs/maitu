package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// v6-W3（方案 4.6）：信号表现按口径过滤后的上线统计。signal_log 只追加、不改历史行，口径只能在汇总时按 payload 过滤：
// 择时信号的上线样本只算正式底部 / 顶部信号（payload.type ∈ {BUY_DIP, SELL_PEAK} 且 observe=false），与回测同口径。

// SignalFilter 是汇总时对 payload 的过滤条件；零值表示不过滤。
type SignalFilter struct {
	Types          []string // payload.type 必须在其中（空表示不限）
	ExcludeObserve bool     // 排除 payload.observe=true 的记录
}

// sql 返回追加到 WHERE 的条件与参数（mt.db 是 SQLite，json_extract 两种构建模式都可用）。
func (f SignalFilter) sql() (string, []any) {
	var conds []string
	var args []any
	if len(f.Types) > 0 {
		conds = append(conds, `json_extract(s.payload,'$.type') IN (`+placeholders(len(f.Types))+`)`)
		for _, t := range f.Types {
			args = append(args, t)
		}
	}
	if f.ExcludeObserve {
		conds = append(conds, `COALESCE(json_extract(s.payload,'$.observe'),0)=0`)
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " AND " + strings.Join(conds, " AND "), args
}

// 旧口径与缺全收益的结果保留位置供回填，任何一项平均值都不能混入旧数。
const outcomeStats = `COUNT(o.signal_id) FILTER (WHERE ` + currentOutcome + `),
 COUNT(DISTINCT o.entry_date) FILTER (WHERE ` + currentOutcome + ` AND o.entry_date<>''),
 AVG(o.ret) FILTER (WHERE ` + currentOutcome + `), AVG(o.excess) FILTER (WHERE ` + currentOutcome + `),
 COUNT(o.excess) FILTER (WHERE ` + currentOutcome + `),
 AVG(o.hit) FILTER (WHERE ` + currentOutcome + `), COUNT(o.hit) FILTER (WHERE ` + currentOutcome + `),
 COUNT(o.hit) FILTER (WHERE o.hit=1 AND ` + currentOutcome + `),
 AVG(o.max_dd) FILTER (WHERE ` + currentOutcome + `), COUNT(*) FILTER (WHERE o.equal_estimate=1 AND ` + currentOutcome + `),
 COUNT(o.signal_id) FILTER (WHERE (o.market_codes='' OR o.tr_ready IS NULL) AND NOT ` + currentOutcome + `),
 COUNT(o.signal_id) FILTER (WHERE o.tr_ready=0 AND o.market_codes IS NOT '')`

// SignalStatsFiltered 与 SignalStats 同口径（只统计 source=live、未被修正替代的记录），另按 filter 过滤 payload。
func (s *Store) SignalStatsFiltered(ctx context.Context, kind, subject, version string, horizon int, filter SignalFilter) (SignalStats, error) {
	var st SignalStats
	extra, extraArgs := filter.sql()
	where := `s.source=? AND s.kind=? AND (?='' OR s.subject=?) AND (?='' OR s.params_version=?) AND ` + signalActive + extra
	args := append([]any{SignalSourceLive, kind, subject, subject, version, version}, extraArgs...)
	var since sql.NullString
	if err := s.readDB.QueryRowContext(ctx, `SELECT COUNT(*), MIN(s.trade_date) FROM signal_log s WHERE `+where, args...).Scan(&st.Count, &since); err != nil {
		return st, err
	}
	st.Since = since.String
	if st.Count == 0 {
		return st, nil
	}
	var avgRet, avgExcess, hitRate, maxDD sql.NullFloat64
	err := s.readDB.QueryRowContext(ctx, `SELECT `+outcomeStats+`
		FROM signal_outcome o JOIN signal_log s ON s.id=o.signal_id WHERE o.horizon=? AND `+where,
		append([]any{horizon}, args...)...).Scan(&st.N, &st.EntryDays, &avgRet, &avgExcess, &st.ExcessN, &hitRate, &st.HitN, &st.Hits, &maxDD, &st.Estimated, &st.Recomputing, &st.MissingTotalReturn)
	if err != nil {
		return st, err
	}
	for _, pair := range []struct {
		src sql.NullFloat64
		dst **float64
	}{{avgRet, &st.AvgRet}, {avgExcess, &st.AvgExcess}, {hitRate, &st.HitRate}, {maxDD, &st.MaxDD}} {
		if pair.src.Valid {
			v := pair.src.Float64
			*pair.dst = &v
		}
	}
	return st, nil
}

// SignalLogSince 返回本机最早一条上线信号的交易日（不分类别、不分参数版本）；没有记录时为空。
func (s *Store) SignalLogSince(ctx context.Context) (string, error) {
	var since sql.NullString
	err := s.readDB.QueryRowContext(ctx, `SELECT MIN(trade_date) FROM signal_log WHERE source=?`, SignalSourceLive).Scan(&since)
	return since.String, err
}

// EarliestSignalEmitted 返回按同一口径（source=live、未被替代、version 与 filter 过滤）计入样本的最早一条信号的发出时刻；
// 没有记录时 ok=false。首批到期日按它和评估侧同一条入场规则推算（15:00 及以后发出的从下一交易日起算）。
func (s *Store) EarliestSignalEmitted(ctx context.Context, kind, subject, version string, filter SignalFilter) (time.Time, bool, error) {
	extra, extraArgs := filter.sql()
	var first sql.NullString
	err := s.readDB.QueryRowContext(ctx, `SELECT MIN(s.emitted_at) FROM signal_log s
		WHERE s.source=? AND s.kind=? AND (?='' OR s.subject=?) AND (?='' OR s.params_version=?) AND `+signalActive+extra,
		append([]any{SignalSourceLive, kind, subject, subject, version, version}, extraArgs...)...).Scan(&first)
	if err != nil || !first.Valid {
		return time.Time{}, false, err
	}
	t, err := time.Parse(time.RFC3339, first.String)
	return t, err == nil, err
}

// ScreenerSignalStats 一次汇总所有内置方案。期限条件放在 JOIN 中，让尚未到期的信号仍计入记录数。
func (s *Store) ScreenerSignalStats(ctx context.Context, horizon int) (map[string]SignalStats, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT s.subject, COUNT(*), MIN(s.trade_date), `+outcomeStats+`
		FROM signal_log s LEFT JOIN signal_outcome o ON o.signal_id=s.id AND o.horizon=?
		WHERE s.source=? AND s.kind=? AND `+signalActive+` GROUP BY s.subject`, horizon, SignalSourceLive, SignalScreener)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]SignalStats{}
	for rows.Next() {
		var id string
		var st SignalStats
		if err := rows.Scan(&id, &st.Count, &st.Since, &st.N, &st.EntryDays, &st.AvgRet, &st.AvgExcess, &st.ExcessN, &st.HitRate, &st.HitN, &st.Hits, &st.MaxDD, &st.Estimated, &st.Recomputing, &st.MissingTotalReturn); err != nil {
			return nil, err
		}
		out[id] = st
	}
	return out, rows.Err()
}
