import assert from 'node:assert/strict'
import test from 'node:test'
import { fmtOvPct, fmtOvPrice, overviewAsOf, overviewAvailable, overviewCells, overviewDrawdown, overviewRange } from './overviewModel.ts'

// v8-G2（方案 4.6、0.4 三态）：概况标签的出与不出、怎么写；数字由服务端给。
const full = {
  bars: 400, firstDate: '2025-11-01', asOf: '2026-12-18', last: 120,
  chg5: 1.234, chg20: -2.5, chg60: 10, chg1y: 35.6, yearFrom: '2025-12-18',
  high52: 150, high52Date: '2026-03-11', low52: 80, low52Date: '2026-04-08', rangePos: 57.142857, fromHigh: -20,
  maxDrawdown: -28.44, maxDrawdownFrom: '2026-03-11', maxDrawdownTo: '2026-04-08',
}

test('v8-G2: overview tab shows only with ≥5 bars and at least one figure; undefined (loading) counts as present', () => {
  assert.equal(overviewAvailable(undefined), true, 'still loading → keep the tab so the selection does not jump')
  assert.equal(overviewAvailable(null), false)
  assert.equal(overviewAvailable({ ...full, bars: 4 }), false)
  assert.equal(overviewAvailable({ ...full, bars: 5, chg5: null, chg20: null, chg60: null, chg1y: null, high52: null, maxDrawdown: null }), false,
    'exactly 5 bars gives no 5-bar change: nothing to show → no tab')
  assert.equal(overviewAvailable({ ...full, bars: 6, chg20: null, chg60: null, chg1y: null, high52: null, maxDrawdown: null }), true)
})

test('v8-G2: change cells say 日 for US and 天 for crypto, and skip figures that cannot be computed', () => {
  assert.deepEqual(overviewCells(full, '日').map((c) => c.label), ['近 5 日', '近 20 日', '近 60 日', '近 1 年'])
  assert.deepEqual(overviewCells({ ...full, chg60: null, chg1y: null }, '天').map((c) => c.label), ['近 5 天', '近 20 天'])
  assert.equal(fmtOvPct(1.234), '+1.23%')
  assert.equal(fmtOvPct(-2.5, 1), '-2.5%')
  assert.equal(fmtOvPct(0), '0.00%')
})

test('v8-G2: 52-week range bar needs high, low and position; drawdown line only when there is a drawdown', () => {
  const r = overviewRange(full)
  assert.equal(r.low, 80)
  assert.equal(r.highDate, '03-11')
  assert.equal(r.lowDate, '04-08')
  assert.ok(Math.abs(r.pos - 57.142857) < 1e-9)
  assert.equal(r.fromHigh, -20)
  assert.equal(overviewRange({ ...full, high52: null }), null)
  assert.equal(overviewRange({ ...full, rangePos: 140 }).pos, 100, 'clamped')
  assert.deepEqual(overviewDrawdown(full), { value: -28.44, text: '（03-11 → 04-08）' })
  assert.equal(overviewDrawdown({ ...full, maxDrawdown: null }), null)
  assert.equal(overviewDrawdown({ ...full, maxDrawdown: 0 }), null, 'no 0 shown')
})

test('v8-G2: as-of text is the exchange date — US Eastern close, crypto UTC day', () => {
  assert.equal(overviewAsOf(full, 'us'), '截至美东 12-18 收盘')
  assert.equal(overviewAsOf(full, 'crypto'), '截至 UTC 12-18')
  assert.equal(overviewAsOf({ ...full, asOf: '' }, 'us'), '')
})

test('v8-G2: prices keep thousands separators for big numbers and 4 significant digits for small coins', () => {
  assert.equal(fmtOvPrice(98765.4321), '98,765.43')
  assert.equal(fmtOvPrice(123.456), '123.46')
  assert.equal(fmtOvPrice(0.012346), '0.01235')
})
