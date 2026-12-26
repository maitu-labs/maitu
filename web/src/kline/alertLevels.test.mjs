import test from 'node:test'
import assert from 'node:assert/strict'
import { alertLevels, alertAxisDigits } from './alertLevels.ts'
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

test('美股按方向与真实阈值去重，标签和坐标轴不把价格舍入到同一档', () => {
  const a = { kind: 'us', code: 'AAA', enabled: true, metric: 'price', threshold: 1.231, op: 'gte' }
  const rules = [a, { ...a }, { ...a, threshold: 1.234 }, { ...a, threshold: 0.9876 }, { ...a, op: 'lte' }]
  const lines = alertLevels(rules, 'us', 'AAA', usDigits)
  assert.deepEqual(lines.map(l => l.title), ['预警 ≥ 1.231', '预警 ≥ 1.234', '预警 ≥ 0.9876', '预警 ≤ 1.231'])
  assert.equal(alertAxisDigits(2, lines), 4)
  assert.equal(alertAxisDigits(4, lines.slice(0, 1)), 4)
  assert.equal(alertAxisDigits(2, undefined), 2)
  assert.equal(alertAxisDigits(2, [{ price: 1.23e-7 }]), 9)
  const cn = rules.map(r => ({ ...r, kind: 'stock', code: '600519' }))
  assert.deepEqual(alertLevels(cn, 'stock', '600519', 2).map(l => l.title), ['预警 ≥ 1.23', '预警 ≥ 0.99', '预警 ≤ 1.23'])
})
