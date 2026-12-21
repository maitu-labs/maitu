import assert from 'node:assert/strict'
import test from 'node:test'
import { simOrderPlacedMessage } from './simOrderNotice.ts'

test('manual order notice names the order, code, side, quantity and queued status', () => {
  const text = simOrderPlacedMessage({ ids: [42], code: '600000', name: '浦发银行', side: 'buy', qty: 1500 })
  assert.match(text, /#42/)
  assert.match(text, /买入 600000 浦发银行 1,500 股/)
  assert.match(text, /待撮合/)
  const sell = simOrderPlacedMessage({ ids: [], code: '510300', side: 'sell', qty: 100 })
  assert.match(sell, /^委托已提交：卖出 510300 100 股/)
})

test('v7 W6: the notice names the concrete fill date when the server gave one', () => {
  const text = simOrderPlacedMessage({ ids: [6], code: '000651', name: '格力电器', side: 'sell', qty: 700, matchDate: '2026-12-22' })
  assert.equal(text, '委托 #6 已提交：卖出 000651 格力电器 700 股 · 状态：待撮合，12-22（周二）收盘价成交')
  const pending = simOrderPlacedMessage({ ids: [7], code: '000651', side: 'sell', qty: 100 })
  assert.match(pending, /待撮合，下一交易日收盘成交$/, 'same meaning while the date is still loading')
})
