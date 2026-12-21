import assert from 'node:assert/strict'
import test from 'node:test'
import { usTogglePeriod } from './usKeys.ts'

test('v7-W2：美股 F5 在分钟图与日 K 之间切换，回到上次看的分钟周期', () => {
  assert.equal(usTogglePeriod('1m', null), '1d')
  assert.equal(usTogglePeriod('5m', '5m'), '1d')
  assert.equal(usTogglePeriod('1d', '5m'), '5m')
  assert.equal(usTogglePeriod('1d', '1m'), '1m')
  assert.equal(usTogglePeriod('1d', null), '1m')
  assert.equal(usTogglePeriod('1d', '1d'), '1m')
})
