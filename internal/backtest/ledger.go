package backtest

import "math"

// positionLedger 用现金、份额和剩余持仓成本记录单标的组合。
type positionLedger struct {
	cash        float64
	units       float64
	basis       float64
	lastPrice   float64
	markedValue float64
}

func (l *positionLedger) mark(price float64) {
	if l.cash == 0 && l.units > 0 && l.lastPrice > 0 {
		// 满仓沿用历史浮点收益计算顺序，份额保持不变。
		l.markedValue *= 1 + (price/l.lastPrice - 1)
	} else {
		l.markedValue = l.units * price
	}
	l.lastPrice = price
}

func (l positionLedger) equity(price float64) float64 {
	if price == l.lastPrice {
		return l.cash + l.markedValue
	}
	return l.cash + l.units*price
}

func (l positionLedger) position(price float64) float64 {
	if equity := l.equity(price); equity > 0 {
		return (equity - l.cash) / equity
	}
	return 0
}

func (l positionLedger) avgCost() float64 {
	if l.units > 0 {
		return l.basis / l.units
	}
	return 0
}

// rebalance 在触发目标变化时成交，并按成交额收取费用，返回净增减份额。
func (l *positionLedger) rebalance(price, target, cost float64) float64 {
	return l.rebalanceLots(price, target, cost, 0)
}

// 用账本副本试算，沿用实际成交的费用和整手取整规则。清仓允许卖出零股。
func (l positionLedger) belowSellLot(price, target, cost, lot float64) bool {
	return target > 0 && lot > 0 && l.rebalanceLots(price, target, cost, lot) >= 0
}

func (l *positionLedger) rebalanceLots(price, target, cost, lot float64) float64 {
	if price <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
		return 0
	}
	if price != l.lastPrice {
		l.mark(price)
	}
	target = min(1, max(0, target))
	oldUnits := l.units
	marketValue := l.markedValue
	delta := l.equity(price)*target - marketValue
	switch {
	case delta > 0 && oldUnits == 0 && target == 1 && lot == 0:
		gross := l.cash * (1 - cost)
		l.cash, l.units, l.basis, l.markedValue = 0, gross/price, gross, gross
	case delta > 0:
		gross := min(delta/(1+target*cost), l.cash/(1+cost))
		gross = orderLotAmount(gross, lot*price)
		l.cash = max(0, l.cash-gross*(1+cost))
		if target == 1 && lot == 0 {
			l.cash = 0
		}
		l.units += gross / price
		l.basis += gross
		l.markedValue += gross
	case delta < 0:
		gross := min(-delta/(1-target*cost), marketValue)
		if target > 0 {
			gross = orderLotAmount(gross, lot*price)
		}
		l.cash += gross * (1 - cost)
		l.units -= gross / price
		l.markedValue -= gross
		if target == 0 {
			l.units, l.markedValue = 0, 0
		}
		l.basis *= l.units / oldUnits
	}
	return l.units - oldUnits
}

func orderLotAmount(amount, lotValue float64) float64 {
	if lotValue == 0 {
		return amount
	}
	return math.Floor(amount/lotValue+1e-10) * lotValue
}
