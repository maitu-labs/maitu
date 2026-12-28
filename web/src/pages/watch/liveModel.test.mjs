import assert from 'node:assert/strict'
import test from 'node:test'
import {
  aggregateDaily, applyBarEvent, closeOnlyFlags, engineCode, hasDepth, hasRealtime, mergeBars, mergeMinute, mergeTicks, minuteSlotTime,
  sessionSlots, symmetricSpan, tickSideTotals, weekKey, withLiveDaily,
} from './liveModel.ts'

const bar = (t, c, over = {}) => ({ t, label: String(t), o: c, h: c, l: c, c, v: 100, ...over })

test('engine codes: indices carry the market prefix, other kinds pass through', () => {
  assert.equal(engineCode('index', '000300'), 'sh000300')
  assert.equal(engineCode('index', '000001'), 'sh000001')
  assert.equal(engineCode('index', '399006'), 'sz399006')
  assert.equal(engineCode('index', '899050'), 'bj899050')
  assert.equal(engineCode('index', 'sz399001'), 'sz399001')
  assert.equal(engineCode('index', 'global:SPX'), '')
  assert.equal(engineCode('stock', '000001'), '000001')
  assert.equal(hasRealtime('index', 'global:SPX'), false)
  assert.equal(hasRealtime('ofund', '000001'), false)
  assert.equal(hasRealtime('fund', '510300'), true)
  assert.equal(hasDepth('index'), false)
  assert.equal(hasDepth('fund'), true)
})

test('minute slots: 9:31 … 11:30 then 13:01 … 15:00 (Beijing time)', () => {
  const slots = sessionSlots('2026-12-10')
  assert.equal(slots.length, 240)
  const bj = (t) => new Date((t + 8 * 3600) * 1000).toISOString().slice(11, 16)
  assert.equal(bj(slots[0]), '09:31')
  assert.equal(bj(slots[119]), '11:30')
  assert.equal(bj(slots[120]), '13:01')
  assert.equal(bj(slots[239]), '15:00')
  assert.equal(minuteSlotTime('2026-12-10', 0), slots[0])
})

test('minute merge: full replaces, partial upserts by index, a new trading day restarts', () => {
  const p = (i, price) => ({ i, t: i, label: '', price, avg: price, vol: 100 })
  let s = mergeMinute(null, { kind: 'stock', code: '600519', date: '2026-12-10', preClose: 10, full: true, synthetic: false, points: [p(1, 10.2), p(0, 10.1)] })
  assert.deepEqual(s.points.map((x) => x.i), [0, 1])
  s = mergeMinute(s, { kind: 'stock', code: '600519', date: '2026-12-10', preClose: 10, full: false, synthetic: true, points: [p(1, 10.3), p(2, 10.4)] })
  assert.deepEqual(s.points.map((x) => x.price), [10.1, 10.3, 10.4])
  assert.equal(s.synthetic, true)
  s = mergeMinute(s, { kind: 'stock', code: '600519', date: '2026-12-11', preClose: 10.4, full: false, points: [p(0, 10.5)] })
  assert.equal(s.date, '2026-12-11')
  assert.deepEqual(s.points.map((x) => x.price), [10.5])
  // 越界的分钟序号与 null points 不会弄坏状态
  s = mergeMinute(s, { kind: 'stock', code: '600519', date: '2026-12-11', preClose: 0, full: false, points: [p(240, 1), p(-1, 1)] })
  assert.equal(s.points.length, 1)
  assert.equal(s.preClose, 10.4)
  s = mergeMinute(s, { kind: 'stock', code: '600519', date: '2026-12-11', preClose: 10.4, full: false, points: null })
  assert.equal(s.points.length, 1)
})

test('symmetric span around the previous close, at least ±1%', () => {
  assert.equal(symmetricSpan([], 10), 0.01)
  assert.ok(Math.abs(symmetricSpan([{ price: 10.5, avg: 10.2 }, { price: 9.8 }], 10) - 0.0525) < 1e-9)
  assert.equal(symmetricSpan([{ price: 10 }], 0), 0.01)
})

test('ticks merge by id, ascending, capped to the most recent', () => {
  const t = (id, side = 'buy', lots = 1) => ({ id, time: '10:00', price: 1, lots, num: 1, side })
  let list = mergeTicks([], [t(3), t(1), t(2)])
  assert.deepEqual(list.map((x) => x.id), [1, 2, 3])
  list = mergeTicks(list, [t(3, 'sell'), t(4)])
  assert.deepEqual(list.map((x) => x.id), [1, 2, 3, 4])
  assert.equal(list[2].side, 'sell')
  assert.equal(mergeTicks(list, []), list)
  assert.equal(mergeTicks(list, null), list)
  assert.deepEqual(mergeTicks(list, [t(5)], 3).map((x) => x.id), [3, 4, 5])
  assert.deepEqual(tickSideTotals([t(1, 'buy', 5), t(2, 'sell', 3), t(3, 'neutral', 9), t(4, 'buy', 2)]), { buy: 7, sell: 3, n: 4 })
})

test('bar events: update the current bar in place, roll to a new one with the closed bar first', () => {
  const bars = [bar(60, 10), bar(120, 11)]
  // 同一根更新
  let r = applyBarEvent(bars, { bar: bar(120, 11.5, { h: 11.6 }) })
  assert.equal(r.op, 'update')
  assert.equal(r.bars.length, 2)
  assert.equal(r.bars[1].c, 11.5)
  assert.equal(bars[1].c, 11, 'input is not mutated')
  // 内容没变
  assert.equal(applyBarEvent(r.bars, { bar: bar(120, 11.5, { h: 11.6 }) }).op, 'none')
  // 换根：先写上一根的最终值，再追加新的一根
  r = applyBarEvent(r.bars, { closed: bar(120, 11.7, { h: 11.8 }), bar: bar(180, 11.7) })
  assert.equal(r.op, 'append')
  assert.deepEqual(r.bars.map((b) => [b.t, b.c]), [[60, 10], [120, 11.7], [180, 11.7]])
  // 更早且已有的一根被校准：需要整体重设
  r = applyBarEvent(r.bars, { bar: bar(60, 9.9) })
  assert.equal(r.op, 'reset')
  assert.equal(r.bars[0].c, 9.9)
  // 更早且没有：忽略
  assert.equal(applyBarEvent(r.bars, { bar: bar(30, 1) }).op, 'none')
  // 空列表直接追加；无效时间忽略
  assert.equal(applyBarEvent([], { bar: bar(60, 1) }).op, 'append')
  assert.equal(applyBarEvent([], { bar: bar(0, 1) }).op, 'none')
})

test('history and live bars merge by time, live wins', () => {
  const merged = mergeBars([bar(60, 1), bar(120, 2)], [bar(120, 2.5), bar(180, 3)])
  assert.deepEqual(merged.map((b) => [b.t, b.c]), [[60, 1], [120, 2.5], [180, 3]])
})

test('daily bars aggregate into weeks and months', () => {
  assert.equal(weekKey('2026-12-10'), '2026-12-07') // 周四 → 周一
  assert.equal(weekKey('2026-12-07'), '2026-12-07')
  assert.equal(weekKey('2026-12-13'), '2026-12-07') // 周日仍属本周
  const rows = [
    { date: '2026-11-30', o: 10, h: 11, l: 9, c: 10.5, v: 100 },
    { date: '2026-12-01', o: 10.5, h: 12, l: 10, c: 11, v: 200 },
    { date: '2026-12-07', o: 11, h: 11.5, l: 8, c: 9, v: 50 },
    { date: '2026-12-08', o: null, h: null, l: null, c: 9.5, v: null },
  ]
  const weeks = aggregateDaily(rows, 'week')
  assert.deepEqual(weeks, [
    { date: '2026-12-01', o: 10, h: 12, l: 9, c: 11, v: 300 },
    { date: '2026-12-08', o: 11, h: 11.5, l: 8, c: 9.5, v: 50 },
  ])
  const months = aggregateDaily(rows, 'month')
  assert.equal(months.length, 2)
  assert.deepEqual(months[0], { date: '2026-11-30', o: 10, h: 11, l: 9, c: 10.5, v: 100 })
  assert.deepEqual(months[1], { date: '2026-12-08', o: 10.5, h: 12, l: 8, c: 9.5, v: 250 })
})

test('v7 K1: weekly and monthly bars sum the daily amount; days without amount do not count as 0', () => {
  const rows = [
    { date: '2026-11-30', o: 10, h: 11, l: 9, c: 10.5, v: 100, a: 1000 },
    { date: '2026-12-01', o: 10.5, h: 12, l: 10, c: 11, v: 200, a: 2500 },
    { date: '2026-12-07', o: 11, h: 11.5, l: 8, c: 9, v: 50, a: null },
    { date: '2026-12-08', o: 11, h: 11.5, l: 8, c: 9, v: 50, a: 600 },
  ]
  const weeks = aggregateDaily(rows, 'week')
  assert.equal(weeks[0].a, 3500)
  assert.equal(weeks[1].a, 600)
  assert.equal(aggregateDaily(rows.slice(2, 3), 'week')[0].a, undefined)
  assert.equal(aggregateDaily(rows, 'month')[1].a, 3100)
})

test('v7 K1: the live daily bar carries the snapshot amount unadjusted, and none when it is 0', () => {
  const rows = [{ date: '2026-12-09', o: 10, h: 11, l: 9, c: 10, v: 1 }]
  const live = { date: '2026-12-10', o: 10.2, h: 10.4, l: 10.1, c: 10.4, v: 5, a: 52000 }
  assert.equal(withLiveDaily(rows, live, 2)[1].a, 52000)
  assert.equal(withLiveDaily(rows, { ...live, a: 0 })[1].a, undefined)
})

test('v7 K1: prevCloseColumn folds the adjustment factor into the previous close', async () => {
  const { prevCloseColumn } = await import('./liveModel.ts')
  // 不复权：除权日前收是除权后的昨收（91 ÷ 1.01），不是 100
  const pc = prevCloseColumn([100, 91, 92], [200, 202, 204.22])
  assert.equal(pc[0], null)
  assert.ok(Math.abs(pc[1] - 91 / 1.01) < 1e-9)
  assert.ok(Math.abs(pc[2] - 92 / (204.22 / 202)) < 1e-9)
  // 复权口径：等于上一根收盘
  const adj = [200, 202, 204.22]
  prevCloseColumn(adj, adj).slice(1).forEach((x, i) => assert.ok(Math.abs(x - adj[i]) < 1e-9))
  // 复权价缺失或不为正：算不出
  assert.deepEqual(prevCloseColumn([10, 11, 12], [1, null, 0]), [null, null, null])
})

test('v7 K1: weekly bars take the first day prevClose; the live bar takes the snapshot preClose times the ratio', () => {
  const rows = [
    { date: '2026-12-07', o: 10, h: 11, l: 9, c: 10.5, v: 1, pc: 9.8 },
    { date: '2026-12-08', o: 10.5, h: 12, l: 10, c: 11, v: 1, pc: 10.5 },
    { date: '2026-12-14', o: 11, h: 11.5, l: 8, c: 9, v: 1, pc: null },
  ]
  const weeks = aggregateDaily(rows, 'week')
  assert.equal(weeks[0].pc, 9.8)
  assert.equal(weeks[1].pc, null)
  const live = { date: '2026-12-15', o: 9, h: 9.5, l: 8.8, c: 9.2, v: 1, pc: 9 }
  assert.equal(withLiveDaily(rows, live)[3].pc, 9)
  assert.equal(withLiveDaily(rows, live, 2)[3].pc, 18)
  assert.equal(withLiveDaily(rows, { ...live, pc: 0 })[3].pc, null)
  assert.equal('pc' in withLiveDaily(rows, { ...live, pc: undefined })[3], false)
})

test('live daily bar appends a new day or replaces today, with sane OHLC', () => {
  const rows = [{ date: '2026-12-09', o: 10, h: 11, l: 9, c: 10, v: 1 }]
  const live = { date: '2026-12-10', o: 10.2, h: 10.1, l: 10.3, c: 10.4, v: 5 }
  const added = withLiveDaily(rows, live)
  assert.equal(added.length, 2)
  assert.deepEqual(added[1], { date: '2026-12-10', o: 10.2, h: 10.4, l: 10.2, c: 10.4, v: 5 })
  const replaced = withLiveDaily(added, { ...live, c: 10.6, h: 10.6 })
  assert.equal(replaced.length, 2)
  assert.equal(replaced[1].c, 10.6)
  assert.equal(withLiveDaily(rows, { ...live, date: '2026-12-01' }), rows, 'older live bar is ignored')
  assert.equal(withLiveDaily(rows, null), rows)
  assert.equal(withLiveDaily(rows, { ...live, c: 0 }), rows)
  assert.equal(withLiveDaily(rows, live, 2)[1].c, 20.8, 'adjustment ratio applies')
})

test('clock to minute index matches the engine (9:31 → 0, 11:30 → 119, 13:01 → 120, 15:00 → 239)', async () => {
  const { minuteIndexOfClock } = await import('./liveModel.ts')
  assert.equal(minuteIndexOfClock('09:25'), 0)
  assert.equal(minuteIndexOfClock('09:31'), 0)
  assert.equal(minuteIndexOfClock('09:32'), 1)
  assert.equal(minuteIndexOfClock('11:30'), 119)
  assert.equal(minuteIndexOfClock('12:00'), -1)
  assert.equal(minuteIndexOfClock('13:01'), 120)
  assert.equal(minuteIndexOfClock('15:00'), 239)
  assert.equal(minuteIndexOfClock('15:01'), -1)
  assert.equal(minuteIndexOfClock('x'), -1)
})

test('five-day view groups 1-minute bars by day, chains previous closes and keeps the last N days', async () => {
  const { daysFromMinuteBars } = await import('./liveModel.ts')
  const bars = [
    { label: '2026-12-07 15:00', c: 9, v: 1 },
    { label: '2026-12-08 09:31', c: 10, v: 100 },
    { label: '2026-12-08 09:32', c: 12, v: 300 },
    { label: '2026-12-08 15:00', c: 11, v: 100 },
    { label: '2026-12-09 09:31', c: 11.5, v: 100 },
    { label: 'bad', c: 1, v: 1 },
  ]
  const days = daysFromMinuteBars(bars, () => 8.5, 2)
  assert.deepEqual(days.map((d) => [d.date, d.preClose]), [['2026-12-08', 9], ['2026-12-09', 11]])
  assert.deepEqual(days[0].points.map((p) => [p.i, p.price]), [[0, 10], [1, 12], [239, 11]])
  assert.equal(days[0].points[1].avg, (10 * 100 + 12 * 300) / 400)
  const first = daysFromMinuteBars(bars.slice(1, 3), () => 9.5)
  assert.equal(first[0].preClose, 9.5)
  assert.equal(daysFromMinuteBars(bars.slice(1, 3), () => 0)[0].preClose, 10)
})

test('close-only days are flagged so the legend does not pass the close off as open/high/low', () => {
  const rows = [
    { date: '2026-09-17', o: null, h: null, l: null, c: 85, v: null },
    { date: '2026-09-18', o: 85, h: 85.5, l: 84, c: 84.3, v: 9e6 },
  ]
  assert.deepEqual(closeOnlyFlags(rows), [true, false])
  assert.equal(closeOnlyFlags(rows.slice(1)), undefined)
  // 周 K：整周都没有开高低才算只有收盘价
  const weeks = aggregateDaily([
    { date: '2026-09-08', o: null, h: null, l: null, c: 87, v: null },
    { date: '2026-09-14', o: null, h: null, l: null, c: 86, v: null }, ...rows,
  ], 'week')
  assert.deepEqual(closeOnlyFlags(weeks), [true, false])
})

test('v7-W7 time-share labels: no 09:31 before the open, live minute shows the snapshot time', async () => {
  const { liveSlotLabel, minuteSlotTime, beijingSeconds } = await import('./liveModel.ts')
  const day = '2026-12-21'
  const first = minuteSlotTime(day, 0) // 09:31 结束
  assert.equal(beijingSeconds(`${day} 09:31:00`), first)
  // 竞价撮合后、开盘前：第一个点写 09:25 撮合。
  assert.equal(liveSlotLabel(first, day, `${day} 09:26:03`), '09:25 撮合')
  assert.equal(liveSlotLabel(first, day, `${day} 09:25:00`), '09:25 撮合')
  // 09:25 之前的竞价试撮：写快照时刻，不写还没到的 09:25。
  assert.equal(liveSlotLabel(first, day, `${day} 09:18:03`), '09:18:03')
  assert.equal(liveSlotLabel(first, day, `${day} 09:24:59`), '09:24:59')
  // 开盘后第一分钟正在走：写快照时刻。
  assert.equal(liveSlotLabel(first, day, `${day} 09:30:12`), '09:30:12')
  // 这一分钟已经走完：用默认的结束时刻。
  assert.equal(liveSlotLabel(first, day, `${day} 09:31:00`), null)
  const tenOFour = minuteSlotTime(day, 33) // 10:04 结束
  assert.equal(new Date((tenOFour + 8 * 3600) * 1000).toISOString().slice(11, 16), '10:04')
  assert.equal(liveSlotLabel(tenOFour, day, `${day} 10:03:27`), '10:03:27')
  assert.equal(liveSlotLabel(tenOFour, day, `${day} 10:05:00`), null)
  // 午后第一分钟。
  const pm = minuteSlotTime(day, 120) // 13:01 结束
  assert.equal(liveSlotLabel(pm, day, `${day} 13:00:30`), '13:00:30')
  // 别的日期（五日里的前几天）、没有快照、格式不对：不改。
  assert.equal(liveSlotLabel(first, '2026-12-18', `${day} 09:26:03`), null)
  assert.equal(liveSlotLabel(first, day, undefined), null)
  assert.equal(liveSlotLabel(first, day, 'bad'), null)
})

// 指数五日：今天换成实时分时时，量沿用 1 分钟 K 的成交量（实时点的量是成交额，单位不同）；个股整天替换。
test('withLiveToday keeps one volume unit across five days for indices', async () => {
  const { withLiveToday } = await import('./liveModel.ts')
  const pt = (i, price, vol, avg = price) => ({ i, t: i, label: '', price, avg, vol })
  const days = [
    { date: '2026-12-18', preClose: 3500, points: [pt(0, 3510, 4e7), pt(1, 3512, 3e7)] },
    { date: '2026-12-21', preClose: 3512, points: [pt(0, 3520, 5e7), pt(1, 3521, 2e7)] },
  ]
  const live = { date: '2026-12-21', preClose: 3512, points: [pt(0, 3520.5, 6.1e9, 3519), pt(1, 3522, 2.4e9, 3520), pt(2, 3523, 1.9e9, 3521)] }
  const idx = withLiveToday(days, live, true)
  const today = idx[1].points
  assert.deepEqual(today.map((p) => p.price), [3520.5, 3522, 3523], 'live prices are used')
  assert.deepEqual(today.map((p) => p.vol), [5e7, 2e7, 0], 'volumes come from the 1-minute K (0 for minutes it has not reached)')
  assert.ok(idx.flatMap((d) => d.points).every((p) => p.vol < 1e9), 'no yuan-sized amounts in an index five-day chart')
  assert.equal(days[1].points[0].price, 3520, 'input is not mutated')
  // 个股：整天换成实时点（量本来就是股）
  const stock = withLiveToday(days, live, false)
  assert.equal(stock[1].points, live.points)
  // 1 分钟 K 里还没有今天：追加，指数的量全记 0
  const appended = withLiveToday([days[0]], live, true)
  assert.equal(appended.length, 2)
  assert.deepEqual(appended[1].points.map((p) => p.vol), [0, 0, 0])
  assert.equal(withLiveToday(days, null, true), days)
})

test('late snapshot cannot undo newer minutes, new day and new stream reset the sequence', () => {
  const frame = (date, seq, price, generation = 'a') => ({ date, seq, generation, full: true, preClose: 10, points: [{ i: 0, price }] })
  const s = mergeMinute(null, frame('2026-12-10', 12, 11))
  assert.equal(mergeMinute(s, frame(s.date, 11, 10)).points[0].price, 11)
  const next = mergeMinute(s, { ...frame('2026-12-11', 1, 12), preClose: 0 })
  assert.equal(next.preClose, 0)
  assert.equal(mergeMinute(next, frame(s.date, 20, 11)), next)
  assert.equal(mergeMinute(s, frame(s.date, 1, 12, 'b')).points[0].price, 12)
})

test('adjusted live bars and 52-week prices share one ex-rights reference', async () => {
  const { dailyBasis } = await import('./liveModel.ts')
  const data = { kind: 'stock', close: [9, 10], adjusted: [18, 20], dates: ['2026-12-09', '2026-12-10'], nextSession: '2026-12-11' }
  const live = { date: '2026-12-11', pc: 5, source: 'tencent', exchangeTime: true, time: '2026-12-11 09:31:00' }
  const q = dailyBasis(data, 'qfq', live)
  assert.deepEqual(q.prices, [4.5, 5])
  const h = dailyBasis(data, 'hfq', live)
  assert.equal(h.ratio * 5, 20)
  assert.equal(dailyBasis(data, 'qfq', { ...live, date: '2026-12-14' }).defer, true)
  assert.equal(dailyBasis(data, 'hfq', { ...live, pc: 0 }).defer, true)
  assert.equal(dailyBasis(data, 'qfq', { ...live, suspect: true }).defer, true)
  assert.equal(dailyBasis({ ...data, adjusted: [18, 0] }, 'qfq', live).defer, true)
  assert.equal(dailyBasis(data, 'none', live).ratio, 1)
})

test('five-day rollover keeps the live afternoon, calibration fills missing morning points', async () => {
  const { withLiveToday } = await import('./liveModel.ts')
  const p = i => ({ i, price: i, vol: 100 })
  const first = { date: '2026-12-10', points: [p(0), p(1)], preClose: 12 }
  const session = withLiveToday([first], { ...first, points: [p(239)] }, false)
  const result = withLiveToday(session, { ...first, date: '2026-12-11', points: [p(0)] }, false)
  assert.deepEqual(result[0].points.map(p => p.i), [0, 1, 239])
})

test('minute startup holds at most one update per bar, clears the buffer on failure', async () => {
  const { minuteBuffer } = await import('./liveModel.ts')
  const q = minuteBuffer(2)
  for (let i = 1; i <= 500; i++) q.push({ bar: bar(i, i) })
  q.push({ bar: bar(500, 501) })
  assert.deepEqual(q.finish([]).map(b => b.c), [499, 501])
  q.push({ bar: bar(501, 502) })
  q.fail()
  q.push({ bar: bar(502, 503) })
  assert.deepEqual(q.finish([]), [])
})

test('a slow first tick request coalesces pushes, discards temporary IDs and handles rollover and truncation', async () => {
  const { tickSession } = await import('./tickSession.ts')
  const pending = []
  let feed
  const s = tickSession(since => new Promise(resolve => pending.push({ since, resolve })), x => { feed = x })
  const push = (id, date = '2026-12-10') => ({ last: id, date, generation: date, ticks: [{ id }] })
  const first = s.load()
  for (let i = 1; i < 20; i++) s.push(push(i))
  assert.equal(pending.length, 1)
  pending.shift().resolve({ available: true, focus: false, ticks: [{ id: 500 }] })
  await first
  assert.equal(pending.length, 1)
  assert.equal(pending[0].since, 0)
  pending.shift().resolve({ available: true, focus: true, ...push(19) })
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(feed.ticks.map(x => x.id), [19])
  for (let i = 20; i <= 500; i++) s.push(push(i))
  s.push(push(1, '2026-12-11'))
  assert.deepEqual(feed.ticks.map(x => x.id), [1])
  assert.equal(pending[0].since, 0)
  pending.shift().resolve({ available: true, focus: true, ...push(1, '2026-12-11') })
  await new Promise(resolve => setImmediate(resolve))
  const refresh = s.load()
  assert.equal(pending[0].since, 1)
  pending.shift().resolve({ available: true, focus: true, truncated: true, ...push(500, '2026-12-11') })
  await refresh
  assert.equal(feed.gap, true)
  assert.deepEqual(feed.ticks.map(x => x.id), [500])
})

test('recovery pages back to overlap, preserves a newer live bar, reports missing history', async () => {
  const { recoverTail, mergeTail } = await import('../../kline/recoverTail.ts')
  const page = async offset => ({ bars: [9, 10].map(t => bar(t - offset, 8)), next: offset + 2, more: true })
  const recovered = await recoverTail(3, page)
  assert.deepEqual(recovered.bars.map(x => x.t), [3,4,5,6,7,8,9,10])
  assert.equal(recovered.gap, false)
  const old = [bar(3, 1)]
  assert.deepEqual(mergeTail([...old, bar(10, 12)], old, recovered.bars).map(x => x.c), [8,8,8,8,8,8,8,12])
  assert.equal((await recoverTail(3, page, 2)).gap, true)
  assert.equal((await recoverTail(3, async () => ({ ...await page(0), more: false }))).gap, true)
})

test('search ignores stale answers and IME keystrokes', async () => {
  const { acceptsSearchKey } = await import('./liveModel.ts')
  const enter = { key: 'Enter' }
  assert.equal(acceptsSearchKey(enter, 'B', 'A'), false)
  assert.equal(acceptsSearchKey({ ...enter, isComposing: true }, 'A', 'A'), false)
  assert.equal(acceptsSearchKey({ key: 'ArrowDown', keyCode: 229 }, 'A', 'A'), false)
  assert.equal(acceptsSearchKey(enter, 'A', 'A'), true)
})

test('one-shot REST can fill the morning but cannot overwrite intervening push prices', async () => {
  const { minuteSnapshot } = await import('./liveModel.ts')
  const frame = { date: '2026-12-10', full: true, preClose: 10, points: [{ i: 0, price: 9 }, { i: 1, price: 10 }] }
  const during = mergeMinute(null, { ...frame, seq: 20, generation: 'b', full: false, points: [{ i: 1, price: 11 }] })
  const result = minuteSnapshot(during, frame, during)
  assert.deepEqual(result.points.map(p => p.price), [9, 11])
  assert.equal(result.seq, 20)
})

test('an older REST frame cannot drop the live minute before the most recent push', async () => {
  const { minuteSnapshot } = await import('./liveModel.ts')
  const frame = { date: '2026-12-10', generation: 'a', seq: 3, full: true, preClose: 10, points: [{ i: 0, price: 9 }] }
  const prior = mergeMinute(null, { ...frame, seq: 4, points: [{ i: 1, price: 10 }] })
  const push = { ...frame, seq: 5, full: false, points: [{ i: 2, price: 11 }] }
  const result = minuteSnapshot(mergeMinute(prior, push), frame, mergeMinute(null, push))
  assert.deepEqual(result.points.map(p => p.price), [9, 10, 11])
})

test('legacy REST and SSE share an empty session and still reset when last rolls back', async () => {
  const { tickSession } = await import('./tickSession.ts')
  const requests = []
  let feed
  const tick = id => ({ last: id, ticks: [{ id }] })
  const session = tickSession(async since => {
    requests.push(since)
    return { available: true, focus: true, ...tick(requests.length === 1 ? 500 : 1) }
  }, next => { feed = next })
  await session.load()
  for (let i = 501; i <= 503; i++) session.push(tick(i))
  assert.deepEqual(feed.ticks.map(t => t.id), [500, 501, 502, 503])
  assert.deepEqual(requests, [0])
  session.push(tick(1))
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(feed.ticks.map(t => t.id), [1])
  assert.deepEqual(requests, [0, 0])
})

test('a normal limited initial tick window is not an incremental gap', async () => {
  const { tickSession } = await import('./tickSession.ts')
  let feed
  const session = tickSession(async since => ({
    focus: true, available: true, date: '2026-12-25', generation: 'a',
    last: since + 500, truncated: true, ticks: [{ id: since + 500 }],
  }), next => { feed = next })
  await session.load()
  assert.equal(feed.gap, false)
  await session.load()
  assert.equal(feed.gap, true)
})

test('closing-day history retains older pages when only nextSession changes overnight', async () => {
  const { refreshDaily } = await import('../../kline/dailyReload.ts')
  const { dailyBasis } = await import('./liveModel.ts')
  const current = { kind: 'stock', dates: ['2025-12-22', '2026-12-24'], adjusted: [9, 10], close: [9, 10] }
  const sessionWindow = { asOf: '2026-12-25', tradingDay: true, lastComplete: '2026-12-24' }
  const next = { ...current, dates: ['2026-12-24'], nextSession: '2026-12-25', sessionWindow }
  const updated = refreshDaily(current, next, '2026-12-24')
  assert.equal(updated.nextSession, '2026-12-25')
  assert.deepEqual(updated.sessionWindow, sessionWindow)
  assert.equal(updated.dates, current.dates)
  assert.equal(updated.close, current.close)
  const quote = { date: '2026-12-25', time: '2026-12-25 09:32:00', source: 'tencent', exchangeTime: true, pc: 5 }
  assert.deepEqual(dailyBasis(updated, 'qfq', quote).prices, [4.5, 5])
  assert.equal(refreshDaily(updated, { ...next, dates: ['2026-12-23'] }, '2026-12-24'), updated)
})

test('unreliable pre-open receipt dates do not re-anchor historical prices or invent a daily return', async () => {
  const { dailyBasis } = await import('./liveModel.ts')
  const data = { kind: 'stock', close: [9.5, 10], adjusted: [19, 20], dates: ['2026-12-23', '2026-12-24'], nextSession: '2026-12-25' }
  const snapshot = { date: '2026-12-25', time: '2026-12-25 08:56:30', source: 'tdx', pc: 9.5, volume: 900, price: 10 }
  for (const mode of ['none', 'qfq', 'hfq']) {
    const result = dailyBasis(data, mode, snapshot)
    assert.equal(result.defer, true)
    assert.equal(result.prices.at(-1), mode === 'hfq' ? 20 : 10)
  }
  assert.equal(dailyBasis(data, 'qfq', { ...snapshot, source: '' }).defer, true)
})

test('deferred stitching labels the last historical bar as close, never current price', async () => {
  const { dailyCaption } = await import('./liveModel.ts')
  const { hoverRows, hoverBarAt } = await import('../../kline/hoverBar.ts')
  const data = { dates: ['2026-12-24'], close: [10], open: [9], high: [11], low: [8] }
  const caption = dailyCaption('日 K', true, true)
  assert.match(caption.title, /暂不拼接/)
  const rows = hoverRows(hoverBarAt(data, 0), 2, { live: !!caption.liveNote })
  assert.match(JSON.stringify(rows), /收盘/)
  assert.doesNotMatch(JSON.stringify(rows), /现价/)
  assert.ok(dailyCaption('日 K', false, true).liveNote)
})

test('legacy temporary tick IDs are discarded before the first focused push', async () => {
  const { tickSession } = await import('./tickSession.ts')
  let feed, n = 0
  const session = tickSession(async () => ++n === 1
    ? { available: true, focus: false, ticks: [{ id: 200 }] }
    : { available: true, focus: true, last: 1, ticks: [{ id: 1 }] }, next => { feed = next })
  await session.load()
  session.push({ last: 1, ticks: [{ id: 1 }] })
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(feed.ticks.map(t => t.id), [1])
})

test('legacy late response cannot repopulate a window after its cursor rolled back', async () => {
  const { tickSession } = await import('./tickSession.ts')
  let feed
  const pending = []
  const session = tickSession(since => new Promise(resolve => pending.push({ since, resolve })), next => { feed = next })
  const tick = id => ({ focus: true, available: true, last: id, ticks: [{ id }] })
  const first = session.load()
  pending.shift().resolve(tick(401))
  await first
  const late = session.load()
  session.push(tick(1))
  pending.shift().resolve(tick(402))
  await late
  assert.deepEqual(feed.ticks.map(t => t.id), [1])
  assert.equal(pending[0].since, 0)
  pending.shift().resolve(tick(1))
})

test('reconnect accepts a downgraded REST window, ignores old requests and resumes incremental ticks', async () => {
  const { tickSession } = await import('./tickSession.ts')
  const pending = []
  let feed
  const s = tickSession((since, signal) => new Promise(resolve => pending.push({ since, signal, resolve })), value => { feed = value })
  const tick = id => ({ focus: true, available: true, last: id, ticks: [{ id }] })
  const full = { date: '2026-12-25', generation: 'a' }
  const init = s.load()
  pending.shift().resolve({ ...tick(500), ...full })
  await init
  const late = s.load()
  const old = pending.shift()
  const connected = s.reconnect()
  assert.equal(old.signal.aborted, true)
  assert.equal(pending[0].since, 500)
  pending.shift().resolve(tick(510))
  await connected
  assert.equal(pending[0].since, 0)
  pending.shift().resolve(tick(510))
  await new Promise(resolve => setImmediate(resolve))
  s.push(tick(511))
  old.resolve({ ...tick(700), ...full })
  await late
  assert.deepEqual(feed.ticks.map(t => t.id), [510, 511])
  assert.equal(pending.length, 0)
  const again = s.reconnect()
  assert.equal(pending[0].since, 511)
  pending.shift().resolve(tick(512))
  await again
  assert.deepEqual(feed.ticks.map(t => t.id), [510, 511, 512])
})

test('a changed first SSE frame rolls over once and preserves pushes during the zero-based fetch', async () => {
  const { tickSession } = await import('./tickSession.ts')
  for (const downgrade of [true, false]) {
    const pending = []
    let feed
    const s = tickSession(since => new Promise(resolve => pending.push({ since, resolve })), value => { feed = value })
    const tick = (id, stamped) => ({ focus: true, available: true, last: id, ticks: [{ id }], ...(stamped ? { date: '2026-12-25', generation: 'a' } : {}) })
    const init = s.load()
    pending.shift().resolve(tick(500, downgrade))
    await init
    const connected = s.reconnect()
    const incremental = pending.shift()
    s.push(tick(501, !downgrade))
    s.push(tick(502, !downgrade))
    incremental.resolve(tick(700, downgrade))
    await connected
    assert.equal(pending.length, 1)
    assert.equal(pending[0].since, 0)
    pending.shift().resolve(tick(501, !downgrade))
    await new Promise(resolve => setImmediate(resolve))
    assert.deepEqual(feed.ticks.map(t => t.id), [501, 502])
    assert.ok(pending.every(p => p.since > 0))
    s.stop()
  }
})

test('Tencent receipt time alone cannot re-anchor a previous close', async () => {
  const { dailySnapshot, dailyBasis } = await import('./liveModel.ts')
  const { mergeQuote } = await import('../../hooks/quoteStoreCore.ts')
  const data = { kind: 'stock', dates: ['2026-12-24'], close: [10], adjusted: [10], nextSession: '2026-12-25' }
  const q = { kind: 'stock', code: '600519', date: data.nextSession, time: '2026-12-25 09:31:00', source: 'tencent', price: 10, preClose: 9.5, volume: 500 }
  const check = snap => dailyBasis(data, 'qfq', dailySnapshot(snap))
  for (const fields of [{}, { exchangeTime: false }, { exchangeTime: true, time: '2026-12-25 09:99:00' }]) {
    const result = check(mergeQuote(undefined, { ...q, ...fields }, 100))
    assert.equal(result.defer, true)
    assert.deepEqual(result.prices, [10])
  }
  const valid = mergeQuote(undefined, { ...q, full: true, exchangeTime: true }, 101, true)
  assert.deepEqual(check(valid).prices, [9.5])
  const clear = mergeQuote(valid, { kind: q.kind, code: q.code, exchangeTime: false }, 102, true)
  assert.equal(check(clear).defer, true)
})
