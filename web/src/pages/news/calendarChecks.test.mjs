import test from 'node:test'
import assert from 'node:assert/strict'
import { calendarChecks } from './calendarChecks.ts'

const today = '2026-12-26'
const complete = { checkedAt: '2026-12-25T17:20:00Z', verified: true }

test('按北京时间含今天 7 天统计，分市场、跨年、排除范围外和预测市场', () => {
  const events = [
    { date: today, kind: 'stock' }, { date: '2027-01-01', kind: 'fund' },
    { date: '2026-12-25', kind: 'stock' }, { date: '2027-01-02', kind: 'stock' },
    { date: '2026-12-31', kind: 'us' }, { series: 'pm', start: today },
  ]
  const [cn, us] = calendarChecks(events, { cn: complete, us: complete }, today)
  assert.match(cn.text, /12-26 01:20/)
  assert.match(cn.text, /命中 2 条/)
  assert.match(us.text, /命中 1 条/)
})

test('只在确实检查过时显示命中 0，未知或局部检查不能用零冒充', () => {
  const [cn, us] = calendarChecks([], { us: complete }, today)
  assert.match(cn.text, /还没核实/)
  assert.doesNotMatch(cn.text, /0 条|没有/)
  assert.match(us.text, /命中 0 条/)
  const [partial] = calendarChecks([{ date: today, kind: 'stock' }], { cn: { ...complete, verified: false } }, today)
  assert.match(partial.text, /还没核实/)
  assert.match(partial.text, /1 条/)
  const [, imported] = calendarChecks([{ date: today, kind: 'us' }], {}, today)
  assert.match(imported.text, /还没核实.*未来 7 天 1 条/)
  assert.doesNotMatch(imported.text, /检查时间|命中 0 条/)
})
