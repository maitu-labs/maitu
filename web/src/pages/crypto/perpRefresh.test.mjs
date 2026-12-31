import '../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'

const { perpInsightKey } = await import('./cryptoPerp.ts')
const { watchPerp } = await import('./perpRefresh.ts')
const t = Date.UTC(2026, 11, 31, 16)
const settled = { t, rate: 0.0004, annualized: 0.438 }
const sample = {
  symbol: 'BTCUSDT', venue: 'okx', days: 7, settled, funding: [settled], asOf: { funding: t },
  oi: [], basis: [], lsr: [], signals: [{ kind: 'overheat', status: 'triggered', venue: 'okx', reasons: ['过热'] }],
}
const flush = () => new Promise(resolve => setImmediate(resolve))

async function start(ctx) {
  const doc = Object.assign(new EventTarget(), { visibilityState: 'visible' })
  globalThis.document = doc
  globalThis.window = globalThis
  let now = t
  ctx.mock.method(Date, 'now', () => now)
  let read = () => Response.json(sample)
  ctx.mock.method(globalThis, 'fetch', async () => read())
  let state
  const stop = watchPerp('BTCUSDT', 'okx', 7, update => { state = typeof update === 'function' ? update(state) : update })
  ctx.after(() => { stop(); delete globalThis.document; delete globalThis.window })
  await flush()
  assert.deepEqual(state.response.settled, settled)
  assert.equal(state.response.signals[0].status, 'triggered')
  return {
    get: () => state, stop,
    resume(next, elapsed = 1000) {
      read = next
      doc.visibilityState = 'hidden'
      doc.dispatchEvent(new Event('visibilitychange'))
      now += elapsed
      doc.visibilityState = 'visible'
      doc.dispatchEvent(new Event('visibilitychange'))
    },
  }
}

test('成功后 HTTP 200 坏正文或错所，撤掉费率和触发状态，保留曲线并报错', async ctx => {
  const { get, resume } = await start(ctx)
  for (const body of ['{"symbol":', '', 'not JSON', 'null', '{}', JSON.stringify({ ...sample, venue: 'binance' })]) {
    resume(() => new Response(body, { status: 200 }))
    await flush()
    assert.equal(get().response.settled, null)
    assert.deepEqual(get().response.signals, [])
    assert.deepEqual(get().response.funding, [settled])
    assert.ok(get().error)
    resume(() => Response.json(sample))
    await flush()
    assert.equal(get().error, '')
    assert.deepEqual(get().response.settled, settled)
  }
})

test('后台超过五分钟，回前台先撤判断再等刷新，卸载后的失败不写回', async ctx => {
  const { get, resume, stop } = await start(ctx)
  const pending = Promise.withResolvers()
  resume(() => pending.promise, 301_000)
  assert.deepEqual(get().response.funding, [settled])
  assert.equal(get().response.settled, null)
  assert.deepEqual(get().response.signals, [])
  assert.ok(get().pending)
  stop()
  pending.resolve(new Response(''))
  await flush()
  assert.equal(get().error, '')
})

test('切换历史区间保留解读，结算或过热失效时换掉旧解读', () => {
  const key = perpInsightKey(sample)
  assert.equal(perpInsightKey({ ...sample, days: 30, funding: [] }), key)
  assert.notEqual(perpInsightKey({ ...sample, settled: null }), key)
  assert.notEqual(perpInsightKey({ ...sample, settled: { ...settled, annualized: null } }), key)
  assert.notEqual(perpInsightKey({ ...sample, signals: [] }), key)
  assert.notEqual(perpInsightKey({ ...sample, signals: [{ ...sample.signals[0], status: 'insufficient' }] }), key)
})
