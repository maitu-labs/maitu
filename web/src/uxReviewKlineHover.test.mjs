import assert from 'node:assert/strict'
import test from 'node:test'
import { SCENARIOS, resolveScenarioIds } from '../../tools/ux-review/scenarios.mjs'
import { hoverPoints, hoverProblems, sameBar, summarizeHover } from '../../tools/ux-review/kline-hover.mjs'

test('sameBar compares month-day, not the tail of the year', () => {
  assert.equal(sameBar('2026-12-11 周五', '2026-12-18'), false)
  assert.equal(sameBar('2026-11-06 周五', '2026-11-09'), false)
  assert.equal(sameBar('2026-12-11 周五', '2026-12-11'), true)
  assert.equal(sameBar('12-18 10:30', '2026-12-18 10:30'), true)
  assert.equal(sameBar('10:30', '2026-12-18 10:30'), true)
  assert.equal(sameBar('10:30', '10:31'), false)
  assert.equal(sameBar('', '2026-12-11'), false)
})

const frame = (over = {}) => ({ t: 0, top: 368, height: 192, width: 800, leftAxis: 0, rightAxis: 66, legendH: 40, legend: '2026-12-11', box: '2026-12-11 周五', cross: '2026-12-11', ...over })
const idle = frame({ legend: '2026-12-22', box: '', cross: '' })

test('a steady hover passes; entering the chart is not counted as a flip', () => {
  const full = summarizeHover([idle, frame(), frame()]), settled = summarizeHover([frame(), frame()])
  assert.deepEqual(hoverProblems(full, settled), [])
})

test('the reported bug fails on every count: height, legend, axis, flipping state and dates apart', () => {
  const bad = [frame(), frame({ top: 377, height: 183, legendH: 49, rightAxis: 52, legend: '2026-12-22', box: '', cross: '2026-12-18' }), frame({ cross: '2026-12-18' })]
  const sum = summarizeHover(bad)
  assert.equal(sum.flips, 2)
  assert.equal(sum.mismatch, 2)
  const text = hoverProblems(sum, sum).join('，')
  for (const word of ['图表高度', '图表位置', '图例高度', '右轴宽度', '悬停状态切换', '日期不一致']) assert.ok(text.includes(word), word)
  assert.deepEqual(hoverProblems(summarizeHover([]), summarizeHover([])), ['没有采到帧'])
})

test('hoverPoints covers the separator, the time axis edge and 4px above / 2px below the chart bottom', () => {
  const row = (top, height) => ({ top, height, bottom: top + height, left: 0, cells: [{ left: 0, width: 0 }, { left: 0, width: 1000 }, { left: 1000, width: 60 }] })
  const geo = { rows: [row(100, 200), row(300, 1), row(301, 60), row(361, 28)] }
  const at = Object.fromEntries(hoverPoints(geo).map((p) => [p.name, p.y]))
  assert.equal(at['分隔条上方 8px'], 292)
  assert.equal(at['时间轴上方 4px'], 357)
  assert.equal(at['图表底边上方 4px'], 385)
  assert.equal(at['图表底边下方 2px'], 391)
  assert.equal(hoverPoints({ rows: [row(0, 100), row(100, 28)] }).some((p) => p.name.includes('分隔条')), false)
  assert.deepEqual(hoverPoints(null), [])
})

test('X20 is registered once and can be selected by id', () => {
  assert.equal(SCENARIOS.filter((x) => x.id === 'X20').length, 1)
  assert.deepEqual(resolveScenarioIds('x20'), ['X20'])
})
