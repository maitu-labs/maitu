import test from 'node:test'
import assert from 'node:assert/strict'
import { chunk, duePolls, pickFeed, POLL_MS } from './watchFeed.ts'
import { LIST_TOPIC_CAP } from './watchModel.ts'
import { MAX_QUOTE_KEYS } from '../../hooks/streamHubCore.ts'

const list = (n) => Array.from({ length: n }, (_, i) => `s${i}`)
const id = (x) => x
const none = new Set()

test('P2-16：不超过名额时全部订阅，顺序不变', () => {
  const items = list(60)
  assert.deepEqual(pickFeed(items, id, { visible: new Set(['s59']), pinned: none, prev: none, cap: 60 }), items)
})

test('P2-16：91 只自选——看得见的行一定有推送，总数不超过 60，加焦点不超过单连接 80', () => {
  const items = list(91)
  const visible = new Set(items.slice(70, 91))
  const fed = pickFeed(items, id, { visible, pinned: new Set(['s5']), prev: new Set(items.slice(0, 60)), cap: LIST_TOPIC_CAP })
  assert.equal(fed.length, LIST_TOPIC_CAP)
  assert.ok(LIST_TOPIC_CAP + 1 <= MAX_QUOTE_KEYS)
  for (const v of visible) assert.ok(fed.includes(v), `${v} 看得见，要有推送`)
  assert.ok(fed.includes('s5'), '打开着的标签留着推送')
  assert.deepEqual(fed, [...fed].sort((a, b) => items.indexOf(a) - items.indexOf(b)), '按列表顺序，集合不变时订阅不变')
  // 滚回去一点、看得见的都已经在订阅里：订阅集合不变
  const again = pickFeed(items, id, { visible: new Set(items.slice(72, 85)), pinned: new Set(['s5']), prev: new Set(fed), cap: LIST_TOPIC_CAP })
  assert.deepEqual(again, fed)
})

test('P2-16：没有推送名额的行约 30 秒取一次价，刚取过的不重复取', () => {
  const at = { a: undefined, b: 1_000, c: 100_000 }
  assert.deepEqual(duePolls(['a', 'b', 'c'], (k) => at[k], 100_000 + 1_000), ['a', 'b'])
  assert.deepEqual(duePolls(['c'], (k) => at[k], 100_000 + POLL_MS), ['c'])
  assert.deepEqual(chunk(list(5), 2).map((x) => x.length), [2, 2, 1])
})
