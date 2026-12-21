import assert from 'node:assert/strict'
import test from 'node:test'
import { edgePlacements } from './levelEdges.ts'

// v7-W7：超出价格轴的成本线、告警线在主图上沿或下沿画箭头标签，不撑开价格轴；在范围内的不画（由价格线画）。
test('edgePlacements puts out-of-range levels on the nearest edge and stacks them', () => {
  const levels = [
    { y: -40, text: '成本 120.00（−22.4%）', color: 'grey' },
    { y: 150, text: '预警 ≥ 95.00', color: 'amber' },
    { y: 900, text: '预警 ≤ 60.00', color: 'amber' },
    { y: -5, text: '预警 ≥ 130.00', color: 'amber' },
    { y: null, text: '还没坐标', color: 'grey' },
  ]
  assert.deepEqual(edgePlacements(levels, 400), [
    { edge: 'top', slot: 0, text: '↑ 成本 120.00（−22.4%）', color: 'grey' },
    { edge: 'bottom', slot: 0, text: '↓ 预警 ≤ 60.00', color: 'amber' },
    { edge: 'top', slot: 1, text: '↑ 预警 ≥ 130.00', color: 'amber' },
  ])
  assert.deepEqual(edgePlacements([{ y: 0, text: 'a', color: 'x' }, { y: 400, text: 'b', color: 'x' }], 400), [])
  assert.deepEqual(edgePlacements(levels, 0), [])
})
