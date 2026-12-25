package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strconv"
	"strings"

	ds "market-thermometer/internal/datasource"
)

func encodeLevels(ls []ds.BookLevel) string {
	var b strings.Builder
	for i, l := range ls {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(l.Price, 'f', -1, 64))
		b.WriteByte(':')
		b.WriteString(strconv.FormatFloat(l.Size, 'f', -1, 64))
	}
	return b.String()
}

func decodeLevels(s string) []ds.BookLevel {
	out := []ds.BookLevel{}
	if s == "" {
		return out
	}
	for part := range strings.SplitSeq(s, ",") {
		p, q, ok := strings.Cut(part, ":")
		if !ok {
			continue
		}
		price, err1 := strconv.ParseFloat(p, 64)
		size, err2 := strconv.ParseFloat(q, 64)
		if err1 == nil && err2 == nil {
			out = append(out, ds.BookLevel{Price: price, Size: size})
		}
	}
	return out
}

// 旧版清理可能只删除映射，孤立盘口的键也不能再分配给其他合约。
const nextBookKey = `SELECT COALESCE(MAX(k),0)+1 FROM (
 SELECT MAX(id) AS k FROM pm_book_token UNION ALL SELECT MAX(k) FROM pm_book
) AS used_keys`

// PMBookKey 返回代币在盘口表里的短键（运行在独立高频库 s.tick 上，不占用主投研库写锁）。
func (s *Store) PMBookKey(ctx context.Context, token string) (int64, error) {
	var id int64
	if err := s.tickRead.QueryRowContext(ctx, `SELECT id FROM pm_book_token WHERE token=?`, token).Scan(&id); err == nil {
		return id, nil
	}
	s.tickWriteMu.Lock()
	defer s.tickWriteMu.Unlock()
	if err := s.tickRead.QueryRowContext(ctx, `SELECT id FROM pm_book_token WHERE token=?`, token).Scan(&id); err == nil {
		return id, nil
	}
	if err := s.tickRead.QueryRowContext(ctx, nextBookKey).Scan(&id); err != nil {
		return 0, err
	}
	if _, err := s.tick.ExecContext(ctx, `INSERT INTO pm_book_token(id, token) VALUES(?, ?) ON CONFLICT(token) DO NOTHING`, id, token); err != nil {
		return 0, err
	}
	err := s.tickRead.QueryRowContext(ctx, `SELECT id FROM pm_book_token WHERE token=?`, token).Scan(&id)
	return id, err
}

type PMBookRow struct {
	Key  int64
	T    int64
	Bids []ds.BookLevel
	Asks []ds.BookLevel
}

type PMSpot struct {
	Symbol string  `json:"symbol"`
	T      int64   `json:"t"`
	P      float64 `json:"p"`
}

func (s *Store) SavePMSnapshot(ctx context.Context, books []PMBookRow, spots []PMSpot) error {
	if len(books) == 0 && len(spots) == 0 {
		return nil
	}
	s.tickWriteMu.Lock()
	defer s.tickWriteMu.Unlock()

	tx, err := s.tick.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if len(books) > 0 {
		const chunk = 400
		for i := 0; i < len(books); i += chunk {
			part := books[i:min(i+chunk, len(books))]
			var sb strings.Builder
			sb.WriteString(`INSERT INTO pm_book(k,t,bids,asks) VALUES `)
			args := make([]any, 0, len(part)*4)
			for j, b := range part {
				if j > 0 {
					sb.WriteByte(',')
				}
				sb.WriteString(`(?,?,?,?)`)
				args = append(args, b.Key, b.T, encodeLevels(b.Bids), encodeLevels(b.Asks))
			}
			sb.WriteString(` ON CONFLICT(k,t) DO UPDATE SET bids=excluded.bids, asks=excluded.asks`)
			if _, err := tx.ExecContext(ctx, sb.String(), args...); err != nil {
				return err
			}
		}
	}
	if len(spots) > 0 {
		const chunk = 400
		for i := 0; i < len(spots); i += chunk {
			part := spots[i:min(i+chunk, len(spots))]
			var sb strings.Builder
			sb.WriteString(`INSERT INTO pm_spot(symbol,t,p) VALUES `)
			args := make([]any, 0, len(part)*3)
			for j, p := range part {
				if j > 0 {
					sb.WriteByte(',')
				}
				sb.WriteString(`(?,?,?)`)
				args = append(args, p.Symbol, p.T, p.P)
			}
			sb.WriteString(` ON CONFLICT(symbol,t) DO UPDATE SET p=excluded.p`)
			if _, err := tx.ExecContext(ctx, sb.String(), args...); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

type PMBookSnap struct {
	T    int64          `json:"t"`
	Bids []ds.BookLevel `json:"bids"`
	Asks []ds.BookLevel `json:"asks"`
}

func (s *Store) PMBooks(ctx context.Context, token string, from, to int64, limit int) ([]PMBookSnap, error) {
	if to == 0 {
		to = 1 << 62
	}
	if limit <= 0 {
		limit = 100_000
	}
	rows, err := s.tickRead.QueryContext(ctx, `SELECT b.t, b.bids, b.asks FROM pm_book b JOIN pm_book_token k ON k.id=b.k
		WHERE k.token=? AND b.t>=? AND b.t<=? ORDER BY b.t LIMIT ?`, token, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PMBookSnap{}
	for rows.Next() {
		var x PMBookSnap
		var bids, asks string
		if err := rows.Scan(&x.T, &bids, &asks); err != nil {
			return nil, err
		}
		x.Bids, x.Asks = decodeLevels(bids), decodeLevels(asks)
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) PMBookAtOrAfter(ctx context.Context, token string, atMs, maxMs int64) (PMBookSnap, bool, error) {
	if maxMs == 0 {
		maxMs = 1 << 62
	}
	var x PMBookSnap
	var bids, asks string
	err := s.tickRead.QueryRowContext(ctx, `SELECT b.t, b.bids, b.asks FROM pm_book b JOIN pm_book_token k ON k.id=b.k
		WHERE k.token=? AND b.t>=? AND b.t<=? ORDER BY b.t ASC LIMIT 1`, token, atMs, maxMs).Scan(&x.T, &bids, &asks)
	if errors.Is(err, sql.ErrNoRows) {
		return PMBookSnap{}, false, nil
	}
	if err != nil {
		return PMBookSnap{}, false, err
	}
	x.Bids, x.Asks = decodeLevels(bids), decodeLevels(asks)
	return x, true, nil
}

func (s *Store) PMBookAtOrBefore(ctx context.Context, token string, atMs int64) (PMBookSnap, bool, error) {
	var x PMBookSnap
	var bids, asks string
	err := s.tickRead.QueryRowContext(ctx, `SELECT b.t, b.bids, b.asks FROM pm_book b JOIN pm_book_token k ON k.id=b.k
		WHERE k.token=? AND b.t<=? ORDER BY b.t DESC LIMIT 1`, token, atMs).Scan(&x.T, &bids, &asks)
	if errors.Is(err, sql.ErrNoRows) {
		return PMBookSnap{}, false, nil
	}
	if err != nil {
		return PMBookSnap{}, false, err
	}
	x.Bids, x.Asks = decodeLevels(bids), decodeLevels(asks)
	return x, true, nil
}

func (s *Store) PMSpotBefore(ctx context.Context, symbol string, atMs int64) (PMSpot, bool, error) {
	var x PMSpot
	err := s.tickRead.QueryRowContext(ctx, `SELECT symbol, t, p FROM pm_spot WHERE symbol=? AND t<=? ORDER BY t DESC LIMIT 1`, symbol, atMs).
		Scan(&x.Symbol, &x.T, &x.P)
	if errors.Is(err, sql.ErrNoRows) {
		return PMSpot{}, false, nil
	}
	return x, err == nil, err
}

func (s *Store) PMSpots(ctx context.Context, symbol string, from, to int64) ([]PMSpot, error) {
	if to == 0 {
		to = 1 << 62
	}
	rows, err := s.tickRead.QueryContext(ctx, `SELECT symbol, t, p FROM pm_spot WHERE symbol=? AND t>=? AND t<=? ORDER BY t`, symbol, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PMSpot{}
	for rows.Next() {
		var x PMSpot
		if err := rows.Scan(&x.Symbol, &x.T, &x.P); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// TickPruneGeneration 供采集器在清理后重新保存摘要未变的首个盘口。
func (s *Store) TickPruneGeneration() uint64 { return s.tickPruneGen.Load() }

func (s *Store) PrunePMBooks(ctx context.Context, before int64) (int64, error) {
	return s.pruneTicks(ctx, " WHERE t<?", before)
}

// 在线清理保留短键。采集器可能已取到键、还没写快照，不能把它分给新合约。
func (s *Store) pruneTicks(ctx context.Context, where string, args ...any) (int64, error) {
	s.tickWriteMu.Lock()
	defer s.tickWriteMu.Unlock()
	tx, err := s.tick.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	r, err := tx.ExecContext(ctx, "DELETE FROM pm_book"+where, args...)
	if err != nil {
		return 0, err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return 0, err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM pm_spot"+where, args...); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	s.tickPruneGen.Add(1)
	return n, nil
}

type PMBookStats struct {
	Books  int   `json:"books"`
	Tokens int   `json:"tokens"`
	Spots  int   `json:"spots"`
	First  int64 `json:"first"`
	Last   int64 `json:"last"`
}

func (s *Store) PMBookStatsAll(ctx context.Context) (PMBookStats, error) {
	var x PMBookStats
	err := s.tickRead.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MIN(t),0), COALESCE(MAX(t),0) FROM pm_book`).Scan(&x.Books, &x.First, &x.Last)
	if err != nil {
		return x, err
	}
	if err = s.tickRead.QueryRowContext(ctx, `SELECT COUNT(*) FROM pm_book_token`).Scan(&x.Tokens); err != nil {
		return x, err
	}
	err = s.tickRead.QueryRowContext(ctx, `SELECT COUNT(*) FROM pm_spot`).Scan(&x.Spots)
	return x, err
}

type PMTickHealth struct {
	Symbol      string  `json:"symbol"`
	Samples     int     `json:"samples"`
	First       int64   `json:"first"`
	Last        int64   `json:"last"`
	P50Ms       int64   `json:"p50Ms"`
	P95Ms       int64   `json:"p95Ms"`
	P99Ms       int64   `json:"p99Ms"`
	MaxGapMs    int64   `json:"maxGapMs"`
	GapsOver10s int     `json:"gapsOver10s"`
	UptimeRatio float64 `json:"uptimeRatio"`
}

func (s *Store) PMTickHealthStats(ctx context.Context, symbol string, sinceMs int64) (PMTickHealth, error) {
	return s.PMTickHealthInWindow(ctx, symbol, sinceMs, 1<<62)
}

// PMTickHealthInWindow 统计 [fromMs, endMs) 内的现货心跳间隔。
func (s *Store) PMTickHealthInWindow(ctx context.Context, symbol string, fromMs, endMs int64) (PMTickHealth, error) {
	h := PMTickHealth{Symbol: symbol}
	rows, err := s.tickRead.QueryContext(ctx, `SELECT t FROM pm_spot WHERE symbol=? AND t>=? AND t<? ORDER BY t`, symbol, fromMs, endMs)
	if err != nil {
		return h, err
	}
	defer rows.Close()
	var tsList []int64
	for rows.Next() {
		var t int64
		if err := rows.Scan(&t); err != nil {
			return h, err
		}
		tsList = append(tsList, t)
	}
	if err := rows.Err(); err != nil {
		return h, err
	}
	h.Samples = len(tsList)
	if len(tsList) == 0 {
		return h, nil
	}
	h.First, h.Last = tsList[0], tsList[len(tsList)-1]
	if len(tsList) < 2 {
		h.UptimeRatio = 1
		return h, nil
	}
	gaps := make([]int64, 0, len(tsList)-1)
	var okSpan, totalSpan int64
	for i := 1; i < len(tsList); i++ {
		g := tsList[i] - tsList[i-1]
		if g < 0 {
			continue
		}
		gaps = append(gaps, g)
		totalSpan += g
		if g > 10_000 {
			h.GapsOver10s++
		} else {
			okSpan += g
		}
	}
	if len(gaps) == 0 {
		return h, nil
	}
	sort.Slice(gaps, func(i, j int) bool { return gaps[i] < gaps[j] })
	pct := func(q float64) int64 {
		idx := int(float64(len(gaps)-1) * q)
		return gaps[idx]
	}
	h.P50Ms, h.P95Ms, h.P99Ms, h.MaxGapMs = pct(0.50), pct(0.95), pct(0.99), gaps[len(gaps)-1]
	if totalSpan > 0 {
		h.UptimeRatio = float64(okSpan) / float64(totalSpan)
	}
	return h, nil
}
