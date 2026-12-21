import assert from 'node:assert/strict'
import test from 'node:test'
import { targetCategory, targetLink } from './notesTargets.ts'
import { resolveHash } from './navigationModel.ts'

test('note targets are grouped by kind', () => {
  assert.equal(targetCategory('stock:600519'), 'security')
  assert.equal(targetCategory('ofund:000001'), 'security')
  assert.equal(targetCategory('pm:some-event'), 'pm')
  assert.equal(targetCategory('portfolio:3'), 'portfolio')
  assert.equal(targetCategory('market'), 'general')
})

test('portfolio notes link straight to that portfolio (V15 target portfolios at #/portfolio/plans)', () => {
  const link = targetLink('portfolio:3')
  assert.equal(link.href, '#/portfolio/plans?id=3')
  assert.equal(link.label, '组合 #3')
  const route = resolveHash(link.href)
  assert.equal(route.page, 'portfolio')
  assert.equal(new URLSearchParams(route.query).get('id'), '3')
  assert.equal(targetLink('portfolio:').href, '#/portfolio/plans', 'a malformed id still opens the portfolio list')
})

test('security and Polymarket notes use the new canonical routes', () => {
  assert.equal(targetLink('stock:600519').href, '#/watch?kind=stock&code=600519')
  assert.equal(resolveHash(targetLink('fund:510300').href).page, 'quote')
  assert.equal(targetLink('ofund:000001').label, '场外基金 000001')
  const pm = targetLink('pm:will-x-happen')
  assert.equal(pm.href, '#/markets/predict/will-x-happen')
  assert.deepEqual(resolveHash(pm.href).rest, ['will-x-happen'])
  assert.equal(targetLink('market'), null)
  assert.equal(targetLink('stock:'), null)
})

test('v5 W9: the empty-state template only has headings for the owner to fill, no numbers', async () => {
  const { NOTE_TEMPLATE } = await import('./notesTargets.ts')
  assert.equal(NOTE_TEMPLATE.target, 'general')
  assert.match(NOTE_TEMPLATE.content, /买入理由/)
  assert.match(NOTE_TEMPLATE.content, /卖出条件/)
  assert.doesNotMatch(NOTE_TEMPLATE.content, /\d/)
})

test('v5 W11：美股笔记（us:<代码>）归“证券”，链接打开美股页', () => {
  assert.equal(targetCategory('us:AAPL'), 'security')
  assert.deepEqual(targetLink('us:AAPL'), { href: '#/us?code=AAPL', label: '美股 AAPL' })
  assert.deepEqual(targetLink('us:BRK.B'), { href: '#/us?code=BRK.B', label: '美股 BRK.B' })
  assert.equal(targetLink('us:'), null)
})

// v8-G2：加密页下方“笔记”绑定 crypto:<交易对>，不带交易所；笔记页算“证券”，链接回到加密页并选中这个交易对。
test('v8-G2: crypto notes are securities and link back to the crypto page with the pair selected', () => {
  assert.equal(targetCategory('crypto:BTCUSDT'), 'security')
  const link = targetLink('crypto:BTCUSDT')
  assert.equal(link.label, '加密 BTC/USDT')
  const route = resolveHash(link.href)
  assert.equal(route.page, 'crypto')
  assert.equal(new URLSearchParams(route.query).get('symbol'), 'BTCUSDT')
  assert.equal(new URLSearchParams(route.query).get('venue'), null, 'no venue: the same note follows the pair across exchanges')
  assert.equal(targetLink('crypto:'), null)
})

test('v8-G2: the note binding picker can find configured crypto pairs', async () => {
  const { cryptoNoteHits } = await import('./notesTargets.ts')
  const pairs = ['BTCUSDT', 'ETHUSDT', 'ETHBTC', 'SOLUSDT']
  assert.deepEqual(cryptoNoteHits('eth', pairs), ['ETHUSDT', 'ETHBTC'])
  assert.deepEqual(cryptoNoteHits('btc', pairs), ['BTCUSDT', 'ETHBTC'], 'prefix matches first')
  assert.deepEqual(cryptoNoteHits('BTC/USDT', pairs), ['BTCUSDT'])
  assert.deepEqual(cryptoNoteHits('600519', pairs), [])
  assert.deepEqual(cryptoNoteHits('  ', pairs), [])
  assert.deepEqual(cryptoNoteHits('usdt', pairs, 2).length, 2)
})
