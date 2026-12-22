import assert from 'node:assert/strict'
import test from 'node:test'
import { cryptoBottomTabs, parseUSBottomKey, pickBottomTab, usBottomTabs } from './bottomTabsModel.ts'

// v8-G2：美股、加密下方页签的顺序与“上次停留的页签这次不出现时退到第一个”。
test('v8-G2: US bottom tabs are 概况 / K 线读盘 / 笔记, with 概况 only when there is data', () => {
  assert.deepEqual(usBottomTabs({ overview: true }).map((t) => t.label), ['概况', 'K 线读盘', '笔记'])
  assert.deepEqual(usBottomTabs({ overview: false }).map((t) => t.key), ['readbar', 'notes'])
  assert.equal(parseUSBottomKey('overview'), 'overview')
  assert.equal(parseUSBottomKey('nope'), null)
})

test('v8-G2: crypto bottom tabs are 概况 / 合约指标 / 笔记 / 归档状态, 合约指标 only with perps on', () => {
  assert.deepEqual(cryptoBottomTabs({ overview: true, perp: true }).map((t) => t.label), ['概况', '合约指标', '笔记', '归档状态'])
  assert.deepEqual(cryptoBottomTabs({ overview: false, perp: false }).map((t) => t.key), ['notes', 'archive'])
  assert.ok(cryptoBottomTabs({ overview: true, perp: true }).length <= 4, 'plan 5.2: at most 4 crypto tabs')
})

test('v8-G2: the remembered tab wins when present, otherwise fall back to the first', () => {
  const tabs = usBottomTabs({ overview: true })
  assert.equal(pickBottomTab('notes', tabs), 'notes')
  assert.equal(pickBottomTab(null, tabs), 'overview', 'nothing remembered → first tab')
  assert.equal(pickBottomTab('overview', usBottomTabs({ overview: false })), 'readbar', 'remembered tab gone this time → first')
  assert.equal(pickBottomTab('perp', cryptoBottomTabs({ overview: true, perp: false })), 'overview')
  assert.equal(pickBottomTab('x', []), null)
})
