import assert from 'node:assert/strict'
import test from 'node:test'
import { cleanScreen, describeScreen, screenConditionCount, screenFromScreenerFilter, screenUsesCurrentState, withoutScreenKeys } from './multiFactorScreen.ts'
import { SCREENER_INIT } from './screenerFilters.ts'

test('选股页条件转成 spec.screen：数值转数字，空条件为 undefined', () => {
  // 默认条件里只有“总市值 ≥ 50 亿”是真正的过滤
  assert.deepEqual(screenFromScreenerFilter(SCREENER_INIT), { mvMin: 50 })
  assert.equal(screenFromScreenerFilter({ ...SCREENER_INIT, mvMin: '' }), undefined)
  assert.equal(screenFromScreenerFilter(undefined), undefined)
  const filter = { ...SCREENER_INIT, mvMin: '', pePctMax: '20', peMin: '0', peMax: '25', industry: '880471', board: 'BK1', aboveMa200: '1', watched: true,
    ret20Min: '-5', ret20Max: '10', amtMin: '5000', q: ' 银行 ', kind: 'fund', asOf: '2024-01-02', sort: 'pe', limit: 50 }
  assert.deepEqual(screenFromScreenerFilter(filter), {
    peMin: 0, peMax: 25, pePctMax: 20, ret20Min: -5, ret20Max: 10, q: '银行', industry: '880471', board: 'BK1', aboveMa200: '1', watched: true,
  })
})

test('cleanScreen 只接受已知条件与合法取值', () => {
  assert.equal(cleanScreen(null), undefined)
  assert.equal(cleanScreen([1]), undefined)
  assert.equal(cleanScreen({ evil: 1, kind: 'stock', amtMin: 100 }), undefined)
  assert.deepEqual(cleanScreen({ peMax: Infinity, pbMax: '1.5', aboveMa200: 1, watched: 1, industry: 'x'.repeat(65), board: ' 880500 ' }), { pbMax: 1.5, board: '880500' })
})

test('条件逐项展示，可以按项去掉', () => {
  const screen = { peMin: 0, peMax: 25, pePctMax: 20, mvMin: 50, industry: '880471', board: 'BK1', aboveMa200: '1', watched: true, ret20Min: -5, ret20Max: 10 }
  const chips = describeScreen(screen, { 880471: '银行' })
  assert.deepEqual(chips.map((c) => c.label), [
    'PE(TTM) 0–25', '5年PE分位 ≤ 20%', '总市值 ≥ 50 亿', '站上 MA200', '仅看自选（当前清单）', '前20日涨跌 -5–10%', '行业 银行', '板块 BK1',
  ])
  assert.equal(screenConditionCount(screen), 8)
  const pe = chips.find((c) => c.label.startsWith('PE(TTM)'))
  assert.deepEqual(withoutScreenKeys(screen, pe.keys), { pePctMax: 20, mvMin: 50, ret20Min: -5, ret20Max: 10, industry: '880471', board: 'BK1', aboveMa200: '1', watched: true })
  assert.equal(withoutScreenKeys({ mvMin: 50 }, ['mvMin']), undefined)
  assert.deepEqual(describeScreen(undefined), [])
})

test('行业 / 板块 / 自选 / 关键字按当前值筛选，需要提示后视偏差', () => {
  assert.equal(screenUsesCurrentState({ peMax: 20, mvMin: 50 }), false)
  assert.equal(screenUsesCurrentState({ industry: '880471' }), true)
  assert.equal(screenUsesCurrentState({ watched: true }), true)
  assert.equal(screenUsesCurrentState({ exclude: '881385' }), true)
  assert.deepEqual(describeScreen({ exclude: '881385,881417' }, { 881385: '银行' }).map((c) => c.label), ['不含 银行、881417'])
  assert.deepEqual(screenFromScreenerFilter({ exclude: '881385', mvMin: '50' }), { exclude: '881385', mvMin: 50 })
  assert.equal(screenUsesCurrentState(undefined), false)
})
