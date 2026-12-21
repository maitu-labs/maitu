import assert from 'node:assert/strict'
import test from 'node:test'
import { splitUpcoming } from './predictUpcoming.ts'

const ev = (id, start) => ({ id, start: '2026-12-21T00:00:00Z', markets: [{ start }] })
const now = Date.parse('2026-12-21T01:30:00Z')

test('v7-W2：进行中的全显示，未开始的只显示下一场，其余折起来', () => {
  const list = [
    ev('a', '2026-12-21T01:15:00Z'), // 进行中
    ev('b', '2026-12-21T01:45:00Z'), // 下一场
    ev('c', '2026-12-21T02:00:00Z'),
    ev('d', '2026-12-21T02:15:00Z'),
    ev('e', '2026-12-21T02:30:00Z'),
  ]
  const { shown, folded } = splitUpcoming(list, now)
  assert.deepEqual(shown.map((e) => e.id), ['a', 'b'])
  assert.deepEqual(folded.map((e) => e.id), ['c', 'd', 'e'])
})

test('v7-W2：下一场按开始时间挑，不看列表顺序；全是进行中时不折；解析不了的当已开始', () => {
  const list = [ev('late', '2026-12-21T03:00:00Z'), ev('soon', '2026-12-21T02:00:00Z'), ev('bad', 'not-a-date')]
  const got = splitUpcoming(list, now)
  assert.deepEqual(got.shown.map((e) => e.id), ['soon', 'bad'])
  assert.deepEqual(got.folded.map((e) => e.id), ['late'])
  assert.deepEqual(splitUpcoming([ev('x', '2026-12-21T01:00:00Z')], now).folded, [])
  assert.deepEqual(splitUpcoming([], now), { shown: [], folded: [] })
  // 没有盘口时用事件的开始时间
  assert.deepEqual(splitUpcoming([{ id: 'm', start: '2026-12-21T02:00:00Z', markets: [] }, { id: 'n', start: '2026-12-21T02:15:00Z', markets: [] }], now).folded.map((e) => e.id), ['n'])
})
