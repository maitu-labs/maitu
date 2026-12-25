import test from 'node:test'
import assert from 'node:assert/strict'

test('tooltip coalesces pending requests, expires empty/partial results early and invalidates on a new session or sync', async () => {
  const { tooltipCache, dailyTTL } = await import('./tooltipCache.ts')
  let now = 0, calls = 0
  const cache = tooltipCache(dailyTTL, () => now)
  const load = async () => ({ dates: ++calls === 1 ? [] : ['a', 'b'], needsRefresh: calls === 2 })
  const get = day => cache.get('000333', day, load)
  const first = get('A')
  now = 100000
  assert.equal(first, get('A'))
  await first
  now += 9999
  await get('A')
  assert.equal(calls, 1)
  now++
  await get('A')
  now += 10000
  await get('A')
  assert.equal(calls, 3)
  now += 59999
  await get('A')
  assert.equal(calls, 3)
  now++
  await get('A')
  await get('B')
  cache.clear()
  await get('B')
  assert.equal(calls, 6)
})

test('an old rejection cannot evict the replacement request', async () => {
  const { tooltipCache, dailyTTL } = await import('./tooltipCache.ts')
  const cache = tooltipCache(dailyTTL)
  let reject
  const first = cache.get('A', '1', () => new Promise((_, fail) => { reject = fail }))
  cache.clear()
  const next = cache.get('A', '1', async () => ({ dates: [] }))
  reject(new Error('offline'))
  await assert.rejects(first)
  assert.equal(next, cache.get('A', '1', assert.fail))
})
