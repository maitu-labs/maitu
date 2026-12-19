import test from 'node:test'
import assert from 'node:assert/strict'
import { metaLength } from '../../ui/stateViewsModel.ts'
import { CALENDAR_RANGES, bjToday, calendarEvents, calendarMeta, eventDay, groupByWeek, isPredictionEvent, weekStart } from './calendarFilter.ts'

const items = [
  { id: 1, code: '600519', type: 'lockup', title: '限售解禁', date: '2027-01-05' },
  { id: 2, code: '600519', type: 'earnings_forecast', title: '业绩预告', date: '2026-12-02' },
  { id: 3, series: 'btc-up-or-down', title: 'Bitcoin Up or Down', start: '2026-12-20T00:00:00Z' },
  { id: 4, code: '000001', type: 'dividend', title: '除权除息', date: '2026-12-18' },
  { id: 5, code: '000333', type: 'buyback', title: '回购', date: '2026-12-22' },
  { id: 6, code: '000651', type: 'custom_csv', title: '自定义', date: '2026-12-19' },
]

test('bjToday uses the Beijing calendar day regardless of the machine timezone', () => {
  assert.equal(bjToday(Date.UTC(2026, 11, 17, 15, 59)), '2026-12-17') // 北京 23:59
  assert.equal(bjToday(Date.UTC(2026, 11, 17, 16, 0)), '2026-12-18') // 北京 00:00
})

test('eventDay prefers date and falls back to the date part of start', () => {
  assert.equal(eventDay({ date: '2026-12-18' }), '2026-12-18')
  assert.equal(eventDay({ start: '2026-12-20T00:00:00Z' }), '2026-12-20')
  assert.equal(eventDay({}), '')
})

test('prediction-market events are recognised by series without type', () => {
  assert.equal(isPredictionEvent(items[2]), true)
  assert.equal(isPredictionEvent(items[0]), false)
  assert.equal(isPredictionEvent({ id: 9, title: '无类型' }), false)
})

test('calendarEvents defaults to today onward, drops prediction markets and sorts by date', () => {
  const out = calendarEvents(items, { today: '2026-12-18' })
  assert.deepEqual(out.map((e) => e.id), [4, 6, 5, 1]) // 今天的事件保留；12-02 已过去；预测市场不进日历
  assert.deepEqual(calendarEvents(items, { today: '2026-12-18', includePast: true }).map((e) => e.id), [2, 4, 6, 5, 1])
  assert.deepEqual(calendarEvents(null, { today: '2026-12-18' }), [])
  assert.deepEqual(calendarEvents([{ id: 7, title: '没日期', code: '600000', type: 'lockup' }], { today: '2026-12-18' }), [])
})

test('weekStart returns the Monday of the week', () => {
  assert.equal(weekStart('2026-12-18'), '2026-12-14') // 周五
  assert.equal(weekStart('2026-12-14'), '2026-12-14') // 周一
  assert.equal(weekStart('2026-12-20'), '2026-12-14') // 周日
  assert.equal(weekStart('2027-01-01'), '2026-12-28')
  assert.equal(weekStart('bad'), '')
})

test('groupByWeek opens this week and next week and collapses later weeks', () => {
  const weeks = groupByWeek(calendarEvents(items, { today: '2026-12-18' }), '2026-12-18')
  assert.deepEqual(weeks.map((w) => [w.label, w.open, w.items.map((e) => e.id)]), [
    ['本周 · 12-14 – 12-20', true, [4, 6]],
    ['下周 · 12-21 – 12-27', true, [5]],
    ['01-04 – 01-10', false, [1]],
  ])
})

test('groupByWeek opens the first group when this and next week are empty', () => {
  const weeks = groupByWeek([{ id: 1, code: '600519', type: 'lockup', title: '解禁', date: '2027-02-01' }], '2026-12-18')
  assert.equal(weeks.length, 1)
  assert.equal(weeks[0].open, true)
  assert.equal(weeks[0].label, '02-01 – 02-07')
  assert.deepEqual(groupByWeek([], '2026-12-18'), [])
})

test('groupByWeek labels last week when past events are included', () => {
  const weeks = groupByWeek(calendarEvents(items, { today: '2026-12-18', includePast: true }), '2026-12-18')
  assert.equal(weeks[0].label, '11-30 – 12-06')
  assert.equal(weeks[0].open, false)
  assert.equal(groupByWeek([{ id: 1, title: 'x', date: '2026-12-08' }], '2026-12-18')[0].label, '上周 · 12-07 – 12-13')
})

test('calendar ranges default to watchlist + holdings and meta stays within 12 characters', () => {
  assert.deepEqual(CALENDAR_RANGES.map((r) => r.value), ['mine', 'market'])
  assert.equal(calendarMeta({ count: 12 }), '12 条 · 今天起')
  assert.equal(calendarMeta({ count: 30, includePast: true }), '30 条 · 近 30 天起')
  assert.equal(calendarMeta({ count: 500, truncated: true }), '前 500 条 · 今天起')
  for (const meta of [calendarMeta({ count: 500, truncated: true }), calendarMeta({ count: 500, includePast: true })]) assert.ok(metaLength(meta) <= 12, meta) // 与 Panel 的副标题计数同一口径
})
