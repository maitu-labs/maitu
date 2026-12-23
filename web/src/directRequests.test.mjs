// v9 L9-b：不走 api 层 request() 的两处请求——AI 副驾的流式提问、推流连接内改订阅——的行为对照。
// 只经公开入口（streamAI、streamHub）测，不管里面怎么发请求：收口前后跑的是同一份测试。
import './test/registerTsx.mjs'
import assert from 'node:assert/strict'
import { afterEach, beforeEach, test } from 'node:test'

const realFetch = globalThis.fetch
const calls = []
let answer = () => new Response('{}', { status: 200 })
/** 记下每次请求和给出的响应；answer 决定怎么回。 */
globalThis.fetch = (url, init) => {
  const call = { url, init, res: null }
  calls.push(call)
  return Promise.resolve().then(() => answer(url, init)).then((res) => (call.res = res))
}

const sources = []
globalThis.window = globalThis
globalThis.EventSource = class {
  constructor(url) { this.url = url; this.listeners = new Map(); sources.push(this) }
  addEventListener(type, fn) { this.listeners.set(type, [...(this.listeners.get(type) ?? []), fn]) }
  close() { this.closed = true }
  emit(type, topic, data) { for (const fn of this.listeners.get(type) ?? []) fn({ data: JSON.stringify({ topic, data }) }) }
}

const { ApiError, api, setUnauthorizedHandler } = await import('./api/endpoints.ts')
const { bootstrapPrimer } = await import('./api/bootstrap.ts')
const { prefetchStore } = await import('./api/prefetch.ts')
const { AIRequestError, streamAI } = await import('./aiChatClient.ts')
const { streamHub } = await import('./hooks/streamHub.ts')
const atLoad = calls.length

let loggedOut = 0
setUnauthorizedHandler(() => { loggedOut++ })
beforeEach(() => { calls.length = 0; loggedOut = 0; answer = () => new Response('{}', { status: 200 }) })
afterEach(() => { bootstrapPrimer.clear(); prefetchStore.clear() })
test.after(() => { globalThis.fetch = realFetch; delete globalThis.EventSource; delete globalThis.window })

const json = (body, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
const sse = (text) => new Response(text, { status: 200, headers: { 'Content-Type': 'text/event-stream; charset=utf-8' } })
const tick = (ms = 0) => new Promise((resolve) => setTimeout(resolve, ms))
const until = async (ok, what) => { for (let i = 0; i < 100; i++) { if (ok()) return; await tick(10) } assert.fail(`等不到：${what}`) }

/** 预置数据（bootstrap 与悬停预取）还在：接下来读这两个地址不用再发请求。 */
async function withPrimedData(run) {
  await bootstrapPrimer.adopt(Promise.resolve({ at: '', since: 0, auth: { initialized: true, authenticated: true }, items: { modules: { path: '/api/modules', data: { kept: true } } } }))
  answer = () => json({ kept: 'prefetched' })
  prefetchStore.prefetch('/api/market/status')
  await tick()
  calls.length = 0
  await run()
  calls.length = 0
  assert.deepEqual(await api.uiModules(), { kept: true }, 'bootstrap 预置数据没有被清掉')
  assert.deepEqual(await api.marketStatus(), { kept: 'prefetched' }, '预取结果没有被清掉')
  assert.equal(calls.length, 0)
}

test('loading the modules sends nothing: no extra request before login or first-time setup', () => {
  assert.equal(atLoad, 0)
})

// ---- AI 流式提问 ----

test('AI stream: same address, method, credentials, headers and body; the caller’s own signal is used', async () => {
  const ctrl = new AbortController()
  const events = []
  answer = () => sse('event: delta\ndata: {"text":"你好"}\n\nevent: done\ndata: {"id":7}\n\n')
  await streamAI('/api/ai/chat', { q: '问' }, ctrl.signal, (name, data) => events.push([name, data]))
  assert.equal(calls.length, 1)
  assert.equal(calls[0].url, '/api/ai/chat')
  const { signal, ...init } = calls[0].init
  assert.deepEqual(init, { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json', Accept: 'text/event-stream' }, body: '{"q":"问"}' })
  assert.equal(signal, ctrl.signal, '不包一层：没有默认超时')
  assert.deepEqual(events, [['delta', { text: '你好' }], ['done', { id: 7 }]])
})

test('AI stream: 401 logs out once and still throws with the server’s reason', async () => {
  answer = () => json({ error: '未登录', reason: 'auth', settingsHref: '#/x' }, 401)
  await assert.rejects(streamAI('/api/ai/chat', {}, new AbortController().signal, () => {}), (err) =>
    err instanceof AIRequestError && err instanceof ApiError && err.status === 401 && err.message === '未登录' && err.reason === 'auth' && err.settingsHref === '#/x')
  assert.equal(loggedOut, 1)
  assert.equal(calls.length, 1)
})

test('AI stream: other failures throw the server text (or HTTP code), never log out, never retry', async () => {
  for (const [res, status, message, reason] of [
    [() => json({ error: '今日用量已满', reason: 'quota' }, 429), 429, '今日用量已满', 'quota'],
    [() => new Response('bad gateway', { status: 502 }), 502, 'HTTP 502', ''],
    [() => json({ error: '未配置模型', reason: 'unconfigured' }), 200, '未配置模型', 'unconfigured'], // 2xx 但不是事件流
  ]) {
    calls.length = 0
    answer = res
    await assert.rejects(streamAI('/api/ai/chat', {}, new AbortController().signal, () => {}), (err) => err instanceof AIRequestError && err.status === status && err.message === message && err.reason === reason)
    assert.equal(calls.length, 1)
  }
  assert.equal(loggedOut, 0)
})

test('AI stream: network errors and cancellation reach the caller unchanged', async () => {
  const boom = new TypeError('Failed to fetch')
  answer = () => { throw boom }
  await assert.rejects(streamAI('/api/ai/chat', {}, new AbortController().signal, () => {}), (err) => err === boom)
  const ctrl = new AbortController()
  answer = (_url, init) => new Promise((_resolve, reject) => init.signal.addEventListener('abort', () => reject(init.signal.reason)))
  const pending = streamAI('/api/ai/chat', {}, ctrl.signal, () => {})
  await tick()
  ctrl.abort()
  await assert.rejects(pending, (err) => err.name === 'AbortError' && !(err instanceof ApiError))
})

test('AI stream: a long answer is not cut off by a default timeout', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  let release
  answer = () => new Promise((resolve) => { release = () => resolve(sse('event: done\ndata: {}\n\n')) })
  const seen = []
  const pending = streamAI('/api/ai/chat', {}, new AbortController().signal, (name) => seen.push(name))
  await new Promise((resolve) => setImmediate(resolve))
  t.mock.timers.tick(30 * 60_000)
  assert.equal(calls[0].init.signal.aborted, false)
  release()
  await pending
  assert.deepEqual(seen, ['done'])
})

test('AI stream: bootstrap and prefetched data survive', async () => {
  await withPrimedData(async () => {
    answer = () => sse('event: done\ndata: {}\n\n')
    await streamAI('/api/ai/chat', {}, new AbortController().signal, () => {})
  })
})

// ---- 连接内改订阅 ----

/** 连上一条推流并收到 hello，再加一个主题：触发一次 POST /api/stream/topics。返回触发函数与收尾函数。 */
async function connectedHub() {
  const from = sources.length
  const offs = [streamHub.subscribe({ topics: 'alerts', handlers: {} })]
  await until(() => sources.length > from, '建立推流连接')
  const source = sources.at(-1)
  source.onopen()
  source.emit('hello', '', { id: 'conn-1' })
  return {
    opened: () => sources.length - from,
    change: () => offs.push(streamHub.subscribe({ topics: 'news', handlers: {} })),
    async close() { offs.forEach((off) => off()); await tick(150) },
  }
}

test('stream topics: same address, method, credentials, headers and body; success keeps the connection', async () => {
  const hub = await connectedHub()
  const before = streamHub.debug().updates
  hub.change()
  await until(() => streamHub.debug().updates > before, '改订阅完成')
  assert.equal(calls.length, 1)
  assert.equal(calls[0].url, '/api/stream/topics')
  assert.deepEqual(calls[0].init, { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: '{"id":"conn-1","topics":["alerts","news"]}' })
  assert.equal(calls[0].res.bodyUsed, true, '响应体要读完，否则 HTTP/1.1 下连接一直被占着')
  assert.equal(hub.opened(), 1, '没有断开重连')
  await hub.close()
})

test('stream topics: any failure falls back to reconnecting — no logout, no retry, no message', async () => {
  for (const [name, res] of [
    ['401', () => json({ error: '未登录' }, 401)],
    ['404 旧服务端', () => new Response('not found', { status: 404 })],
    ['500', () => json({ error: 'boom' }, 500)],
    ['网络错误', () => { throw new TypeError('Failed to fetch') }],
  ]) {
    calls.length = 0
    const hub = await connectedHub()
    answer = res
    hub.change()
    await until(() => hub.opened() === 2, `${name}：退回断开重连`)
    assert.equal(calls.length, 1, name)
    assert.equal(loggedOut, 0, `${name}：不退出登录`)
    if (calls[0].res) assert.equal(calls[0].res.bodyUsed, true, name)
    await hub.close()
  }
})

test('stream topics: bootstrap and prefetched data survive', async () => {
  const hub = await connectedHub()
  await withPrimedData(async () => {
    const before = streamHub.debug().updates
    hub.change()
    await until(() => streamHub.debug().updates > before, '改订阅完成')
  })
  await hub.close()
})
