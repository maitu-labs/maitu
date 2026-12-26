import '../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

const { useBottomPanel } = await import('./BottomTabs.tsx')
const { ValuationTab } = await import('./tabs/ValuationTab.tsx')
const sec = { kind: 'stock', code: '000333', name: '美的集团' }
const data = {
  ...sec, dates: ['2026-12-24', '2026-12-25'], close: [94.32, 95.70], adjusted: [94.32, 95.70], high: [95, 95.85],
  valuation: { '5y': { pe: { last: 15.1, pct: 91.4 } }, all: { pe: { last: 15.1, pct: 62 } } },
}

function Overview({ series }) {
  return useBottomPanel({ sec, data: series, tab: 'overview', fills: [], news: [], valWin: 'all', valuation: data.valuation.all }).body
}

test('财务估值选全历史后，概况仍读五年分位，52 周高低只按收盘', () => {
  const html = renderToStaticMarkup(React.createElement(Overview, { series: data }))
  assert.match(html, /近 5 年 91% 分位/)
  assert.doesNotMatch(html, /62% 分位|95\.85/)
  assert.match(html, /52 周最高收盘.*95\.70/)
  assert.match(html, /52 周最低收盘.*94\.32/)
  const noFive = renderToStaticMarkup(React.createElement(Overview, { series: { ...data, valuation: { all: data.valuation.all } } }))
  assert.doesNotMatch(noFive, /近 5 年/)
})

test('切到短窗口没有样本时仍能切回五年或全历史', () => {
  const html = renderToStaticMarkup(React.createElement(ValuationTab, { model: null, valWin: '3y' }))
  assert.match(html, /近 5 年.*全历史.*60 个交易日/)
})
