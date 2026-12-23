import './test/registerTsx.mjs'
import assert from 'node:assert/strict'
import test from 'node:test'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { changeValue, quoteChange } from './quoteChange.ts'
import { applyQuotes, rowChange } from './pages/today/todayModel.ts'
import { statCells } from './pages/watch/watchModel.ts'
import { paletteQuoteText } from './paletteQuotes.ts'

const { quoteStore } = await import('./hooks/quoteStore.ts')
const { WatchList } = await import('./pages/watch/WatchList.tsx')
const { LiveChange } = await import('./screener/LiveQuote.tsx')
const { QuoteChange } = await import('./pages/news/QuoteChange.tsx')
const { MyDayItem } = await import('./pages/today/MyDayPanel.tsx')
const h = React.createElement
const html = (el) => ReactDOMServer.renderToStaticMarkup(el)
const day = '2026-12-23'
const quote = (over = {}) => ({ kind: 'fund', code: '160105', name: '南方积配LOF', price: 1.141, preClose: 1.141, open: 0, high: 0, low: 0, change: 0, changePct: 0, volume: 0, amount: 0,
  date: day, time: `${day} 09:40:16`, trading: true, source: 'tdx', recvAt: 1000, feed: 'live', suspect: false, halted: false, ...over })
const traded = (over = {}) => quote({ open: 1.13, volume: 100, price: 1.1524, ...over })

test('涨跌怎么写：停牌、无成交、空报价、更早日期、涨跌', () => {
  assert.deepEqual(quoteChange(quote()), { state: 'noTrade', text: '无成交' })
  assert.deepEqual(quoteChange(quote({ time: `${day} 09:11:26`, halted: true })), { state: 'halted', text: '停牌' }, '9:15 之前停牌也写停牌')
  assert.equal(quoteChange(quote({ time: `${day} 09:11:26` })).state, 'none', '空报价')
  assert.equal(quoteChange(quote({ time: `${day} 09:20:00` })).state, 'value', '集合竞价是试撮价')
  assert.equal(changeValue(traded())?.toFixed(4), '0.0100')
  assert.equal(changeValue(traded({ time: '2026-12-22 15:00:03' }), day), null, '同一列表里停在昨天的')
  assert.equal(changeValue(traded({ time: '2026-12-22 15:00:03' }), '2026-12-22')?.toFixed(4), '0.0100', '整个列表都是昨天的，汇总行写明日期')
  assert.equal(quoteChange({ changePct: 0, time: `${day} 10:00:00`, noTrade: true }).state, 'noTrade', '接口已判好的')
  assert.equal(quoteChange({ price: 10, changePct: 0, time: `${day} 10:00:00` }).pct, 0, '有成交的平盘照常写 0.00%')
  assert.equal(quoteChange(undefined).state, 'none')
  assert.equal(quoteChange({ price: 10, changePct: NaN, time: '' }).state, 'none')
})

test('9:10–9:15 自选列表：还停在昨天的那一行不写昨天的涨跌', () => {
  quoteStore.apply({ ...traded({ kind: 'stock', code: '600519', name: '贵州茅台', price: 1530, preClose: 1500.93, open: 1500, date: '2026-12-22', time: '2026-12-22 16:14:48', trading: false }), seq: 1, full: true }, 1000)
  const list = (items) => html(h(WatchList, { groups: [{ key: 'watch', items }], cat: 'watch', onCat() {}, current: null, onOpen() {}, flags: new Map(), watchedReady: true, holdOff: false, onWatchAdded() {},
    funds: { watched: [], infoCount: 0, configured: true, error: '', running: false, add: async () => true, remove: async () => true, sync() {}, search: async () => [] } }))
  const maotai = { kind: 'stock', code: '600519', name: '贵州茅台' }
  assert.match(list([maotai]), /\+1\.94%/, '整个列表都还是昨天的')
  quoteStore.apply({ ...quote({ kind: 'stock', code: '000333', name: '美的集团', price: 93.7, preClose: 93.7, time: `${day} 09:11:26`, trading: false }), seq: 2, full: true }, 1000)
  const mixed = list([maotai, { kind: 'stock', code: '000333', name: '美的集团' }])
  assert.doesNotMatch(mixed, /1\.94%|0\.00%/)
  assert.match(mixed, /1530\.00/, '价格照常显示')
})

test('零成交：选股页、⌘K、资讯页、今日页“我的”都写“无成交”，不写 0.00%', () => {
  quoteStore.apply({ ...quote(), seq: 3, full: true }, 1000)
  const row = { kind: 'fund', code: '160105', name: '南方积配LOF', group: 'watch', price: 1.141, preClose: 1.141, pct: 0, quoteTime: `${day} 09:40:16`, noTrade: true, sev: 0, reasons: [] }
  for (const [where, out] of [
    ['选股页', html(h(LiveChange, { kind: 'fund', code: '160105', feed: { keys: new Set(['fund:160105']), settled: true, closedDay: '' } }))],
    ['⌘K', paletteQuoteText('fund', quote()).pct],
    ['资讯页', html(h(QuoteChange, { quote: { price: 1.141, changePct: 0, trading: true, time: `${day} 09:40:16`, noTrade: true } }))],
    ['今日页', html(h(MyDayItem, { row, today: day, past: false }))],
  ]) {
    assert.match(out, /无成交/, where)
    assert.doesNotMatch(out, /0\.00%/, where)
  }
})

test('资讯页：停牌股 9:15 之前也写“停牌”', () => {
  assert.match(html(h(QuoteChange, { quote: { price: 13.13, changePct: 0, trading: false, time: `${day} 09:11:26`, halted: true } })), /停牌/)
  assert.equal(html(h(QuoteChange, { quote: { price: 1530, changePct: 0, trading: false, time: `${day} 09:11:26` } })), '')
})

test('今日页：有了第一笔成交，哪怕价格没变，也从“无成交”换成涨跌', () => {
  const d = { rows: [{ kind: 'fund', code: '160105', group: 'watch', price: 1.141, preClose: 1.141, pct: 0, quoteTime: `${day} 09:40:16`, noTrade: true, sev: 0, reasons: [] }], holdings: {}, counts: {}, sources: {}, asOf: '' }
  assert.equal(applyQuotes(d, [{ kind: 'fund', code: '160105', price: 1.141, preClose: 1.141, time: `${day} 09:41:00`, noTrade: true }]), d)
  const next = applyQuotes(d, [{ kind: 'fund', code: '160105', price: 1.141, preClose: 1.141, time: `${day} 09:42:00` }])
  assert.deepEqual(rowChange(next.rows[0], day, false), { state: 'value', pct: 0 })
})

test('9:15–9:30 缺量比、换手：写明在等开盘、等成交，不叫人去补数据', () => {
  const full = { pastVols: [1e6, 1e6, 1e6, 1e6, 1e6], floatMv: 19100, totalMv: 19100, peTtm: 23 }
  const reason = (q, label, extra = full) => statCells('stock', { ...quote({ kind: 'stock', price: 1530, preClose: 1530 }), ...q }, extra, null, false).find((c) => c.label === label)?.reason
  for (const time of ['09:15:00', '09:20:03', '09:24:59']) {
    assert.equal(reason({ time: `${day} ${time}` }, '量比'), '9:30 开盘后才算得出量比', time)
    assert.equal(reason({ time: `${day} ${time}` }, '换手'), '还没有成交，成交后显示换手', time)
  }
  const matched = { time: `${day} 09:26:00`, open: 1531, volume: 5000, amount: 7.6e6 }
  assert.equal(reason(matched, '量比'), '9:30 开盘后才算得出量比', '9:25 撮合后有成交，量比仍要等开盘')
  assert.equal(reason(matched, '换手'), undefined, '有成交就有换手')
  assert.match(reason({ time: `${day} 09:20:03` }, '量比', {}), /数据健康页可补/, '真的缺日线数据时照旧')
  assert.match(reason({ time: `${day} 09:20:03` }, '换手', {}), /数据健康页可补/)
  assert.equal(reason({ time: `${day} 10:00:00` }, '量比'), '当天没有成交，算不出量比')
})
