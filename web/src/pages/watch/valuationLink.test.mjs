import test from 'node:test'
import assert from 'node:assert/strict'
import { isDailyOrHigher, planValuationFollow, valuationCrosshairIndex, valuationFollowPlan, valuationZoomRange } from './valuationLink.ts'

const dates = ['2024-01-02', '2024-01-03', '2024-01-04', '2024-01-05', '2024-01-08']

test('valuationZoomRange maps a visible date range to clipped indices', () => {
  assert.deepEqual(valuationZoomRange({ from: '2024-01-03', to: '2024-01-05' }, dates), { startValue: 1, endValue: 3 })
  // 区间超出估值图范围：两侧裁剪
  assert.deepEqual(valuationZoomRange({ from: '2023-01-01', to: '2025-01-01' }, dates), { startValue: 0, endValue: 4 })
  assert.deepEqual(valuationZoomRange({ from: '2023-01-01', to: '2024-01-04' }, dates), { startValue: 0, endValue: 2 })
  assert.deepEqual(valuationZoomRange({ from: '2024-01-05', to: '2025-01-01' }, dates), { startValue: 3, endValue: 4 })
})

test('valuationZoomRange returns null when the ranges do not overlap', () => {
  assert.equal(valuationZoomRange({ from: '2023-01-01', to: '2023-12-31' }, dates), null)
  assert.equal(valuationZoomRange({ from: '2025-01-01', to: '2025-12-31' }, dates), null)
  // 完全落在两个交易日之间的空隙
  assert.equal(valuationZoomRange({ from: '2024-01-06', to: '2024-01-07' }, dates), null)
  assert.equal(valuationZoomRange(null, dates), null)
  assert.equal(valuationZoomRange({ from: '2024-01-02', to: '2024-01-08' }, []), null)
  assert.equal(valuationZoomRange({ from: '2024-01-08', to: '2024-01-02' }, dates), null)
})

test('valuationZoomRange handles a single-date valuation array', () => {
  assert.deepEqual(valuationZoomRange({ from: '2024-01-04', to: '2024-01-04' }, ['2024-01-04']), { startValue: 0, endValue: 0 })
  assert.equal(valuationZoomRange({ from: '2024-01-03', to: '2024-01-03' }, ['2024-01-04']), null)
})

test('valuationCrosshairIndex takes the last trading day on or before the date', () => {
  assert.equal(valuationCrosshairIndex('2024-01-04', dates), 2)
  assert.equal(valuationCrosshairIndex('2024-01-02', dates), 0)
  assert.equal(valuationCrosshairIndex('2024-01-08', dates), 4)
  // 周末/假日：取 <= 该日期的最后一个交易日
  assert.equal(valuationCrosshairIndex('2024-01-06', dates), 3)
  assert.equal(valuationCrosshairIndex('2024-01-07', dates), 3)
  // 晚于估值范围：取最后一个交易日
  assert.equal(valuationCrosshairIndex('2024-01-09', dates), 4)
  // 早于首个交易日：隐藏提示
  assert.equal(valuationCrosshairIndex('2023-12-29', dates), null)
  assert.equal(valuationCrosshairIndex(null, dates), null)
  assert.equal(valuationCrosshairIndex('2024-01-04', []), null)
})

test('weekly and monthly bar dates link via date-range conversion', () => {
  // 周 K 可见区间为周末日期：2024-01-05（周五）至 2024-01-12（周五，超出估值范围被裁剪）
  assert.deepEqual(valuationZoomRange({ from: '2024-01-05', to: '2024-01-12' }, dates), { startValue: 3, endValue: 4 })
  // 月末日期落在非交易日：十字光标取 <= 该日期的最后一个交易日
  assert.equal(valuationCrosshairIndex('2024-01-31', dates), 4)
  // 周中日期（周 K 之外的普通日子）同样映射到前一交易日
  assert.equal(valuationCrosshairIndex('2024-01-03', dates), 1)
})

test('isDailyOrHigher gates linkage to daily, weekly and monthly intervals', () => {
  assert.equal(isDailyOrHigher('1d'), true)
  assert.equal(isDailyOrHigher('1w'), true)
  assert.equal(isDailyOrHigher('1M'), true)
  assert.equal(isDailyOrHigher('1m'), false)
  assert.equal(isDailyOrHigher('5m'), false)
  assert.equal(isDailyOrHigher('60m'), false)
  assert.equal(isDailyOrHigher('1h'), false)
  assert.equal(isDailyOrHigher('4h'), false)
})

test('planValuationFollow resets only on the enabled-to-disabled transition', () => {
  assert.equal(planValuationFollow(true, false), 'reset')
  assert.equal(planValuationFollow(false, false), 'none')
  assert.equal(planValuationFollow(false, true), 'align')
  assert.equal(planValuationFollow(true, true), 'align')
})

test('valuationFollowPlan clears residual tip only when follow turns off', () => {
  assert.deepEqual(valuationFollowPlan(true, false), { action: 'reset', actions: [{ type: 'hideTip' }, { type: 'updateAxisPointer', currTrigger: 'leave' }] })
  assert.deepEqual(valuationFollowPlan(false, true), { action: 'align', actions: [] })
  assert.deepEqual(valuationFollowPlan(true, true), { action: 'align', actions: [] })
  assert.deepEqual(valuationFollowPlan(false, false), { action: 'none', actions: [] })
})
