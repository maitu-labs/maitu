import test from 'node:test'
import assert from 'node:assert/strict'
import { reviewPeriod, attributionDifference } from './reviewRange.ts'

const view = {
  cutoff: '2026-12-26', account: { cash: 100 },
  state: { equity: 135, curve: ['2026-11-26', '2026-12-01', '2026-12-17', '2026-12-22', '2026-12-25']
    .map((date, i) => ({ date, equity: [90, 99, 120, 125, 135][i] })) },
  bench: [100, 115, 120, 123, 132],
}

test('周末按本周一以前最后收盘算，月初同理，假期不假造交易日', () => {
  const w = reviewPeriod(view, 'week')
  assert.equal(w.baseDate, '2026-12-17')
  assert.equal(w.from, '2026-12-22')
  assert.equal(w.base, 120)
  assert.equal(w.ret, .125)
  assert.ok(Math.abs(w.excess - .025) < 1e-9)
  assert.deepEqual(w.bench, [120, 123, 132])
  assert.equal(w.curve.length, 3)
  const m = reviewPeriod(view, 'month')
  assert.equal(m.baseDate, '2026-11-26')
  assert.equal(m.ret, .5)
  assert.ok(Math.abs(m.excess - .18) < 1e-9)
  assert.equal(reviewPeriod(view, 'all').base, 100)
  assert.equal(reviewPeriod({ ...view, cutoff: '2026-12-28' }, 'week').empty, true)
})

test('区间内开户用初始资金，缺基准不伪造超额，无收盘不显示收益', () => {
  const start = reviewPeriod({ ...view, state: { ...view.state, curve: view.state.curve.slice(3) }, bench: [0,132] }, 'week')
  assert.equal(start.base, 100)
  assert.equal(start.excess, null)
  assert.equal(reviewPeriod({ ...view, state: { curve: [] } }, 'week').empty, true)
})

test('所有股票按显示到分的净盈亏对账，清仓股、负数和第 13 只均参与，差额不摊回', () => {
  const items = Array.from({ length: 12 }, () => ({ realized: 1.02, unrealized: -.02 }))
  items.push({ realized: -5.005, unrealized: 0 })
  assert.equal(attributionDifference(items, 6.99), 0)
  assert.equal(attributionDifference(items, 7), .01)
  assert.equal(attributionDifference(items, 6.98), -.01)
})
