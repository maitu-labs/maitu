import test from 'node:test'
import assert from 'node:assert/strict'
import { showBacktestField, strategyLacksData } from './backtestRows.ts'

test('a never-invested strategy in an insufficient run is shown as missing data', () => {
  assert.equal(strategyLacksData({ totalRet: 0, exposure: 0, switches: 0 }, true), true)
})

test('real zero results and sufficient runs keep their numbers', () => {
  // 数据充足时，一直空仓的 0% 是真实结果。
  assert.equal(strategyLacksData({ totalRet: 0, exposure: 0, switches: 0 }, false), false)
  // 持过仓或有收益就不是缺数据。
  assert.equal(strategyLacksData({ totalRet: 0.36, exposure: 0.62, switches: 40 }, true), false)
  assert.equal(strategyLacksData({ totalRet: 0, exposure: 0.1, switches: 2 }, true), false)
  assert.equal(strategyLacksData(undefined, true), false)
})

test('数据充足但整段没交易过的策略：写清没触发信号的原因，不显示一行 0', async () => {
  const { neverTradedReason } = await import('./backtestRows.ts')
  const idle = { name: 'thermometer', totalRet: 0, exposure: 0, switches: 0 }
  assert.match(neverTradedReason(idle, 3130), /3,130 个交易日缺数据/)
  assert.match(neverTradedReason(idle, 0), /一次都没有买入/)
  assert.equal(neverTradedReason({ ...idle, switches: 5, exposure: 0.2, totalRet: 0.1 }, 0), '')
  assert.equal(neverTradedReason({ name: 'hold', totalRet: 0, exposure: 0, switches: 0 }, 0), '')
})

test('估值档持仓隐藏分层仓位参数，切回分层仍显示，规则选择和阈值始终可见', () => {
  for (const path of ['position.baseCheap', 'position.baseFair', 'position.baseExpensive', 'position.step']) {
    assert.equal(showBacktestField(path, 'valuation'), false)
    assert.equal(showBacktestField(path, ''), true)
    assert.equal(showBacktestField(path, undefined), true)
  }
  for (const path of ['position.rule', 'cheapBelow', 'expensiveAbove']) assert.equal(showBacktestField(path, 'valuation'), true)
})
