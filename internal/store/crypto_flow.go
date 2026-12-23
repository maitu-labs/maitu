package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// v8-G5 永续主动买卖比与大户持仓多空比存储（market.duckdb 的 crypto_flow，随 duckSchema 幂等建表）。
// 一张表两种序列，kind 区分；SQL 只用两种引擎都支持的语法（ON CONFLICT ... DO UPDATE、MAX）。

// 序列种类。
const (
	CryptoFlowTaker       = "taker"        // 主动买卖比：ratio=买入量/卖出量，long_side/short_side=主动买入/卖出量（币数）
	CryptoFlowTopPosition = "top_position" // 大户持仓多空比：ratio=多头持仓/空头持仓，long_side/short_side=多/空持仓占比（0–1，可空）
)

// CryptoFlowPoint 是一条比值记录。LongSide/ShortSide 来源不提供时为 nil（不用 0 冒充）。
type CryptoFlowPoint struct {
	T         int64
	Ratio     float64
	LongSide  *float64
	ShortSide *float64
}

func validFlowKind(kind string) error {
	if kind != CryptoFlowTaker && kind != CryptoFlowTopPosition {
		return fmt.Errorf("crypto_flow: 未知种类 %q", kind)
	}
	return nil
}

// SaveCryptoFlow 批量覆盖写入（同 venue/symbol/kind/period/t 更新比值与分量）。
func (s *Store) SaveCryptoFlow(ctx context.Context, venue, symbol, kind, period string, pts []CryptoFlowPoint) error {
	if err := validFlowKind(kind); err != nil {
		return err
	}
	if len(pts) == 0 {
		return nil
	}
	dedup := make([]CryptoFlowPoint, 0, len(pts))
	pos := make(map[int64]int, len(pts))
	for _, p := range pts {
		if idx, ok := pos[p.T]; ok {
			dedup[idx] = p
		} else {
			pos[p.T] = len(dedup)
			dedup = append(dedup, p)
		}
	}
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const chunk = 300
	for i := 0; i < len(dedup); i += chunk {
		part := dedup[i:min(i+chunk, len(dedup))]
		var sb strings.Builder
		sb.WriteString(`INSERT INTO crypto_flow(venue,symbol,kind,period,t,ratio,long_side,short_side) VALUES `)
		args := make([]any, 0, len(part)*8)
		for j, p := range part {
			if j > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(`(?,?,?,?,?,?,?,?)`)
			args = append(args, venue, symbol, kind, period, p.T, p.Ratio, p.LongSide, p.ShortSide)
		}
		sb.WriteString(` ON CONFLICT(venue,symbol,kind,period,t) DO UPDATE SET ratio=excluded.ratio, long_side=excluded.long_side, short_side=excluded.short_side`)
		if _, err := tx.ExecContext(ctx, sb.String(), args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CryptoFlows 按时间升序读取 [from,to) 内一种序列；to=0 表示不设上限。
func (s *Store) CryptoFlows(ctx context.Context, venue, symbol, kind, period string, from, to int64) ([]CryptoFlowPoint, error) {
	if err := validFlowKind(kind); err != nil {
		return nil, err
	}
	rows, err := s.duckRead.QueryContext(ctx, `SELECT t,ratio,long_side,short_side FROM crypto_flow WHERE venue=? AND symbol=? AND kind=? AND period=? AND t>=? AND t<? ORDER BY t`,
		venue, symbol, kind, period, from, normalizeKlineTo(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CryptoFlowPoint{}
	for rows.Next() {
		var p CryptoFlowPoint
		if err := rows.Scan(&p.T, &p.Ratio, &p.LongSide, &p.ShortSide); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// LastCryptoFlowT 返回一种序列最新一条的时间，无数据为 0。
func (s *Store) LastCryptoFlowT(ctx context.Context, venue, symbol, kind, period string) (int64, error) {
	var t sql.NullInt64
	err := s.duckRead.QueryRowContext(ctx, `SELECT MAX(t) FROM crypto_flow WHERE venue=? AND symbol=? AND kind=? AND period=?`, venue, symbol, kind, period).Scan(&t)
	return t.Int64, err
}
