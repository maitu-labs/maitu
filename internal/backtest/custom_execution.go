package backtest

import (
	"math"

	"market-thermometer/internal/datasource"
	"market-thermometer/internal/sim"
)

const defaultStockCapital = 1_000_000

type customOrder struct {
	side      string
	target    float64
	reason    string
	placedIdx int
}

func (t CustomTarget) isExchangeSecurity() bool {
	return t.Kind == datasource.KindStock || t.Kind == datasource.KindFund
}

func (s CustomSpec) startingCapital() float64 {
	if !s.Target.isExchangeSecurity() {
		return 1
	}
	if s.InitialCash > 0 {
		return s.InitialCash
	}
	return defaultStockCapital
}

func (s CustomSpec) executionLot(point CustomSeriesPoint) float64 {
	if !s.Target.isExchangeSecurity() || (s.RoundLots != nil && !*s.RoundLots) || point.Close <= 0 {
		return 0
	}
	return 100 * point.executionPrice() / point.Close
}

func (p CustomSeriesPoint) executionPrice() float64 {
	if p.RawClose > 0 {
		return p.RawClose
	}
	return p.Close
}

func (s CustomSpec) stockOrderBlocked(points []CustomSeriesPoint, i int, side string) bool {
	if !s.Target.isExchangeSecurity() {
		return false
	}
	p := points[i]
	if p.Close <= 0 || (p.VolumeKnown && p.Volume <= 0) {
		return true
	}
	if i == 0 {
		return false
	}
	name := s.ExecutionName
	if name == "" {
		name = s.Target.Name
	}
	return priceLimitBlocked(s.Target.Code, name, side, points[i-1], p)
}

// priceLimitBlocked 判断按收盘价成交是否因涨跌停无法成交：买入要求收盘封涨停（最高价不高于收盘），
// 卖出要求收盘封跌停（最低价不低于收盘）；涨跌停价按前一根的不复权收盘与当日除权乘数计算。
// 多因子与轮动回测共用这一口径。
func priceLimitBlocked(code, name, side string, prev, p CustomSeriesPoint) bool {
	tolerance := math.Abs(p.Close) * 1e-9
	atClose := (side == sim.Buy && p.High <= p.Close+tolerance) || (side == sim.Sell && (p.Low <= 0 || p.Low >= p.Close-tolerance))
	return atClose && sim.AtPriceLimit(code, name, p.Date, side, prev.executionPrice(), p.executionPrice(), p.Mult)
}
