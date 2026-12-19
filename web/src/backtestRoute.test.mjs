import './test/registerTsx.mjs'
import assert from 'node:assert/strict'
import test from 'node:test'

const { parseBacktestQuery, parseBacktestTarget } = await import('./backtestRoute.ts')

test('?target=stock:600519 预填自定义回测标的（P13 命令面板“回测这只”）', () => {
  assert.deepEqual(parseBacktestTarget('stock:600519'), { kind: 'stock', code: '600519' })
  assert.deepEqual(parseBacktestTarget('fund:510300'), { kind: 'fund', code: '510300' })
  for (const bad of ['', null, undefined, 'stock:60051', 'stock:6005190', 'index:000300', 'crypto:BTCUSDT', 'stock:600519;x', '600519']) {
    assert.equal(parseBacktestTarget(bad), undefined, String(bad))
  }
  const r = parseBacktestQuery('workbench=custom&target=stock%3A600519')
  assert.equal(r.workbench, 'custom')
  assert.deepEqual(r.target, { kind: 'stock', code: '600519' })
})

test('只带 target 没写 workbench 时进自定义回测；其他工作台忽略 target', () => {
  assert.equal(parseBacktestQuery('target=stock:000001').workbench, 'custom')
  assert.equal(parseBacktestQuery('workbench=rotation&target=stock:000001').target, undefined)
  assert.equal(parseBacktestQuery('target=bad').workbench, 'thermo')
  assert.equal(parseBacktestQuery('').workbench, 'thermo')
  assert.equal(parseBacktestQuery('workbench=custom&strategy=7').strategyId, 7)
  assert.equal(parseBacktestQuery('workbench=custom&strategy=7').target, undefined)
})

test('v5 W8：参数网格（lab）和母组合（combo）是回测页的第 5、6 个工作台；不认识的参数回到大盘温度', () => {
  assert.equal(parseBacktestQuery('workbench=lab').workbench, 'lab')
  assert.equal(parseBacktestQuery('workbench=combo').workbench, 'combo')
  assert.equal(parseBacktestQuery('workbench=thermo').workbench, 'thermo')
  assert.equal(parseBacktestQuery('workbench=nope').workbench, 'thermo')
  // 预填只属于对应的工作台：lab / combo 不带 target、轮动池和多因子预填。
  const lab = parseBacktestQuery('workbench=lab&target=stock:600519&universe=510300,159915&mf=x')
  assert.equal(lab.target, undefined)
  assert.equal(lab.pool, undefined)
  assert.equal(lab.mf, undefined)
})
