import assert from 'node:assert/strict'
import test from 'node:test'
import { simTotals, simReadOnly } from './simTotals.ts'

test('缺价时隐藏汇总，已确认的零权益计入亏损', () => {
  const account = equity => ({ equity, account: { cash: 100 } })
  assert.equal(simTotals([account(110), account(null)]), null)
  assert.deepEqual(simTotals([account(110), account(0)]), { equity: 110, pnl: -90 })
})

test('只有账本明确允许写入时才开放模拟账户操作', () => {
  for (const state of [null, {}, { readOnly: true }, { readOnly: null }]) {
    assert.equal(simReadOnly(state), true)
  }
  assert.equal(simReadOnly({ readOnly: false }), false)
})
