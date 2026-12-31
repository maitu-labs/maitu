import '../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { proposalWeights } from '../../proposalWeights.ts'

const { ProposalPreview } = await import('../../ProposalPreview.tsx')
const date = '2026-12-31', code = '510300', price = 4.067, equity = 1001311.33
const buy = { code, kind: 'fund', side: 'buy', qty: 73400 }
const plan = {
  orders: [buy], prices: { [code]: price }, targets: [{ Code: code, Kind: 'fund', Weight: 1 }],
  strategyName: '估值档持仓', allocPct: .3, targetWeight: 1,
  protected: [{ code, qty: 30000, inScope: true }],
}
const proposal = { id: 3, accountId: 1, status: 'pending', mode: 'proposal', signalDate: date, plan }
const holding = { code, kind: 'fund', qty: 30000, price, priceDate: date }
const state = { asOf: date, equity, positions: [holding], curve: [{ date, equity }] }
const view = {
  account: { id: 1, name: '模拟' }, state, replayVersion: 'r1', names: { [code]: '沪深300ETF华泰柏瑞' },
  riskUsage: { equity: 1 }, orders: [{ ...buy, status: 'pending' }, { ...buy, status: 'filled' }],
}
const estimate = (changes, snapshot, extra) => proposalWeights({ ...proposal, plan: { ...plan, ...changes } },
  { ...view, state: { ...state, ...snapshot }, ...extra })?.rows.get(code)

test('手工与别的策略都已在全户内，保护量、风险占用和待单不再加一次', () => {
  const row = estimate()
  assert.equal(row.text, '全账户占比 12.2% → 42.0%')
  assert.match(row.tip, /30,000 → 103,400 份/)
  assert.match(row.tip, /2026-12-31 收盘/)
  assert.match(row.tip, /买入 73,400 份/)
  assert.equal(proposalWeights(proposal, view).pending, 1)
})

test('按整份提案净变动估算，卖出可以不在目标里，空仓新买要核对实际取价日', () => {
  const sell = { ...buy, side: 'sell', qty: 30000 }
  assert.equal(estimate({ orders: [sell], targets: null }).text, '全账户占比 12.2% → 0.0%')
  assert.equal(estimate({ orders: [sell, buy] }).text, '全账户占比 12.2% → 29.8%')
  assert.equal(estimate({ priceDates: { [code]: date } }, { positions: null }).text, '全账户占比 0.0% → 29.8%')
  assert.match(estimate({}, { positions: null }).tip, /取价日/)
  assert.match(estimate({ orders: [{ ...sell, qty: 31000 }] }).tip, /负/)
})

test('提案遇到回放缺日、跨日或回放未齐时分列持仓和委托，除权前后不能直接相加', () => {
  const old = '2026-12-30'
  const gap = estimate({}, {}, { replayMissingDays: [old] })
  assert.match(gap.tip, /缺.*2026-12-30/)
  const stale = { asOf: old, curve: [{ date: old, equity }], positions: [{ ...holding, priceDate: old }] }
  const sell = estimate({ orders: [{ ...buy, side: 'sell', qty: 2000 }] }, stale)
  assert.match(sell.tip, /2026-12-30 持有 30,000 份.*本提案 −2,000 份/)
  assert.doesNotMatch(sell.text + sell.tip, /%|→|28,000/)
  for (const row of [
    gap, estimate({}, stale), estimate({}, { curve: [] }), estimate({}, { equity: 0 }),
    estimate({}, {}, { replayVersion: '' }), estimate({}, {}, { replayCalendarUnavailable: true }),
  ]) {
    assert.doesNotMatch(row.text + row.tip, /%|→|103,400/)
    assert.match(row.tip, /2026-12-3[01] 持有 30,000 份.*本提案 \+73,400 份/)
  }
})

test('价格不齐或类型不明时不能按过期价或别的类型换算', () => {
  const old = '2026-12-30'
  for (const row of [
    estimate({ prices: {} }), estimate({ prices: { [code]: 4 } }), estimate({ priceDates: { [code]: old } }),
    estimate({}, { positions: [holding, { ...holding, code: '600001', priceDate: old }] }),
  ]) {
    assert.doesNotMatch(row.text, /%/)
    assert.match(row.tip, /2026-12-31 持有 30,000 份.*本提案 \+73,400 份/)
  }
  for (const row of [
    estimate({ orders: [{ ...buy, qty: -1 }] }), estimate({}, { positions: [{ ...holding, qty: -1 }] }),
    estimate({}, { positions: [holding, { ...holding, kind: 'stock' }] }),
    estimate({ targets: [{ Code: code, Kind: 'stock' }] }),
  ]) assert.doesNotMatch(row.text + row.tip, /%|103,400/)
})

test('三个入口共用的提案展示区分预算和整户，历史、其他账户与切换途中不套用', () => {
  const render = changes => renderToStaticMarkup(React.createElement(ProposalPreview, {
    account: view.account, proposal, view, names: view.names, ...changes,
  }))
  const html = render()
  assert.match(render({ view: null }), /回放读取失败.*策略目标占预算 100%/)
  assert.match(html, /策略上限 30%.*策略目标占预算 100%/)
  assert.match(html, /沪深300ETF华泰柏瑞.*510300.*73,400 份.*<details[^>]*><summary[^>]*>全账户占比 12.2% → 42.0%<\/summary>.*30,000 → 103,400 份/)
  assert.match(html, /1 笔待成交委托未纳入/)
  assert.match(html, /提交时做风控检查/)
  for (const changes of [
    { loading: true }, { proposal: { ...proposal, status: 'submitted' } }, { proposal: { ...proposal, mode: 'auto_sim' } },
    { view: { ...view, account: { id: 2 } } }, { proposal: { ...proposal, accountId: 2 } },
  ]) assert.doesNotMatch(render(changes), /42.0%/)
})
