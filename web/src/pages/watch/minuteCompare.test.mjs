import assert from 'node:assert/strict'
import test from 'node:test'
import { readFileSync } from 'node:fs'
import { measureMinutes } from '../../charts/minuteRange.ts'
import { minuteSlotTime } from './liveModel.ts'
import { comparisonChoices, comparisonPath, compareMinutes } from './minuteCompare.ts'

const stock = { kind: 'stock', code: '688981', name: '中芯国际' }
const target = { kind: 'index', code: '000688', name: '科创50' }
const date = '2026-12-25'
const point = (i, price) => ({ i, price, t: minuteSlotTime(date, i), vol: 100 })
const day = { date, points: [point(193, 113.52), point(194, 113.40), point(207, 114.90)] }
const end = minuteSlotTime(date, 207)
const { range } = measureMinutes(day, { date, a: 193, b: 207 }, end)
const data = { ...target, date, code: 'sh000688', points: [point(193, 1228.72), point(207, 1242.28)] }
const compare = (other = data, at = end, r = range, time = '') => compareMinutes(day, r, time, target, { data: other, startedAt: at })

test('去重并排除当前、场外、海外和没有分时的指数，沪指与平安银行不互相排除', () => {
  const bank = { ...stock, code: '000001', name: '平安银行' }
  const index = { ...target, code: '000001', name: '上证指数' }
  assert.deepEqual(comparisonChoices(stock, [stock, bank, index, target, target, { ...stock, kind: 'ofund' },
    { ...target, code: '000985' }, { ...target, code: 'SPX' }]), [bank, index, target])
})

test('同一起点归零，先相减再舍入，缺点断开，另一条线保留真实点', () => {
  const { result } = compare()
  assert.equal(result.pct.toFixed(2), '1.10')
  assert.equal(result.delta.toFixed(2), '0.11')
  assert.deepEqual(result.points[0], { time: '14:14', main: 0, peer: 0 })
  assert.equal(result.points.length, 15)
  assert.equal(result.points[1].peer, null)
  assert.ok(result.points[1].main < 0)
  assert.equal(comparisonPath([0, 1, null, 2], x => x), 'M0 0 L1 1  M3 2')
  const hs = { ...target, code: '000300' }
  const hsd = { ...data, code: 'sh000300', points: [point(193, 3903.96), point(207, 3912.46)] }
  assert.equal(compareMinutes(day, range, '', hs, { data: hsd, startedAt: end }).result.delta.toFixed(2), '1.00')
})

test('两边都必须收完，参照发起时还差一秒也不算，走到下一分钟不能自动补全', () => {
  assert.match(compare(data, end - 1).error, /到 14:14/)
  assert.match(compare(data, end, { ...range, preview: true }).error, /未收完/)
  assert.match(compare(data, end, range, date + ' 14:27:59').error, /未收完/)
  assert.ok(compare(data, end, range, date + ' 14:28:00').result)
  const lunch = { date, points: [point(119, 10), point(120, 11)] }
  const measured = measureMinutes(lunch, { date, a: 119, b: 120 }, end).range
  assert.equal(compareMinutes(lunch, measured, '', target, { startedAt: end, data: { ...data, ...lunch } }).result.points.length, 2)
})

test('代码、类型、日期、结束秒、序号错位，停牌和未成交占位都不作价', () => {
  for (const diff of [{ code: '000688' }, { kind: 'stock' }, { date: '2026-12-24' }, { points: [] },
    { points: data.points.map(p => ({ ...p, vol: 0 })) }, { points: data.points.map(p => ({ ...p, i: p.i + 1 })) },
    { points: data.points.map(p => ({ ...p, t: p.t - 1 })) }, { points: data.points.slice(1) }]) {
    assert.equal(compare({ ...data, ...diff }).result, undefined)
  }
})

test('对照只有一个主动取数入口，不建立行情推送或轮询', () => {
  const src = readFileSync(new URL('./MinuteCompare.tsx', import.meta.url), 'utf8')
  assert.equal(src.match(/api\.securityMinute\(/g)?.length, 1)
  assert.doesNotMatch(src, /useMinuteFeed|useQuote|subscribe|useVisibilityPoll|setInterval/)
})
