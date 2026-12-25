import test from 'node:test'
import assert from 'node:assert/strict'
import { customMark, drawdownSeries, monthlyReturns, relativeEquity, rollingReturns, tradeDistribution } from './backtestVisualData.ts'

const approx = (actual, expected) => assert.ok(Math.abs(actual - expected) < 1e-9, `${actual} ≠ ${expected}`)

test('month and year returns compound across the previous month close', () => {
  const dates = ['2024-11-10', '2024-11-30', '2024-12-31', '2025-01-31', '2025-03-31']
  const [recent, older] = monthlyReturns(dates, [100, 110, 121, 108.9, 119.79])
  assert.equal(recent.year, '2025')
  assert.equal(older.year, '2024')
  approx(older.months[10], .1)
  approx(older.months[11], .1)
  approx(older.total, .21)
  approx(recent.months[0], -.1)
  assert.equal(recent.months[1], null)
  approx(recent.months[2], .1)
  approx(recent.total, -.01)
  assert.deepEqual(monthlyReturns([], []), [])
})

test('rolling returns require 250 elapsed sessions and the benchmark uses the same endpoints', () => {
  const strategy = Array(251).fill(1)
  const benchmark = Array(251).fill(1)
  strategy[250] = 1.4
  benchmark[250] = 1.1
  const out = rollingReturns(strategy, benchmark)
  assert.deepEqual(out[249], { strategy: null, base: null, excess: null })
  approx(out[250].strategy, .4)
  approx(out[250].base, .1)
  approx(out[250].excess, .3)
  assert.equal(rollingReturns([1, 2], [1], 1)[1].excess, null)
  assert.deepEqual(relativeEquity([1, 0, 2], [1, 1, 0]), [1, 0, null])
  assert.deepEqual(drawdownSeries([1, 2, 1, 0]), [0, 0, -.5, -1])
})

test('trade distribution excludes open positions and assigns exact bucket edges', () => {
  assert.equal(tradeDistribution([]).buckets.every((b) => b.count === 0), true)
  assert.deepEqual(tradeDistribution([]).points, [])
  const result = tradeDistribution([{ holdDays: 7, ret: -.20 }, { holdDays: 3, ret: 0 }, { holdDays: 14, ret: .20 }, { holdDays: 4, ret: .06, open: true }])
  assert.deepEqual(result.points, [[7, -20], [3, 0], [14, 20]])
  assert.deepEqual(result.buckets.map((b) => b.count), [0, 1, 0, 0, 1, 0, 0, 1])
})

test('撤单显示中性圆点并保留原因，与卖出分开', () => {
  const m = { date: '2026-11-30', price: 4.3, side: 'cancel', reason: '买入条件已失效' }
  const point = customMark(m, 'red', 'green', 'gray')
  assert.equal(point.symbol, 'circle')
  assert.equal(point.itemStyle.color, 'gray')
  assert.equal(point.name, '2026-11-30 撤单 · 买入条件已失效')
  assert.match(customMark({ ...m, side: 'sell' }, 'red', 'green', 'gray').name, / 卖 · /)
})
