import assert from 'node:assert/strict'
import test from 'node:test'
import { MAX_FOCUS_KEYS, MAX_QUOTE_KEYS, STREAM_PRIORITY, budgetTopics, createStreamHub, engineTopicKey } from './streamHubCore.ts'

// v7-W7：单条推流连接最多 80 只证券（焦点证券最多 4 只），超了服务端整次拒绝；前端合并订阅时按优先级截断。
function fakeEnv() {
  let now = 0
  let seq = 0
  const timers = new Map()
  const sources = []
  const updates = []
  const env = {
    debounceMs: 80,
    setTimeout: (fn, ms) => { const id = ++seq; timers.set(id, { at: now + ms, fn }); return id },
    clearTimeout: id => { timers.delete(id) },
    isHidden: () => false,
    updateTopics: async (id, topics) => { updates.push(topics); return true },
    createEventSource: url => {
      const listeners = new Map()
      const source = {
        url, closed: false, onopen: null, onerror: null,
        addEventListener(type, fn) { listeners.set(type, [...(listeners.get(type) ?? []), fn]) },
        close() { this.closed = true },
        emit(type, topic, data) { for (const fn of listeners.get(type) ?? []) fn({ data: JSON.stringify({ topic, data }) }) },
      }
      sources.push(source)
      return source
    },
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
  return { env, advance, sources, updates }
}

const flush = () => new Promise(resolve => setImmediate(resolve))
const quotes = (n, from = 0) => Array.from({ length: n }, (_, i) => `quote:stock:${String(600000 + from + i)}`)
const topicsOf = url => decodeURIComponent(url.split('topics=')[1]).split(',')
const engineKeys = topics => new Set(topics.map(engineTopicKey).filter(Boolean).map(x => x.key))

test('engineTopicKey counts securities, not topics', () => {
  assert.deepEqual(engineTopicKey('quote:stock:600519'), { key: 'stock:600519', focus: false })
  assert.deepEqual(engineTopicKey('bar:fund:510300:1d'), { key: 'fund:510300', focus: true })
  assert.deepEqual(engineTopicKey('minute:index:sh000300'), { key: 'index:sh000300', focus: true })
  assert.equal(engineTopicKey('news'), null)
  assert.equal(engineTopicKey('us:quote:AAPL'), null)
  assert.equal(engineTopicKey('crypto:okx:spot:BTCUSDT'), null)
})

test('budgetTopics keeps the first groups and the first topics of a group', () => {
  // 焦点证券的 4 个主题只占 1 只名额；资讯等非行情主题不占名额。
  const focus = ['quote:stock:600519', 'bar:stock:600519:1d', 'minute:stock:600519', 'tick:stock:600519']
  const r = budgetTopics([focus, [...quotes(85), 'news'], quotes(6, 200)], 80, 4)
  const keys = engineKeys(r.topics)
  assert.equal(keys.size, 80)
  assert.ok(focus.every(t => r.topics.includes(t)))
  assert.ok(r.topics.includes('news'))
  // 列表前 79 只留下，后 6 只与全局组件的 6 只被截掉。
  assert.ok(r.topics.includes('quote:stock:600078'))
  assert.ok(!r.topics.includes('quote:stock:600079'))
  assert.equal(r.dropped.length, 6 + 6)
  assert.ok(r.dropped.includes('quote:stock:600200'))
})

test('budgetTopics caps focus securities separately', () => {
  const focus = n => [`bar:stock:${600000 + n}:1d`, `quote:stock:${600000 + n}`]
  const r = budgetTopics([0, 1, 2, 3, 4].map(focus), MAX_QUOTE_KEYS, MAX_FOCUS_KEYS)
  assert.deepEqual(r.dropped, ['bar:stock:600004:1d'])
  // 第 5 只的快照主题不受焦点上限影响。
  assert.ok(r.topics.includes('quote:stock:600004'))
})

test('hub never sends more than 80 securities and drops global subscribers first', async () => {
  const fake = fakeEnv()
  const hub = createStreamHub(fake.env)
  // ⌘K 这样的全局组件先订阅（优先级 0），看盘页列表后订阅（优先级 20）：名额不够时先丢全局组件的。
  hub.subscribe({ topics: quotes(6, 500), handlers: { quote: () => {} } })
  hub.subscribe({ topics: ['news', 'alerts'], handlers: { news: () => {} } })
  const list = hub.subscribe({ topics: quotes(78), handlers: { quote: () => {} }, priority: STREAM_PRIORITY.list })
  hub.subscribe({ topics: ['quote:stock:600000', 'bar:stock:600000:1d', 'minute:stock:600000', 'tick:stock:600000'], handlers: { quote: () => {} }, priority: STREAM_PRIORITY.focus })
  fake.advance(80)
  const first = topicsOf(fake.sources[0].url)
  assert.equal(engineKeys(first).size, 80)
  assert.ok(first.includes('news') && first.includes('alerts'))
  assert.ok(first.includes('quote:stock:600077'))
  assert.ok(first.includes('quote:stock:600500') && first.includes('quote:stock:600501'))
  assert.ok(!first.includes('quote:stock:600502'))
  assert.equal(hub.getDropped().length, 4)
  assert.equal(hub.isDropped(quotes(6, 500)), true)
  assert.equal(hub.isDropped(quotes(78)), false)

  // 看盘页离开：全局组件的 6 只补上名额（连接内改订阅）。
  const source = fake.sources[0]
  source.onopen()
  source.emit('hello', '', { id: 'c1' })
  let budgetChanges = 0
  hub.subscribeBudget(() => { budgetChanges += 1 })
  list()
  fake.advance(80)
  await flush()
  assert.equal(budgetChanges, 1)
  assert.deepEqual(hub.getDropped(), [])
  const updated = fake.updates.at(-1)
  assert.ok(quotes(6, 500).every(t => updated.includes(t)))
  assert.ok(!updated.includes('quote:stock:600077'))
  assert.equal(fake.sources.length, 1)
})

test('a full budget is stable: re-planning the same subscribers does not reconnect', () => {
  const fake = fakeEnv()
  const hub = createStreamHub(fake.env)
  hub.subscribe({ topics: quotes(90), handlers: { quote: () => {} }, priority: STREAM_PRIORITY.list })
  fake.advance(80)
  fake.sources[0].onopen()
  fake.sources[0].emit('hello', '', { id: 'c1' })
  // 同样的主题再订一次（另一个组件），截断结果不变，不改订阅也不重连。
  const off = hub.subscribe({ topics: quotes(3), handlers: { quote: () => {} } })
  fake.advance(200)
  off()
  fake.advance(200)
  assert.equal(fake.sources.length, 1)
  assert.equal(fake.updates.length, 0)
  assert.equal(hub.getDropped().length, 10)
  assert.equal(hub.debug().dropped.length, 10)
})
