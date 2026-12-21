import assert from 'node:assert/strict'
import test from 'node:test'
import { findAsOfWithoutDate, findPlaceholderCells } from '../../tools/ux-review/checks.mjs'

// v8-G2：体验评审的两条新检查（方案 5.2 第 1、2 条）。
test('v8-G2: placeholder cells in new blocks are flagged (—, 0, empty), real values are not', () => {
  const found = findPlaceholderCells([
    { where: 'us-quote', text: '3.9 万亿美元' },
    { where: 'us-quote', text: '亏损' },
    { where: 'us-quote', text: '0.33%' },
    { where: 'overview', text: '+1.23%' },
    { where: 'overview', text: '—' },
    { where: 'overview', text: '0' },
    { where: 'overview', text: '  ' },
  ])
  assert.deepEqual(found.map((f) => f.kind), ['placeholder', 'zero', 'empty'])
  assert.deepEqual(findPlaceholderCells([]), [])
})

test('v8-G2: a block with data-asof must show a date or time', () => {
  const missing = findAsOfWithoutDate([
    { where: 'overview', asof: '2026-12-18', text: '近 5 日 +1.2% 截至美东 12-18 收盘' },
    { where: 'overview', asof: '2026-12-20', text: '近 5 天 +3.0% 截至 UTC 12-20' },
    { where: 'overview', asof: '2026-12-18', text: '近 5 日 +1.2%' },
    { where: 'other', asof: '', text: '没有日期也不检查' },
  ])
  assert.deepEqual(missing, [{ where: 'overview', asof: '2026-12-18' }])
})
