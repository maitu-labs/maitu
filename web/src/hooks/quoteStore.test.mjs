import assert from 'node:assert/strict'
import test from 'node:test'
import { createQuoteStore, isFullQuote, mergeQuote, quoteKey } from './quoteStoreCore.ts'

const full = (over = {}) => ({
  kind: 'stock', code: '600519', name: '贵州茅台', price: 1500, preClose: 1490, open: 1495, high: 1505, low: 1488,
  change: 10, changePct: 0.0067, volume: 1e6, amount: 1.5e9, date: '2026-12-10', time: '2026-12-10 10:42:15',
  trading: true, source: 'tdx', bids: [{ price: 1499.9, vol: 12 }], asks: [{ price: 1500.1, vol: 3 }], recvAt: 1000, feed: 'live', seq: 5, ...over,
})

test('full detection: delta first frame, stock_quote and REST are full; other delta frames are not', () => {
  assert.equal(isFullQuote({ ...full(), full: true }), true)
  assert.equal(isFullQuote(full()), true)
  assert.equal(isFullQuote({ kind: 'stock', code: '600519', price: 1501, seq: 6, recvAt: 2000, feed: 'live' }), false)
  assert.equal(isFullQuote({ ...full(), full: false }), false)
})

test('delta merge keeps untouched fields and replaces changed ones', () => {
  const base = mergeQuote(undefined, { ...full(), full: true }, 1100)
  assert.equal(base.price, 1500)
  assert.equal(base.arrivedAt, 1100)
  assert.equal('full' in base, false)
  const next = mergeQuote(base, { kind: 'stock', code: '600519', price: 1501, volume: 1.1e6, seq: 6, recvAt: 2500, feed: 'live', bids: [] }, 2600)
  assert.equal(next.price, 1501)
  assert.equal(next.volume, 1.1e6)
  assert.equal(next.name, '贵州茅台')
  assert.equal(next.preClose, 1490)
  assert.deepEqual(next.bids, [])
  assert.deepEqual(next.asks, [{ price: 1500.1, vol: 3 }])
  assert.equal(next.recvAt, 2500)
  assert.equal(next.arrivedAt, 2600)
})

test('delta without a base is dropped until the next full frame', () => {
  assert.equal(mergeQuote(undefined, { kind: 'stock', code: '600519', price: 1501, seq: 6, recvAt: 2000 }, 2100), undefined)
})

test('stale frames never overwrite a newer snapshot', () => {
  const base = mergeQuote(undefined, full({ seq: 10, recvAt: 5000 }), 5100)
  // 增量帧 seq 回退：丢弃
  assert.equal(mergeQuote(base, { kind: 'stock', code: '600519', price: 1, seq: 9, recvAt: 6000 }, 6100), base)
  // REST 兜底回来晚了（更旧的全量）：丢弃
  assert.equal(mergeQuote(base, full({ price: 1, seq: 8, recvAt: 4000 }), 6100), base)
  // 引擎重启后 seq 从头开始，但收到时间更新：接受
  const restarted = mergeQuote(base, full({ price: 1499, seq: 1, recvAt: 9000 }), 9100)
  assert.equal(restarted.price, 1499)
})

test('old feed without recvAt falls back to the browser arrival time', () => {
  const q = full()
  delete q.recvAt
  delete q.seq
  delete q.feed
  const snap = mergeQuote(undefined, q, 7777)
  assert.equal(snap.recvAt, 7777)
  assert.equal(snap.feed, '')
  assert.equal(snap.seq, 0)
})

test('malformed fields are ignored instead of poisoning the snapshot', () => {
  const base = mergeQuote(undefined, full(), 1)
  const next = mergeQuote(base, { kind: 'stock', code: '600519', price: 'oops', high: Number.NaN, asks: 'x', seq: 6, recvAt: 2 }, 3)
  assert.equal(next.price, 1500)
  assert.equal(next.high, 1505)
  assert.deepEqual(next.asks, [])
})

test('store notifies only subscribers of the changed symbol, with a stable snapshot identity', () => {
  const store = createQuoteStore()
  const calls = { a: 0, b: 0, all: [] }
  store.subscribe(quoteKey('stock', '600519'), () => calls.a++)
  const unsubB = store.subscribe(quoteKey('stock', '000001'), () => calls.b++)
  store.subscribeAll((key) => calls.all.push(key))
  assert.equal(store.apply({ ...full(), full: true }, 10), true)
  const first = store.get('stock:600519')
  assert.equal(store.get('stock:600519'), first, 'same object between reads (useSyncExternalStore requirement)')
  assert.equal(calls.a, 1)
  assert.equal(calls.b, 0)
  // 不认识的消息与需要基底的增量不通知
  assert.equal(store.apply({ kind: 'stock', code: '000001', price: 10, seq: 1, recvAt: 1 }, 11), false)
  assert.equal(store.apply(null, 11), false)
  assert.equal(store.apply({ foo: 1 }, 11), false)
  assert.equal(calls.b, 0)
  store.apply({ kind: 'stock', code: '600519', price: 1502, seq: 6, recvAt: 20 }, 21)
  assert.equal(calls.a, 2)
  assert.notEqual(store.get('stock:600519'), first)
  assert.deepEqual(calls.all, ['stock:600519', 'stock:600519'])
  unsubB()
  store.apply(full({ code: '000001', name: '平安银行', price: 11 }), 30)
  assert.equal(calls.b, 0)
  assert.equal(store.get('stock:000001').name, '平安银行')
})

test('index quotes are keyed by the prefixed engine code', () => {
  const store = createQuoteStore()
  store.apply(full({ kind: 'index', code: 'sh000300', name: '沪深300', bids: undefined, asks: undefined }), 1)
  assert.equal(store.get('index:sh000300').name, '沪深300')
  assert.deepEqual(store.get('index:sh000300').bids, [])
})

test('the same frame delivered to two subscribers is merged once', () => {
  const store = createQuoteStore()
  let calls = 0
  store.subscribe('stock:600519', () => calls++)
  const frame = { ...full({ seq: 7, recvAt: 70 }), full: true }
  assert.equal(store.apply(frame, 71), true)
  assert.equal(store.apply(frame, 72), false)
  const delta = { kind: 'stock', code: '600519', price: 1503, seq: 8, recvAt: 80 }
  assert.equal(store.apply(delta, 81), true)
  assert.equal(store.apply(delta, 82), false)
  assert.equal(calls, 2)
})

test('v7 H1: a delta frame whose price and preClose both changed is still a delta (keeps trading and source)', () => {
  // 增量帧：价格、昨收都变了，且总带 kind / code / time，字段“看起来齐全”
  const deltaFrame = { kind: 'index', code: 'sh000300', price: 3993.91, preClose: 3990.7, time: '2026-12-21 09:33:04', seq: 9, recvAt: 3000, feed: 'live' }
  assert.equal(isFullQuote(deltaFrame), true, 'without the delta flag the old heuristic treats it as full')
  assert.equal(isFullQuote(deltaFrame, true), false)
  const store = createQuoteStore()
  store.apply({ ...full({ kind: 'index', code: 'sh000300', price: 3992, preClose: 3990.6, bids: [], asks: [] }), full: true }, 2000, true)
  store.apply(deltaFrame, 3100, true)
  const snap = store.get(quoteKey('index', 'sh000300'))
  assert.equal(snap.price, 3993.91)
  assert.equal(snap.trading, true)
  assert.equal(snap.source, 'tdx')
  // 没有基底的增量帧照旧丢弃
  assert.equal(mergeQuote(undefined, deltaFrame, 3100, true), undefined)
})

test('v7 H1: suspect flag is merged and can flip back', () => {
  const base = mergeQuote(undefined, { ...full(), full: true }, 1100, true)
  assert.equal(base.suspect, false)
  const bad = mergeQuote(base, { kind: 'stock', code: '600519', price: 0, suspect: true, feed: 'suspect', seq: 6, recvAt: 2000 }, 2100, true)
  assert.equal(bad.suspect, true)
  assert.equal(bad.feed, 'suspect')
  const ok = mergeQuote(bad, { kind: 'stock', code: '600519', price: 1501, suspect: false, feed: 'live', seq: 7, recvAt: 3000 }, 3100, true)
  assert.equal(ok.suspect, false)
  assert.equal(ok.price, 1501)
})
