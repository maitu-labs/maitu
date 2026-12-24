import test from 'node:test'
import assert from 'node:assert/strict'
import { queueWaitText } from './computeWait.ts'

test('排队说明写明前面在算什么、等了多久', () => {
  assert.equal(queueWaitText('', 30), '')
  assert.equal(queueWaitText(undefined, 30), '')
  assert.equal(queueWaitText('因子研究', 2), '前面还有一份因子研究在算，这一份在排队')
  assert.equal(queueWaitText('因子研究', 17), '前面还有一份因子研究在算，这一份在排队，已等 17 秒')
  assert.equal(queueWaitText('选股预设回测', 75), '前面还有一份选股预设回测在算，这一份在排队，已等 1 分 15 秒')
})
