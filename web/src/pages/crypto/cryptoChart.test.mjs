import test from 'node:test'
import assert from 'node:assert/strict'
import { createCryptoChart } from './cryptoChart.ts'
import { cryptoHeadStamp } from './cryptoKeys.ts'
import { chartQuote } from './cryptoVenue.ts'

const hour = 3600_000, t = Date.UTC(2026, 11, 31, 2)
const src = { symbol: 'BTCUSDT', venue: 'okx', market: 'perp' }
const query = { ...src, venue: 'binance', interval: '1h', duration: hour }
const bar = (t, c) => ({ t, o: 100, c, h: Math.max(100, c), l: Math.min(100, c) })
const fallback = { venue: 'auto', source: 'okx', fallback: true, klines: [bar(t - hour, 101)], more: true }
const restored = { venue: 'binance', klines: [bar(t - hour, 98)], more: true }
const tick = { ...src, price: 99, time: new Date(t + 1000).toISOString() }

test('断流跨整点没有新推送时不把临时报价当收盘，补尾才推进', async ctx => {
  let now = t + 2000
  ctx.mock.method(Date, 'now', () => now)
  const pages = [fallback, { ...fallback, klines: [...fallback.klines, bar(t, 102)] }]
  const chart = createCryptoChart(query, async () => pages.shift(), assert.fail)
  await chart.reload()
  chart.handlers.crypto_tick(tick, chart.get().topic)
  now = t + hour + 1000
  const { meta, closed, bars, liveTick } = chart.get()
  assert.equal(bars.at(-1).c, 99)
  const head = chartQuote({ ...src, meta, bar: closed, tick: liveTick.tick, now })
  assert.equal(head.status, '仅有收盘价')
  assert.equal(head.price, 101)
  assert.equal(cryptoHeadStamp({ ...head, now, intervalMs: hour }).text, 'K 线至 12-31 10:00 北京')
  await chart.syncTail()
  assert.equal(chart.get().closed.c, 102)
})

test('分钟线和强平故障保留报价，只有明确收盘的分钟事件推进收盘价', async ctx => {
  ctx.mock.method(Date, 'now', () => t + 2000)
  const chart = createCryptoChart({ ...query, interval: '1m', duration: 60000 }, async () => fallback, assert.fail)
  await chart.reload()
  const { crypto_tick, crypto_bar, crypto_unavailable } = chart.handlers
  crypto_tick(tick, chart.get().topic)
  crypto_bar({ ...src, bar: bar(t, 103), closed: false })
  for (const purpose of ['bar', 'liquidation']) crypto_unavailable({ ...src, purpose })
  assert.equal(chart.get().liveTick.tick, tick)
  assert.equal(chart.get().closed.c, 101)
  crypto_unavailable({ ...src, purpose: 'quote' })
  crypto_bar({ ...src, bar: bar(t, 104), closed: true })
  assert.equal(chart.get().liveTick, undefined)
  assert.equal(chart.get().closed.c, 104)
})

test('来源恢复后丢弃旧翻页的成功、失败和收尾', async ctx => {
  ctx.mock.method(Date, 'now', () => t)
  for (const failed of [false, true]) {
    const old = Promise.withResolvers(), current = Promise.withResolvers()
    const pages = [fallback, old.promise, restored, current.promise]
    const chart = createCryptoChart(query, async () => pages.shift(), assert.fail)
    await chart.reload()
    const pending = chart.older()
    await chart.reload(true)
    const next = chart.older()
    if (failed) old.reject(new Error('旧页超时'))
    else old.resolve({ ...fallback, klines: [bar(t - 2 * hour, 92)] })
    await pending
    assert.deepEqual(chart.get().bars, restored.klines)
    assert.equal(chart.get().error, '')
    assert.equal(chart.get().loadingMore, true)
    current.resolve({ venue: 'binance', klines: [], more: false })
    await next
    assert.equal(chart.get().loadingMore, false)
  }
})

test('空来源复查只读本地，恢复失败保留回退图和订阅，重试成功一起替换', async ctx => {
  ctx.mock.method(Date, 'now', () => t)
  const reads = [], pending = Promise.withResolvers()
  const pages = [{ venue: 'auto', klines: [] }, fallback, pending.promise, restored]
  const chart = createCryptoChart(query, async (...args) => { reads.push(args[4]); return pages.shift() }, assert.fail)
  await chart.reload()
  assert.equal(chart.get().topic, '')
  await chart.reload(true)
  const retry = chart.reload(true)
  assert.equal(chart.get().topic, 'crypto:okx:perp:BTCUSDT')
  chart.handlers.crypto_tick(tick, chart.get().topic)
  pending.reject(new Error('超时'))
  await retry
  assert.equal(chart.get().topic, 'crypto:okx:perp:BTCUSDT')
  assert.equal(chart.get().liveTick.tick, tick)
  assert.equal(chart.get().bars.at(-1).c, 99)
  await chart.reload(true)
  assert.equal(chart.get().topic, 'crypto:binance:perp:BTCUSDT')
  assert.equal(chart.get().closed.c, 98)
  assert.equal(chart.get().liveTick, undefined)
  assert.deepEqual(reads, [true, 'local', 'local', 'local'])
})
