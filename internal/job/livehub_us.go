package job

import (
	"context"
	"strings"
	"time"
)

// 美股报价推流（方案 U2）：主题 us:quote:{代码}，事件 us_quote（数据为 USQuote）。
// 与 A 股行情完全分开：A 股主题 quote:{kind}:{code} 走行情引擎或 pollQuotes；美股主题只由这里的一个轮询器供数，
// 按插件 maxBatch 合批调用 quotes.snapshot，间隔取插件建议的 pollHintSec（常规时段 15 秒、休市 300 秒，夹在 3–300 秒）。
// 只在美股常规时段（按 market_calendar，含提前收盘的实际钟点）高频轮询；收盘后再取 10 分钟，其余时间只给新订阅的主题补一帧。
// 有人订阅才轮询，最后一个美股主题退订后停止。
// v8-G4：盯盘告警引擎也是订阅者——有美股告警规则时，它只在美股常规时段订阅对应主题，所以没人开美股页时轮询器照样在常规时段运行，收盘后随退订停止。

// usMarket 返回接上的美股数据服务（v8-G4，告警引擎判断美股时段用）；没接时为 nil。
func (h *LiveQuoteHub) usMarket() *USMarket {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.us
}

const (
	USQuoteTopicPrefix = "us:quote:"
	USQuoteEvent       = "us_quote"
	usPollDefault      = 15 * time.Second
	usPollMin          = 3 * time.Second
	usPollMax          = 300 * time.Second
	usPollBackoffMax   = 2 * time.Minute
	usPollIdleMax      = 60 * time.Second
	usPollAfterClose   = 10 * time.Minute // 收盘后再取这么久，一直开着的页面才会拿到收盘价和“已收盘”
)

// IsUSQuoteTopic 判断是否为美股报价主题，返回代码。
func IsUSQuoteTopic(topic string) (string, bool) {
	sym, ok := strings.CutPrefix(topic, USQuoteTopicPrefix)
	return sym, ok && sym != ""
}

// SetUSMarket 接上美股数据服务；为 nil 时美股主题不会有数据。
func (h *LiveQuoteHub) SetUSMarket(u *USMarket) {
	h.mu.Lock()
	h.us = u
	h.mu.Unlock()
}

// ensureUSPollerLocked 在有美股主题时启动轮询器（已在跑时叫醒它，让新主题立刻拿到首帧）。
func (h *LiveQuoteHub) ensureUSPollerLocked() {
	if h.us == nil {
		return
	}
	if h.usCancel != nil {
		select {
		case h.usWake <- struct{}{}:
		default:
		}
		return
	}
	ctx, cancel := context.WithCancel(h.ctx)
	h.usCancel = cancel
	h.usWake = make(chan struct{}, 1)
	wake := h.usWake
	h.wg.Go(func() { h.pollUS(ctx, wake) })
}

// stopUSPollerIfIdleLocked 在最后一个美股主题退订后停止轮询器。
func (h *LiveQuoteHub) stopUSPollerIfIdleLocked() {
	if h.usCancel == nil {
		return
	}
	for key := range h.topics {
		if _, ok := IsUSQuoteTopic(key); ok {
			return
		}
	}
	h.usCancel()
	h.usCancel = nil
}

func (h *LiveQuoteHub) pollUS(ctx context.Context, wake <-chan struct{}) {
	// 同一代码退订后立刻重订也需要首帧。标记与退避均只属于本次主题实例。
	type firstFrame struct {
		topic   *liveTopic
		done    bool
		retryAt time.Time
		delay   time.Duration
	}
	frames := map[string]*firstFrame{}
	interval := usPollDefault
	failures := 0
	for ctx.Err() == nil {
		h.mu.Lock()
		for sym, frame := range frames {
			if h.topics[USQuoteTopicPrefix+sym] != frame.topic {
				delete(frames, sym)
			}
		}
		for key, topic := range h.topics {
			if sym, ok := IsUSQuoteTopic(key); ok && frames[sym] == nil {
				frames[sym] = &firstFrame{topic: topic}
			}
		}
		u := h.us
		h.mu.Unlock()
		now := u.now()
		trading := u.InRegularSession(ctx, now)
		// 刚收盘时照常取全部，之后只补缺失的首帧。
		idle := !trading && !u.InRegularSession(ctx, now.Add(-usPollAfterClose))
		var requests []string
		for sym, frame := range frames {
			if !idle || (!frame.done && !now.Before(frame.retryAt)) {
				requests = append(requests, sym)
			}
		}
		if len(requests) > 0 {
			quotes, hint, err := u.Quotes(ctx, requests)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				failures++
			} else {
				failures = 0
			}
			for _, sym := range requests {
				frame := frames[sym]
				q, ok := quotes[sym]
				frame.done = ok
				if !ok {
					frame.delay = min(max(frame.delay*2, usPollDefault), usPollBackoffMax)
					frame.retryAt = now.Add(frame.delay)
					continue
				}
				frame.delay = 0
				h.publish(USQuoteTopicPrefix+sym, frame.topic, LiveEvent{USQuoteEvent, q}, "")
			}
			if hint > 0 {
				interval = min(max(time.Duration(hint)*time.Second, usPollMin), usPollMax)
			}
		}
		wait := interval
		if !trading {
			// 休市时插件建议 300 秒；空转最多等 60 秒，开盘后页面最晚 1 分钟开始动
			wait = min(wait, usPollIdleMax)
		}
		for range min(failures, 5) {
			wait = min(wait*2, usPollBackoffMax)
		}
		if idle {
			for _, frame := range frames {
				if !frame.done {
					wait = min(wait, frame.retryAt.Sub(now))
				}
			}
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}
