package quote

import "time"

// minuteTotals 保存交易分钟边界的累计值，end[0] 是开盘前，end[1] 是 09:31。
// 同一边界只取大，缺失分钟沿用此前累计。先补旧分钟也只会改变相邻柱子的分配。
type minuteTotals struct {
	end        [sessionMinutes + 1]float64
	firstAt    time.Time
	initial    float64 // 还没有全日分时时，从最早一笔快照起算，不把开盘至启动的量全塞进首柱。
	calibrated bool
}

func (c *minuteTotals) snapshot(i int, at time.Time, value float64) {
	if !c.calibrated && (c.firstAt.IsZero() || at.Before(c.firstAt)) {
		c.firstAt, c.initial = at, value
	}
	c.end[i+1] = max(c.end[i+1], value)
	c.carry(i + 1)
}

func (c *minuteTotals) calibrate(key Key, raw []RawMinute) {
	c.calibrated, c.initial = true, 0
	var total float64
	for i, point := range raw {
		total += minuteVol(key, point.Lots)
		c.end[i+1] = max(c.end[i+1], total)
	}
	c.carry(1)
}

func (c *minuteTotals) carry(from int) {
	for i := from + 1; i < len(c.end); i++ {
		c.end[i] = max(c.end[i], c.end[i-1])
	}
}

// between 对单分钟和各周期 K 使用相同的 [from,to) 区间差。
func (c *minuteTotals) between(from, to int) float64 {
	return max(c.initial, c.end[to]) - max(c.initial, c.end[from])
}

// indexAmount 只跟踪原始快照与采信值的对应关系。分时校准写入分钟累计，不改来源的偏移。
type indexAmount struct {
	volume, accepted float64
	offset           map[string]float64
}

func (a *indexAmount) accept(q Quote) float64 {
	amount := q.Amount - a.offset[q.Source]
	if q.Volume < a.volume {
		return min(amount, a.accepted)
	}
	if a.volume > 0 {
		estimate := (q.Volume - a.volume) * a.accepted / a.volume
		if amount-a.accepted > 3*estimate+1 {
			// 换源时累计额异常跳涨，只采信按原均价估算的成交额。下一笔从新源原始值继续。
			amount = a.accepted + estimate
			if a.offset == nil {
				a.offset = make(map[string]float64)
			}
			a.offset[q.Source] = q.Amount - amount
		}
	}
	a.volume, a.accepted = q.Volume, max(a.accepted, amount)
	return amount
}
