package quote

import "time"

// series 是一只焦点证券当日的服务端合成状态：分时、各周期当前这根 K、逐笔缓冲。
// 只由引擎在持有 Engine.mu 时访问。
type series struct {
	key      Key
	date     string
	preClose float64

	points     []MinutePoint // 下标即交易分钟序号
	minuteSeq  uint64
	calibrated bool // 至少用通达信分时校准过一次
	calibAt    time.Time

	bars    map[string]*Bar
	seeded  map[string]bool // 当前这根是否已用通达信分钟 K 补过开高低
	noTrade map[string]bool // 当前这根确定还没有成交（建出时增量已知为 0）

	lastVol float64 // 当日累计成交量高水位
	lastAmt float64 // 当日累计成交额高水位（指数分时的量柱是成交额）
	haveVol bool    // 股量和指数成交额可能先后由不同来源建立基线
	haveAmt bool

	ticks    []Tick
	tickNext uint64 // 下一笔逐笔的 ID（从 1 开始）
	tickAt   time.Time
}

const maxTicks = 6000 // 每只焦点证券当日逐笔缓冲上限（超出丢最早的）

func newSeries(key Key, date string) *series {
	return &series{key: key, date: date, bars: map[string]*Bar{}, seeded: map[string]bool{}, noTrade: map[string]bool{}, tickNext: 1}
}

// applyResult 是一次快照合成的产出：需要推送的分时点与 K 线事件。
type applyResult struct {
	points []MinutePoint
	bars   []BarEvent
}

// apply 用一笔快照更新分时与当前 K。at 是快照时间（腾讯为交易所时间，通达信为收到时间）。
// 集合竞价撮合（9:25）之前的虚拟价不进分时与 K 线。
func (s *series) apply(q Quote, at time.Time) applyResult {
	var res applyResult
	if beforeAuctionMatch(at) || q.Volume <= 0 || (q.Date != "" && q.Date != s.date) {
		return res
	}
	if q.PreClose > 0 {
		s.preClose = q.PreClose
	}
	// 慢源回落时不下调基线，否则切回快源会重复计量。换日由引擎新建 series。
	known := s.haveVol // 分时可能在第一笔快照之前已经提供了股量基线
	dv, da := 0.0, 0.0
	if s.haveVol {
		dv = max(0, q.Volume-s.lastVol)
	}
	if s.haveAmt {
		da = max(0, q.Amount-s.lastAmt)
		// 换源的那一刻两个源的累计成交额可能差一截（成交量那边按手对齐，差得很小）：
		// 成交额增量明显超出“成交量增量 × 累计均价”时按后者估，避免指数分时某一分钟的成交额柱突高（下次校准会盖掉）。
		if s.lastVol > 0 && s.lastAmt > 0 {
			if est := dv * s.lastAmt / s.lastVol; da > 3*est+1 {
				da = est
			}
		}
	}
	s.lastVol, s.haveVol = max(s.lastVol, q.Volume), true
	if q.Amount > 0 {
		s.lastAmt, s.haveAmt = max(s.lastAmt, q.Amount), true
	}
	idx := MinuteIndex(at)
	avg := 0.0
	if q.Volume > 0 && q.Kind != KindIndex {
		avg = q.Amount / q.Volume
	}
	// 分时点的量：个股、基金为成交量（股）；指数为成交额（元），与通达信指数分时同口径（见 minuteVol）。
	pv := dv
	if q.Kind == KindIndex {
		pv = da
	}
	if p := s.touchPoint(idx, at, q.Price, avg, pv); p != nil {
		res.points = append(res.points, *p)
	}
	for _, period := range Periods {
		if ev, ok := s.applyBar(period, q, at, dv, known); ok {
			res.bars = append(res.bars, ev)
		}
	}
	return res
}

// touchPoint 更新第 idx 分钟的点；中间缺的分钟（例如引擎刚启动、尚未校准）不补，等校准。
func (s *series) touchPoint(idx int, at time.Time, price, avg, dv float64) *MinutePoint {
	for len(s.points) <= idx {
		i := len(s.points)
		end := minuteEnd(at, i+1)
		s.points = append(s.points, MinutePoint{I: i, T: end.Unix(), Label: end.Format("15:04")})
	}
	p := &s.points[idx]
	p.Price = price
	if avg > 0 {
		p.Avg = avg
	} else if p.Avg == 0 {
		p.Avg = price
	}
	p.Vol += dv
	s.minuteSeq++
	return p
}

func (s *series) applyBar(period string, q Quote, at time.Time, dv float64, known bool) (BarEvent, bool) {
	ev := BarEvent{Kind: s.key.Kind, Code: s.key.Code, Period: period, Synthetic: !s.calibrated, RecvAt: q.RecvAt}
	if period == "1d" {
		end := BarEnd(at, period)
		b := &Bar{T: end.Unix(), Label: barLabel(end, period), O: q.Open, H: q.High, L: q.Low, C: q.Price, V: q.Volume}
		if b.O <= 0 {
			b.O = q.Price
		}
		if b.H < b.C {
			b.H = max(b.C, b.O)
		}
		if b.L <= 0 || b.L > b.C {
			b.L = min(b.C, b.O)
		}
		s.bars[period] = b
		ev.Bar = *b
		ev.Synthetic = false
		return ev, true
	}
	end := BarEnd(at, period)
	cur := s.bars[period]
	if cur == nil || cur.T != end.Unix() {
		if cur != nil && cur.T < end.Unix() {
			closed := *cur
			ev.Closed = &closed
		} else if cur != nil && cur.T > end.Unix() {
			return ev, false // 乱序的旧快照
		}
		// 引擎看到的第一根是从中途开始的，需要用通达信分钟 K 补开高低；之后换出的新根从头看到，不用补。
		s.seeded[period] = cur != nil
		cur = &Bar{T: end.Unix(), Label: barLabel(end, period), O: q.Price, H: q.Price, L: q.Price, C: q.Price}
		s.bars[period] = cur
		// 分时先到时，新建的股票 K 要包含这一周期已有的量。touchPoint 已经加过本笔。
		if s.calibrated && s.key.Kind != KindIndex {
			from, to := minuteRange(end, period)
			dv = 0
			for i := from; i < min(to, len(s.points)); i++ {
				dv += s.points[i].Vol
			}
		}
		s.noTrade[period] = known && dv == 0
	}
	// 这根还没有成交（例如收盘集合竞价 14:57–15:00 期间建出的 15:00 那根，价格只是停在最后成交价），
	// 第一笔成交到来时开高低从这笔重新算，与通达信分钟 K 一致（实测 15:00 那根开盘应是集合竞价成交价）。
	if s.noTrade[period] && dv > 0 {
		cur.O, cur.H, cur.L = q.Price, q.Price, q.Price
		s.noTrade[period] = false
	}
	cur.C = q.Price
	cur.H = max(cur.H, q.Price)
	cur.L = min(cur.L, q.Price)
	cur.V += dv
	ev.Bar = *cur
	return ev, true
}

// seedBar 用通达信分钟 K 的同一根补齐开高低量（焦点开始于这根中途时，合成值只从当时开始）。
func (s *series) seedBar(period string, b Bar) (BarEvent, bool) {
	cur := s.bars[period]
	if cur == nil || cur.T != b.T || s.seeded[period] {
		return BarEvent{}, false
	}
	cur.O = b.O
	cur.H = max(cur.H, b.H)
	cur.L = min(cur.L, b.L)
	cur.V = max(cur.V, b.V)
	s.seeded[period] = true
	if b.V > 0 {
		s.noTrade[period] = false
	}
	return BarEvent{Kind: s.key.Kind, Code: s.key.Code, Period: period, Bar: *cur, Synthetic: !s.calibrated}, true
}

// calibrate 用通达信当日分时替换合成分时（第 i 点对应第 i 个交易分钟，最后一点是正在走的这一分钟），
// 并用分钟量校准各周期当前这根 K 的量与高低。返回需要推送的 K 线事件。
func (s *series) calibrate(raw []RawMinute, at time.Time) []BarEvent {
	if len(raw) == 0 || tradingDate(at) != s.date {
		return nil
	}
	if len(raw) == 1 && raw[0].Lots == 0 && beforeAuctionMatch(at) {
		// 开盘前通达信返回一个占位点（量 0，价格是昨天的收盘价）：不当成今天 9:31 的分时。标记已校准，开盘前不反复请求。
		s.calibrated, s.calibAt = true, at
		return nil
	}
	n := min(len(raw), sessionMinutes)
	points := make([]MinutePoint, n, max(n, len(s.points)))
	var total float64
	for i := range n {
		end := minuteEnd(at, i+1)
		points[i] = MinutePoint{I: i, T: end.Unix(), Label: end.Format("15:04"), Price: raw[i].Price, Avg: raw[i].Avg, Vol: minuteVol(s.key, raw[i].Lots)}
		total += points[i].Vol
	}
	// 保留请求期间合成的后续分钟。落后的校准只能补齐已覆盖的部分，不能抹掉快照已到的增量。
	if len(s.points) > n {
		points = append(points, s.points[n:]...)
		for _, p := range points[n:] {
			total += p.Vol
		}
	}
	if !beforeAuctionMatch(at) {
		base, known := &s.lastVol, &s.haveVol
		if s.key.Kind == KindIndex {
			base, known = &s.lastAmt, &s.haveAmt
		}
		// total 已包括保留的后续分钟，只补校准末分钟尚未反映的差额。
		points[n-1].Vol += max(0, *base-total)
		*base, *known = max(*base, total), true
	}
	s.points = points
	s.calibrated, s.calibAt = true, at
	s.minuteSeq++
	var out []BarEvent
	for _, period := range Periods {
		cur := s.bars[period]
		if cur == nil || period == "1d" {
			continue
		}
		from, to := minuteRange(time.Unix(cur.T, 0), period)
		if from >= len(s.points) {
			continue
		}
		vol := 0.0
		for i := from; i < min(to, len(s.points)); i++ {
			p := s.points[i]
			vol += p.Vol
			if p.Price > 0 {
				cur.H = max(cur.H, p.Price)
				cur.L = min(cur.L, p.Price)
			}
		}
		// 指数分时点的量是成交额，不能拿来校准分钟 K 的成交量（指数分钟 K 的量仍按快照累计的成交量）。
		// 已知局限：一根分钟 K 走到一半才开始看这只指数时，这一根的量只从开始看的那笔快照累计，偏小；换到下一根就正常。
		if s.key.Kind != KindIndex {
			cur.V = vol
		}
		out = append(out, BarEvent{Kind: s.key.Kind, Code: s.key.Code, Period: period, Bar: *cur})
	}
	return out
}

// minuteEvent 返回全量分时事件。
func (s *series) minuteEvent(full bool, points []MinutePoint) MinuteEvent {
	if full {
		// 引擎中途开始合成、尚未校准时，前面的分钟只是占位（价格为 0），全量里不带，等校准补齐。
		points = make([]MinutePoint, 0, len(s.points))
		for _, p := range s.points {
			if p.Price > 0 {
				points = append(points, p)
			}
		}
	}
	return MinuteEvent{Kind: s.key.Kind, Code: s.key.Code, Date: s.date, PreClose: s.preClose, Seq: s.minuteSeq, Full: full, Synthetic: !s.calibrated, Points: points}
}

// mergeTicks 把一次逐笔拉取（升序）并入缓冲：在新页里找缓冲末尾 k 条（k≤3）按序出现的最后位置，
// 其后为新增。缓冲为空时整页都是新增。对不齐返回 aligned=false（新增超过一页，需要翻页）。
// complete 表示这一页少于请求的条数，即数据源已回当天全部逐笔。只有这时，完整 k 条窗口都对不上后，
// 才允许“缓冲末尾 m 条（m<k）等于新页开头 m 条”算对齐（m 从大到小试）：数据源会丢掉集合竞价前的试撮，
// 缓冲尾 [试撮, 试撮, 撮合] 或 [撮合前一笔, 撮合, 开盘第一笔] 在当天全量页里只剩开头那一两条（H4 P1-2）。
// 满页（可能只是当天的一部分）不走这条放宽规则，避免巧合匹配；正常增量页仍按完整窗口对齐。
func (s *series) mergeTicks(page []RawTick, complete bool) (added []Tick, aligned bool) {
	if len(page) == 0 {
		return nil, true
	}
	start := 0
	if n := len(s.ticks); n > 0 {
		k := min(3, n)
		tail := s.ticks[n-k:]
		start = -1
		for i := len(page) - k; i >= 0; i-- {
			if ticksMatch(page[i:i+k], tail) {
				start = i + k
				break
			}
		}
		if start < 0 && complete {
			for m := min(k-1, len(page)); m >= 1; m-- {
				if ticksMatch(page[:m], tail[k-m:]) {
					start = m
					break
				}
			}
		}
		if start < 0 {
			return nil, false
		}
	}
	for _, r := range page[start:] {
		t := Tick{ID: s.tickNext, Time: r.Time, Price: r.Price, Lots: r.Lots, Num: r.Num, Side: r.Side}
		s.tickNext++
		s.ticks = append(s.ticks, t)
		added = append(added, t)
	}
	if len(s.ticks) > maxTicks {
		s.ticks = append([]Tick(nil), s.ticks[len(s.ticks)-maxTicks:]...)
	}
	return added, true
}

// appendGap 对不齐（翻页后仍对不齐）时整页作为新增追加，并标记可能有缺口。
func (s *series) appendGap(page []RawTick) []Tick {
	var added []Tick
	for _, r := range page {
		t := Tick{ID: s.tickNext, Time: r.Time, Price: r.Price, Lots: r.Lots, Num: r.Num, Side: r.Side}
		s.tickNext++
		s.ticks = append(s.ticks, t)
		added = append(added, t)
	}
	if len(s.ticks) > maxTicks {
		s.ticks = append([]Tick(nil), s.ticks[len(s.ticks)-maxTicks:]...)
	}
	return added
}

// ticksMatch 判断 page 与 tail 逐条相同（两者等长）。
func ticksMatch(page []RawTick, tail []Tick) bool {
	for j := range tail {
		if !tickEqual(page[j], tail[j]) {
			return false
		}
	}
	return true
}

func tickEqual(r RawTick, t Tick) bool {
	return r.Time == t.Time && r.Price == t.Price && r.Lots == t.Lots && r.Num == t.Num && r.Side == t.Side
}

// ticksSince 返回 ID 大于 since 的逐笔；since 早于缓冲最早一笔时 truncated 为 true。
func (s *series) ticksSince(since uint64, limit int) (out []Tick, truncated bool) {
	if len(s.ticks) > 0 && since+1 < s.ticks[0].ID && since > 0 {
		truncated = true
	}
	for i := len(s.ticks) - 1; i >= 0; i-- {
		if s.ticks[i].ID <= since {
			out = append([]Tick(nil), s.ticks[i+1:]...)
			break
		}
		if i == 0 {
			out = append([]Tick(nil), s.ticks...)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
		truncated = true
	}
	return out, truncated
}

// minuteVol 把通达信当日分时一个点的“量”换成 MinutePoint.Vol：个股、场内基金是手，换成股（× 100）；
// 指数的这个字段实测是成交额（万元）——分钟合计 × 1 万 = 当天日线成交额（上证 2026-12-21：61642093 × 1 万 ≈ 6164.2 亿元），
// 换成元。与历史分时（HistoryMinutePoints）同一口径；前端指数分时按成交额显示。
func minuteVol(k Key, lots int) float64 {
	if k.Kind == KindIndex {
		return float64(lots) * 1e4
	}
	return float64(lots) * 100
}
