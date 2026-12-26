package backtest

import (
	"slices"
	"time"
)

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
func RelativeHistoryOf(r MultiFactorResult, open func(time.Time) bool) *RelativeHistory {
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
		year, _ := time.Parse("2006", y.Year)
		partial := from != yearEdge(year, 1, open) || to != yearEdge(year, -1, open)
		if start > 0 {
			prev, _ := time.Parse("2006", r.Dates[start-1][:4])
			for gap := prev.AddDate(1, 0, 0); gap.Before(year); gap = gap.AddDate(1, 0, 0) {
				h.Years = append(h.Years, RelativeYear{YearlyStat: YearlyStat{Year: gap.Format("2006")}, Missing: true})
			}
			// 上一条净值不是上年最后一个交易日，不能把跨缺口的收益或回撤归到本年。
			if r.Dates[start-1] != yearEdge(year.AddDate(-1, 0, 0), -1, open) {
				y = yearlyStats(r.Dates[start:i], r.Equity[start:i], r.Bench[start:i])[0]
				partial, peak, h.Current = true, -1, 0
			}
		}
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

func yearEdge(year time.Time, step int, open func(time.Time) bool) string {
	d := year
	if step < 0 {
		d = year.AddDate(1, 0, -1)
	}
	for ; d.Year() == year.Year(); d = d.AddDate(0, 0, step) {
		if open(d) {
			return d.Format(time.DateOnly)
		}
	}
	return ""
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
