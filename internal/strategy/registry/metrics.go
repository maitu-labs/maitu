package registry

import (
	"math"
	"sort"
	"strconv"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/perf"
)

// 引擎结果 → 卡片上的回测摘要。只读各引擎已有的输出，不改它们的计算。

func fptr(x float64) *float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return nil
	}
	return &x
}

func iptr(x int) *int { return &x }

func annualTurnover(cumulative *float64, days, periods int) *float64 {
	if cumulative == nil || days < 2 {
		return nil
	}
	return fptr(*cumulative * float64(periods) / float64(days-1))
}

// minSummaryDays：少于约一年的交易日，年化与回撤只是噪声，卡片上不给数。
const minSummaryDays = 250

func lacking(from, to, reason string) BacktestSummary {
	return BacktestSummary{Available: false, From: from, To: to, Reason: reason}
}

// FromCustomResult 把条件择时的回测结果压成摘要。
func FromCustomResult(res backtest.CustomResult) BacktestSummary {
	if res.Days < minSummaryDays {
		return lacking(res.From, res.To, shortReason(res.Days))
	}
	m := res.Summary
	out := BacktestSummary{
		Available: true, From: res.From, To: res.To, Split: res.Spec.Split,
		CAGR: fptr(m.CAGR), BenchCAGR: fptr(m.BenchCAGR), MaxDD: fptr(m.MaxDD), Trades: iptr(m.Trades),
		Turnover: annualTurnover(m.Turnover, res.Days, res.Spec.Periods()), Benchmark: "标的买入持有",
	}
	if res.Spec.Benchmark != "" {
		out.Benchmark = res.Spec.Benchmark
	}
	out.OOSCAGR, out.OOSBenchCAGR = res.OutSample.AnnualizedReturns()
	return out
}

// FromRotationResult 把轮动的回测结果压成摘要。
func FromRotationResult(res backtest.RotationResult) BacktestSummary {
	days := len(res.Dates)
	from, to := "", ""
	if days > 0 {
		from, to = res.Dates[0], res.Dates[days-1]
	}
	if days < minSummaryDays {
		return lacking(from, to, shortReason(days))
	}
	m := res.Summary
	out := BacktestSummary{
		Available: true, From: from, To: to, Split: res.Spec.Split,
		CAGR: fptr(m.CAGR), BenchCAGR: fptr(m.BenchCAGR), MaxDD: fptr(m.MaxDD), Trades: iptr(res.Rebalances),
		Turnover: annualTurnover(fptr(res.Turnover), days, perf.CNPeriods), Benchmark: "标的池等权买入持有",
	}
	out.OOSCAGR, out.OOSBenchCAGR = res.OutSample.AnnualizedReturns()
	return out
}

// FromMultiFactorResult 把多因子的回测结果压成摘要（样本外按 split 切净值重算）。
func FromMultiFactorResult(res backtest.MultiFactorResult, split string) BacktestSummary {
	days := len(res.Dates)
	from, to := "", ""
	if days > 0 {
		from, to = res.Dates[0], res.Dates[days-1]
	}
	eligible, largest := backtest.EligiblePeriods(res)
	if reason := backtest.MultiFactorSampleReason(res.Spec.TopN, eligible, largest, days); reason != "" {
		return lacking(from, to, reason)
	}
	m := res.Summary
	out := BacktestSummary{
		EligiblePeriods: iptr(eligible),
		Available:       true, From: from, To: to, Split: split,
		CAGR: fptr(m.CAGR), BenchCAGR: fptr(m.BenchCAGR), MaxDD: fptr(m.MaxDD), Trades: iptr(len(res.Rebalances)),
		Turnover: fptr(m.AnnualTurnover), Benchmark: backtest.MultiFactorBenchmark,
	}
	out.OOSCAGR, out.OOSBenchCAGR = oos(res.Dates, res.Equity, res.Bench, split)
	return out
}

// FromThermoResult 取 backtest.Run 结果里 line 对应的那条持仓线压成摘要；基准是“买入持有”线（沪深300）。
func FromThermoResult(res backtest.Result, line string) BacktestSummary {
	if res.Days < minSummaryDays {
		return lacking(res.From, res.To, shortReason(res.Days))
	}
	var strat, hold *backtest.Strategy
	for i := range res.Strategies {
		switch res.Strategies[i].Name {
		case line:
			strat = &res.Strategies[i]
		case "hold":
			hold = &res.Strategies[i]
		}
	}
	if strat == nil || hold == nil {
		return lacking(res.From, res.To, "回测结果里没有这条持仓线")
	}
	out := BacktestSummary{
		Available: true, From: res.From, To: res.To, Split: res.Config.Split,
		CAGR: fptr(strat.CAGR), BenchCAGR: fptr(hold.CAGR), MaxDD: fptr(strat.MaxDD), BenchMaxDD: fptr(hold.MaxDD),
		Trades:   iptr(strat.Switches),
		Turnover: annualTurnover(strat.Turnover, res.Days, perf.CNPeriods), Benchmark: "沪深300 买入持有",
	}
	out.OOSCAGR, out.OOSBenchCAGR = oos(res.Dates, strat.Equity, hold.Equity, res.Config.Split)
	return out
}

func oos(dates []string, equity, bench []float64, split string) (*float64, *float64) {
	if split == "" || len(dates) != len(equity) || len(dates) != len(bench) {
		return nil, nil
	}
	sp := sort.SearchStrings(dates, split)
	if sp <= 0 || !backtest.CanAnnualize(len(dates)-sp) {
		return nil, nil
	}
	cfg := perf.Config{Dates: dates[sp:]}
	a, b := perf.Analyze(equity[sp:], nil, cfg), perf.Analyze(bench[sp:], nil, cfg)
	return fptr(a.CAGR), fptr(b.CAGR)
}

func shortReason(days int) string {
	if days == 0 {
		return "回测区间没有可用的历史数据（标的日线尚未同步或区间太短）"
	}
	return "回测区间只有 " + strconv.Itoa(days) + " 个交易日，至少需要 250 个（约 1 年）才给出年化与回撤"
}
