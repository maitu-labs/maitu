import '../../../test/registerTsx.mjs'
import assert from 'node:assert/strict'
import test from 'node:test'

const { parseBacktestTarget, parseEditPrefill } = await import('./backtestRoute.ts')

test('?target=stock:600519 预填条件择时的标的（P13 命令面板“回测这只”）', () => {
  assert.deepEqual(parseBacktestTarget('stock:600519'), { kind: 'stock', code: '600519' })
  assert.deepEqual(parseBacktestTarget('fund:510300'), { kind: 'fund', code: '510300' })
  for (const bad of ['', null, undefined, 'stock:60051', 'stock:6005190', 'index:000300', 'crypto:BTCUSDT', 'stock:600519;x', '600519']) {
    assert.equal(parseBacktestTarget(bad), undefined, String(bad))
  }
})

test('v6-W7：编辑页新建时的预填只属于对应的 kind（旧回测地址跳过来后照带）', () => {
  assert.deepEqual(parseEditPrefill('kind=rule&target=stock%3A600519', 'rule'), { target: { kind: 'stock', code: '600519' } })
  assert.equal(parseEditPrefill('kind=rule&target=bad', 'rule'), undefined)
  assert.deepEqual(parseEditPrefill('kind=rotation&universe=510300,159915,510300,bad', 'rotation'), { pool: ['510300', '159915'] })
  assert.equal(parseEditPrefill('kind=rotation&universe=510300', 'rotation'), undefined, '轮动池至少 2 只')
  assert.deepEqual(parseEditPrefill(`kind=multifactor&mf=${encodeURIComponent(JSON.stringify({ topN: 20 }))}`, 'multifactor'), { mf: { topN: 20 } })
  assert.equal(parseEditPrefill('kind=multifactor&mf=not-json', 'multifactor'), undefined)
  // 别的 kind 的预填一律忽略
  assert.equal(parseEditPrefill('target=stock:600519', 'rotation'), undefined)
  assert.equal(parseEditPrefill('universe=510300,159915', 'rule'), undefined)
  assert.equal(parseEditPrefill('target=stock:600519', 'multifactor'), undefined)
  assert.equal(parseEditPrefill('target=stock:600519', null), undefined)
})
