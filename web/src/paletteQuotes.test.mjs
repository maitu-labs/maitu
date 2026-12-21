import assert from 'node:assert/strict'
import test from 'node:test'
import { aShareQuotes, cryptoQuotes, paletteQuoteKey, paletteQuoteRequest, paletteQuoteText } from './paletteQuotes.ts'

const sec = (kind, code) => ({ section: '证券', sec: { kind, code } })

test('v7-W2：只给证券组前 6 条取价；指数、场外基金、美股不取', () => {
  const entries = [
    { section: '页面', sec: undefined },
    sec('stock', '600519'), sec('index', '000001'), sec('fund', '510300'), sec('ofund', '110011'), sec('us', 'BABA'), sec('crypto', 'BTCUSDT'),
    sec('stock', '000001'),
  ]
  const a = (...list) => list.map(([kind, code]) => ({ kind, code }))
  assert.deepEqual(paletteQuoteRequest(entries), { a: a(['stock', '600519'], ['fund', '510300']), crypto: ['BTCUSDT'] })
  // 第 7 条之后不取
  assert.deepEqual(paletteQuoteRequest(entries, 7), { a: a(['stock', '600519'], ['fund', '510300'], ['stock', '000001']), crypto: ['BTCUSDT'] })
  // 没有 sec 的证券行（“加入关注并打开”）跳过
  assert.deepEqual(paletteQuoteRequest([{ section: '证券' }, sec('stock', '600519'), sec('stock', '600519')]), { a: a(['stock', '600519']), crypto: [] })
})

test('v7-W2：A 股结果按请求时的类别记键，取不到价的不记', () => {
  const got = aShareQuotes([{ kind: 'stock', code: '600519' }, { kind: 'fund', code: '510300' }, { kind: 'stock', code: '000002' }],
    { 600519: { price: 1500.5, changePct: 1.234 }, 510300: { price: 4.076, changePct: -0.3 }, '000002': { price: 0, changePct: 0 } })
  assert.deepEqual(got, { 'stock:600519': { price: 1500.5, pct: 1.234 }, 'fund:510300': { price: 4.076, pct: -0.3 } })
  assert.equal(got[paletteQuoteKey('index', '600519')], undefined)
})

test('v7-W2：加密只留请求的交易对，没有实时快照的不记', () => {
  const got = cryptoQuotes(['BTCUSDT', 'ETHUSDT'], [
    { symbol: 'BTCUSDT', tick: { price: 97000.5, pct24h: 2.5 } },
    { symbol: 'ETHUSDT', tick: null },
    { symbol: 'SOLUSDT', tick: { price: 200, pct24h: 1 } },
  ])
  assert.deepEqual(got, { 'crypto:BTCUSDT': { price: 97000.5, pct: 2.5 } })
})

test('v7-W2：行内文字——股票 2 位、ETF 3 位、加密按交易对并注明 24h', () => {
  assert.deepEqual(paletteQuoteText('stock', '600519', { price: 1500.5, pct: 1.234 }), { price: '1500.50', pct: '+1.23%', dir: 'up' })
  assert.deepEqual(paletteQuoteText('fund', '510300', { price: 4.076, pct: -0.3 }), { price: '4.076', pct: '−0.30%', dir: 'down' })
  assert.deepEqual(paletteQuoteText('stock', '600000', { price: 10, pct: 0.001 }), { price: '10.00', pct: '0.00%', dir: 'flat' })
  assert.deepEqual(paletteQuoteText('stock', '600000', { price: 10, pct: null }), { price: '10.00', pct: '', dir: 'flat' })
  assert.deepEqual(paletteQuoteText('crypto', 'BTCUSDT', { price: 97000.5, pct: 2.5 }), { price: '$97,000.50', pct: '+2.50% · 24h', dir: 'up' })
})
