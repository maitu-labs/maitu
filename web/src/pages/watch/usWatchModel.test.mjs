import assert from 'node:assert/strict'
import test from 'node:test'
import { keepQueuedMinutes, minutePollDue, bjEtLabel, fmtSignedPct, fmtUSPrice, mergeUSQuote, mergeQuoteIntoBars, mergeQuoteIntoDaily, usDisplayName, usQuoteStatus, usIntradayPollMs, usTrading, usSourceLabel } from './usWatchModel.ts'

test('分钟 K 悬停：北京时间为主，附美东时间；夏令时按时区库换算，不写死时差', () => {
  // 冬令时：北京 12-18 22:31 = 美东 12-18 09:31
  assert.equal(bjEtLabel(Date.UTC(2026, 11, 18, 14, 31)), '北京 12-18 22:31 · 美东 09:31')
  // 夏令时：北京 06-17 21:30 = 美东 06-17 09:30
  assert.equal(bjEtLabel(Date.UTC(2026, 5, 17, 13, 30)), '北京 06-17 21:30 · 美东 09:30')
  // 跨日：北京 12-19 04:59 = 美东 12-18 15:59，美东带上日期
  assert.equal(bjEtLabel(Date.UTC(2026, 11, 18, 20, 59)), '北京 12-19 04:59 · 美东 12-18 15:59')
})

test('价格位数：≥1 美元两位、<1 美元四位；没有价格不显示 0', () => {
  assert.equal(fmtUSPrice(189.5), '189.50')
  assert.equal(fmtUSPrice(0.4321), '0.4321')
  assert.equal(fmtUSPrice(0), '')
  assert.equal(fmtUSPrice(undefined), '')
  assert.equal(fmtSignedPct(1.234), '+1.23%')
  assert.equal(fmtSignedPct(-0.5), '−0.50%')
  assert.equal(fmtSignedPct(undefined), '')
})

test('名称：插件名称优先，清单没同步时用兜底名，都没有为空', () => {
  assert.equal(usDisplayName('AAPL', '苹果'), '苹果')
  assert.equal(usDisplayName('SPX', ''), '标普500')
  assert.equal(usDisplayName('ZZZZ', ''), '')
})

test('实时报价并进分钟 K：同一根更新收盘与高低，跨周期新开一根，休市不动', () => {
  const m = 60_000
  const bars = [{ t: 0, o: 10, h: 11, l: 9, c: 10, v: 5 }, { t: m, o: 10, h: 10.5, l: 9.8, c: 10.2, v: 3 }]
  const same = mergeQuoteIntoBars(bars, { price: 10.8, ts: m + 30_000, session: 'regular' }, m)
  assert.deepEqual(same.at(-1), { t: m, o: 10, h: 10.8, l: 9.8, c: 10.8, v: 3 })
  assert.equal(same.length, 2)
  const next = mergeQuoteIntoBars(bars, { price: 10.1, ts: 3 * m + 5, session: 'regular' }, m)
  assert.deepEqual(next.at(-1), { t: 3 * m, o: 10.1, h: 10.1, l: 10.1, c: 10.1, v: 0 })
  assert.equal(mergeQuoteIntoBars(bars, { price: 12, ts: m + 1, session: 'closed' }, m), bars)
  assert.equal(mergeQuoteIntoBars(bars, { price: 12, ts: -5, session: 'regular' }, m), bars)
})

test('把报价并成日 K 的当天这根（美东日期）：收盘后保留到正式日线写进来，正式日线不改', () => {
  const d = { dates: ['2026-12-16', '2026-12-17'], open: [1, 2], high: [2, 3], low: [1, 2], close: [1.5, 2.5], volume: [10, 20] }
  const today = mergeQuoteIntoDaily(d, { price: 2.8, date: '2026-12-18', open: 2.6, high: 2.9, low: 2.5, volume: 7, session: 'regular' })
  assert.deepEqual(today.dates, ['2026-12-16', '2026-12-17', '2026-12-18'])
  assert.deepEqual([today.open[2], today.high[2], today.low[2], today.close[2], today.volume[2]], [2.6, 2.9, 2.5, 2.8, 7])
  const same = mergeQuoteIntoDaily(d, { price: 3.5, date: '2026-12-17', session: 'regular' })
  assert.deepEqual([same.dates.length, same.close[1], same.high[1]], [2, 3.5, 3.5])
  // 收盘后、日线同步之前：当天这根照样在（2026-12-25 02:06 苹果日 K 退回 12-23，报价头却已是 12-24 收盘价）
  const closed = mergeQuoteIntoDaily(d, { price: 2.9, date: '2026-12-18', open: 2.6, high: 3, low: 2.5, volume: 9, session: 'closed' })
  assert.deepEqual([closed.dates.at(-1), closed.open[2], closed.high[2], closed.low[2], closed.close[2], closed.volume[2]], ['2026-12-18', 2.6, 3, 2.5, 2.9, 9])
  // 正式日线写进来以后以它为准；比日线旧的报价不动
  assert.equal(mergeQuoteIntoDaily(d, { price: 9, date: '2026-12-17', session: 'closed' }), d)
  assert.equal(mergeQuoteIntoDaily(d, { price: 9, date: '2026-12-16', session: 'closed' }), d)
})

test('分钟 K 轮询：盘中 30 秒；刚收盘接着取到最后一分钟补齐；平时不轮询', () => {
  assert.equal(usIntradayPollMs(true, null), 30_000)
  assert.equal(usIntradayPollMs(true, { trading: true, retryAfterSec: 3 }), 3000)
  assert.equal(usIntradayPollMs(false, { trading: false, retryAfterSec: 5 }), 5000)
  assert.equal(usIntradayPollMs(false, { trading: true }), 30_000) // 上一次是盘中取的：收盘后至少再取一次
  assert.equal(usIntradayPollMs(false, { trading: false, settling: true }), 60_000)
  assert.equal(usIntradayPollMs(false, { trading: false, settling: false }), null)
  assert.equal(usIntradayPollMs(false, null), null)
})

test('报价状态：盘中写北京与美东时间，收盘后写已收盘与美东日期', () => {
  assert.deepEqual(usQuoteStatus({ ts: Date.UTC(2026, 11, 18, 14, 31), session: 'regular' }), { tone: 'live', text: '盘中 · 北京 22:31 · 美东 09:31' })
  assert.deepEqual(usQuoteStatus({ ts: Date.UTC(2026, 11, 17, 20, 59), session: 'closed', date: '2026-12-17' }), { tone: 'idle', text: '已收盘 · 美东 12-17' })
  assert.deepEqual(usQuoteStatus(null), { tone: 'idle', text: '' })
})

test('报价来源写中文或品牌名，认不出的原样显示', () => {
  assert.equal(usSourceLabel('yahoo'), 'Yahoo')
  assert.equal(usSourceLabel('tencent'), '腾讯')
  assert.equal(usSourceLabel('EastMoney'), '东财')
  assert.equal(usSourceLabel('polygon'), 'polygon')
  assert.equal(usSourceLabel(undefined), '')
})

test('美股同一成交时刻仍可收盘和修正量价，迟到的快照不能让状态回退', () => {
  const q = { symbol: 'AAPL', ts: 1300, price: 110, session: 'regular', volume: 30 }
  const current = mergeUSQuote({}, q)
  assert.equal(mergeUSQuote(current, { ...q }), current)
  assert.equal(mergeUSQuote(current, { ...q, ts: 1200, price: 99 }), current)
  const closed = mergeUSQuote(current, { ...q, session: 'closed' })
  assert.equal(closed.AAPL.session, 'closed')
  assert.equal(mergeUSQuote(closed, q), closed)
  assert.equal(mergeUSQuote(closed, { ...closed.AAPL, volume: 40 }).AAPL.volume, 40)
  assert.equal(mergeUSQuote(current, { ...q, prevClose: 113 }).AAPL.prevClose, 113)
  assert.equal(mergeUSQuote(current, { ...q, symbol: 'QQQ', ts: 1100 }).AAPL, q)
})

test('跨交易日的收盘报价不沿用首屏的盘中标记', () => {
  const initial = { trading: true, date: '2026-12-22' }
  assert.equal(usTrading(initial, { session: 'closed', date: '2026-12-23' }), false)
  assert.equal(usTrading(initial, { session: 'closed', date: '2026-12-22' }), false)
  assert.equal(usTrading(initial, { session: 'closed', date: '2026-12-21' }), true)
  assert.equal(usTrading({ ...initial, trading: false }, { session: 'regular', date: '2026-12-23' }), true)
})

test('at most five short waits per opening, no rapid catch-up after visibility changes', () => {
  const queue = { trading: true, retryAfterSec: 3 }
  const delays = Array.from({ length: 7 }, (_, i) => usIntradayPollMs(true, queue, i + 1))
  assert.deepEqual(delays, [3000, 3000, 3000, 3000, 3000, 30_000, 30_000])
  assert.equal(usIntradayPollMs(false, { ...queue, trading: false, settling: true }, 6), 60_000)
  assert.equal(usIntradayPollMs(false, { ...queue, trading: false }, 6), null)
  assert.equal(usIntradayPollMs(true, { ...queue, retryAfterSec: 45 }, 1), 10_000)
  assert.equal(usIntradayPollMs(true, { ...queue, retryAfterSec: 0.3 }, 1), 1000)
  assert.equal(minutePollDue(Infinity, 3000, 8000), false)
  assert.equal(minutePollDue(7000, 3000, 7001), false)
  assert.equal(minutePollDue(7000, 3000, 10_000), true)
  assert.equal(minutePollDue(10_000, 30_000, 13_000), false)
})

test('only keep queued bars for the same symbol, period and session', () => {
  const prev = { code: 'TSM', period: '1m', date: '2026-12-24', bars: [{ t: Date.parse('2026-12-24T17:59Z'), c: 348.11 }] }
  const queue = { ...prev, bars: [], retryAfterSec: 3 }
  assert.equal(keepQueuedMinutes(prev, queue).bars, prev.bars)
  for (const change of [{ date: '2026-12-28' }, { date: undefined }, { period: '5m' }, { code: 'CAL' }]) {
    const next = { ...queue, ...change }
    assert.equal(keepQueuedMinutes(prev, next), next)
  }
  const today = { ts: Date.parse('2026-12-28T14:30Z'), session: 'regular', price: 350 }
  assert.equal(mergeQuoteIntoBars(prev.bars, today, 60_000), prev.bars)
  assert.equal(mergeQuoteIntoBars(prev.bars, today, 300_000), prev.bars)
})

test('收盘定稿优先于同日盘中时间戳，保留正式日 K，次日恢复盘中', () => {
  const live = { symbol: 'AAPL', date: '2026-12-28', ts: Date.parse('2026-12-28T20:59:55Z'), price: 103, session: 'regular' }
  const final = { ...live, price: 102, session: 'closed', ts: live.ts - 1000 }
  const closed = mergeUSQuote({ AAPL: live }, final)
  assert.equal(closed.AAPL, final)
  assert.equal(mergeUSQuote(closed, live), closed)
  const d = { dates: [live.date], open: [101], high: [104], low: [99], close: [102], volume: [100] }
  assert.equal(mergeQuoteIntoDaily(d, closed.AAPL), d)
  const next = { ...live, date: '2026-12-29', ts: Date.parse('2026-12-29T14:31:00Z') }
  assert.equal(mergeUSQuote(closed, next).AAPL, next)
  const pre = { ...final, date: next.date, ts: next.ts - 3600_000 }
  assert.equal(mergeUSQuote({ AAPL: pre }, next).AAPL, next)
})
