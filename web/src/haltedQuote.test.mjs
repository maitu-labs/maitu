import './test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { priceLabel, quoteText, triggerDistance } from './alertTargetModel.ts'
import { mergeQuote } from './hooks/quoteStoreCore.ts'
import { shownPrice } from './pages/portfolio/portfolioModel.ts'
import { fillTabNames, hasMinuteChart, initialPeriod, statusView } from './pages/watch/watchModel.ts'
import { paletteQuoteText } from './paletteQuotes.ts'

const { quoteStore } = await import('./hooks/quoteStore.ts')
const { TickList } = await import('./pages/watch/DepthPanels.tsx')
const { LivePrice, LiveChange } = await import('./screener/LiveQuote.tsx')
const { WatchList } = await import('./pages/watch/WatchList.tsx')
const h = React.createElement

const halted = { kind: 'stock', code: '603360', name: '百傲化学', price: 13.13, preClose: 13.13, open: 0, high: 0, low: 0, change: 0, changePct: 0, volume: 0, amount: 0,
  date: '2026-12-22', time: '2026-12-22 10:00:00', trading: true, source: 'tdx', recvAt: 1000, feed: 'live', seq: 5, suspect: false, halted: true }

// v7 终审 P2-11：停牌的百傲化学报价头写“交易中”、涨跌 0.00%。报价头、列表、持仓、告警、⌘K 都写“停牌”。
test('停牌：报价头写“停牌”，复牌后恢复', () => {
  const now = 2000
  const snap = mergeQuote(undefined, { ...halted, full: true }, now)
  assert.equal(snap.halted, true)
  assert.deepEqual(statusView(snap, 'connected', now, '2026-12-22'), { tone: 'closed', text: '停牌', detail: '' })
  assert.equal(statusView({ ...snap, trading: false, feed: 'closed' }, 'connected', now, '2026-12-22').text, '停牌', '收盘后也写停牌')
  const back = mergeQuote(snap, { kind: 'stock', code: '603360', halted: false, price: 14, open: 13.5, volume: 100, seq: 6, recvAt: 1900 }, now, true)
  assert.match(statusView(back, 'connected', now, '2026-12-22').text, /^交易中/, '增量推送能把停牌改回来')
})

test('停牌：告警规则、持仓、⌘K 同一个词，不写 0.00% 和距触发', () => {
  const quote = { price: 13.13, changePct: 0, trading: true, time: halted.time, halted: true }
  assert.equal(priceLabel(quote), '停牌')
  assert.equal(quoteText('stock', quote), '停牌 13.13')
  assert.deepEqual(triggerDistance({ kind: 'stock', metric: 'price', op: 'gte', threshold: 14 }, quote), { current: '停牌', distance: '', state: 'far' })
  assert.equal(shownPrice(halted, false, { price: 13.13, preClose: 13.13, quoted: true }).price, null)
  assert.deepEqual(paletteQuoteText('stock', halted), { price: '13.13', pct: '停牌', dir: 'flat' })
})

const list = (items, props = {}) => ReactDOMServer.renderToStaticMarkup(h(WatchList, {
  groups: [{ key: 'watch', items }], cat: 'watch', onCat: () => {}, current: null, onOpen: () => {}, flags: new Map(), watchedReady: true, holdOff: false, onWatchAdded: () => {},
  funds: { watched: [], infoCount: 0, configured: true, error: '', running: false, add: async () => true, remove: async () => true, sync: () => {}, search: async () => [] }, ...props,
}))

test('左栏：停牌的行写“停牌”；没有推送名额的行照样有价格和涨跌（P2-16）', () => {
  quoteStore.apply({ ...halted, full: true }, 1000)
  quoteStore.apply({ ...halted, code: '600036', name: '招商银行', price: 41.2, preClose: 40, open: 40.5, volume: 100, halted: false, seq: 0, full: true }, 1000)
  const html = list([{ kind: 'stock', code: '603360', name: '百傲化学' }, { kind: 'stock', code: '600036', name: '招商银行' }], { liveKeys: new Set() })
  assert.match(html, /停牌/)
  assert.doesNotMatch(html, /0\.00%/)
  assert.doesNotMatch(html, /不推送/)
  assert.match(html, /41\.20/)
  assert.match(html, /\+3\.00%/)
  assert.match(html, /1\/2/, '汇总只算有涨跌的')
})

// P2-4：深链打开指数时旁边的标签一直写“名称同步中 600519”。
test('标签缺名称时用已知名称补，没有可补的原样返回', () => {
  const tabs = [{ kind: 'stock', code: '600519', name: '' }, { kind: 'index', code: '000300', name: '沪深300' }]
  assert.deepEqual(fillTabNames(tabs, () => '贵州茅台')[0], { kind: 'stock', code: '600519', name: '贵州茅台' })
  assert.equal(fillTabNames(tabs, () => ''), tabs)
  const named = [tabs[1]]
  assert.equal(fillTabNames(named, () => '别的'), named)
})

test('停牌：逐笔不显示行情源给的 0 手占位行', () => {
  const feed = { ticks: [{ id: 1, time: '15:00', price: 13.13, lots: 0, num: 0, side: 'buy' }], available: true, loading: false, gap: false, reason: '' }
  const html = ReactDOMServer.renderToStaticMarkup(h(TickList, { kind: 'stock', feed, preClose: 13.13, halted: true }))
  assert.match(html, /停牌，没有成交/)
  assert.doesNotMatch(html, /竞价试撮/)
})

test('通达信没有分时的中证指数直接进日 K，不给空的分时图', () => {
  assert.equal(hasMinuteChart('index', '000922'), false)
  assert.equal(hasMinuteChart('index', '000300'), true)
  assert.equal(hasMinuteChart('stock', '000922'), true, '同代码的佳电股份不受影响')
  assert.equal(initialPeriod('index', hasMinuteChart('index', '000922'), 'ts'), '1d')
})

test('选股页：停牌的行价格格写“停牌”，涨跌留空；收盘后报价日期不是今天的同样处理', () => {
  const cell = (feed) => ReactDOMServer.renderToStaticMarkup(h(React.Fragment, null, h(LivePrice, { kind: 'stock', code: '603360', feed }), h(LiveChange, { kind: 'stock', code: '603360', feed })))
  const keys = new Set(['stock:603360'])
  quoteStore.apply({ ...halted, full: true, seq: 50, recvAt: 5000 }, 5000)
  for (const closedDay of ['', '2026-12-22']) {
    const html = cell({ keys, settled: true, closedDay })
    assert.equal(html.match(/停牌/g)?.length >= 1, true)
    assert.doesNotMatch(html, /0\.00%|13\.13/)
  }
  quoteStore.apply({ ...halted, halted: false, date: '2026-12-18', full: true, seq: 51, recvAt: 6000 }, 6000)
  assert.match(cell({ keys, settled: true, closedDay: '2026-12-22' }), /停牌/)
})
