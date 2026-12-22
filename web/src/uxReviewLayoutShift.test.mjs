import assert from 'node:assert/strict'
import test from 'node:test'
import { SCENARIOS, resolveScenarioIds } from '../../tools/ux-review/scenarios.mjs'
import { summarizeShift } from '../../tools/ux-review/layout-shift.mjs'

test('summarizeShift reports how far the chart moved and which late block pushed it', () => {
  const s = summarizeShift({ cls: 0.1, log: [
    { t: 0, top: 213.3, height: 452, above: [['wtabs', 32], ['quote-head', 71.8]] },
    { t: 500, top: 238, height: 427, above: [['wtabs', 32], ['quote-head', 73], ['qnote', 23.5]] },
    { t: 900, top: 266.5, height: 399, above: [['wtabs', 32], ['quote-head', 73], ['quote-stats', 52]] },
  ] })
  assert.equal(s.range, 53.2)
  assert.equal(s.moves, 2)
  assert.equal(s.lastMoveAt, 900)
  assert.deepEqual(s.changed, ['quote-head 71.8→73', 'qnote 0→23.5', 'quote-stats 0→52'])
})

test('summarizeShift: a steady page has no moves; an empty log is not reported as a pass', () => {
  const one = summarizeShift({ cls: 0, log: [{ t: 0, top: 266.5, height: 399, above: [['wtabs', 32]] }] })
  assert.equal(one.moves, 0)
  assert.equal(one.frames, 1)
  const side = summarizeShift({ cls: 0.2, log: [{ t: 0, top: 113, height: 500, left: 22, width: 1396, above: [] }, { t: 400, top: 113, height: 500, left: 263, width: 886, above: [] }] })
  assert.equal(side.moves, 1, 'a side column that appears late moves the chart sideways')
  assert.equal(side.sideRange, 510)
  assert.equal(summarizeShift({ cls: 0, log: [] }).frames, 0)
})

test('X22 is registered once and can be selected by id', () => {
  assert.equal(SCENARIOS.filter((x) => x.id === 'X22').length, 1)
  assert.deepEqual(resolveScenarioIds('x22'), ['X22'])
})
