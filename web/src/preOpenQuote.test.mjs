import assert from 'node:assert/strict'
import test from 'node:test'
import { isPreOpenQuote } from './preOpenQuote.ts'
import { statCells, statLabels } from './pages/watch/watchModel.ts'
import { blankBefore } from './quoteChange.ts'
import { holdingsWaiting, pastQuoteDay, rowChange } from './pages/today/todayModel.ts'

// 主实例 2026-12-23 09:11：指数、自选、报价头涨跌全是 0.00%，成交量 0 手，持仓今日盈亏 0 元。
test('quotes stamped before the call auction carry no market data yet', () => {
  assert.equal(isPreOpenQuote('2026-12-23 09:11:26'), true)
  assert.equal(isPreOpenQuote('2026-12-22 16:14:48'), false, 'yesterday’s close')
  for (const t of ['09:15:00', '09:20:03', '09:30:00', '11:30:00', '15:00:03']) assert.equal(isPreOpenQuote(`2026-12-23 ${t}`), false, t)
  assert.equal(isPreOpenQuote(''), false)
  assert.equal(isPreOpenQuote(undefined), false)
})

test('stat row waits instead of printing 0 lots and 0 yuan, with the same cell count', () => {
  const q = { price: 1530, preClose: 1530, open: 0, high: 0, low: 0, volume: 0, amount: 0, time: '2026-12-23 09:11:26', date: '2026-12-23' }
  for (const kind of ['stock', 'fund', 'index']) {
    const cells = statCells(kind, q, { peTtm: 23.3, totalMv: 19100, floatMv: 19100 }, 100, false)
    assert.deepEqual(cells.map((c) => c.label), statLabels(kind), kind)
    const state = Object.fromEntries(cells.map((c) => [c.label, c.state]))
    assert.equal(state['成交量'], 'waiting')
    assert.equal(state['成交额'], 'waiting')
    assert.equal(state['昨收'], 'value')
    assert.ok(cells.every((c) => c.state !== 'missing'), kind)
  }
  const live = statCells('stock', { ...q, volume: 100, amount: 153000, time: '2026-12-23 09:31:00' }, {}, null, false)
  assert.equal(live.find((c) => c.label === '成交量').state, 'value')
})

// 9:05 看过 A（报价还是 12-22 的），9:11 打开今日页，B 是今天的空报价：不能写“持仓今日盈亏”加 A 昨天的数。
test('an empty quote next to yesterday’s quote waits for the open', () => {
  const rows = [{ group: 'hold', quoteTime: '2026-12-22 16:14:48', pct: -0.07 }, { group: 'hold', quoteTime: '2026-12-23 09:11:26', pct: 0 }]
  const past = pastQuoteDay(rows, '2026-12-23')
  assert.equal(past, '')
  assert.equal(holdingsWaiting(rows), true)
  const rowPct = (...a) => { const c = rowChange(...a); return c.state === 'value' ? c.pct : null }
  const blank = (list) => blankBefore(list.map((r) => ({ time: r.quoteTime })))
  assert.deepEqual(rows.map((r) => rowPct(r, blank(rows))), [null, null])
  assert.equal(rowPct(rows[0], blank([rows[0]])), -0.07, 'the whole panel is dated 12-22: keep it')
  const weekend = [rows[0], { group: 'hold', quoteTime: '2026-12-26 14:00:00', pct: 0.01 }]
  assert.deepEqual(weekend.map((r) => rowPct(r, blank(weekend))), [-0.07, 0.01], 'weekend, one quote stamped with its arrival time: keep both')
  assert.equal(rowPct({ pct: 0.01 }, '2026-12-23'), 0.01, 'no quote time')
})

test('holdings PnL waits until a holding has a real quote', () => {
  const row = (quoteTime, group = 'hold') => ({ group, quoteTime })
  assert.equal(holdingsWaiting([row('2026-12-23 09:11:26'), row(undefined)]), true)
  assert.equal(holdingsWaiting([row('2026-12-23 09:11:26'), row('2026-12-23 09:15:03')]), false)
  assert.equal(holdingsWaiting([row('2026-12-22 16:14:48')]), false)
  assert.equal(holdingsWaiting([row('2026-12-23 09:11:26', 'watch')]), false)
  assert.equal(holdingsWaiting([]), false)
})
