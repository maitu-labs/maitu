import assert from 'node:assert/strict'
import test from 'node:test'
import { minuteSlotTime } from '../pages/watch/liveModel.ts'
import { measureMinutes, minuteLabel, pickMinute } from './minuteRange.ts'

const date = '2026-12-25'
const point = (i, price = 114, vol = 100) => ({ i, price, t: minuteSlotTime(date, i), vol })
const points = [664, 642, 510, 884, 817, 869, 6011, 3025, 2635, 1059, 1018, 1601, 1032, 4358, 8230]
  .map((v, i) => point(i + 193, i === 0 ? 113.52 : i === 14 ? 114.90 : 114, v * 100))
const day = { date, points }
const selection = pickMinute(pickMinute(null, date, 207), date, 193)
const now = points.at(-1).t

test('中芯 14:14 → 14:28 倒选，按 A 价算涨幅，量只取 (A,B]', () => {
  assert.deepEqual(selection, { date, a: 193, b: 207, active: 'a' })
  const { range } = measureMinutes(day, selection, now)
  assert.equal(minuteLabel(date, range.a.i), '14:14')
  assert.equal(minuteLabel(date, range.b.i), '14:28')
  assert.equal(range.change.toFixed(2), '1.38')
  assert.equal(range.pct.toFixed(2), '1.22')
  assert.equal(range.volume, 3269100)
  assert.equal(range.preview, false)
  assert.equal(pickMinute(selection, date, 194).a, 194)
})

test('午休只走一格，零量保留，校准后按原槽重算', () => {
  const sel = { date, a: 119, b: 120 }
  const a = point(119), b = point(120, 115, 0)
  assert.equal(minuteLabel(date, a.i), '11:30')
  assert.equal(minuteLabel(date, b.i), '13:01')
  assert.equal(measureMinutes({ date, points: [a, b] }, sel, now).range.volume, 0)
  assert.equal(measureMinutes({ date, points: [a, point(120, 116)] }, sel, now).range.change, 2)
})

test('中间缺格只缺量，缺端点、跨日、同点、竞价、未来不能给数', () => {
  const gap = measureMinutes({ date, points: points.filter(p => p.i !== 200) }, selection, now)
  assert.equal(gap.range.volume, null)
  assert.equal(gap.range.pct.toFixed(2), '1.22')
  assert.equal(measureMinutes({ date, points: points.slice(1) }, selection, now).range, undefined)
  assert.equal(measureMinutes({ ...day, date: '2026-12-24' }, selection, now).range, undefined)
  assert.equal(measureMinutes(day, { ...selection, b: 193 }, now).range, undefined)
  assert.equal(measureMinutes(day, selection, now, () => '09:25 撮合').range, undefined)
  assert.equal(measureMinutes(day, selection, now - 61).range, undefined)
  assert.ok(measureMinutes(day, selection, now - 1).range.preview)
  assert.ok(measureMinutes(day, selection, now, t => t === now ? '14:27:55' : null).range.preview)
})
