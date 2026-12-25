package backtest

import (
	"market-thermometer/internal/perf"
	"math"
	"sort"
)

type TargetPosition struct {
	Date   string  `json:"date"`
	Weight float64 `json:"weight"`
	Reason string  `json:"reason"`
}

// RunTargetPositions 在信号日或下一交易日收盘执行插件目标仓位。
func RunTargetPositions(points []CustomSeriesPoint, target []TargetPosition, spec CustomSpec) CustomResult {
	result := CustomResult{Spec: spec}
	previousWeight, previousClose, bench := 0.0, 0.0, 1.0
	capital := spec.startingCapital()
	ledger := positionLedger{cash: capital}
	risk := perf.Config{BondYields: spec.BondYields, Periods: spec.periods()}
	lag := min(1, max(0, spec.ExecLag))
	benchmarkBase := 0.0
	for i, point := range points {
		if point.Date < spec.From || (spec.To != "" && point.Date > spec.To) || point.Close <= 0 {
			continue
		}
		if point.OHLCFallback {
			result.OHLCFallbackDays++
		}
		ledger.mark(point.Close)
		if previousClose > 0 {
			change := point.Close/previousClose - 1
			bench *= 1 + change
		}
		if spec.Benchmark != "" && point.BenchmarkClose > 0 {
			if benchmarkBase == 0 {
				benchmarkBase = point.BenchmarkClose
			}
			bench = point.BenchmarkClose / benchmarkBase
		}
		var choice TargetPosition
		var turnover float64
		if j := i - lag; j >= 0 && j < len(target) {
			choice = target[j]
		}
		if math.Abs(choice.Weight-previousWeight) > 1e-6 {
			preTrade := ledger.equity(point.Close)
			side := "buy"
			if choice.Weight < ledger.position(point.Close) {
				side = "sell"
			}
			if !spec.stockOrderBlocked(points, i, side) {
				lot := spec.executionLot(point)
				delta := ledger.rebalanceLots(point.Close, choice.Weight, max(0, spec.CostBps)/1e4, lot)
				if delta != 0 {
					turnover = perf.TradeFraction(delta*point.Close, preTrade)
					result.Marks = append(result.Marks, CustomSignalMark{Date: point.Date, Side: side, Price: point.Close, Reason: choice.Reason})
				}
				previousWeight = choice.Weight
			}
		}
		risk.Turnover = append(risk.Turnover, turnover)
		previousClose = point.Close
		result.Dates = append(result.Dates, point.Date)
		result.Close = append(result.Close, point.Close)
		result.Position = append(result.Position, ledger.position(point.Close))
		result.Equity = append(result.Equity, ledger.equity(point.Close)/capital)
		result.BenchEquity = append(result.BenchEquity, bench)
	}
	n := len(result.Dates)
	if n == 0 {
		return result
	}
	result.From, result.To, result.Days = result.Dates[0], result.Dates[n-1], n
	result.TargetWeight = previousWeight
	if lag == 1 {
		if i := sort.Search(len(points), func(i int) bool { return points[i].Date >= result.To }); i < len(target) {
			choice := target[i]
			if math.Abs(choice.Weight-previousWeight) > 1e-6 {
				result.HasPending, result.PendingTargetWeight = true, choice.Weight
				side := "buy"
				if choice.Weight < previousWeight {
					side = "sell"
				}
				result.closeSignal = CustomSignalMark{Date: result.To, Side: side, Price: result.Close[n-1], Reason: choice.Reason}
			}
		}
	}
	metrics := func(period string, from, to int) CustomMetrics {
		return calcCustomMetrics(period, result.Dates, result.Equity, result.BenchEquity, result.Position, nil, from, to, risk)
	}
	result.Summary = metrics("all", 0, n)
	if split := sort.SearchStrings(result.Dates, spec.Split); split > 1 && split < n-1 {
		result.InSample = new(metrics("in", 0, split))
		result.OutSample = new(metrics("out", split, n))
	}
	result.Yearly = yearlyStats(result.Dates, result.Equity, result.BenchEquity)
	return result
}
