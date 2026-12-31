import '../../test/registerTsx.mjs'
import assert from 'node:assert/strict'
import test from 'node:test'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { speedFrame, speedRows, rankSpeed, rowSpeed, speedWindow } from './speed.ts'

const { MyDayItem } = await import('./MyDayPanel.tsx')
const { MarketStrip } = await import('./MarketStrip.tsx')
const day = '2026-12-31'
const row = { code: '300454', kind: 'stock', name: '深信服', price: 205.99, pct: 0.1566, quoteTime: day + ' 14:55:02', group: 'watch', sev: 1, reasons: [] }
const quote = (kind, five) => ({ ...row, kind, time: row.quoteTime, speed: { at: '14:55:00', from: '14:36', five } })
const frame = (prev, sec, five) => speedFrame(prev, 5, [quote('stock', five), quote('fund', 0)], day + 'T14:55:' + sec + '+08:00')

test('不同类型同码不串，推送只更新数字，满 30 秒或点选时再排，缺数放最后', () => {
  assert.deepEqual(['30', '5', '1', null].map(speedWindow), [30, 5, 0, 0])
  const rows = [{ ...row, kind: 'fund' }, { ...row, kind: 'missing' }, row]
  const order = f => speedRows(rows, f.order).map(r => r.kind)
  const first = frame(null, '00', 0.04)
  const next = frame(first, '29', -0.02)
  assert.deepEqual(order(next), ['stock', 'fund', 'missing'])
  assert.equal(rowSpeed(row, 5, next).change, -0.02)
  assert.deepEqual(order(rankSpeed(next, 5)), ['fund', 'stock', 'missing'])
  assert.deepEqual(order(frame(next, '30', -0.02)), ['fund', 'stock', 'missing'])
  assert.equal(frame(next, '01', 0.02), next)
  const missing = speedFrame(next, 5, [], day + 'T14:55:31+08:00')
  assert.equal(rowSpeed(row, 5, missing).change, undefined)
})

test('日涨跌仍在，零涨速、积累中、停牌、待核、断流与跨日各有区分', () => {
  const f = frame(null, '03', 0)
  const render = (n, data = f) => renderToStaticMarkup(React.createElement(MyDayItem, { row, today: day, blankDay: '', speed: rowSpeed(row, n, data) }))
  assert.match(render(5), /15\.66%.*5 分.*0\.00%/)
  assert.match(render(30), /30 分.*—.*从 14:36 开始有数/)
  assert.doesNotMatch(render(0), /myday-speed/)
  assert.match(render(5, null), /5 分.*—/)
  for (const change of [{ quoteNote: '报价待核' }, { quoteNote: '停牌' }, { noTrade: true }, { quoteTime: '2026-12-30 14:55:00' }]) {
    assert.equal(rowSpeed({ ...row, ...change }, 5, f).change, null)
  }
})

test('手机收起其余指数，主指数按代码识别，保留看盘链接', () => {
  const indices = ['399001', '000300', '000001', '399006', '000688', '899050'].map(code => ({ code, name: code, price: 10, pct: 0, spark: [] }))
  const html = renderToStaticMarkup(React.createElement(MarketStrip, { today: day, data: { indices } }))
  assert.equal(html.match(/class="idx-extra"/g).length, 4)
  assert.match(html, /aria-expanded="false"[^>]*>其余 4 个指数/)
  assert.match(html, /<div title="000300 .*?idx-link/)
  assert.match(html, /<div title="000001 .*?idx-link/)
})
