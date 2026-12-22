import assert from 'node:assert/strict'
import test from 'node:test'
import { createQueryCache } from './queryCacheCore.ts'

const deferred = () => {
  let resolve, reject
  const promise = new Promise((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

test('concurrent fetches of the same key share one in-flight request', async () => {
  const cache = createQueryCache()
  let calls = 0
  const d = deferred()
  const fetcher = () => { calls += 1; return d.promise }
  const a = cache.fetch('modules', fetcher)
  const b = cache.fetch('modules', fetcher)
  assert.equal(calls, 1)
  assert.equal(cache.get('modules').fetching, true)
  d.resolve({ crypto: true })
  assert.deepEqual(await a, { crypto: true })
  assert.deepEqual(await b, { crypto: true })
  assert.deepEqual(cache.get('modules').data, { crypto: true })
  assert.equal(cache.get('modules').fetching, false)
})

test('fresh data within staleMs is reused; force and expiry refetch', async () => {
  let now = 1000
  const cache = createQueryCache({ now: () => now })
  let calls = 0
  const fetcher = async () => ++calls
  assert.equal(await cache.fetch('k', fetcher, { staleMs: 5000 }), 1)
  now += 4000
  assert.equal(await cache.fetch('k', fetcher, { staleMs: 5000 }), 1, 'reused while fresh')
  assert.equal(await cache.fetch('k', fetcher, { staleMs: 5000, force: true }), 2, 'force refetches')
  now += 6000
  assert.equal(await cache.fetch('k', fetcher, { staleMs: 5000 }), 3, 'refetches once stale')
  assert.equal(await cache.fetch('k', fetcher), 4, 'staleMs defaults to 0')
})

test('errors are recorded, keep the last data, and clear on the next success', async () => {
  const cache = createQueryCache()
  await cache.fetch('h', async () => 'ok')
  await assert.rejects(cache.fetch('h', async () => { throw new Error('down') }))
  assert.equal(cache.get('h').data, 'ok')
  assert.equal(cache.get('h').error.message, 'down')
  await cache.fetch('h', async () => 'again')
  assert.equal(cache.get('h').error, undefined)
})

test('invalidate marks the entry stale, notifies subscribers and discards in-flight results', async () => {
  const cache = createQueryCache()
  await cache.fetch('health', async () => 'v1')
  let notified = 0
  const unsubscribe = cache.subscribe('health', () => { notified += 1 })
  const slow = deferred()
  const pending = cache.fetch('health', () => slow.promise, { force: true })
  const before = cache.get('health').invalidations
  cache.invalidate('health')
  assert.equal(cache.get('health').invalidations, before + 1)
  assert.equal(cache.get('health').updatedAt, 0)
  assert.ok(notified >= 1)
  slow.resolve('stale result')
  await pending
  assert.equal(cache.get('health').data, 'v1', 'a result that started before invalidate is ignored')
  assert.equal(await cache.fetch('health', async () => 'v2', { staleMs: 60_000 }), 'v2', 'invalidated data is not fresh')
  unsubscribe()
  const count = notified
  cache.invalidate((key) => key.startsWith('heal'))
  assert.equal(notified, count, 'unsubscribed listeners are not called')
})

test('set writes data directly and wins over an older in-flight request', async () => {
  const cache = createQueryCache()
  const slow = deferred()
  const pending = cache.fetch('modules', () => slow.promise)
  cache.set('modules', { saved: true })
  slow.resolve({ saved: false })
  await pending
  assert.deepEqual(cache.get('modules').data, { saved: true })
})

test('each change produces a new state object and clear() resets data', async () => {
  const cache = createQueryCache()
  const empty = cache.get('x')
  await cache.fetch('x', async () => 1)
  const loaded = cache.get('x')
  assert.notEqual(empty, loaded)
  assert.equal(cache.get('x'), loaded, 'unchanged state keeps its identity (useSyncExternalStore)')
  cache.clear()
  assert.equal(cache.get('x').data, undefined)
  assert.equal(cache.get('x').updatedAt, 0)
})

test('a fetcher that throws synchronously rejects instead of breaking the cache', async () => {
  const cache = createQueryCache()
  await assert.rejects(cache.fetch('bad', () => { throw new Error('sync') }))
  assert.equal(cache.get('bad').fetching, false)
  assert.equal(await cache.fetch('bad', async () => 'fine'), 'fine')
})

test('H4 P1-1: force fetches with coalesceMs join an in-flight request started moments ago', async () => {
  let now = 1000
  const cache = createQueryCache({ now: () => now })
  let calls = 0
  const d = deferred()
  const fetcher = () => { calls += 1; return d.promise }
  const a = cache.fetch('k', fetcher, { force: true, coalesceMs: 2000 })
  now += 500
  const b = cache.fetch('k', fetcher, { force: true, coalesceMs: 2000 })
  assert.equal(calls, 1, 'second force within coalesceMs shares the first request')
  d.resolve('x')
  assert.equal(await a, 'x')
  assert.equal(await b, 'x')
  assert.equal(cache.get('k').updatedAt, 1500)

  const d2 = deferred()
  const slow = () => { calls += 1; return d2.promise }
  const c = cache.fetch('k', slow, { force: true, coalesceMs: 2000 })
  now += 3000
  const e = cache.fetch('k', async () => { calls += 1; return 'y' }, { force: true, coalesceMs: 2000 })
  assert.equal(calls, 3, 'in-flight request older than coalesceMs is not joined')
  assert.equal(await e, 'y')
  d2.resolve('stale')
  assert.equal(await c, 'stale')
  assert.equal(cache.get('k').data, 'y', 'older request still does not overwrite the newer one')
  const f = cache.fetch('k', async () => { calls += 1; return 'z' }, { force: true })
  assert.equal(calls, 4, 'force without coalesceMs keeps the old behaviour')
  assert.equal(await f, 'z')
})
