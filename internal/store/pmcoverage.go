package store

import (
	"context"
	"strings"
)

type PMBookWindow struct {
	Token string
	From  int64
	End   int64
}

type PMBookWindowCoverage struct {
	Snapshots int64
	MaxGapMs  int64 // 含区间起止两端
}

// PMTwoSidedBookCoverage 按输入顺序统计每个代币在 [From, End) 内的双边盘口。
func (s *Store) PMTwoSidedBookCoverage(ctx context.Context, windows []PMBookWindow) ([]PMBookWindowCoverage, error) {
	coverage := make([]PMBookWindowCoverage, len(windows))
	const batchSize = 200
	for first := 0; first < len(windows); first += batchSize {
		batch := windows[first:min(first+batchSize, len(windows))]
		args := make([]any, 0, len(batch)*4)
		for i, window := range batch {
			index := first + i
			coverage[index].MaxGapMs = window.End - window.From
			args = append(args, index, window.Token, window.From, window.End)
		}
		values := strings.Repeat("(?,?,?,?),", len(batch)-1) + "(?,?,?,?)"
		rows, err := s.tickRead.QueryContext(ctx, `WITH intervals(i, token, from_t, end_t) AS (VALUES `+values+`),
			observations AS (
				SELECT w.i, w.end_t, b.t,
					coalesce(lag(b.t) OVER (PARTITION BY w.i ORDER BY b.t), w.from_t) AS prev_t
				FROM intervals w JOIN pm_book_token k ON k.token=w.token
				JOIN pm_book b ON b.k=k.id AND b.t>=w.from_t AND b.t<w.end_t
				WHERE b.bids<>'' AND b.asks<>''
			)
			SELECT i, count(*), `+sqlGreatest("max(t-prev_t)", "max(end_t)-max(t)")+`
			FROM observations GROUP BY i`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var i int
			var sample PMBookWindowCoverage
			if err := rows.Scan(&i, &sample.Snapshots, &sample.MaxGapMs); err != nil {
				rows.Close()
				return nil, err
			}
			coverage[i] = sample
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return coverage, nil
}
