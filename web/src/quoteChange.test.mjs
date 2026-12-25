import './test/registerTsx.mjs'
import assert from 'node:assert/strict'
import test from 'node:test'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { blankBefore, changeValue, quoteChange } from './quoteChange.ts'
import { applyQuotes, rowChange } from './pages/today/todayModel.ts'
import { statCells } from './pages/watch/watchModel.ts'
import { paletteQuoteText } from './paletteQuotes.ts'

const { quoteStore } = await import('./hooks/quoteStore.ts')
const { WatchList } = await import('./pages/watch/WatchList.tsx')
const { LiveChange } = await import('./screener/LiveQuote.tsx')
const { QuoteChange } = await import('./pages/news/QuoteChange.tsx')
const { MyDayItem } = await import('./pages/today/MyDayPanel.tsx')
const { MarketStrip } = await import('./pages/today/MarketStrip.tsx')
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

// 通达信报价盖的是收到时刻（internal/quote/tdx.go）：周末、隔夜它的日期比腾讯的新，但数还是上一交易日收盘的，不能因此把整列清空。
test('隔夜、周末：一只走通达信、其余走腾讯，涨跌照常显示，汇总写上一交易日', () => {
  const list = (items) => html(h(WatchList, { groups: [{ key: 'watch', items }], cat: 'watch', onCat() {}, current: null, onOpen() {}, flags: new Map(), watchedReady: true, holdOff: false, onWatchAdded() {},
    funds: { watched: [], infoCount: 0, configured: true, error: '', running: false, add: async () => true, remove: async () => true, sync() {}, search: async () => [] } }))
  const today = new Date(Date.now() + 8 * 3600e3).toISOString().slice(0, 10)
  const last = new Date(Date.now() - 16 * 3600e3).toISOString().slice(0, 10)
  let seq = 100
  for (const clock of ['00:10:00', '02:00:00', '08:59:00', '09:05:00', '14:00:00', '23:30:00']) {
    const put = (code, price, preClose, time, source) => quoteStore.apply({ ...traded({ kind: 'stock', code, name: code, price, preClose, open: preClose, volume: 1e6, date: time.slice(0, 10), time, trading: false, source }), seq: ++seq, recvAt: 1000 + seq, full: true }, 1000 + seq)
    put('601398', 8.81, 8.73, `${last} 16:14:27`, 'tencent')
    put('601318', 54.9, 54.26, `${last} 16:14:45`, 'tencent')
    put('000651', 39.5, 39.38, `${today} ${clock}`, 'tdx')
    const out = list(['601398', '601318', '000651'].map((code) => ({ kind: 'stock', code, name: code })))
    for (const pct of [/\+0\.92%/, /\+1\.18%/, /\+0\.30%/]) assert.match(out, pct, `${clock} ${pct}`)
    assert.match(out, /3\/3/, clock)
    assert.match(out, new RegExp(`${last.slice(5)} 等权`), `${clock}：汇总里有上一交易日的，不写“今日”`)
  }
})

test('只有最新那条是 9:00–9:15 的空报价时，更早日期的行才留空', () => {
  const old = { time: '2026-12-22 16:14:48', open: 1500, volume: 100 }
  const at = (clock, over = {}) => blankBefore([old, undefined, { time: `${day} ${clock}`, open: 0, volume: 0, ...over }])
  assert.equal(at('09:11:26'), day)
  assert.equal(at('09:14:59'), day)
  assert.equal(at('09:15:00'), '', '集合竞价开始后都会刷新')
  assert.equal(at('09:11:26', { open: 39.4, volume: 1e6 }), '', '带着成交量：上一交易日的收盘')
  assert.equal(at('02:00:00'), '', '隔夜，通达信补的零成交证券')
  assert.equal(at('14:00:00'), '', '周末')
  assert.equal(blankBefore([old, old]), '')
  assert.equal(blankBefore([undefined]), '')
  assert.equal(blankBefore([old, { time: `${day} 09:11:26` }]), day, '今日页的行不带成交量')
})

test('零成交：选股页、⌘K、资讯页、今日页“我的”都写“无成交”，不写 0.00%', () => {
  quoteStore.apply({ ...quote(), seq: 3, full: true }, 1000)
  const row = { kind: 'fund', code: '160105', name: '南方积配LOF', group: 'watch', price: 1.141, preClose: 1.141, pct: 0, quoteTime: `${day} 09:40:16`, noTrade: true, sev: 0, reasons: [] }
  for (const [where, out] of [
    ['选股页', html(h(LiveChange, { kind: 'fund', code: '160105', feed: { keys: new Set(['fund:160105']), settled: true, closedDay: '' } }))],
    ['⌘K', paletteQuoteText('fund', quote()).pct],
    ['资讯页', html(h(QuoteChange, { quote: { price: 1.141, changePct: 0, trading: true, time: `${day} 09:40:16`, noTrade: true } }))],
    ['今日页', html(h(MyDayItem, { row, today: day, blankDay: '' }))],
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
  assert.deepEqual(rowChange(next.rows[0], ''), { state: 'value', pct: 0 })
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

test('今日页 9:10–9:15：报价还停在昨天的那一行，“跌停”“跌破均线”写明是哪天的', () => {
  const reasons = [{ kind: 'move', tone: 'down', text: '跌停', sev: 3 }, { kind: 'ma', tone: 'warn', text: '跌破 60 日线', sev: 2 }]
  const row = (quoteTime, list = reasons) => ({ kind: 'stock', code: '603360', name: 'ST百傲', group: 'watch', price: 11.82, preClose: 13.13, pct: -0.0998, quoteTime, sev: 3, reasons: list, summary: '跌停：没查到今天的相关公告' })
  const mixed = html(h(MyDayItem, { row: row('2026-12-22 16:14:49'), today: day, blankDay: day }))
  assert.match(mixed, />12-22 跌停</)
  assert.match(mixed, />12-22 跌破 60 日线</)
  assert.match(mixed, /按 12-22 收盘：跌停：/, '悬停里的一句原因')
  const news = html(h(MyDayItem, { row: row('2026-12-22 16:14:49', [{ kind: 'news', tone: 'info', text: '公告：复牌', sev: 1 }]), today: day, blankDay: day }))
  assert.match(news, />公告：复牌</, '公告不按报价算，不加日期')
  assert.match(html(h(MyDayItem, { row: row(`${day} 10:00:00`), today: day, blankDay: '' })), />跌停</, '今天的照原样')
  assert.match(html(h(MyDayItem, { row: row('2026-12-22 16:14:49'), today: day, blankDay: '' })), />跌停</, '整栏都是昨天的，标题已写“12-22 收盘”')
})

test('今日页指数：9:15 前写“昨收”时用昨收，不用空报价里差几分的现价', () => {
  const strip = (time) => html(h(MarketStrip, { today: '2026-12-25', data: { indices: [{ code: '000001', name: '上证指数', price: 3583.57, preClose: 3583.72, pct: -0.00004, amount: 0, time, spark: [] }], indicesAsOf: '', indicesError: '', sufficient: false } }))
  const pre = strip('2026-12-25 09:11:00')
  assert.match(pre, /3,583\.72/)
  assert.match(pre, /昨收/)
  assert.doesNotMatch(pre, /3,583\.57/)
  assert.match(strip('2026-12-25 09:31:00'), /3,583\.57/, '开盘后照常用现价')
})
