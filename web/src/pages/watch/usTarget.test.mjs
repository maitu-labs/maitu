import assert from 'node:assert/strict'
import test from 'node:test'
import { usCodeFromHash } from './usTarget.ts'
import { isQuoteTarget, isUSTarget, normalizeUSCode, quoteHash } from '../../quoteTargets.ts'

test('美股路由：kind=us 与 /us/<code> 两种写法，代码统一成大写与点号', () => {
  assert.equal(usCodeFromHash('#/watch?kind=us&code=AAPL'), 'AAPL')
  assert.equal(usCodeFromHash('#/watch?kind=us&code=brk-b'), 'BRK.B')
  assert.equal(usCodeFromHash('#/watch/us/BRK.B'), 'BRK.B')
  assert.equal(usCodeFromHash('#/watch?kind=us&code=600519'), '', '6 位数字不是美股代码')
  assert.equal(usCodeFromHash('#/watch/us'), '')
})

test('A 股路由不受影响：不是 us 类别一律返回 null，交给原来的看盘逻辑', () => {
  for (const h of ['#/watch?kind=stock&code=600519', '#/watch/stock/600519', '#/watch/600519', '#/watch', '#/overview', '#/watch?kind=index&code=global:SPX']) {
    assert.equal(usCodeFromHash(h), null, h)
  }
})

test('quoteTargets：A 股校验不变，美股走独立的 us 类别', () => {
  assert.equal(isQuoteTarget('stock', '600519'), true)
  assert.equal(isQuoteTarget('us', 'AAPL'), false, 'A 股看盘目标不混入美股')
  assert.equal(isQuoteTarget('stock', 'AAPL'), false)
  assert.equal(isUSTarget('us', 'AAPL'), true)
  assert.equal(isUSTarget('us', 'BRK.B'), true)
  assert.equal(isUSTarget('us', '600519'), false)
  assert.equal(isUSTarget('stock', 'AAPL'), false)
  assert.equal(normalizeUSCode(' qqq '), 'QQQ')
  assert.equal(normalizeUSCode('BRK/B'), 'BRK.B')
  assert.equal(normalizeUSCode('A_B'), '')
  assert.equal(normalizeUSCode('TOOLONGSYMBOL1'), '')
  assert.equal(quoteHash({ kind: 'us', code: 'AAPL' }), '#/watch?kind=us&code=AAPL')
})
