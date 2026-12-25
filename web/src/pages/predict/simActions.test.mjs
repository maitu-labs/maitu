import '../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

test('账户操作必须匹配完整子路由和返回的账户', async () => {
  const { predictRoute } = await import('./predictRoute.ts')
  assert.equal(predictRoute('#/markets/predict/acct/1').accountId, 1)
  assert.equal(predictRoute('#/markets/predict/acct/2').accountId, 2)
  assert.equal(predictRoute('#/predict/acct/2').accountId, 2)
  assert.equal(predictRoute('#/markets/predict/acct/9007199254740993').accountId, 0)
})

const draft = { account: 1, slug: 'test', conditionId: 'c', outcome: 0, side: 'buy', mode: 'amount', qty: '10', limit: '' }
const fill = { status: 'filled', fill: { levels: [{ price: 0.4 }, { price: 0.6 }] } }

test('试算限价与单位固定，非法数字不能变成不限价', async () => {
  const { orderRequest, confirmRequest } = await import('./simActions.ts')
  for (const limit of ['abc', '0', '-1', '100', 'Infinity', ' ']) assert.throws(() => orderRequest({ ...draft, limit }))
  for (const qty of ['0', 'NaN', 'Infinity', '-1']) assert.throws(() => orderRequest({ ...draft, qty }))
  const req = orderRequest(draft)
  const buy = confirmRequest(req, fill)
  assert.equal(buy.limit, 0.6)
  assert.equal(buy.amount, 10)
  assert.equal(buy.dryRun, false)
  assert.equal(req.dryRun, true)
  const sell = confirmRequest(orderRequest({ ...draft, side: 'sell' }), fill)
  assert.equal(sell.limit, 0.4)
  assert.equal(sell.shares, 10)
  assert.equal(confirmRequest(orderRequest({ ...draft, limit: '75' }), fill).limit, 0.75)
  assert.throws(() => confirmRequest(req, { ...fill, fill: { levels: [] } }))
})

test('风控草稿只覆盖编辑项，熔断只改已保存参数', async () => {
  const { riskParams } = await import('./simActions.ts')
  const saved = { maxOrderUsd: 50, maxDailyUsd: 500, halted: false }
  const changes = { maxOrderUsd: '25' }
  assert.deepEqual(riskParams(saved, changes, true), { halted: true })
  assert.deepEqual(riskParams({ ...saved, halted: true, maxDailyUsd: 600 }, changes, false),
    { maxOrderUsd: 25 })
  assert.throws(() => riskParams(saved, { maxOrderUsd: '' }, false))
})

test('账户有键盘链接，缺价不展示为零权益', async () => {
  const { SimPanel } = await import('./PMSim.tsx')
  const account = { id: 2, name: '模拟账户', params: {} }
  const state = { cash: 10, realized: 0, fees: 0, orders: 0 }
  const html = renderToStaticMarkup(React.createElement(SimPanel, { offlineAccounts: [{ account, state, equity: null, unrealized: null }] }))
  assert.match(html, /<a [^>]*href="#\/markets\/predict\/acct\/2"[^>]*>模拟账户<\/a>/)
  assert.match(html, /估值不全/)
})

test('确认后改账户、数量及结果，延迟回执仍属于原委托且刷新余额', async () => {
  const { orderRequest, submitOrder } = await import('./simActions.ts')
  const inputs = { ...draft }
  const trial = { request: orderRequest(inputs), order: { ...fill, question: '问题甲', outcomeName: '红' } }
  const response = Promise.withResolvers()
  let refreshes = 0
  const pending = submitOrder(trial, '一号账户', req => {
    assert.equal(req.account, 1)
    assert.equal(req.amount, 10)
    assert.equal(req.dryRun, false)
    return response.promise
  }, () => { refreshes++ })
  Object.assign(inputs, { account: 2, qty: '100', outcome: 1 })
  response.resolve({ ...trial.order, id: 31 })
  const receipt = await pending
  assert.match(receipt.label, /一号账户.*问题甲.*红/)
  assert.equal(receipt.order.id, 31)
  assert.equal(refreshes, 1)
})
