import '../../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

const { RebalanceTable } = await import('./RebalanceTable.tsx')
const row = { decision: '2026-11-30', exec: '2026-12-01', blockedBuys: [], blockedSells: [], turnover: 0.5, cost: 0.001, universe: 219,
  picks: [{ code: '002432', name: '九安医疗', industry: '医疗器械', score: 84.2, weight: 0.1 }] }
const rows = [{ ...row, decision: '2026-10-30', exec: '2026-11-02', picks: [] }, row]
const render = (open, preset) => renderToStaticMarkup(React.createElement(RebalanceTable, { rows, preset, open, onOpen() {} }))

test('名单只在选中期下方跨行展开，日期、名次或得分跟随该期', () => {
  const html = render(row.decision, true)
  assert.match(html, /aria-expanded="true"[^]*?<\/tr><tr><td colSpan="7"[^]*?决策日 2026-11-30 · 成交日 2026-12-01[^]*?九安医疗[^]*?002432[^]*?第 1 名 · 医疗器械 · 10.0%[^]*?2026-10-30/)
  assert.doesNotMatch(html, /得分/)
  assert.match(render(row.decision, false), /得分 84.2/)
  assert.doesNotMatch(render('', true), /九安医疗|colSpan/)
})
