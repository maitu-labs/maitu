import assert from 'node:assert/strict'
import test from 'node:test'
import { isRetiredVisit, readPaletteVisits, rememberPaletteVisit } from './paletteRoutes.ts'

function storage() {
  const values = new Map()
  return { getItem: (key) => values.get(key) ?? null, setItem: (key, value) => values.set(key, value) }
}

test('palette history ignores malformed localStorage records', () => {
  globalThis.localStorage = storage()
  localStorage.setItem('mt-recent-routes', '{bad')
  assert.deepEqual(readPaletteVisits(), [])
  rememberPaletteVisit({ href: '#/overview', title: '市场', detail: '工作区' })
  assert.equal(readPaletteVisits()[0].href, '#/overview')
})

test('palette links use the V7 canonical routes', async () => {
  const { cryptoHash, strategyHash } = await import('./paletteRoutes.ts')
  const { quoteHash } = await import('./quoteTargets.ts')
  assert.equal(cryptoHash('BTCUSDT'), '#/markets/crypto?symbol=BTCUSDT')
  assert.equal(strategyHash('cs:7'), '#/strategy/edit?key=cs%3A7')
  assert.equal(strategyHash('builtin:ma200'), '#/strategy/edit?key=builtin%3Ama200')
  assert.equal(quoteHash({ kind: 'stock', code: '600519' }), '#/watch?kind=stock&code=600519')
})

test('v6-W7：旧“策略回测”页的访问记录不再列出', () => {
  globalThis.localStorage = storage()
  rememberPaletteVisit({ href: '#/strategy/backtest', title: '策略回测', detail: '策略' })
  rememberPaletteVisit({ href: '#/strategy/library', title: '策略库', detail: '策略' })
  assert.deepEqual(readPaletteVisits().map((v) => v.href), ['#/strategy/library'])
  for (const href of ['#/backtest', '#/backtest?workbench=lab', '#/strategy/backtest?workbench=custom', '#/research/combo', '#/research/temperature-lab']) assert.ok(isRetiredVisit(href), href)
  for (const href of ['#/strategy/library', '#/strategy/signals', '#/strategy/tools?tool=lab', '#/research/valuation']) assert.ok(!isRetiredVisit(href), href)
})

test('v7-W2：旧证券访问记录的标题读出来是“名称 代码”', async () => {
  const { securityVisitTitle } = await import('./paletteRoutes.ts')
  assert.equal(securityVisitTitle('#/watch?kind=stock&code=600519', '600519 贵州茅台'), '贵州茅台 600519')
  assert.equal(securityVisitTitle('#/markets/crypto?symbol=BTCUSDT', 'BTCUSDT 比特币 Bitcoin'), '比特币 Bitcoin BTCUSDT')
  assert.equal(securityVisitTitle('#/watch?kind=stock&code=600519', '贵州茅台 600519'), '贵州茅台 600519')
  assert.equal(securityVisitTitle('#/watch?kind=stock&code=600519', '600519'), '600519')
  assert.equal(securityVisitTitle('#/strategy/library', '策略库'), '策略库')
  // 幂等：名称以代码开头的，读多少次都是“名称 代码”
  assert.equal(securityVisitTitle('#/us?code=ARM', 'ARM ARM Holdings'), 'ARM Holdings ARM')
  assert.equal(securityVisitTitle('#/us?code=ARM', 'ARM Holdings ARM'), 'ARM Holdings ARM')
  globalThis.localStorage = storage()
  rememberPaletteVisit({ href: '#/us?code=BABA', title: 'BABA 阿里巴巴', detail: '美股' })
  assert.equal(readPaletteVisits()[0].title, '阿里巴巴 BABA')
})
