package job

import (
	"math"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
)

// v4 P4：云图浮窗的迷你分时。全市场扫描每轮（交易时段 60 秒）顺手把每只股票的现价记进内存环形缓冲：
// 每只 240 个 float32（09:30–11:30、13:00–15:00 每分钟一格），全市场约 5,200 只约 5MB。
// 只在连续竞价时段记点（启动补扫、午休、收盘定格都不记），没扫到的分钟留空（NaN），不补 0；换交易日整体清空。

// MinuteSlots 是一天的分钟格数（上午 120 + 下午 120）。
const MinuteSlots = 240

// MinuteSlot 把北京时间的分钟数映射到格序号；不在连续竞价时段返回 -1。
// 11:30 与 15:00 是上午、下午最后一笔，记在各自最后一格。
func MinuteSlot(minute int) int {
	switch {
	case minute >= 9*60+30 && minute < 11*60+30:
		return minute - (9*60 + 30)
	case minute == 11*60+30:
		return 119
	case minute >= 13*60 && minute < 15*60:
		return 120 + minute - 13*60
	case minute == 15*60:
		return MinuteSlots - 1
	}
	return -1
}

// MinuteBook 是全市场每分钟一点的价格缓冲。
type MinuteBook struct {
	mu     sync.RWMutex
	day    string
	series map[string]*[MinuteSlots]float32
}

func NewMinuteBook() *MinuteBook {
	return &MinuteBook{series: map[string]*[MinuteSlots]float32{}}
}

// Record 记一轮扫描：at 为扫描完成时刻，day 为交易日。不在连续竞价时段的扫描不记。
func (b *MinuteBook) Record(day string, at time.Time, stocks map[string]HomeStock) bool {
	slot := MinuteSlot(minuteOf(at.In(ds.Shanghai)))
	if slot < 0 || day == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.day != day {
		b.day = day
		b.series = make(map[string]*[MinuteSlots]float32, len(stocks))
	}
	for code, st := range stocks {
		if st.NoTrade() { // 停牌或还没成交：这一分钟留空
			continue
		}
		s := b.series[code]
		if s == nil {
			s = new([MinuteSlots]float32)
			for i := range s {
				s[i] = float32(math.NaN())
			}
			b.series[code] = s
		}
		s[slot] = float32(st.Price)
	}
	return true
}

// Series 返回某只股票当天已记录的分时（截到最后一个有值的格，缺口为 NaN）；没有数据返回 nil。
func (b *MinuteBook) Series(code string) (string, []float32) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	s := b.series[code]
	if s == nil {
		return b.day, nil
	}
	last := -1
	for i := MinuteSlots - 1; i >= 0; i-- {
		if !math.IsNaN(float64(s[i])) {
			last = i
			break
		}
	}
	if last < 0 {
		return b.day, nil
	}
	out := make([]float32, last+1)
	copy(out, s[:last+1])
	return b.day, out
}

// Day 返回缓冲所属的交易日（还没记过为空）。
func (b *MinuteBook) Day() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.day
}
