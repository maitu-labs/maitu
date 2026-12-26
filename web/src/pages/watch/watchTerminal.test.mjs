import '../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'

const { IndexMembersCard, OtcFundCard } = await import('./RightCards.tsx')
const { WatchList } = await import('./WatchList.tsx')

const h = React.createElement
const render = (el) => ReactDOMServer.renderToStaticMarkup(el)

const row = (code, name, pct) => ({ code, name, prefix: name.startsWith('XD') ? 'XD' : '', pct, price: 10 })

test('index member card: name + code rows, prefix tag, breadth marker', () => {
  const html = render(h(IndexMembersCard, { data: {
    scopeName: '上证A股', refresh: '已收盘 · 15:00 定格',
    board: {
      top: [{ code: '600519', name: '贵州茅台', prefix: 'XD', pct: 0.0321, price: 1500 }, row('600036', '招商银行', 0.012)],
      bottom: [row('601318', '中国平安', -0.021)],
      ranked: 3, breadth: { up: 1200, flat: 100, down: 900, halted: 12, count: 2212 },
    },
  } }))
  assert.match(html, /data-ux-block="index-members"/)
  assert.match(html, /data-ux-block="breadth"/)
  assert.match(html, /data-sec="a:600519"/, 'rows carry the name + code marker')
  assert.match(html, /data-ux-block="sec-prefix"[^>]*>XD</, 'XD prefix is a separate tag')
  assert.match(html, /贵州茅台/)
  assert.match(html, /领涨/)
  assert.match(html, /领跌/)
  assert.match(html, /涨 1200/)
  assert.match(html, /\+3\.21%/)
  assert.match(html, /#\/watch/, 'rows open the stock in the watch page')
})

const funds = (over = {}) => ({
  watched: [{ code: '000001', name: '华夏成长', type: '混合型', first: '2020-01-02', last: '2026-12-17', count: 1500, nav: 1.2345, accNav: 3.4567, addedAt: '' }],
  infoCount: 10000, configured: true, error: '', running: false,
  add: async () => true, remove: async () => true, sync: () => {}, search: async () => [],
  ...over,
})

test('OTC fund card shows NAV from the funds API and the sync action', () => {
  const html = render(h(OtcFundCard, { code: '000001', funds: funds() }))
  assert.match(html, /1\.2345/)
  assert.match(html, /3\.4567/)
  assert.match(html, /2026-12-17/)
  assert.match(html, /同步净值/)
  const off = render(h(OtcFundCard, { code: '000001', funds: funds({ configured: false }) }))
  assert.match(off, /去插件页启用/)
})

const groups = [
  { key: 'watch', items: [{ kind: 'stock', code: '600519', name: 'XD贵州茅' }, { kind: 'stock', code: '000001', name: '平安银行' }] },
  { key: 'hold', items: [] },
  { key: 'recent', items: [] },
  { key: 'index', items: [{ kind: 'index', code: '000001', name: '上证指数' }] },
  { key: 'etf', items: [] },
  { key: 'fund', items: [{ kind: 'ofund', code: '000001', name: '华夏成长' }] },
]
const listProps = (over = {}) => ({
  groups, cat: 'watch', onCat: () => {}, current: { kind: 'stock', code: '600519' }, onOpen: () => {},
  flags: new Map([['stock:600519', { reason: '放量 2.4 倍 · 有公告', tone: 'warn' }]]),
  funds: funds(), watchedReady: true, holdOff: false, onWatchAdded: () => {}, ...over,
})

test('left list: six categories, ● from my-day, names never truncated into prefixes', () => {
  const html = render(h(WatchList, listProps()))
  assert.match(html, /data-ux-block="market-list"/)
  for (const label of ['自选', '持仓', '最近', '指数', 'ETF', '基金']) assert.match(html, new RegExp(`role="tab"[^>]*>${label}<`))
  assert.doesNotMatch(html, /美股/, 'no US tab in the A-share list')
  assert.match(html, /data-flag/)
  assert.match(html, /data-sec="a:600519"/)
  assert.match(html, /data-ux-block="sec-prefix"[^>]*>XD</)
  assert.match(html, /data-ux-block="watchlist-summary"/)
})

test('left list: OTC funds show NAV and date; empty categories give one next step', () => {
  const fund = render(h(WatchList, listProps({ cat: 'fund', current: null })))
  assert.match(fund, /1\.2345/)
  assert.match(fund, /12-17/)
  assert.match(fund, /同步净值/)
  const hold = render(h(WatchList, listProps({ cat: 'hold', current: null })))
  assert.match(hold, /data-empty/)
  assert.match(hold, /模拟盘里还没有持仓/)
  const noFunds = groups.map((g) => (g.key === 'fund' ? { ...g, items: [] } : g))
  const off = render(h(WatchList, listProps({ groups: noFunds, cat: 'fund', current: null, funds: funds({ watched: [], configured: false }) })))
  assert.match(off, /场外基金数据源未启用/)
})

// v5 F2（复评 P2-1）：1280×800 下展开快捷下单时，逐笔成交不能被压成 0 高、和快捷下单的标题叠在一起。
// 最小高度写在 watch.css（components 层），逐笔这一节不能再带 Tailwind 的 min-h-0（utilities 层会盖掉它）。
test('ticks panel keeps a minimum height in the right rail (no min-h-0 override)', async () => {
  const { readFileSync } = await import('node:fs')
  const panels = readFileSync(new URL('./DepthPanels.tsx', import.meta.url), 'utf8')
  const section = panels.match(/<section className="([^"]*)" aria-label="逐笔成交"/)
  assert.ok(section, 'ticks section found')
  assert.doesNotMatch(section[1], /\bmin-h-0\b/)
  const css = readFileSync(new URL('./watch.css', import.meta.url), 'utf8')
  // v7-W7（方案 8.3）：1280 宽展开快捷下单时逐笔最小高度 160px。
  assert.match(css, /\.wright > \[data-ux-block="ticks"\] \{[^}]*min-height: 160px/)
})

test('模拟盘关闭时快捷下单保留启用入口', async () => {
  const { QuickOrder } = await import('./QuickOrder.tsx')
  const html = render(h(QuickOrder, {
    sec: { kind: 'stock', code: '600000', name: '浦发银行' },
    sim: { status: 'off', accounts: [], view: null }, pending: [], open: false,
  }))
  assert.match(html, /模拟盘模块未启用/)
  assert.match(html, /<a [^>]*href="#\/portfolio"[^>]*>去启用模拟盘<\/a>/)
})

// v7-W7：看盘页快捷下单的成交日与持仓页同一字段、同一写法（W6 的 nextMatchDate + matchSentence），不再写死“下一交易日”。
test('watch quick order uses the server match date (nextMatchDate) like the portfolio page', async () => {
  const { readFileSync } = await import('node:fs')
  const src = readFileSync(new URL('./QuickOrder.tsx', import.meta.url), 'utf8')
  const poll = readFileSync(new URL('./orderPanel.ts', import.meta.url), 'utf8')
  assert.match(src, /openOrderPanel\(liveId,/)
  assert.match(poll, /simLiveApi\.get\(/)
  assert.match(src, /\.nextMatchDate/)
  assert.match(src, /matchSentence\(matchDate\)/)
  assert.match(src, /simOrderPlacedMessage\(\{[^}]*matchDate/)
  assert.doesNotMatch(src, /下一交易日收盘价成交/)
})

// v7-W7 跟进：左栏悬停或聚焦时暂停涨跌重排（按停下那一刻的顺序摆），离开后再排。
// H4 P1-3：只认列表行上的悬停和焦点（分类标签、排序按钮不算）。
// P2-15：暂停有时限（sortHold.test.mjs），不再看焦点还在不在行上。
test('watch list pauses re-sorting on row activity, not on lingering focus', async () => {
  const { readFileSync } = await import('node:fs')
  const src = readFileSync(new URL('./WatchList.tsx', import.meta.url), 'utf8')
  assert.match(src, /onClickCapture=\{\(e\) => \{ if \(isWatchRowTarget\(e\.target\)\) holdRef\.current\?\.act\(\) \}\}/)
  assert.match(src, /onMouseMove=\{\(e\) => \{ if \(isWatchRowTarget\(e\.target\)\) holdRef\.current\?\.hover\(/)
  assert.doesNotMatch(src, /onFocus=/)
  assert.match(src, /keepOrder\(sorted, frozen\.ids, rowId\)/)
})
