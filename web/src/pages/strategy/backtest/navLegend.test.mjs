import assert from 'node:assert/strict'
import test from 'node:test'
import { navGrid } from './navLegend.ts'

test('净值图单行图例保留原布局，多行按实际高度让开最上面的刻度，回撤图上方间距不变', () => {
  for (const height of [0, 22, 24]) assert.deepEqual(navGrid(height, 380), { top: 30, height: '58%' })
  for (const height of [44, 47.5, 72]) {
    const grid = navGrid(height, 380)
    assert.ok(grid.top >= height + 6)
    assert.equal(grid.top + grid.height, 30 + 380 * 0.58)
  }
})
