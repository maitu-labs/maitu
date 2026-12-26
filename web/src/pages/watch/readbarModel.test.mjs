import '../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { patternLabel, readbarAsOfText, recentRows, regimeLabel, scoreChips } from './readbarModel.ts'

const { ReadbarView } = await import('./tabs/ReadbarTab.tsx')

const candle = (patch = {}) => ({
  date: '2026-12-11', open: 10, high: 11, low: 9.9, close: 10.9, volume: 1e6, direction: 'bull',
  bodyPct: 81.8, upperWickPct: 9.1, lowerWickPct: 9.1, closePosPct: 90.9, rangeAtr: 1.9, rangePct: 11, changePct: 9.0,
  gapPct: 0, prevHigh: 10.2, prevLow: 9.8, closedAbovePrevHigh: true, closedBelowPrevLow: false, pattern: 'BULLISH_MARUBOZU', relVol: 1.85,
  ...patch,
})

test('pattern and regime labels; unknown values stay empty', () => {
  assert.equal(patternLabel('HAMMER'), '锤头线')
  assert.equal(patternLabel('NONE'), '')
  assert.equal(patternLabel(undefined), '')
  assert.equal(patternLabel('WHATEVER'), '')
  assert.equal(regimeLabel('TREND_UP'), '上升趋势')
  assert.equal(regimeLabel(''), '')
})

test('recent rows go newest first and leave missing cells empty instead of 0', () => {
  const rows = recentRows([
    candle({ date: '2026-12-10', direction: undefined, open: null, high: null, low: null, bodyPct: null, closePosPct: null, relVol: null, pattern: '', closedAbovePrevHigh: null, changePct: -1.234 }),
    candle({ limitUp: true, oneWord: true, closePosPct: null, pattern: 'FLAT' }),
  ])
  assert.equal(rows[0].date, '12-11')
  assert.equal(rows[0].note, '一字涨停、收破前高')
  assert.equal(rows[0].closePos, '')
  assert.equal(rows[0].pattern, '一字线')
  assert.deepEqual([rows[1].dir, rows[1].closePos, rows[1].relVol, rows[1].pattern, rows[1].change], ['', '', '', '', '−1.23%'])
  assert.equal(rows[1].note, '缺开高低')
  assert.deepEqual(recentRows(null), [])
})

test('score chips carry each factor score and reasons for the hover', () => {
  const chips = scoreChips({ total: 52, complete: false, factors: [
    { key: 'trend', name: '趋势', score: 20, max: 20, reasons: ['EMA20 在 EMA50 上方 +7', '收盘在 EMA20 上方 +6'] },
    { key: 'volume', name: '量能', score: 6, max: 20, reasons: ['阳线，但相对成交量缺失，按低于均量计 +6'], missing: true },
  ] })
  assert.deepEqual(chips.map((c) => c.tone), ['high', 'low'])
  assert.equal(chips[0].tip, '趋势 20/20：EMA20 在 EMA50 上方 +7；收盘在 EMA20 上方 +6')
  assert.match(chips[1].tip, /（有输入缺失）$/)
  assert.deepEqual(scoreChips(null), [])
})

test('as-of text says which day was read and whether today is still open', () => {
  assert.equal(readbarAsOfText({ asOf: '2026-12-11', pending: false, stale: false }), '2026-12-11 收盘')
  assert.equal(readbarAsOfText({ asOf: '2026-12-11', pending: true, stale: false }), '2026-12-11 收盘；今天盘中这根还没收盘，不参与')
  assert.equal(readbarAsOfText({ asOf: '', pending: true, stale: false }), '')
})

const data = (patch = {}) => ({
  code: '600519', kind: 'stock', name: '贵州茅台', asOf: '2026-12-11', pending: true, stale: false,
  reading: { candle: candle(), recent: { candles: [candle({ date: '2026-12-10' }), candle()], bull: 2, bear: 0, flat: 0, unknown: 0, changePct: 12 } },
  facts: [{ id: 'F1', label: 'K 线｜收盘在当日振幅中的位置', value: 90.9, unit: '%', asOf: '2026-12-11', source: '本地日线' }],
  notes: ['K 线读盘只用已收盘的日 K（截至 2026-12-11）：今天盘中这根还没收盘，不参与'],
  lines: ['阳线，收在全天振幅的 90.9% 高位[F1]。', '<b>不该渲染成标签</b>。'],
  ...patch,
})

test('readbar view renders cited lines, the recent table and escapes text', () => {
  const html = ReactDOMServer.renderToStaticMarkup(React.createElement(ReadbarView, { data: data() }))
  assert.match(html, /data-ux-block="readbar"/)
  assert.match(html, /2026-12-11 收盘；今天盘中这根还没收盘/)
  assert.match(html, /最近 2 个交易日/)
  assert.match(html, /光头光脚阳线/)
  assert.match(html, /1\.85 倍/)
  assert.doesNotMatch(html, /<b>不该渲染成标签<\/b>/)
  assert.match(html, /不构成买卖建议/)
})

test('readbar view states: loading, error, no daily bars', () => {
  const r = (props) => ReactDOMServer.renderToStaticMarkup(React.createElement(ReadbarView, props))
  assert.match(r({ data: null }), /正在读最近一根已收盘的日 K/)
  assert.match(r({ data: null, error: new Error('x') }), /暂时读不到/)
  assert.match(r({ data: data({ reading: null, lines: [] }) }), /本地还没有这只证券的日线/)
  const bse = r({ data: data({ kind: 'stock', code: '920121', reading: null, lines: [] }) })
  assert.match(bse, /内置数据源没有北交所的历史日线，可以<a[^>]*>自己导入<\/a>/)
  assert.doesNotMatch(bse, /自动向行情源补齐/)
})
