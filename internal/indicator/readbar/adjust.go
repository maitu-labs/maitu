package readbar

import "math"

// RawDay 是一天的不复权日线：收盘价与除权乘数来自 stock_bar，开高低与成交量来自 stock_daily_ext（缺失为 0）。
type RawDay struct {
	Date   string
	Close  float64
	Mult   float64 // 除权乘数：前收在当日口径下 = 前收 / Mult；无除权为 1
	Open   float64
	High   float64
	Low    float64
	Volume float64 // 股
}

// RepairOHLC 修复扩展字段里开高低与不复权收盘价口径不一致（历史上按前复权存的）的情况，并做防御性夹紧：
// high = max(high, open, close)，low = min(low, open, close)。qfqClose 是当日的前复权收盘价（用于识别口径）。
// 缺开盘价或最低价时原样返回 ok=false，不拿收盘价顶替（读盘按“缺开高低”处理）。看盘页日 K 与读盘共用这段逻辑。
func RepairOHLC(o, h, l, c, qfqClose float64) (float64, float64, float64, bool) {
	if !(c > 0 && h > 0) {
		return o, h, l, false
	}
	if h < c*0.985 || l > c*1.015 {
		if qfqClose > 0 && l <= qfqClose*1.02 && h >= qfqClose*0.98 {
			scale := c / qfqClose
			o, h, l = o*scale, h*scale, l*scale
		}
	}
	if !(o > 0 && l > 0) {
		return o, h, l, false
	}
	h = math.Max(h, math.Max(o, c))
	l = math.Min(l, math.Min(o, c))
	return o, h, l, true
}

// Adjust 把不复权日线换算成前复权读盘输入（最后一根等于真实价格），并标出涨跌停。
// 开高低按当日复权系数同比例换算，成交量反向换算（送转后的股数和之前可比）。
// limitRate 是板块涨跌幅（0.1 / 0.2 / 0.3 / 0.05，≤0 不判断涨跌停），digits 是价格小数位（股票 2、场内基金 3）。
func Adjust(days []RawDay, limitRate float64, digits int) []Bar {
	return AdjustWith(days, func(string) float64 { return limitRate }, digits)
}

// AdjustWith 同 Adjust，但涨跌幅按日期给出（例如创业板 2020-08-24 前是 10%）；rate 返回 ≤0 时当天不判断涨跌停。
func AdjustWith(days []RawDay, rate func(date string) float64, digits int) []Bar {
	n := len(days)
	out := make([]Bar, 0, n)
	if n == 0 {
		return out
	}
	hfq := make([]float64, n)
	for i, d := range days {
		if i == 0 || days[i-1].Close <= 0 {
			hfq[i] = d.Close
			continue
		}
		m := d.Mult
		if !(m > 0) {
			m = 1
		}
		hfq[i] = hfq[i-1] * d.Close * m / days[i-1].Close
	}
	k := 1.0
	if hfq[n-1] > 0 {
		k = days[n-1].Close / hfq[n-1]
	}
	for i, d := range days {
		if !(d.Close > 0) {
			continue
		}
		qfq := hfq[i] * k
		f := qfq / d.Close
		if !(f > 0) || math.IsInf(f, 0) {
			f = 1
		}
		b := Bar{Date: d.Date, Close: qfq}
		o, h, l, good := RepairOHLC(d.Open, d.High, d.Low, d.Close, qfq)
		if good {
			b.Open, b.High, b.Low = o*f, h*f, l*f
		}
		if d.Volume > 0 {
			b.Volume = d.Volume / f
		}
		if limitRate := rate(d.Date); limitRate > 0 && i > 0 && days[i-1].Close > 0 {
			up, down := LimitPrices(days[i-1].Close, d.Mult, limitRate, digits)
			scale := math.Pow10(digits)
			cu := math.Round(d.Close * scale)
			b.LimitUp = cu >= math.Round(up*scale)
			b.LimitDown = cu <= math.Round(down*scale)
			if good {
				b.OpenLimitUp = math.Round(o*scale) >= math.Round(up*scale)
				b.LockedLimitDown = math.Round(h*scale) <= math.Round(down*scale)
			}
		}
		out = append(out, b)
	}
	return out
}

// LimitPrices 返回当日涨停价与跌停价（不复权）：前收先按除权乘数换到当日口径，再按交易所规则四舍五入到最小价位。
func LimitPrices(prevClose, mult, rate float64, digits int) (up, down float64) {
	if !(mult > 0) {
		mult = 1
	}
	scale := math.Pow10(digits)
	base := int64(math.Round(prevClose / mult * scale))
	pct := int64(math.Round(rate * 100))
	upUnits := (base*(100+pct) + 50) / 100
	downUnits := (base*(100-pct) + 50) / 100
	return float64(upUnits) / scale, float64(downUnits) / scale
}
