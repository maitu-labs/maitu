package registry

import (
	"encoding/json"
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

func TestThermoSummaryDrawdown(t *testing.T) {
	for _, dd := range []float64{-.42, 0} {
		res := backtest.Result{Days: 300, Strategies: []backtest.Strategy{
			{Name: LineValuation, MaxDD: -.1}, {Name: LineLayered, MaxDD: -.2},
			{Name: LineSignal, MaxDD: -.3}, {Name: "hold", MaxDD: dd},
		}}
		for _, line := range res.Strategies[:3] {
			raw, err := json.Marshal(FromThermoResult(res, line.Name))
			var got struct{ MaxDD, BenchMaxDD *float64 }
			if err != nil || json.Unmarshal(raw, &got) != nil || got.MaxDD == nil || *got.MaxDD != line.MaxDD || got.BenchMaxDD == nil || *got.BenchMaxDD != dd {
				t.Errorf("%s 应与同次回测的买入持有线比较：%s", line.Name, raw)
			}
		}
	}
}
