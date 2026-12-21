import assert from 'node:assert/strict'
import test from 'node:test'
import { buildStreamURL, createStreamHub, nextBackoff, normalizeTopics, parseEnvelope, statusAfterFailure } from './streamHubCore.ts'

// 可控的假时钟与假 EventSource。
function fakeEnv({ supported = true } = {}) {
  let now = 0
  let seq = 0
  const timers = new Map()
  const sources = []
  let hidden = false
  const env = {
    debounceMs: 80,
    setTimeout: (fn, ms) => { const id = ++seq; timers.set(id, { at: now + ms, fn }); return id },
    clearTimeout: id => { timers.delete(id) },
    isHidden: () => hidden,
    createEventSource: supported ? url => {
      const listeners = new Map()
      const source = {
        url, closed: false, onopen: null, onerror: null,
        addEventListener(type, fn) { listeners.set(type, [...(listeners.get(type) ?? []), fn]) },
        close() { this.closed = true },
        emit(type, topic, data) { for (const fn of listeners.get(type) ?? []) fn({ data: JSON.stringify({ topic, data }) }) },
        emitRaw(type, raw) { for (const fn of listeners.get(type) ?? []) fn({ data: raw }) },
        listenerCount: type => (listeners.get(type) ?? []).length,
      }
      sources.push(source)
      return source
    } : null,
  }
  const advance = ms => {
    const until = now + ms
    for (;;) {
      const due = [...timers.entries()].filter(([, t]) => t.at <= until).sort((a, b) => a[1].at - b[1].at)[0]
      if (!due) break
      timers.delete(due[0])
      now = due[1].at
      due[1].fn()
    }
    now = until
  }
  const open = () => sources.filter(s => !s.closed)
  return { env, advance, sources, open, setHidden: value => { hidden = value } }
}

test('normalizeTopics splits, trims, deduplicates and sorts', () => {
  assert.deepEqual(normalizeTopics('news, alerts,news,,quote:stock:600000'), ['alerts', 'news', 'quote:stock:600000'])
  assert.deepEqual(normalizeTopics(['pm', 'alerts', 'pm']), ['alerts', 'pm'])
  assert.deepEqual(normalizeTopics(null), [])
  assert.equal(buildStreamURL(['news', 'alerts']), '/api/stream?mux=1&delta=1&topics=alerts%2Cnews')
})

test('backoff grows exponentially and caps; failures move reconnecting -> offline', () => {
  assert.deepEqual([0, 1, 2, 3].map(n => nextBackoff(n)), [1000, 2000, 4000, 8000])
  assert.equal(nextBackoff(20), 30000)
  assert.equal(statusAfterFailure(1), 'reconnecting')
  assert.equal(statusAfterFailure(3), 'offline')
})

test('parseEnvelope routes mux payloads and tolerates legacy payloads', () => {
  assert.deepEqual(parseEnvelope('{"topic":"pm","data":{"a":1}}'), { topic: 'pm', data: { a: 1 } })
  assert.deepEqual(parseEnvelope('{"a":1}'), { topic: '', data: { a: 1 } })
})

test('all subscribers share one debounced connection with merged topics', () => {
  const { env, advance, sources, open } = fakeEnv()
  const hub = createStreamHub(env)
  const offNews = hub.subscribe({ topics: 'news', handlers: { news: () => {} } })
  const offAlerts = hub.subscribe({ topics: ['alerts'], handlers: { alert_triggered: () => {} } })
  const offQuote = hub.subscribe({ topics: 'quote:stock:600000,news', handlers: { stock_quote: () => {} } })
  assert.equal(sources.length, 0, 'debounced: nothing opened synchronously')
  advance(79)
  assert.equal(sources.length, 0)
  advance(1)
  assert.equal(sources.length, 1)
  assert.equal(sources[0].url, buildStreamURL(['alerts', 'news', 'quote:stock:600000']))
  assert.deepEqual(hub.debug().refs, { news: 2, alerts: 1, 'quote:stock:600000': 1 })
  // 退订共享主题的一方不重建连接。
  offQuote()
  advance(100)
  assert.equal(sources.length, 2, 'quote topic removed -> rebuild')
  assert.deepEqual(hub.debug().refs, { news: 1, alerts: 1 })
  assert.equal(open().length, 1, 'never more than one live connection')
  offNews()
  offAlerts()
  advance(100)
  assert.equal(open().length, 0, 'zero subscribers closes the connection')
  assert.equal(hub.getStatus(), 'idle')
})

test('unsubscribe + resubscribe of the same topics within debounce keeps the connection', () => {
  const { env, advance, sources } = fakeEnv()
  const hub = createStreamHub(env)
  const off = hub.subscribe({ topics: 'crypto:BTCUSDT', handlers: { crypto_tick: () => {} } })
  advance(80)
  sources[0].onopen()
  off()
  const off2 = hub.subscribe({ topics: 'crypto:BTCUSDT', handlers: { crypto_tick: () => {} } })
  advance(200)
  assert.equal(sources.length, 1)
  assert.equal(sources[0].closed, false)
  off2()
})

test('events are routed by envelope topic, not by event name alone', () => {
  const { env, advance, sources } = fakeEnv()
  const hub = createStreamHub(env)
  const strip = []
  const chart = []
  hub.subscribe({ topics: 'crypto:BTCUSDT', handlers: { crypto_tick: (data, topic) => strip.push([topic, data.price]) } })
  hub.subscribe({ topics: 'crypto:binance:perp:BTCUSDT', handlers: { crypto_tick: (data, topic) => chart.push([topic, data.price]), crypto_bar: () => {} } })
  advance(80)
  const es = sources[0]
  assert.equal(es.listenerCount('crypto_tick'), 1, 'one DOM listener per event type')
  es.emit('crypto_tick', 'crypto:binance:perp:BTCUSDT', { price: 2 })
  es.emit('crypto_tick', 'crypto:BTCUSDT', { price: 1 })
  es.emitRaw('crypto_tick', '{not json')
  assert.deepEqual(strip, [['crypto:BTCUSDT', 1]], 'strip never sees perp ticks')
  assert.deepEqual(chart, [['crypto:binance:perp:BTCUSDT', 2]])
})

test('a throwing subscriber does not break delivery to others', () => {
  const { env, advance, sources } = fakeEnv()
  const hub = createStreamHub(env)
  const got = []
  hub.subscribe({ topics: 'pm', handlers: { tick: () => { throw new Error('boom') } } })
  hub.subscribe({ topics: 'pm', handlers: { tick: data => got.push(data) } })
  advance(80)
  sources[0].emit('tick', 'pm', { n: 1 })
  assert.deepEqual(got, [{ n: 1 }])
})

test('errors reconnect with exponential backoff, status machine and onReconnect callbacks', () => {
  const { env, advance, sources, open } = fakeEnv()
  const hub = createStreamHub(env)
  const statuses = []
  hub.subscribeStatus(status => statuses.push(status))
  const reconnects = []
  hub.subscribe({ topics: 'news', handlers: { news: () => {} }, onReconnect: info => reconnects.push(info.first) })
  advance(80)
  assert.equal(hub.getStatus(), 'connecting')
  sources[0].onopen()
  assert.equal(hub.getStatus(), 'connected')
  assert.deepEqual(reconnects, [true])
  sources[0].onerror()
  assert.equal(sources[0].closed, true, 'failed source is closed manually')
  assert.equal(hub.getStatus(), 'reconnecting')
  advance(999)
  assert.equal(sources.length, 1)
  advance(1)
  assert.equal(sources.length, 2, 'retry after 1s')
  sources[1].onerror()
  advance(2000)
  sources[2].onerror()
  assert.equal(hub.getStatus(), 'offline', 'third consecutive failure -> offline')
  advance(3999)
  assert.equal(sources.length, 3)
  advance(1)
  assert.equal(sources.length, 4, 'retry after 4s')
  sources[3].onopen()
  assert.equal(hub.getStatus(), 'connected')
  assert.deepEqual(reconnects, [true, false])
  assert.equal(open().length, 1)
  assert.deepEqual(statuses, ['connecting', 'connected', 'reconnecting', 'offline', 'connected'])
  // 新订阅者加入已在线连接（主题已存在）：立即收到首次连接回调。
  const late = []
  hub.subscribe({ topics: 'news', handlers: { news: () => {} }, onReconnect: info => late.push(info.first) })
  assert.deepEqual(late, [true])
})

test('stale sources cannot change state after a rebuild', () => {
  const { env, advance, sources } = fakeEnv()
  const hub = createStreamHub(env)
  hub.subscribe({ topics: 'news', handlers: { news: () => {} } })
  advance(80)
  hub.subscribe({ topics: 'alerts', handlers: { alert_triggered: () => {} } })
  advance(80)
  assert.equal(sources.length, 2)
  sources[0].onopen?.()
  sources[0].onerror?.()
  assert.equal(hub.getStatus(), 'connecting')
  assert.equal(sources.length, 2, 'stale error does not schedule a retry')
})

test('visibility return reconnects immediately and notifies onResume', () => {
  const { env, advance, sources, setHidden } = fakeEnv()
  const hub = createStreamHub(env)
  const resumes = []
  hub.subscribe({ topics: 'news', handlers: { news: () => {} }, onResume: info => resumes.push(info.connected) })
  advance(80)
  sources[0].onopen()
  sources[0].onerror()
  sources.length = 0
  setHidden(true)
  hub.handleVisibility()
  assert.deepEqual(resumes, [], 'hidden: no callbacks')
  setHidden(false)
  hub.handleVisibility()
  assert.equal(sources.length, 1, 'reconnects without waiting for backoff')
  assert.deepEqual(resumes, [false])
  sources[0].onopen()
  advance(60_000)
  assert.equal(sources.length, 1, 'pending retry timer was cancelled')
  hub.handleVisibility()
  assert.deepEqual(resumes, [false, true])
})

test('unsupported EventSource goes straight to offline so callers fall back to polling', () => {
  const { env, advance } = fakeEnv({ supported: false })
  const hub = createStreamHub(env)
  hub.subscribe({ topics: 'alerts', handlers: {} })
  advance(80)
  assert.equal(hub.getStatus(), 'offline')
})

// v7 N3：顶栏状态点用的只读统计：状态从什么时候开始、各类主题最近一次收到事件的时间、连续失败次数。
test('stats record when the status changed and when each topic family last pushed', async () => {
  const { topicFamily } = await import('./streamHubCore.ts')
  assert.equal(topicFamily('quote:stock:600519', 'quote'), 'quote')
  assert.equal(topicFamily('news', 'news'), 'news')
  assert.equal(topicFamily('', 'tick'), 'tick')
  const { env, advance, open } = fakeEnv()
  const hub = createStreamHub(env)
  hub.subscribe({ topics: ['news', 'quote:stock:600519'], handlers: { news: () => {}, quote: () => {} } })
  advance(100)
  const src = open()[0]
  src.onopen?.()
  const before = hub.stats()
  assert.equal(before.status, 'connected')
  assert.ok(before.since > 0)
  assert.equal(before.lastAt.news, undefined)
  src.emit('news', 'news', { id: 'x' })
  src.emit('quote', 'quote:stock:600519', { price: 1 })
  const after = hub.stats()
  assert.ok(after.lastAt.news > 0 && after.lastAt.quote > 0)
  after.lastAt.news = 0
  assert.ok(hub.stats().lastAt.news > 0, '返回的是副本')
  src.onerror?.()
  assert.equal(hub.stats().status, 'reconnecting')
  assert.equal(hub.stats().failures, 1)
  assert.ok(hub.stats().downSince > 0, '离开已连接时记下断开起点')
  assert.equal(after.downSince, 0, '已连接时为 0')
})
