import './test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

const { OvernightDetails, OvernightFacts } = await import('./OvernightDetails.tsx')
const info = { from: '2026-12-24T15:00:00+08:00', cutoff: '2026-12-25T09:30:00+08:00', open: '2026-12-25T09:30:00+08:00', base: '2026-12-23' }
const facts = (fields) => renderToStaticMarkup(React.createElement(OvernightFacts, { data: { ...info, ...fields }, recent: true }))

test('只在点击后挂载抽屉，今日和研究共用入口', () => {
  for (const recent of [true, false]) {
    const html = renderToStaticMarkup(React.createElement(OvernightDetails, { recent }))
    assert.match(html, recent ? /上次开盘前/ : /看我的 A 股/)
    assert.doesNotMatch(html, /dialog class=|正在读取/)
  }
})
test('无新场次、未定稿和两源不合均不拼出涨跌', () => {
  assert.match(facts({}), /没有新的美股收盘/)
  assert.match(facts({ sessions: ['2026-12-24'] }), /收盘日线待齐/)
  const mismatch = facts({ sessions: ['2026-12-24'], mismatch: '2026-12-24' })
  assert.match(mismatch, /两源收盘价待核对/)
  assert.doesNotMatch(mismatch, /0.00%|VIX|US10Y/)
})
test('累计和最后一场可相反，单位和快讯链接各自保留', () => {
  const html = facts({ sessions: ['2026-12-24', '2026-12-28'], ndx: { change: -2, last: 1, source: '美股日线' },
    us10y: { change: 3 }, vix: { change: -0.5 }, news: [{ id: 'a/b', ts: 1, title: '消息' }] })
  for (const s of ['累计 -2.00%', '最后一场 +1.00%', '+3.0 基点', '-0.50 点', '#/news/a%2Fb?category=all']) assert.ok(html.includes(s), s)
})
