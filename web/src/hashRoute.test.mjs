import assert from 'node:assert/strict'
import test from 'node:test'
import { hashPage, patchHashQuery, replaceHashQuery } from './hashRoute.ts'

test('hashPage normalizes empty hashes and legacy aliases', () => {
  assert.equal(hashPage(''), 'overview')
  assert.equal(hashPage('#/'), 'overview')
  assert.equal(hashPage('#/market?tab=trend'), 'overview')
  assert.equal(hashPage('#/backtest?workbench=custom'), 'strategy-new', 'v6-W7: the old backtest page redirects')
  assert.equal(hashPage('#/quote/stock/600519'), 'quote')
  assert.equal(hashPage('#/today?tab=brief'), 'overview')
  assert.equal(hashPage('#/strategy/backtest?workbench=custom'), 'strategy-new')
  assert.equal(hashPage('#/strategy/backtest?workbench=lab'), 'strategy-tools')
  assert.equal(hashPage('#/watch/stock/600519'), 'quote')
})

test('patchHashQuery sets, overrides and deletes params while keeping the rest', () => {
  assert.equal(patchHashQuery('#/today', 'overview', { tab: 'trend' }), '#/today?tab=trend')
  assert.equal(patchHashQuery('', 'overview', { tab: 'brief' }), '#/today?tab=brief')
  assert.equal(patchHashQuery('#/today?date=2026-01-02&tab=brief', 'overview', { tab: 'model' }), '#/today?date=2026-01-02&tab=model')
  assert.equal(patchHashQuery('#/today?tab=brief&sync=12', 'overview', { tab: null, sync: null }), '#/today')
  assert.equal(patchHashQuery('#/market?tab=brief', 'overview', { tab: 'trend' }), '#/today?tab=trend', 'legacy hashes are rewritten to the canonical route')
  assert.equal(patchHashQuery('#/overview?tab=brief', 'overview', { sync: '3' }), '#/today?tab=brief&sync=3')
})

test('advanced tools switch keeps the canonical strategy tools route', () => {
  assert.equal(patchHashQuery('#/strategy/tools?tool=lab', 'strategy-tools', { tool: 'combo' }), '#/strategy/tools?tool=combo')
  // 旧书签先跳到新位置，再改参数
  assert.equal(patchHashQuery('#/strategy/backtest?workbench=lab', 'strategy-tools', { tool: 'combo' }), '#/strategy/tools?tool=combo')
})

test('patching a hash of another page starts from an empty query', () => {
  assert.equal(patchHashQuery('#/screener?x=1', 'portfolio', { id: '3' }), '#/portfolio/plans?id=3')
  assert.equal(patchHashQuery('#/portfolio?id=2', 'portfolio', { id: '5' }), '#/portfolio/plans?id=5')
  assert.equal(patchHashQuery('#/portfolio?action=rebalance', 'sim', { action: null }), '#/portfolio')
})

test('replaceHashQuery only rewrites the current page and never adds history entries', () => {
  const calls = []
  globalThis.location = { hash: '#/today?tab=trend' }
  globalThis.history = { state: { k: 1 }, replaceState: (state, _title, url) => { calls.push([state, url]); globalThis.location.hash = url } }
  try {
    replaceHashQuery('overview', { tab: 'brief' })
    assert.deepEqual(calls, [[{ k: 1 }, '#/today?tab=brief']])
    replaceHashQuery('overview', { tab: 'brief' })
    assert.equal(calls.length, 1, 'unchanged hash is not rewritten')
    replaceHashQuery('portfolio', { id: '3' })
    assert.equal(calls.length, 1, 'another page is never rewritten')
  } finally {
    delete globalThis.location
    delete globalThis.history
  }
})
