package quote

import "time"

type stampSample struct {
	until, next time.Time
	quote       Quote
}

// StampedSamples 只读已订阅证券的最近一笔交易所快照，并短暂标记下一轮选源需求。
// 不持有证券、不唤醒引擎、不补拉。只有接收时间的源不能给涨速定时。
func (e *Engine) StampedSamples(keys []Key) map[Key]Quote {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now()
	out := make(map[Key]Quote)
	if e.samples == nil {
		e.samples = make(map[Key]*stampSample)
	}
	for _, k := range keys {
		if !e.want[k] {
			continue
		}
		s := e.samples[k]
		if s == nil || !now.Before(s.until) {
			s = &stampSample{}
			e.samples[k] = s
		}
		s.until = now.Add(12 * time.Second)
		if s.quote.ExchangeTime {
			out[k] = s.quote
		}
	}
	return out
}

// 与原批次共用同一次请求。每 15 秒至多一轮优先用有交易所时间的源，
// 不拆批、不改变主备冷却和价格校验，停止续期后按原有优先级取数。
func (e *Engine) sampleDue(keys []Key, now time.Time) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	due := false
	for _, k := range keys {
		if s := e.samples[k]; s != nil && now.Before(s.until) && !now.Before(s.next) {
			due = true
			s.next = now.Add(15 * time.Second)
		}
	}
	return due
}
