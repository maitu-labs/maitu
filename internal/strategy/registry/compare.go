package registry

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/perf"
)

// Curve 是某条策略用自己的引擎跑出来的净值（或基准的价格序列）。
type Curve struct {
	Key     string
	Name    string
	Kind    string
	Dates   []string
	Equity  []float64
	Err     string
	Periods int // 0 按 A 股交易日历
}

// CompareSeries 是对齐、起点归一后的一条曲线及其指标（比率为小数）。
type CompareSeries struct {
	Key      string    `json:"key,omitempty"`
	Name     string    `json:"name"`
	Kind     string    `json:"kind,omitempty"`
	OwnFrom  string    `json:"ownFrom,omitempty"` // 这条策略自己的回测起止（对齐前）
	OwnTo    string    `json:"ownTo,omitempty"`
	Equity   []float64 `json:"equity"`
	TotalRet *float64  `json:"totalRet"`
	CAGR     *float64  `json:"cagr"`
	MaxDD    *float64  `json:"maxDD"`
	Excess   *float64  `json:"excess"` // 相对基准的年化超额
	Error    string    `json:"error,omitempty"`
}

// CompareResult 是 POST /api/strategies/compare 的结果：按日期对齐、起点归一。
type CompareResult struct {
	From      string          `json:"from"` // 实际对齐区间
	To        string          `json:"to"`
	Dates     []string        `json:"dates"`
	Benchmark *CompareSeries  `json:"benchmark"`
	Series    []CompareSeries `json:"series"`
	Note      string          `json:"note,omitempty"`
}

func valid(c Curve) bool {
	return c.Err == "" && len(c.Dates) >= 2 && len(c.Dates) == len(c.Equity) && c.Equity[0] > 0
}

// Align 把几条曲线对齐到共同日期区间：起点取最晚的起点、终点取最早的终点，日期取各条策略都有的交易日；
// 基准缺的日子沿用前一天的值。每条从对齐后的第一天起归一为 1，指标在对齐后的区间上重算。
func Align(curves []Curve, bench *Curve) CompareResult {
	out := CompareResult{Dates: []string{}, Series: make([]CompareSeries, 0, len(curves))}
	from, to := "", ""
	var late []string
	var crypto, stock bool
	for _, c := range curves {
		if !valid(c) {
			continue
		}
		if c.Periods == perf.CryptoPeriods {
			crypto = true
		} else {
			stock = true
		}
		if c.Dates[0] > from {
			from = c.Dates[0]
		}
		if last := c.Dates[len(c.Dates)-1]; to == "" || last < to {
			to = last
		}
	}
	counts := map[string]int{}
	n := 0
	for _, c := range curves {
		if !valid(c) {
			continue
		}
		n++
		for _, d := range c.Dates {
			if d >= from && d <= to {
				counts[d]++
			}
		}
		if c.Dates[0] == from && from != "" {
			late = append(late, c.Name)
		}
	}
	for d, k := range counts {
		if k == n {
			out.Dates = append(out.Dates, d)
		}
	}
	sort.Strings(out.Dates)
	if len(out.Dates) > 0 {
		out.From, out.To = out.Dates[0], out.Dates[len(out.Dates)-1]
	}
	// 所有序列（含基准）共用对齐后的年化分母。混合日历按首尾自然日差，
	// 避免把周末未采样的加密收益当作单日收益。
	periods, intervals := perf.CNPeriods, len(out.Dates)-1
	if crypto && intervals > 0 {
		periods = perf.CryptoPeriods
		out.Note = "加密日线按每年 365 天年化"
		if stock {
			start, e1 := time.Parse(time.DateOnly, out.From)
			end, e2 := time.Parse(time.DateOnly, out.To)
			if e1 == nil && e2 == nil {
				intervals = int(end.Sub(start) / (24 * time.Hour))
				out.Note = "跨市场仅采样共同交易日，按首尾相隔自然日数和每年 365 天年化"
			}
		}
	}
	for _, c := range curves {
		s := CompareSeries{Key: c.Key, Name: c.Name, Kind: c.Kind, Equity: []float64{}}
		if len(c.Dates) > 0 {
			s.OwnFrom, s.OwnTo = c.Dates[0], c.Dates[len(c.Dates)-1]
		}
		switch {
		case c.Err != "":
			s.Error = c.Err
		case !valid(c):
			s.Error = "没有可用的回测净值"
		case len(out.Dates) < 2:
			s.Error = "和其他策略没有共同的交易日"
		default:
			s.Equity = pick(c, out.Dates)
			fill(&s, intervals, periods)
		}
		out.Series = append(out.Series, s)
	}
	if bench != nil && valid(*bench) && len(out.Dates) >= 2 {
		if eq := pick(*bench, out.Dates); eq != nil {
			b := CompareSeries{Key: bench.Key, Name: bench.Name, Kind: bench.Kind, Equity: eq, OwnFrom: bench.Dates[0], OwnTo: bench.Dates[len(bench.Dates)-1]}
			fill(&b, intervals, periods)
			out.Benchmark = &b
			for i := range out.Series {
				if s := &out.Series[i]; s.CAGR != nil && b.CAGR != nil {
					s.Excess = fptr(*s.CAGR - *b.CAGR)
				}
			}
		}
	}
	if len(out.Dates) >= 2 && n > 1 {
		started := false
		for _, c := range curves {
			if valid(c) && c.Dates[0] < out.From {
				started = true
			}
		}
		if started {
			if out.Note != "" {
				out.Note += "。"
			}
			out.Note += fmt.Sprintf("各条策略的回测区间不同，按共同区间 %s 至 %s 对齐（%s 起始最晚）", out.From, out.To, strings.Join(late, "、"))
		}
	}
	return out
}

// pick 按 dates 取值并归一；c 缺的日子沿用前一天，第一天之前没有值时返回 nil。
func pick(c Curve, dates []string) []float64 {
	out := make([]float64, len(dates))
	j, last := 0, 0.0
	for i, d := range dates {
		for j < len(c.Dates) && c.Dates[j] <= d {
			if c.Equity[j] > 0 {
				last = c.Equity[j]
			}
			j++
		}
		if last <= 0 {
			return nil
		}
		out[i] = last
	}
	base := out[0]
	for i := range out {
		out[i] /= base
	}
	return out
}

func fill(s *CompareSeries, intervals, periods int) {
	eq := s.Equity
	if len(eq) < 2 {
		return
	}
	s.TotalRet = fptr(eq[len(eq)-1]/eq[0] - 1)
	if backtest.CanAnnualize(len(eq)) {
		s.CAGR = fptr(perf.Annualized(eq[0], eq[len(eq)-1], intervals, periods))
	}
	peak, dd := eq[0], 0.0
	for _, v := range eq {
		peak = max(peak, v)
		if peak > 0 {
			dd = min(dd, v/peak-1)
		}
	}
	s.MaxDD = fptr(dd)
}
