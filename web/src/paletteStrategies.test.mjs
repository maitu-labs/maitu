import assert from 'node:assert/strict'
import test from 'node:test'
import { PALETTE_STRATEGY_TTL_MS, createStrategyCache } from './paletteStrategies.ts'

const item = (key) => ({ key, name: key })

test('v6-W7：⌘K 的策略列表只取一次，在 TTL 内复用；同时只发一个请求', async () => {
  let calls = 0
  const cache = createStrategyCache(async () => { calls++; return [item('builtin:ma200')] })
  assert.equal(cache.peek(), null, '没取过：不预先请求')
  assert.equal(calls, 0)
  const [a, b] = await Promise.all([cache.get(), cache.get()])
  assert.equal(calls, 1, '并发的两次只发一个请求')
  assert.deepEqual(a, b)
  await cache.get()
  assert.equal(calls, 1, '缓存有效时不再请求')
  assert.deepEqual(cache.peek(), [item('builtin:ma200')])
  assert.equal(cache.peek(Date.now() + PALETTE_STRATEGY_TTL_MS + 1), null, '过了 TTL 失效')
  await cache.get(Date.now() + PALETTE_STRATEGY_TTL_MS + 1)
  assert.equal(calls, 2)
})

test('v6-W7：失效（换页，策略增删改后）后下一次重新取；请求期间失效的结果不进缓存', async () => {
  let calls = 0
  let release
  const cache = createStrategyCache(() => { calls++; return new Promise((resolve) => { release = () => resolve([item(`cs:${calls}`)]) }) })
  const p = cache.get()
  cache.invalidate()
  release()
  assert.deepEqual(await p, [item('cs:1')], '这次调用照样拿到结果')
  assert.equal(cache.peek(), null, '但不进缓存')
  const q = cache.get()
  release()
  assert.deepEqual(await q, [item('cs:2')])
  assert.deepEqual(cache.peek(), [item('cs:2')])
  cache.invalidate()
  assert.equal(cache.peek(), null)
})

test('v6-W7：请求失败不进缓存，下一次重试', async () => {
  let calls = 0
  const cache = createStrategyCache(async () => { calls++; if (calls === 1) throw new Error('boom'); return [item('x')] })
  await assert.rejects(cache.get())
  assert.equal(cache.peek(), null)
  assert.deepEqual(await cache.get(), [item('x')])
})
