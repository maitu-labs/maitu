import '../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

const { SaleSummary } = await import('./SaleSummary.tsx')

test('窄屏统计网格允许收缩，保存后的账户刷新只在当前编辑器仍在时执行', () => {
  const source = readFileSync(new URL('./SimJournal.tsx', import.meta.url), 'utf8')
  assert.match(source, /data-ux-block="review-journal"[\s\S]*?grid grid-cols-1/)
  assert.match(source, /await api\.updateSimReview[\s\S]*?if \(!task\.current\(\)\) return\s+onSaved\(\)/)
})
const order = { id: 8, kind: 'fund', code: '510300', fillDate: '2026-12-15', qty: 200, side: 'sell', status: 'filled' }
const info = { pnl: 8.75, holdDays: 2.25, move: { days: 5, to: '2026-12-22', stock: 0.012, bench: 0.02 } }
const render = (sale, row = order, loading = false) => renderToStaticMarkup(React.createElement(SaleSummary, { name: '沪深300ETF', order: row, sale, loading }))

test('实际净额和卖后相对表现分列，盈亏方向可以不同', () => {
  const html = render(info)
  assert.match(html, /沪深300ETF 510300.*2026-12-15 卖出 200 份/)
  assert.match(html, /本笔净赚 8.75 元.*平均持有 2.25 个交易日/)
  assert.match(html, /2026-12-22.*\+1.20%.*沪深300 \+2.00%.*跑输 0.80 个百分点/)
  assert.match(render({ ...info, pnl: -15, move: { ...info.move, stock: 0.03 } }), /本笔净亏 15.00 元.*跑赢 1.00 个百分点/)
})

test('买单与未成交不显示，未满、缺数据或读取失败时不填零', () => {
  assert.equal(render(info, { ...order, side: 'buy' }), '')
  assert.equal(render(info, { ...order, status: 'pending' }), '')
  assert.match(render(undefined, order, true), /正在核对/)
  assert.match(render(undefined), /暂时无法核对/)
  const young = render({ ...info, move: { days: 4 } })
  assert.match(young, /本笔净赚 8.75 元.*已过 4\/5 个交易日/)
  const missing = render({ ...info, move: { days: 5, note: '2026-12-18 停牌或缺少日线' } })
  assert.match(missing, /12-18 停牌或缺少日线/)
  assert.doesNotMatch(young + missing, /%|跑赢|跑输|持平/)
})
