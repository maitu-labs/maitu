package store

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"sort"
	"time"
)

// FactorRankInput describes one cross-sectional input used by both the
// screener and the persisted composite factor rank.
type FactorRankInput struct {
	Read         func(ScreenerRow) *float64
	Inverse      bool
	PositiveOnly bool
	Nonnegative  bool
}

// FactorDefinition is the shared factor and weight-table definition.
type FactorDefinition struct {
	Key    string
	Inputs []FactorRankInput
}

var factorDefinitions = []FactorDefinition{
	{Key: "value", Inputs: []FactorRankInput{{Read: func(r ScreenerRow) *float64 { return r.PETTM }, Inverse: true, PositiveOnly: true}, {Read: func(r ScreenerRow) *float64 { return r.PB }, Inverse: true, PositiveOnly: true}}},
	{Key: "quality", Inputs: []FactorRankInput{{Read: func(r ScreenerRow) *float64 { return r.ROE }}, {Read: func(r ScreenerRow) *float64 { return r.DebtRatio }, Inverse: true, Nonnegative: true}}},
	{Key: "dividend", Inputs: []FactorRankInput{{Read: func(r ScreenerRow) *float64 { return r.DivYieldTTM }, Nonnegative: true}}},
	{Key: "growth", Inputs: []FactorRankInput{{Read: func(r ScreenerRow) *float64 { return r.ProfitYoY }}}},
	{Key: "momentum", Inputs: []FactorRankInput{{Read: func(r ScreenerRow) *float64 { return r.Ret20 }}, {Read: func(r ScreenerRow) *float64 { return r.Ret60 }}}},
	{Key: "lowVol", Inputs: []FactorRankInput{{Read: func(r ScreenerRow) *float64 { return r.Vol20 }, Inverse: true, Nonnegative: true}}},
}

func FactorDefinitions() []FactorDefinition { return factorDefinitions }

func factorRankValue(input FactorRankInput, row ScreenerRow) (float64, bool) {
	value := input.Read(row)
	if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) || (input.PositiveOnly && *value <= 0) || (input.Nonnegative && *value < 0) {
		return 0, false
	}
	return *value, true
}

// factorCompositeRanks uses the same six cross-sectional inputs as D4 and equal weights.
// Missing or single-valued inputs receive the neutral score 50.
func factorCompositeRanks(rows []ScreenerRow) map[string]float64 {
	scores := make([]float64, len(rows))
	stockIndexes := make([]int, 0, len(rows))
	for i, row := range rows {
		if row.Kind == "stock" {
			stockIndexes = append(stockIndexes, i)
		}
	}
	for _, factor := range factorDefinitions {
		inputs := factor.Inputs
		factorScores := make([]float64, len(rows))
		for _, input := range inputs {
			values := make([]float64, 0, len(stockIndexes))
			for _, index := range stockIndexes {
				row := rows[index]
				if value, ok := factorRankValue(input, row); ok {
					values = append(values, value)
				}
			}
			sort.Float64s(values)
			for _, index := range stockIndexes {
				row := rows[index]
				score := 50.0
				if value, ok := factorRankValue(input, row); ok && len(values) > 1 {
					lower := sort.SearchFloat64s(values, value)
					upper := sort.Search(len(values), func(index int) bool { return values[index] > value })
					score = 100 * float64(lower+upper-1) / (2 * float64(len(values)-1))
					if input.Inverse {
						score = 100 - score
					}
				}
				factorScores[index] += score
			}
		}
		for _, index := range stockIndexes {
			scores[index] += factorScores[index] / float64(len(inputs))
		}
	}
	stockScores := make([]float64, 0, len(rows))
	stockRows := make([]ScreenerRow, 0, len(rows))
	for _, index := range stockIndexes {
		stockRows = append(stockRows, rows[index])
		stockScores = append(stockScores, scores[index]/float64(len(factorDefinitions)))
	}
	out := make(map[string]float64, len(stockRows))
	percentiles := percentileRanks(stockScores)
	for i, row := range stockRows {
		out[row.Code] = math.Round(percentiles[i]*10000) / 10000
	}
	return out
}

func percentileRanks(values []float64) []float64 {
	if len(values) <= 1 {
		out := make([]float64, len(values))
		for i := range out {
			out[i] = 50
		}
		return out
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	ranks := make(map[float64]float64)
	for start := 0; start < len(sorted); {
		end := start + 1
		for end < len(sorted) && sorted[end] == sorted[start] {
			end++
		}
		ranks[sorted[start]] = 100 * float64(start+end-1) / (2 * float64(len(sorted)-1))
		start = end
	}
	out := make([]float64, len(values))
	for i, value := range values {
		out[i] = ranks[value]
	}
	return out
}

// SaveFactorRanks writes one daily cross-section and retains the latest 30 calendar days.
func (s *Store) SaveFactorRanks(ctx context.Context, asOf string, ranks map[string]float64) error {
	date, err := time.Parse(time.DateOnly, asOf)
	if err != nil {
		return err
	}
	cutoff := date.AddDate(0, 0, -29).Format(time.DateOnly)
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM factor_rank_daily WHERE as_of < ?`, cutoff); err != nil {
		return err
	}
	codes := make([]string, 0, len(ranks))
	for code := range ranks {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	values := make([][]any, len(codes))
	for i, code := range codes {
		values[i] = []any{asOf, code, ranks[code]}
	}
	if err := bulkUpsert(ctx, tx, `INSERT INTO factor_rank_daily(as_of,code,rank) VALUES `,
		` ON CONFLICT(as_of,code) DO UPDATE SET rank=excluded.rank`, 3, values, duckBulkChunk); err != nil {
		return err
	}
	return tx.Commit()
}

var ErrValuationRebuilding = errors.New("个股估值历史重算中，暂不提供含价值因子的排名")

// BuildFactorRanks computes and stores the full-market rank after a completed stock sync.
func (s *Store) BuildFactorRanks(ctx context.Context, asOf string) (int, error) {
	if pending, err := s.ValuationHistoryPending(ctx); err != nil {
		return 0, err
	} else if pending {
		return 0, ErrValuationRebuilding
	}
	rows, actual, err := s.BuildScreenerSnapshotAt(ctx, asOf)
	if err != nil {
		return 0, err
	}
	if actual != asOf || len(rows) == 0 {
		return 0, nil
	}
	ranks := factorCompositeRanks(rows)
	if err := s.SaveFactorRanks(ctx, asOf, ranks); err != nil {
		return 0, err
	}
	return len(ranks), nil
}

// StockFactorRank returns a rank only for the requested completed cross-section date.
func (s *Store) StockFactorRank(ctx context.Context, code string, date time.Time) (*float64, error) {
	if pending, err := s.ValuationHistoryPending(ctx); err != nil || pending {
		return nil, err
	}
	var rank sql.NullFloat64
	err := s.duckRead.QueryRowContext(ctx, `SELECT rank FROM factor_rank_daily WHERE code=? AND as_of=?`, code, date.Format(time.DateOnly)).Scan(&rank)
	if err != nil || !rank.Valid {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &rank.Float64, nil
}
