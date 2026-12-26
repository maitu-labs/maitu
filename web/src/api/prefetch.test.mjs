import test from 'node:test'
import assert from 'node:assert/strict'
import { PREFETCH_TTL_MS, PREFETCH_WAIT_MS, createPrefetchStore } from './prefetch.ts'

function env() {
  let clock = 1_000_000
  const calls = []
  const pending = []
  return {
    calls,
    tick: (ms) => { clock += ms },
    resolveAll: (value) => { for (const r of pending.splice(0)) r(value) },
    env: { now: () => clock, fetch: (path) => { calls.push(path); return new Promise((resolve) => pending.push(resolve)) } },
  }
}

test('预取去重：同一地址（参数顺序不同也算同一个）在有效期内只发一次', async () => {
  const e = env()
  const store = createPrefetchStore(e.env)
  assert.equal(store.prefetch('/api/market/cloud?scope=all&size=mv'), true)
  assert.equal(store.prefetch('/api/market/cloud?size=mv&scope=all'), false)
  assert.deepEqual(e.calls, ['/api/market/cloud?scope=all&size=mv'])
  e.tick(PREFETCH_TTL_MS + 1)
  assert.equal(store.prefetch('/api/market/cloud?scope=all&size=mv'), true, '过期后可以再预取')
})

test('页面取用：在途时等它，结果只用一次', async () => {
  const e = env()
  const store = createPrefetchStore(e.env)
  store.prefetch('/api/sim/accounts')
  const waiting = store.take('/api/sim/accounts')
  assert.ok(waiting instanceof Promise)
  e.resolveAll({ accounts: [1] })
  assert.deepEqual(await waiting, { data: { accounts: [1] } })
  assert.equal(store.take('/api/sim/accounts'), undefined, '取走即删')
  assert.equal(store.take('/api/never'), undefined)
})

test('过期、失败与清空都退回页面自己请求', async () => {
  const e = env()
  const store = createPrefetchStore(e.env)
  store.prefetch('/api/a')
  e.tick(PREFETCH_TTL_MS + 1)
  assert.equal(store.take('/api/a'), undefined, '过期')

  store.prefetch('/api/b')
  const b = store.take('/api/b')
  e.resolveAll(undefined) // 401、5xx、网络错误
  assert.equal(await b, undefined)

  store.prefetch('/api/c')
  const c = store.take('/api/c')
  store.clear() // 写操作或退出
  e.resolveAll({ stale: true })
  assert.equal(await c, undefined, '写操作之后不能拿到写之前的数据')
  assert.equal(store.size(), 0)

  const throwing = createPrefetchStore({ now: () => 0, fetch: () => { throw new Error('boom') } })
  throwing.prefetch('/api/d')
  assert.equal(await throwing.take('/api/d'), undefined)
})

test('预取卡住时页面最多等 PREFETCH_WAIT_MS，之后照常自己请求', async () => {
  const timers = []
  const store = createPrefetchStore({ now: () => 0, fetch: () => new Promise(() => {}), setTimeout: (fn, ms) => { timers.push({ fn, ms }) } })
  store.prefetch('/api/slow')
  const waiting = store.take('/api/slow')
  assert.deepEqual(timers.map((t) => t.ms), [PREFETCH_WAIT_MS])
  timers[0].fn()
  assert.equal(await waiting, undefined)
})

test('首屏早取：页面取走同一个请求，有效期从接管时算起', async () => {
  const e = env()
  const store = createPrefetchStore(e.env)
  let resolve
  const early = { '/api/securities/stock/600519/series?local=1': new Promise((r) => { resolve = r }), '/api/x?b=2&a=1': Promise.resolve({ data: 1 }) }
  e.tick(60_000) // 慢网：请求发出一分钟后页面代码才到
  store.adopt(early)
  const waiting = store.take('/api/securities/stock/600519/series?local=1')
  assert.ok(waiting, '页面接手在途的请求')
  resolve({ data: { dates: ['2026-01-05'] } })
  assert.deepEqual(await waiting, { data: { dates: ['2026-01-05'] } })
  assert.equal(store.take('/api/securities/stock/600519/series?local=1'), undefined, '只用一次，之后的刷新照常请求')
  assert.deepEqual(await store.take('/api/x?a=1&b=2'), { data: 1 }, '参数顺序不同也算同一个')
  assert.deepEqual(e.calls, [])

  early['/api/late'] = Promise.resolve({ data: 2 }) // 资讯列表要等启动包回来才发
  assert.deepEqual(await store.take('/api/late'), { data: 2 })
  early['/api/old'] = Promise.resolve({ data: 3 })
  e.tick(PREFETCH_TTL_MS + 1)
  assert.equal(store.take('/api/old'), undefined, '没人用的结果过期作废')
})

test('首屏早取：失败和写操作之后退回页面自己请求', async () => {
  const store = createPrefetchStore(env().env)
  store.adopt({ '/api/a': Promise.resolve(undefined), '/api/b': Promise.resolve({ data: 1 }), '/api/c': Promise.resolve({ data: 1 }) })
  assert.equal(await store.take('/api/a'), undefined)
  const b = store.take('/api/b')
  store.clear()
  assert.equal(await b, undefined)
  assert.equal(store.take('/api/c'), undefined)
})

test('首屏已发出的请求不再悬停预取，切回页面只能取一次', async () => {
  const e = env()
  const store = createPrefetchStore(e.env)
  const path = '/api/home/bundle'
  store.adopt({ [path]: Promise.resolve({ data: 1 }) })
  assert.equal(store.prefetch(path), false)
  assert.deepEqual(e.calls, [])
  assert.deepEqual(await store.take(path), { data: 1 })
  assert.equal(store.take(path), undefined)
  assert.equal(store.prefetch(path), true)
  e.resolveAll(2)
  assert.deepEqual(await store.take(path), { data: 2 })
})

test('资讯首屏键晚于悬停预取加入时，一次取走两边的同键结果', async () => {
  const e = env()
  const store = createPrefetchStore(e.env)
  const early = {}
  store.adopt(early)
  const path = '/api/news?limit=50&category=all'
  assert.equal(store.prefetch(path), true)
  early['/api/news?category=all&limit=50'] = Promise.resolve({ data: 1 })
  e.resolveAll(2)
  assert.deepEqual(await store.take(path), { data: 2 })
  assert.equal(store.take(path), undefined)
})
