import './test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { withoutDay } from './pages/watch/liveModel.ts'
import { noTrade, noTradeNote, statusView, summaryPct } from './pages/watch/watchModel.ts'

const { quoteStore } = await import('./hooks/quoteStore.ts')
const { WatchList } = await import('./pages/watch/WatchList.tsx')
const h = React.createElement

// 2026-12-23 09:40 主实例实测：南方积配LOF 今天零成交，行情源给的现价就是昨收，报价头却写“0.00% 交易中 · 1.6 秒前”。
const cold = { kind: 'fund', code: '160105', name: '南方积配LOF', price: 1.141, preClose: 1.141, open: 0, high: 0, low: 0, change: 0, changePct: 0, volume: 0, amount: 0,
  date: '2026-12-23', time: '2026-12-23 09:40:16', trading: true, source: 'tdx', recvAt: 1000, arrivedAt: 1000, feed: 'live', seq: 5, suspect: false, halted: false }
const day = '2026-12-23'

test('零成交：不写“交易中”和几秒前，写明价格是昨收；有成交后恢复', () => {
  assert.equal(noTrade(cold), true)
  assert.deepEqual(statusView(cold, 'connected', 2600, day), { tone: 'closed', text: '今天还没有成交 · 价格是昨收', detail: '' })
  assert.match(statusView({ ...cold, open: 1.13, price: 1.13, volume: 100 }, 'connected', 2600, day).text, /^交易中/)
  assert.equal(statusView({ ...cold, trading: false, feed: 'closed', time: `${day} 11:30:05` }, 'connected', 0, day).text, '午间休市 · 今天还没有成交')
  assert.equal(statusView({ ...cold, trading: false, feed: 'closed', time: `${day} 15:00:03` }, 'connected', 0, day).text, '已收盘 · 今天没有成交')
  assert.equal(statusView(cold, 'reconnecting', 2600, day).text, '推送中断 · 轮询中', '推送中断仍优先提示')
})

test('零成交：开盘前、集合竞价和指数不算；昨天的快照不写成“今天”', () => {
  assert.equal(noTrade({ ...cold, time: `${day} 09:20:00` }), false)
  assert.equal(noTrade({ ...cold, kind: 'index' }), false)
  assert.equal(noTrade(undefined), false)
  assert.match(statusView({ ...cold, trading: false, feed: 'closed', date: '2026-12-22', time: '2026-12-22 15:00:03' }, 'connected', 0, day).text, /最后快照/)
})

test('零成交：9:29 不算，9:30 起算', () => {
  assert.equal(noTrade({ ...cold, time: `${day} 09:29:59` }), false)
  assert.equal(noTrade({ ...cold, time: `${day} 09:30:00` }), true)
  assert.match(statusView({ ...cold, time: `${day} 09:29:59` }, 'connected', 2600, day).text, /^即将开盘/)
  assert.match(statusView({ ...cold, time: `${day} 09:30:00` }, 'connected', 2600, day).text, /^今天还没有成交/)
})

// 周末、次日盘前打开：快照还是上一交易日的。那天的假 K 线照样不画，但不能写“今天”。
test('昨天的快照：仍算零成交（不画假 K 线、不写 0.00%），文字写那天的日期', () => {
  const old = { ...cold, date: '2026-12-22', time: '2026-12-22 15:00:03', trading: false, feed: 'closed' }
  assert.equal(noTrade(old), true)
  assert.deepEqual(noTradeNote(old, day), { price: '12-22 没有成交，价格是前一次收盘', chart: '12-22 没有成交，没有分时' })
  assert.deepEqual(noTradeNote({ ...old, halted: true }, day), { price: '12-22 停牌，价格是前一次收盘', chart: '12-22 停牌，没有分时' })
  assert.equal(statusView(old, 'connected', 0, day).text, '已收盘 · 最后快照 12-22 15:00:03')
  assert.equal(noTradeNote(cold, day).chart, '今天还没有成交，成交后显示分时')
  assert.equal(noTradeNote({ ...cold, time: `${day} 15:00:03` }, day).chart, '今天没有成交，没有分时', '收盘后不再写“还没有”')
  assert.equal(noTradeNote({ ...cold, halted: true }, day).chart, '今天停牌，没有分时')
})

test('零成交：不画行情源给的今天的占位分钟 K，前几天的保留', () => {
  const bars = [{ label: '2026-12-22 15:00', c: 1.141, v: 300 }, { label: '2026-12-23 09:35', c: 1.141, v: 0 }]
  assert.deepEqual(withoutDay(bars, day), [bars[0]])
  assert.equal(withoutDay(bars, ''), bars)
})

test('零成交：左栏涨跌写“无成交”，不计入汇总', () => {
  quoteStore.apply({ ...cold, full: true }, 1000)
  const html = ReactDOMServer.renderToStaticMarkup(h(WatchList, {
    groups: [{ key: 'watch', items: [{ kind: 'fund', code: '160105', name: '南方积配LOF' }] }], cat: 'watch', onCat: () => {}, current: null, onOpen: () => {}, flags: new Map(), watchedReady: true, holdOff: false, onWatchAdded: () => {},
    funds: { watched: [], infoCount: 0, configured: true, error: '', running: false, add: async () => true, remove: async () => true, sync: () => {}, search: async () => [] },
  }))
  assert.match(html, /1\.141/)
  assert.match(html, /无成交/)
  assert.doesNotMatch(html, /0\.00%/)
  assert.match(html, /0\/1/)
})

test('零成交：汇总不算这一只（不当成 0.00% 拉低平均），有成交后算进去', () => {
  assert.equal(summaryPct(cold, day), null)
  assert.equal(summaryPct({ ...cold, open: 1.13, volume: 100, price: 1.149 }, day)?.toFixed(4), '0.0070')
})
