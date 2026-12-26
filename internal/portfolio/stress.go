package portfolio

import (
	"sort"
	"time"
)

type StressStats struct {
	Return       float64 `json:"return"`
	MaxDrawdown  float64 `json:"maxDrawdown"`
	RecoveryDays *int    `json:"recoveryDays"`
}

type StressWindow struct {
	Name      string       `json:"name"`
	From      string       `json:"from"`
	To        string       `json:"to"`
	DataFrom  string       `json:"dataFrom,omitempty"`
	DataTo    string       `json:"dataTo,omitempty"`
	Portfolio *StressStats `json:"portfolio"`
	Equal     *StressStats `json:"equal"`
	Benchmark *StressStats `json:"benchmark"`
}

func testStress(p pricePanel) []StressWindow {
	windows := []StressWindow{
		{Name: "2015 股灾", From: "2015-06-12", To: "2015-08-26"},
		{Name: "2018 熊市", From: "2018-01-29", To: "2018-12-31"},
		{Name: "2020 疫情冲击", From: "2020-01-20", To: "2020-03-23"},
		{Name: "2022 深度回撤", From: "2022-01-04", To: "2022-10-31"},
		{Name: "2024 年初小微盘流动性危机", From: "2024-01-02", To: "2024-02-07"},
		{Name: "近一年最大回撤期"},
	}
	if len(p.dates) < 2 {
		return windows
	}
	current, equal := make([]float64, len(p.assets)), make([]float64, len(p.assets))
	var sum float64
	for i, asset := range p.assets {
		current[i] = max(0, asset.Weight)
		equal[i] = 1 / float64(len(p.assets))
		sum += current[i]
	}
	if sum > 0 {
		normalizeWeights(current)
	} else {
		copy(current, equal)
	}
	for i := range len(windows) - 1 {
		w := &windows[i]
		first := sort.SearchStrings(p.dates, w.From)
		end := sort.Search(len(p.dates), func(i int) bool { return p.dates[i] > w.To })
		fillStressWindow(w, p, current, equal, first, end)
	}
	endDate := p.dates[len(p.dates)-1]
	latest, err := time.Parse(time.DateOnly, endDate)
	if err != nil {
		return windows
	}
	fromDate := latest.AddDate(-1, 0, 0).Format(time.DateOnly)
	first := sort.SearchStrings(p.dates, fromDate)
	w := &windows[len(windows)-1]
	w.From, w.To = fromDate, endDate
	if len(p.dates)-first >= 2 {
		decline := holdNAV(p.prices, current, first)
		peak, trough, dd := worstDrawdown(decline)
		if dd < 0 {
			first, trough = first+peak, first+trough
			w.From, w.To = p.dates[first], p.dates[trough]
			fillStressWindow(w, p, current, equal, first, trough+1)
		} else {
			fillStressWindow(w, p, current, equal, first, len(p.dates))
		}
	}
	return windows
}

func fillStressWindow(w *StressWindow, p pricePanel, current, equal []float64, first, end int) {
	if end-first < 2 {
		return
	}
	w.DataFrom, w.DataTo = p.dates[first], p.dates[end-1]
	w.Portfolio = stressStats(holdNAV(p.prices, current, first), end-first)
	w.Equal = stressStats(holdNAV(p.prices, equal, first), end-first)
	// 缺失全收益时保留组合的压力测试。窗口之后遇到缺口也不跨过去推算修复日。
	bench := p.bench[first:]
	for i, value := range bench {
		if !validPrice(value) {
			bench = bench[:i]
			break
		}
	}
	if len(bench) >= end-first {
		w.Benchmark = stressStats(bench, end-first)
	}
}

func holdNAV(prices [][]float64, weights []float64, first int) []float64 {
	nav := make([]float64, len(prices[0])-first)
	for i, price := range prices {
		units := weights[i] / price[first]
		for t, value := range price[first:] {
			nav[t] += units * value
		}
	}
	return nav
}

func worstDrawdown(values []float64) (peak, trough int, drawdown float64) {
	high := 0
	for i, value := range values {
		if value >= values[high] {
			high = i
			continue
		}
		if drop := value/values[high] - 1; drop < drawdown {
			peak, trough, drawdown = high, i, drop
		}
	}
	return
}

func stressStats(values []float64, n int) *StressStats {
	peak, trough, dd := worstDrawdown(values[:n])
	s := &StressStats{Return: values[n-1]/values[0] - 1, MaxDrawdown: dd}
	if dd == 0 {
		s.RecoveryDays = new(0)
		return s
	}
	for i := trough + 1; i < len(values); i++ {
		if values[i] >= values[peak] {
			s.RecoveryDays = new(i - trough)
			break
		}
	}
	return s
}
