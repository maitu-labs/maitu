package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"

	"market-thermometer/internal/store"
)

var screenerFactors = store.FactorDefinitions()

func parseScreenerWeights(raw string) (map[string]float64, error) {
	if raw == "" {
		return nil, nil
	}
	var weights map[string]float64
	if err := json.Unmarshal([]byte(raw), &weights); err != nil {
		return nil, errors.New("综合打分权重格式无效")
	}
	var total float64
	for key, value := range weights {
		valid := false
		for _, factor := range screenerFactors {
			if key == factor.Key {
				valid = true
				break
			}
		}
		if !valid || value < 0 || value > 100 {
			return nil, fmt.Errorf("因子 %q 的权重无效，须使用已支持的 0–100 权重", key)
		}
	}
	for _, factor := range screenerFactors {
		total += weights[factor.Key]
	}
	if total == 0 {
		return nil, errors.New("至少一个因子权重须大于 0")
	}
	for _, factor := range screenerFactors {
		weights[factor.Key] /= total
	}
	return weights, nil
}

func screenerRankValue(input store.FactorRankInput, row store.ScreenerRow) (float64, bool) {
	v := input.Read(row)
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) || (input.PositiveOnly && *v <= 0) || (input.Nonnegative && *v < 0) {
		return 0, false
	}
	return *v, true
}

func (s *Server) stockWatchAddMany(w http.ResponseWriter, r *http.Request) {
	var items []store.StockWatch
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&items); err != nil || len(items) == 0 || len(items) > 100 {
		writeErr(w, http.StatusBadRequest, "请选择 1–100 个股票或场内基金")
		return
	}
	for _, item := range items {
		if (item.Kind != store.SecStock && item.Kind != store.SecFund) || !reFundCode.MatchString(item.Code) {
			writeErr(w, http.StatusBadRequest, "自选中包含无效的证券类别或代码")
			return
		}
	}
	added, err := s.store.WatchMarketStocks(r.Context(), items, s.now())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "批量加入自选失败")
		return
	}
	if added > 0 {
		s.home.myday.invalidateMine()
	}
	writeJSON(w, http.StatusOK, map[string]int64{"added": added})
}

func scoreScreenerRows(rows []store.ScreenerRow, weights map[string]float64) []string {
	neutral := make([]string, 0)
	for i := range rows {
		rows[i].FactorScores = make(map[string]float64, len(screenerFactors))
	}
	for _, factor := range screenerFactors {
		sums := make([]float64, len(rows))
		hasRanking := false
		for _, input := range factor.Inputs {
			values := make([]float64, 0, len(rows))
			for _, row := range rows {
				if v, ok := screenerRankValue(input, row); ok {
					values = append(values, v)
				}
			}
			sort.Float64s(values)
			hasRanking = hasRanking || len(values) > 1
			for i, row := range rows {
				score := 50.0
				if v, ok := screenerRankValue(input, row); ok && len(values) > 1 {
					lower := sort.SearchFloat64s(values, v)
					upper := sort.Search(len(values), func(i int) bool { return values[i] > v })
					score = 100 * float64(lower+upper-1) / (2 * float64(len(values)-1))
					if input.Inverse {
						score = 100 - score
					}
				}
				sums[i] += score
			}
		}
		if !hasRanking {
			neutral = append(neutral, factor.Key)
		}
		for i, score := range sums {
			rows[i].FactorScores[factor.Key] = score / float64(len(factor.Inputs))
		}
	}
	for i := range rows {
		var score float64
		for _, factor := range screenerFactors {
			score += weights[factor.Key] * rows[i].FactorScores[factor.Key]
		}
		rows[i].CompositeScore = new(math.Round(score*10000) / 10000)
	}
	return neutral
}
