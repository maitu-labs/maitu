import assert from 'node:assert/strict'
import test from 'node:test'
import { alertLevels, costLevel, costLine, costPctText, positionCost } from './decisionModel.ts'

const view = (positions) => ({ state: { positions } })

test('positionCost divides the account cost by quantity, per kind and code', () => {
  const v = view([
    { code: '000333', kind: 'stock', qty: 1000, cost: 93380 },
    { code: '510300', kind: 'fund', qty: 30000, cost: 102900 },
    { code: '000333', kind: 'stock', qty: 0, cost: 0 },
  ])
  assert.deepEqual(positionCost(v, 'stock', '000333'), { avg: 93.38, qty: 1000 })
  assert.equal(positionCost(v, 'fund', '510300').avg, 3.43)
  assert.equal(positionCost(v, 'stock', '510300'), null)
  assert.equal(positionCost(null, 'stock', '000333'), null)
  // 旧数据没有 kind：按股票算。
  assert.deepEqual(positionCost(view([{ code: '600519', kind: '', qty: 100, cost: 150000 }]), 'stock', '600519'), { avg: 1500, qty: 100 })
})

test('cost line labels round to one decimal so the line is not redrawn on every tick', () => {
  assert.equal(costPctText(93.84, 93.38), '+0.5%')
  assert.equal(costPctText(93.86, 93.38), '+0.5%')
  assert.equal(costPctText(72.5, 93.38), '−22.4%')
  assert.equal(costPctText(93.38, 93.38), '0.0%')
  assert.equal(costPctText(0, 93.38), '')
  assert.deepEqual(costLevel(93.38, 93.84, 2), { price: 93.38, title: '成本 93.38（+0.5%）', tone: 'cost', edgeText: '成本 93.38（+0.5%）' })
  assert.equal(costLevel(3.43, 0, 3).title, '成本 3.430')
  assert.equal(costLine(93.38, 93.84, 2), '成本 93.38 · 浮盈 +0.5%')
  assert.equal(costLine(93.38, 90, 2), '成本 93.38 · 浮亏 −3.6%')
  assert.equal(costLine(93.38, 0, 2), '成本 93.38')
})

test('alert lines: enabled price alerts of this security only, one line per distinct level', () => {
  const alerts = [
    { id: 1, kind: 'stock', code: '600519', metric: 'price', op: 'gte', threshold: 1550, enabled: true },
    { id: 2, kind: 'stock', code: '600519', metric: 'price', op: 'lte', threshold: 1380, enabled: true },
    { id: 3, kind: 'stock', code: '600519', metric: 'price', op: 'gte', threshold: 1600, enabled: false },
    { id: 4, kind: 'stock', code: '600519', metric: 'change_pct', op: 'gte', threshold: 5, enabled: true },
    { id: 5, kind: 'stock', code: '000333', metric: 'price', op: 'gte', threshold: 100, enabled: true },
    { id: 6, kind: 'stock', code: '600519', metric: 'price', op: 'gte', threshold: 1550, enabled: true },
  ]
  assert.deepEqual(alertLevels(alerts, 'stock', '600519', 2).map((l) => l.title), ['预警 ≥ 1550.00', '预警 ≤ 1380.00'])
  assert.equal(alertLevels(alerts, 'stock', '600519', 2)[0].tone, 'alert')
  assert.deepEqual(alertLevels(null, 'stock', '600519', 2), [])
})
