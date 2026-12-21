import assert from 'node:assert/strict'
import test from 'node:test'
import { collapseAuctionTicks, headerMetrics, lastValued, sessionPhase, statusView } from './watchModel.ts'

const q = (over = {}) => ({
  recvAt: 10_000, arrivedAt: 10_300, time: '2026-12-21 10:42:15', date: '2026-12-21', trading: true, feed: 'live', source: 'tdx', ...over,
})

test('v7 H1: status during trading hours follows the top bar phases', () => {
  assert.equal(sessionPhase('09:20'), '集合竞价')
  assert.equal(sessionPhase('09:27'), '即将开盘')
  assert.equal(sessionPhase('09:30'), '交易中')
  assert.equal(sessionPhase('11:31'), '午间休市')
  assert.equal(sessionPhase('14:58'), '收盘竞价')
  assert.equal(sessionPhase('15:01'), '已收盘')
  const pre = statusView(q({ time: '2026-12-21 09:27:03' }), 'connected', 11_000, '2026-12-21')
  assert.match(pre.text, /^即将开盘 · 09:27:03/)
  const live = statusView(q(), 'connected', 11_000, '2026-12-21')
  assert.match(live.text, /^交易中 · 10:42:15/)
})

test('v7 H1: suspect quotes say 报价待核 instead of showing a price or 已收盘', () => {
  const v = statusView(q({ feed: 'suspect', trading: true }), 'connected', 11_000, '2026-12-21')
  assert.equal(v.tone, 'warn')
  assert.match(v.text, /报价待核/)
})

test('v7 H1: zero-lot auction ticks collapse into one 竞价试撮 row per run', () => {
  const ticks = [
    { id: 1, time: '09:20', price: 11.95, lots: 0 },
    { id: 2, time: '09:21', price: 11.96, lots: 0 },
    { id: 3, time: '09:24', price: 11.97, lots: 0 },
    { id: 4, time: '09:25', price: 11.97, lots: 120 },
    { id: 5, time: '09:30', price: 11.98, lots: 3 },
  ]
  const rows = collapseAuctionTicks(ticks)
  assert.deepEqual(rows.map((r) => [r.id, r.trial ?? 0]), [[3, 3], [4, 0], [5, 0]])
  assert.equal(collapseAuctionTicks([]).length, 0)
  assert.deepEqual(collapseAuctionTicks([{ id: 1, lots: 0 }]).map((r) => r.trial), [1])
})

test('v7 H1: header PE looks back the whole series and notes its date', () => {
  const dates = Array.from({ length: 40 }, (_, i) => `2026-11-${String(i + 1).padStart(2, '0')}`)
  const pe = dates.map((_, i) => (i < 5 ? 117.3 + i : null))
  const got = lastValued(dates, pe)
  assert.equal(got.value, 121.3)
  assert.equal(got.date, dates[4])
  assert.deepEqual(lastValued(dates, undefined), { value: null, date: '' })
  const quote = { price: 12, preClose: 11.9, open: 11.9, high: 12.1, low: 11.8, volume: 1e6, amount: 1.2e7, time: '2026-12-21 10:00:00', date: '2026-12-21' }
  const { metrics } = headerMetrics(quote, 'stock', { peTtm: got.value, peDate: got.date, lastDate: dates[39] })
  const m = metrics.find((x) => x.label === '市盈率 TTM')
  assert.equal(m.value, '121.3')
  assert.match(m.hint, /截至 2026-11-05/)
})
