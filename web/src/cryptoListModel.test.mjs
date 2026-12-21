import assert from 'node:assert/strict'
import test from 'node:test'
import {
  chartState, fmtPairPrice, fmtTurnover, followAdd, followMove, followRemove, keyLevels, normalizeQuery, pairLabel, pairQuote, priceDigits,
  isPeggedStable, quickAddCandidates, splitPair, submitTarget, undoFollow, CRYPTO_BACKFILL_KEY, markCryptoBackfill, takeCryptoBackfill,
} from './cryptoListModel.ts'

const item = (symbol, extra = {}) => {
  const p = splitPair(symbol)
  return { symbol, base: p.base, quote: p.quote, last: null, open24h: null, high24h: null, low24h: null, quoteVolume24h: null, pct24h: null, followed: false, ...extra }
}

test('pairs split on the same quote suffixes as the backend', () => {
  assert.deepEqual(splitPair('BTCUSDT'), { base: 'BTC', quote: 'USDT' })
  assert.deepEqual(splitPair('ETHBTC'), { base: 'ETH', quote: 'BTC' })
  assert.deepEqual(splitPair('SOLUSDC'), { base: 'SOL', quote: 'USDC' })
  assert.equal(splitPair('USDT'), null)
  assert.equal(pairLabel('DOGEUSDT'), 'DOGE/USDT')
  assert.equal(pairLabel('WEIRD'), 'WEIRD')
})

// v5 F2（复评 P2-2）：低价币按量级保留 5 位有效数字，DOGE 0.05 不再写成“$0.05”；小数位固定，看得出跳动。
test('price digits follow the price magnitude (5 significant digits below 1)', () => {
  assert.equal(priceDigits(91234.5), 2)
  assert.equal(priceDigits(150), 2)
  assert.equal(priceDigits(2.5), 4)
  assert.equal(priceDigits(0.5), 5)
  assert.equal(priceDigits(0.1), 5)
  assert.equal(priceDigits(0.0999), 6)
  assert.equal(priceDigits(0.05), 6)
  assert.equal(priceDigits(0.00001234), 9)
  assert.equal(priceDigits(1e-12), 10, 'capped')
  assert.equal(priceDigits(0), 2)
  assert.equal(priceDigits(Number.NaN), 2)
  assert.equal(fmtPairPrice(0.05, 'USDT'), '$0.050000')
  assert.equal(fmtPairPrice(0.050123, 'USDT'), '$0.050123')
  assert.equal(fmtPairPrice(0.00001234, 'USDT'), '$0.000012340')
})

test('prices and turnover format from interface values only', () => {
  assert.equal(fmtPairPrice(91234.567, 'USDT'), '$91,234.57')
  assert.equal(fmtPairPrice(0.123456, 'USDT'), '$0.12346')
  assert.equal(fmtPairPrice(0.0331, 'BTC'), '0.033100 BTC')
  assert.equal(fmtPairPrice(2.1, 'USDT'), '$2.1000', 'fixed digits: trailing zeros kept')
  assert.equal(fmtPairPrice(null, 'USDT'), '')
  assert.equal(fmtPairPrice(0, 'USDT'), '')
  assert.equal(fmtTurnover(1.2346e9, 'USDT'), '12.35 亿 USDT')
  assert.equal(fmtTurnover(56789, 'USDT'), '5.68 万 USDT')
  assert.equal(fmtTurnover(null, 'USDT'), '')
})

test('follow list keeps at least one symbol and undoes only the step taken', () => {
  assert.deepEqual(followAdd(['BTCUSDT'], 'DOGEUSDT'), ['BTCUSDT', 'DOGEUSDT'])
  assert.deepEqual(followAdd(['BTCUSDT'], 'BTCUSDT'), ['BTCUSDT'])
  assert.deepEqual(followRemove(['BTCUSDT', 'ETHUSDT'], 'BTCUSDT'), ['ETHUSDT'])
  assert.equal(followRemove(['BTCUSDT'], 'BTCUSDT'), null)
  assert.deepEqual(followMove(['A', 'B', 'C'], 'C', 'A'), ['C', 'A', 'B'])
  // 连加两个再撤第一个：只去掉第一个。
  assert.deepEqual(undoFollow(['BTCUSDT', 'DOGEUSDT', 'SOLUSDT'], { kind: 'add', symbol: 'DOGEUSDT' }), ['BTCUSDT', 'SOLUSDT'])
  // 撤销取消关注：放回原来的位置。
  assert.deepEqual(undoFollow(['BTCUSDT', 'SOLUSDT'], { kind: 'remove', symbol: 'ETHUSDT', index: 1 }), ['BTCUSDT', 'ETHUSDT', 'SOLUSDT'])
  assert.deepEqual(undoFollow(['BTCUSDT'], { kind: 'add', symbol: 'BTCUSDT' }), ['BTCUSDT'], 'never undo into an empty list')
})

test('quick add takes the top 8 unfollowed pairs by 24h turnover, skipping dollar-pegged stablecoins', () => {
  const items = Array.from({ length: 12 }, (_, i) => item(`C${i}USDT`, { quoteVolume24h: (i + 1) * 1e6 }))
  items.push(item('NOVOLUSDT'))
  items.push(item('USDCUSDT', { quoteVolume24h: 9e9, high24h: 1.0004, low24h: 0.9996 }))
  items.push(item('BTCUSDC', { quoteVolume24h: 8e9, high24h: 92000, low24h: 89000 }))
  const top = quickAddCandidates(items, ['C11USDT'])
  assert.equal(top.length, 8)
  assert.equal(top[0].symbol, 'BTCUSDC')
  assert.equal(top[1].symbol, 'C10USDT')
  assert.ok(!top.some((it) => it.symbol === 'C11USDT' || it.symbol === 'NOVOLUSDT' || it.symbol === 'USDCUSDT'))
  assert.equal(isPeggedStable(item('ETHBTC', { high24h: 1.01, low24h: 0.99 })), false, 'only dollar quotes count as pegged')
})

test('row quote prefers live ticks, then the exchange ticker, then local closes, never mixing sources', () => {
  const ex = item('BTCUSDT', { last: 90000, pct24h: 1.5 })
  const snap = { symbol: 'BTCUSDT', points: [], tick: { symbol: 'BTCUSDT', price: 89000, source: '本地', time: '', pct24h: -0.5 } }
  assert.deepEqual(pairQuote({ symbol: 'BTCUSDT', price: 91000, source: 'binance', time: '', pct24h: 2 }, ex, snap), { price: 91000, change: 2, source: 'live' })
  assert.deepEqual(pairQuote(null, ex, snap), { price: 90000, change: 1.5, source: 'exchange' })
  assert.deepEqual(pairQuote(null, null, snap), { price: 89000, change: -0.5, source: 'local' })
  assert.deepEqual(pairQuote(null, null, null), { price: null, change: null, source: null })
})

test('key levels list only values the exchange returned', () => {
  assert.deepEqual(keyLevels(null), [])
  const levels = keyLevels(item('BTCUSDT', { high24h: 92000, low24h: 89000, quoteVolume24h: 9e9 }))
  assert.deepEqual(levels.map((l) => l.key), ['high', 'low', 'turnover'])
  assert.equal(levels[0].value, '$92,000.00')
})

test('chart shows “backfilling” only for a pair with no local archive while sync runs', () => {
  const cov = [{ symbol: 'BTCUSDT', interval: '1h', count: 100, first: 0, last: 0, source: 'binance' }]
  assert.equal(chartState(10, 'DOGEUSDT', cov, true), 'ready')
  assert.equal(chartState(0, 'DOGEUSDT', cov, true), 'backfilling')
  assert.equal(chartState(0, 'DOGEUSDT', cov, false), 'empty')
  assert.equal(chartState(0, 'BTCUSDT', cov, true), 'empty')
})

test('search submit opens the exact pair first', () => {
  const items = [item('DOGEBTC'), item('DOGEUSDT'), item('DOGSUSDT')]
  assert.equal(normalizeQuery(' doge/usdt '), 'DOGEUSDT')
  assert.equal(submitTarget(items, 'doge-usdt').symbol, 'DOGEUSDT')
  assert.equal(submitTarget(items, 'doge').symbol, 'DOGEUSDT')
  assert.equal(submitTarget(items.slice(0, 1), 'doge').symbol, 'DOGEBTC')
  assert.equal(submitTarget([], 'doge'), null)
  assert.equal(submitTarget(items, '  '), null)
})

test('v5 W11：⌘K 加入关注后留下的回填提示，只有关注列表里有它时才取走', () => {
  const store = new Map()
  const fake = { getItem: (k) => store.get(k) ?? null, setItem: (k, v) => store.set(k, String(v)), removeItem: (k) => store.delete(k) }
  const saved = Object.getOwnPropertyDescriptor(globalThis, 'sessionStorage')
  Object.defineProperty(globalThis, 'sessionStorage', { value: fake, configurable: true })
  try {
    assert.equal(takeCryptoBackfill(['BTCUSDT']), '')
    markCryptoBackfill('DOGEUSDT')
    assert.equal(store.get(CRYPTO_BACKFILL_KEY), 'DOGEUSDT')
    assert.equal(takeCryptoBackfill(['BTCUSDT']), '', 'stale list: keep the hint for the next refresh')
    assert.equal(store.has(CRYPTO_BACKFILL_KEY), true)
    assert.equal(takeCryptoBackfill(['BTCUSDT', 'DOGEUSDT']), 'DOGEUSDT')
    assert.equal(store.has(CRYPTO_BACKFILL_KEY), false, 'taken once')
    assert.equal(takeCryptoBackfill(['DOGEUSDT']), '')
  } finally {
    if (saved) Object.defineProperty(globalThis, 'sessionStorage', saved)
    else delete globalThis.sessionStorage
  }
})
