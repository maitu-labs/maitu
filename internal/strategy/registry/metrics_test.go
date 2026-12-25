package registry

import (
	"testing"

	"market-thermometer/internal/backtest"
)

func TestSummaryShortOutSample(t *testing.T) {
	for _, days := range []int{2, 25, 26} {
		m := &backtest.CustomMetrics{Days: days}
		for _, bt := range []BacktestSummary{
			FromCustomResult(backtest.CustomResult{Days: 300, OutSample: m}),
			FromRotationResult(backtest.RotationResult{Dates: make([]string, 300), OutSample: m}),
		} {
			if !bt.Available || (bt.OOSCAGR != nil) != (days >= 26) || (bt.OOSBenchCAGR != nil) != (days >= 26) {
				t.Errorf("%d 日样本外年化 %+v", days, bt)
			}
		}
	}
}
