import '../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'

const { RebalancePreview, rebalanceSourceText, protectedSummary, rebalanceConfirmText } = await import('./RebalancePreview.tsx')
const html = (props) => ReactDOMServer.renderToStaticMarkup(React.createElement(RebalancePreview, props))

const protectedList = [
  { code: '000333', name: '美的集团', qty: 1000, value: 60000 },
  { code: '000651', name: '格力电器', qty: 1500, value: 60000 },
  { code: '000858', name: '五 粮 液', qty: 600, value: 90000 }, // 通达信简称的字间空格要去掉
  { code: '002594', name: '比亚迪', qty: 300, value: 90000 },
]

test('来源一行：策略名、资金上限（折合金额）、目标仓位', () => {
  assert.equal(rebalanceSourceText({ strategyName: '沪深300 择时', allocPct: 0.3, budget: 300000, targetWeight: 1 }),
    '来自策略「沪深300 择时」 · 资金上限 30%（约 30.0 万） · 目标仓位 100%')
  assert.equal(rebalanceSourceText({}, '按组合“核心”的目标权重调仓'), '来源：按组合“核心”的目标权重调仓')
})

test('不会动的持仓：列前 3 只加“等 N 只”', () => {
  assert.equal(protectedSummary(protectedList), '美的集团 000333、格力电器 000651、五粮液 000858 等 4 只')
  assert.equal(protectedSummary(protectedList.slice(0, 2)), '美的集团 000333、格力电器 000651')
})

test('确认按钮带“模拟”，勾选卖出目标之外时写明只数', () => {
  assert.equal(rebalanceConfirmText(false, 2), '确认模拟调仓')
  assert.equal(rebalanceConfirmText(true, 2), '确认模拟调仓（含卖出 2 只目标之外的持仓）')
  assert.equal(rebalanceConfirmText(true, 0), '确认模拟调仓')
})

test('策略预览：只有范围内委托 + 来源一行 + 不会动的持仓 + 手工部分说明', () => {
  const out = html({
    orders: [{ code: '510300', side: 'buy', qty: 72700, note: '调到目标 100.0%（可用资金不足，按可用资金买入）' }],
    info: { strategyName: '沪深300 择时', allocPct: 0.3, budget: 300000, targetWeight: 1,
      protected: [...protectedList, { code: '510300', name: '沪深300ETF', qty: 10000, value: 41000, inScope: true }] },
    names: { 510300: '沪深300ETF' }, prices: { 510300: 4.1 }, onConfirm: () => {},
  })
  assert.match(out, /data-rebalance-preview/)
  assert.match(out, /data-rebalance-source/)
  assert.match(out, /不会动的持仓：美的集团 000333、格力电器 000651、五粮液 000858 等 4 只/)
  assert.match(out, /账户里另有手工或其他策略持有的 沪深300ETF 510300 10,000 股，不计入本策略/)
  assert.match(out, /约 298,070/)
  assert.match(out, /可用资金不足，按可用资金买入/, '每笔委托的说明要显示出来')
  assert.match(out, /确认模拟调仓/)
  assert.doesNotMatch(out, /卖出/)
})

test('目标组合：目标之外的持仓单独成块，默认不卖', () => {
  const props = { orders: [{ code: '600000', side: 'buy', qty: 4900 }], info: { outOfTarget: protectedList.slice(0, 2) }, onSellOthersChange: () => {}, onConfirm: () => {} }
  const out = html(props)
  assert.match(out, /data-rebalance-out-of-target/)
  assert.match(out, /目标之外的持仓（2 只，合计约 120,000 元）/)
  assert.match(out, /默认不卖/)
  assert.match(out, /同时卖出目标之外的 2 只/)
  assert.match(html({ ...props, sellOthers: true }), /确认模拟调仓（含卖出 2 只目标之外的持仓）/)
})

test('未保存的策略：写明只买不卖', () => {
  const out = html({ orders: [], info: { strategyName: '回测中的策略（未保存）', allocPct: 0.3, buyOnly: true } })
  assert.match(out, /未保存的策略只会买入、不会卖出，保存后才能按策略管理仓位/)
  assert.match(out, /范围内现有的持仓已不低于目标，不需要买入/)
})
