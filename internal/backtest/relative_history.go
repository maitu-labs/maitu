package backtest

import "slices"

// RelativeHistory 只保留卡片和分年度表要用的数。Longest 不含相对前高日和收复日，Current 是截至末日仍未收复的天数。
type RelativeHistory struct {
	From    string         `json:"from"`
	To      string         `json:"to"`
	Years   []RelativeYear `json:"years"`
	Longest int            `json:"longest"`
	Peak    string         `json:"peak,omitempty"`
	Last    string         `json:"last,omitempty"`
	Current int            `json:"current"`
}

type RelativeYear struct {
	YearlyStat
	Missing bool `json:"missing,omitempty"`
	Partial bool `json:"partial,omitempty"`
}

// RelativeHistoryOf 复用分年收益和逐日扣费净值。不把缺因子时的中性分或整年空仓当成有效业绩。
func RelativeHistoryOf(r MultiFactorResult) *RelativeHistory {
	h := &RelativeHistory{}
	i, peak := 0, -1
	for _, y := range r.Yearly {
		start := i
		for i < len(r.Dates) && r.Dates[i][:4] == y.Year {
			i++
		}
		if start == i {
			continue
		}
		from, to := r.Dates[start], r.Dates[i-1]
		partial := from[5:] > "01-07" || to[5:] < "12-28" ||
			start == 0 && r.Spec.From > y.Year+"-01-01" ||
			i == len(r.Dates) && to[5:] != "12-31" && r.Spec.To != y.Year+"-12-31"
		missing := !yearHasFactors(r, y.Year)
		h.Years = append(h.Years, RelativeYear{YearlyStat: y, Partial: partial, Missing: missing})
		if missing {
			peak, h.Current = -1, 0
			continue
		}
		if h.From == "" {
			h.From = from
		}
		h.To = to
		for j := start; j < i; j++ {
			if peak < 0 || r.Equity[j]/r.Bench[j] >= r.Equity[peak]/r.Bench[peak] {
				peak = j
			}
			h.Current = j - peak
			if h.Current > 0 && h.Current >= h.Longest {
				h.Longest, h.Peak, h.Last = h.Current, r.Dates[peak], r.Dates[j]
			}
		}
	}
	return h
}

func yearHasFactors(r MultiFactorResult, year string) bool {
	seen := map[string]bool{}
	candidates := false
	decisions := false
	for _, rb := range r.Rebalances {
		if rb.Decision[:4] != year {
			continue
		}
		decisions = true
		if rb.Universe == 0 {
			continue
		}
		candidates = true
		for k, w := range r.Spec.Weights {
			if w > 0 && !slices.Contains(rb.Neutral, k) {
				seen[k] = true
			}
		}
	}
	// 年初尚未到本年第一次决策时，组合仍按上年末选出的名单持有。
	if !decisions && len(r.Rebalances) > 0 {
		last := r.Rebalances[len(r.Rebalances)-1]
		return last.Exec != "" && last.Exec[:4] == year && last.Universe > 0 && len(last.Neutral) == 0
	}
	for k, w := range r.Spec.Weights {
		if w > 0 && !seen[k] {
			return false
		}
	}
	return candidates
}
