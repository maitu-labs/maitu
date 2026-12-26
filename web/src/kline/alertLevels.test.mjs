import test from 'node:test'
import assert from 'node:assert/strict'
import { alertLevels } from './alertLevels.ts'
import { usDigits } from '../pages/watch/usWatchModel.ts'

test('按告警价本身选精度，换股、停用和非价格规则不留线', () => {
  const a = { kind: 'us', code: 'AAA', enabled: true, metric: 'price', threshold: 0.9876, op: 'lte' }
  const rules = [a, a, { ...a, enabled: false, threshold: 2 }, { ...a, metric: 'change_pct', threshold: 3 },
    { ...a, kind: 'stock', threshold: 4 }, { ...a, op: 'gte', threshold: 1.23 }]
  const lines = alertLevels(rules, 'us', 'AAA', usDigits)
  assert.deepEqual(lines.map(l => l.title), ['预警 ≤ 0.9876', '预警 ≥ 1.23'])
  assert.deepEqual(lines.map(l => l.price), [0.9876, 1.23])
  assert.deepEqual(alertLevels(rules, 'us', 'BBB', usDigits), [])
  assert.deepEqual(alertLevels(rules, 'stock', 'AAA', 2).map(l => l.title), ['预警 ≤ 4.00'])
})
