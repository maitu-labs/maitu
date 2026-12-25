package quote

import (
	"context"
	"errors"
	"time"
)

var errPartial = errors.New("批量报价返回不到请求的一半")

// 逐笔首次加载：每页 800 条，最多往回翻 4 页（当日较早的逐笔超出时只保留最近的部分）。
const (
	tickFirstPage  = 800
	tickFirstPages = 4
	tickIncrement  = 100 // 每 3 秒取最新 100 条（V9a：贵州茅台 3 秒新增 0–2 条）
	tickCatchUp    = 500 // 对不齐时再取 500 条重试
)

// stepDetail 为焦点证券做分时校准（每 60 秒；焦点开始时立即一次）、补当前 K 的开高低、拉逐笔增量（每 3 秒）。
// 非交易时段只在焦点开始时各取一次（失败按 1/3/10 秒退避），之后不再请求。
func (e *Engine) stepDetail(ctx context.Context) time.Duration {
	focus, _ := e.snapshotInterest()
	if len(focus) == 0 {
		return idleWait
	}
	next := e.cfg.TickEvery
	for _, k := range focus {
		if ctx.Err() != nil {
			return next
		}
		next = min(next, e.detailOne(ctx, k))
	}
	return max(next, 100*time.Millisecond)
}

// 盘前和休市时优先用交易所快照日期。通达信的时间是接收时间，不能给历史分时定日。
// 用同一交易日历判断候选日的上午开市时段，避免午休、收盘后误退一天。
func (e *Engine) detailTime(now time.Time, q Quote) time.Time {
	local := now.In(Shanghai)
	if e.trading(now) {
		return local
	}
	open := func(d time.Time) bool {
		morning := time.Date(d.Year(), d.Month(), d.Day(), 10, 0, 0, 0, Shanghai)
		return InSession(morning) && e.trading(morning)
	}
	// 保留接收时刻的盘前语义，calibrate 据此过滤零量占位点。
	atDay := func(d time.Time) time.Time {
		return time.Date(d.Year(), d.Month(), d.Day(), local.Hour(), local.Minute(), local.Second(), 0, Shanghai)
	}
	latest := local
	if beforeAuctionMatch(local) {
		latest = local.AddDate(0, 0, -1)
	}
	if q.Source != "tdx" && !q.Suspect && q.Date <= tradingDate(latest) {
		if at, err := time.ParseInLocation(time.DateOnly, q.Date, Shanghai); err == nil && open(at) {
			return atDay(at)
		}
	}
	for i := 0; i < 30; i++ {
		d := latest.AddDate(0, 0, -i)
		if open(d) {
			return atDay(d)
		}
	}
	return latest
}

// 先按交易日历确定分时归属日。历史交易日可取全天，当天只取撮合后已到的交易分钟。
func (e *Engine) minuteWindow(now time.Time, q Quote) (time.Time, int) {
	at := e.detailTime(now, q)
	if tradingDate(at) < tradingDate(now) {
		return at, sessionMinutes
	}
	if beforeAuctionMatch(now) {
		return at, 0
	}
	return at, MinuteIndex(now) + 1
}

// 分时在请求期间可能多出新的一分钟。以收到时刻复核上限，换日的响应留给下一次请求重取。
func (e *Engine) readMinutes(ctx context.Context, k Key, started, day time.Time) ([]RawMinute, error) {
	raw, err := e.detail.Minute(ctx, k)
	if err != nil {
		return nil, err
	}
	received := e.now()
	q, _ := e.Latest(k)
	at, limit := e.minuteWindow(received, q)
	if tradingDate(received) != tradingDate(started) || tradingDate(at) != tradingDate(day) || len(raw) > limit {
		return nil, nil
	}
	return raw, nil
}

// detailOne 处理一只焦点证券，返回距它下一项到期的时间。
func (e *Engine) detailOne(ctx context.Context, k Key) time.Duration {
	now := e.now()
	trading := e.trading(now)
	q, ok := e.Latest(k)
	if !trading && !ok {
		return 500 * time.Millisecond
	}
	calibAt, limit := e.minuteWindow(now, q)
	e.mu.Lock()
	s := e.series[k]
	if s == nil {
		e.mu.Unlock()
		return e.cfg.TickEvery
	}
	if r := e.detailTry[k]; r != nil && now.Before(r.next) {
		e.mu.Unlock()
		return r.next.Sub(now)
	}
	if date := tradingDate(calibAt); date != s.date {
		s = newSeries(k, date)
		e.series[k] = s
	}
	needCalib := limit > 0 && (!s.calibrated || (trading && now.Sub(s.calibAt) >= e.cfg.CalibrateEvery))
	ticksSupported := k.Kind != KindIndex
	needTicks := ticksSupported && (s.tickAt.IsZero() || (trading && now.Sub(s.tickAt) >= e.cfg.TickEvery))
	firstTicks := len(s.ticks) == 0 && s.tickAt.IsZero()
	var seed []string
	if trading && s.calibrated {
		for _, p := range Periods {
			if b := s.bars[p]; b != nil && p != "1d" && !s.seeded[p] {
				seed = append(seed, p)
			}
		}
	}
	e.mu.Unlock()

	var failed bool
	if needCalib {
		raw, err := e.readMinutes(ctx, k, now, calibAt)
		if err != nil || len(raw) == 0 {
			failed = err != nil
		} else {
			e.mu.Lock()
			var bars []BarEvent
			var minute MinuteEvent
			if s == e.series[k] {
				if q, ok := e.last[k]; ok && q.Date == s.date && s.preClose == 0 {
					s.preClose = q.PreClose
				}
				bars = s.calibrate(raw, calibAt)
				if trading {
					s.calibAt = e.now()
				}
				minute = s.minuteEvent(true, nil)
			}
			publish := e.publish
			e.mu.Unlock()
			if minute.Date != "" && publish != nil {
				publish(MinuteTopic(k), EventMinute, minute)
				for _, ev := range bars {
					publish(BarTopic(k, ev.Period), EventBar, ev)
				}
			}
		}
	}
	for _, p := range seed {
		bars, err := e.detail.Bars(ctx, k, p, 2)
		if err != nil {
			failed = true
			continue
		}
		e.mu.Lock()
		var events []BarEvent
		if s == e.series[k] {
			matched := false
			for _, b := range bars {
				if ev, ok := s.seedBar(p, b); ok {
					events = append(events, ev)
					matched = true
				}
			}
			if !matched {
				s.seeded[p] = true // 分钟 K 里还没有这一根（刚换根），之后换出的新根从头看到，不必再补
			}
		}
		publish := e.publish
		e.mu.Unlock()
		if publish != nil {
			for _, ev := range events {
				publish(BarTopic(k, p), EventBar, ev)
			}
		}
	}
	if needTicks {
		if err := e.pullTicks(ctx, s, firstTicks); err != nil {
			failed = true
		}
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if failed {
		r := e.detailTry[k]
		if r == nil {
			r = &retryState{}
			e.detailTry[k] = r
		}
		wait := firstFrameRetry[min(r.attempt, len(firstFrameRetry)-1)]
		r.attempt++
		r.next = e.now().Add(wait)
		return wait
	}
	delete(e.detailTry, k)
	if !trading {
		return idleWait
	}
	return e.cfg.TickEvery
}

// pullTicks 拉一次逐笔：首次往回翻页加载当日逐笔；之后取最新 100 条按末尾对齐，对不齐再取 500 条，
// 仍对不齐就整页追加并标记可能有缺口。
func (e *Engine) pullTicks(ctx context.Context, s *series, first bool) error {
	// 翻页期间可能切日或重新订阅同一证券，只写回发起请求的序列。
	k := s.key
	var added []Tick
	gap := false
	if first {
		var all []RawTick
		complete := false // 翻到了当天第一笔（某页少于请求条数）
		for page := range tickFirstPages {
			rows, err := e.detail.Ticks(ctx, k, page*tickFirstPage, tickFirstPage)
			if err != nil {
				if page == 0 {
					return err
				}
				break
			}
			all = append(rows, all...)
			if len(rows) < tickFirstPage {
				complete = true
				break
			}
		}
		e.mu.Lock()
		if s == e.series[k] {
			if len(s.ticks) == 0 {
				added = s.appendGap(all)
			} else {
				added, _ = s.mergeTicks(all, complete)
			}
			s.tickAt = e.now()
		}
	} else {
		rows, err := e.detail.Ticks(ctx, k, 0, tickIncrement)
		if err != nil {
			return err
		}
		e.mu.Lock()
		if s != e.series[k] {
			e.mu.Unlock()
			return nil
		}
		var ok bool
		added, ok = s.mergeTicks(rows, len(rows) < tickIncrement)
		e.mu.Unlock()
		if !ok {
			rows, err = e.detail.Ticks(ctx, k, 0, tickCatchUp)
			if err != nil {
				return err
			}
		}
		e.mu.Lock()
		if s == e.series[k] {
			if !ok {
				if added, ok = s.mergeTicks(rows, len(rows) < tickCatchUp); !ok {
					// 新页少于请求的条数说明数据源已回当天全部逐笔，整页追加也不会漏，不标缺口（H4 P1-2）。
					added, gap = s.appendGap(rows), len(rows) >= tickCatchUp
				}
			}
			s.tickAt = e.now()
		}
	}
	var ev TickEvent
	if s == e.series[k] && len(added) > 0 {
		ev = TickEvent{Date: s.date, Generation: s.generation, Kind: k.Kind, Code: k.Code, Last: added[len(added)-1].ID, Gap: gap, Ticks: added}
	}
	publish := e.publish
	e.mu.Unlock()
	if len(ev.Ticks) > 0 && publish != nil {
		publish(TickTopic(k), EventTick, ev)
	}
	return nil
}

// MinuteSnapshot 返回焦点证券当日分时全量（REST /minute）。不是焦点证券时返回 false，由调用方直接查上游。
func (e *Engine) MinuteSnapshot(k Key) (MinuteEvent, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.series[k]
	if s == nil {
		return MinuteEvent{}, false
	}
	return s.minuteEvent(true, nil), true
}

// MinuteOnce 直接向上游取一次当日分时（非焦点证券的 REST 请求）。
func (e *Engine) MinuteOnce(ctx context.Context, k Key) (MinuteEvent, error) {
	if e.detail == nil {
		return MinuteEvent{}, errors.New("分时数据源未启用")
	}
	now := e.now()
	q, _ := e.Latest(k)
	at, limit := e.minuteWindow(now, q)
	s := newSeries(k, tradingDate(at))
	s.generation = "" // 独立快照无焦点流序号
	if q.Date == s.date {
		s.preClose = q.PreClose
	}
	if limit > 0 {
		raw, err := e.readMinutes(ctx, k, now, at)
		if err != nil {
			return MinuteEvent{}, err
		}
		s.calibrate(raw, at)
	}
	return s.minuteEvent(true, nil), nil
}

// TicksSince 返回焦点证券 ID 大于 since 的逐笔（REST /ticks?since=）。不是焦点证券时返回 false。
func (e *Engine) TicksSince(k Key, since uint64, limit int) (ticks []Tick, last uint64, truncated, ok bool) {
	ev, truncated, ok := e.TickSnapshot(k, since, limit)
	return ev.Ticks, ev.Last, truncated, ok
}

// TickSnapshot 在同一把锁下读取日期、代次、游标和逐笔，避免换日时混用。
func (e *Engine) TickSnapshot(k Key, since uint64, limit int) (TickEvent, bool, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.series[k]
	if s == nil || s.tickAt.IsZero() {
		return TickEvent{}, false, false
	}
	ticks, truncated := s.ticksSince(since, limit)
	return TickEvent{Date: s.date, Generation: s.generation, Kind: k.Kind, Code: k.Code, Last: s.tickNext - 1, Ticks: ticks}, truncated, true
}

// TicksOnce 直接向上游取最近 count 条逐笔（非焦点证券的 REST 请求；ID 只在本次响应内有效）。
func (e *Engine) TicksOnce(ctx context.Context, k Key, count int) ([]Tick, error) {
	if e.detail == nil {
		return nil, errors.New("逐笔数据源未启用")
	}
	rows, err := e.detail.Ticks(ctx, k, 0, count)
	if err != nil {
		return nil, err
	}
	s := newSeries(k, tradingDate(e.now()))
	return s.appendGap(rows), nil
}

// DetailEnabled 表示是否有分时与逐笔数据源。
func (e *Engine) DetailEnabled() bool { return e.detail != nil }
