package quote

import (
	"cmp"
	"slices"
	"time"
)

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

// 每个源只留首次读数（换源估算的锚点）及每分钟最大的原始累计，不保留逐笔历史。
// 先按快照时刻还原采信的累计额，再与独立的分时校准取大。迟到快照也能修正后续换源的偏移。
type indexReading struct {
	at          time.Time
	source      string
	volume, raw float64
}

type indexKey struct {
	source string
	minute int
}

type indexAmounts struct {
	raw                 map[indexKey]indexReading
	calibration, merged minuteTotals
}

func (a *indexAmounts) snapshot(idx int, at time.Time, q Quote) {
	if a.raw == nil {
		a.raw = make(map[indexKey]indexReading)
	}
	r := indexReading{at, q.Source, q.Volume, q.Amount}
	first, end := indexKey{q.Source, -1}, indexKey{q.Source, idx}
	if prev, ok := a.raw[first]; !ok || at.Before(prev.at) {
		a.raw[first] = r
	}
	if prev := a.raw[end]; r.raw > prev.raw || (r.raw == prev.raw && r.volume > prev.volume) {
		a.raw[end] = r
	}

	a.merge()
}

func (a *indexAmounts) merge() {
	a.merged = a.calibration
	if len(a.raw) == 0 {
		return
	}
	// 排序依据事件时刻，不依赖抵达顺序。原始量额只负责识别和延续换源偏移。
	readings := make([]indexReading, 0, len(a.raw))
	for _, v := range a.raw {
		readings = append(readings, v)
	}
	slices.SortFunc(readings, func(x, y indexReading) int {
		if c := x.at.Compare(y.at); c != 0 {
			return c
		}
		if c := cmp.Compare(x.volume, y.volume); c != 0 {
			return c
		}
		if c := cmp.Compare(x.raw, y.raw); c != 0 {
			return c
		}
		return cmp.Compare(x.source, y.source)
	})
	if !a.merged.calibrated {
		a.merged.firstAt, a.merged.initial = readings[0].at, readings[0].raw
	}
	var volume, accepted float64
	offset := map[string]float64{}
	for _, v := range readings {
		if v.volume < volume {
			continue
		}
		amount := v.raw - offset[v.source]
		if volume > 0 {
			estimate := (v.volume - volume) * accepted / volume
			// 本次跳变只认原均价估算的增量，后续该源的原始累计扣除同一个偏移。
			if amount-accepted > 3*estimate+1 {
				amount = accepted + estimate
				offset[v.source] = v.raw - amount
			}
		}
		volume, accepted = v.volume, max(accepted, amount)
		i := MinuteIndex(v.at) + 1
		a.merged.end[i] = max(a.merged.end[i], accepted)
	}
	a.merged.carry(1)
}
