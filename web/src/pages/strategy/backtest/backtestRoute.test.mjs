import '../../../test/registerTsx.mjs'
import assert from 'node:assert/strict'
import test from 'node:test'

const { parseBacktestTarget, parseEditPrefill } = await import('./backtestRoute.ts')
const { multiFactorHref, replayPrefill, defaultMultiFactorSpec, prefillFromScreener } = await import('../../../multiFactor.ts')
const { rankPresets } = await import('../../screener/presetRanking.ts')

// 对照 PresetBacktestSpec 序列化后的原始参数。六个股票方案都不走因子打分。
const filters = {
  'dividend-low-vol': { mvMin: 50, divYieldMin: 3, vol20Max: 25 },
  garp: { mvMin: 50, roeMin: 10, profitYoYMin: 10, peMin: 0, peMax: 25, debtRatioMax: 65 },
  'big-value': { mvMin: 200, peMin: 0, peMax: 15 },
  'low-pct': { mvMin: 100, peMin: 0, pePctMax: 20 },
  'ma200-up': { mvMin: 100, aboveMa200: '1' },
  'deep-pb': { mvMin: 50, peMin: 0, pbMin: 0, pbMax: 0.8 },
}
const preset = (presetId) => ({
  presetId, from: '2023-12-25', to: '2026-12-25', weights: null,
  rebalance: 'monthly', topN: 10, weighting: 'equal', excludeST: false, minAvgAmount: 0,
  maxPerIndustry: 0, costBps: 10, stampDutyBps: 5, screen: { kind: 'stock', ...filters[presetId] },
})

test('六个内置股票方案从卡片到编辑页均保留原始条件和排序，不混入默认权重或额外限制', () => {
  for (const id of Object.keys(filters)) {
    const spec = preset(id)
    const record = { status: 'matched', subject: id, live: { count: 0, n: 0 }, minSamples: 30, backtest: { kind: 'screener', from: spec.from, to: spec.to, spec,
      strategy: { cagr: -0.1 }, baseline: { cagr: 0.02 } } }
    const { more } = rankPresets({ [id]: record })
    const replay = more.find(v => v.p.id === id).replay
    assert.deepEqual(replay, { ...spec, weights: {} }, id)
    const prefill = parseEditPrefill(multiFactorHref(replay).split('?')[1], 'multifactor')
    assert.deepEqual({ ...defaultMultiFactorSpec(), ...prefill.mf }, replay)
    assert.deepEqual(replayPrefill(replay), replay)
    for (const status of ['pending', 'insufficient', 'mismatch']) {
      assert.equal(rankPresets({ [id]: { ...record, status } }).more.find(v => v.p.id === id).replay, undefined)
    }
  }
})

test('不接受伪装成原方案的参数；相同条件的旧多因子方案仍按权重打分', () => {
  const spec = preset('ma200-up')
  for (const patch of [{ presetId: 'etf-mom' }, { presetId: 'unknown' }, { presetId: 'garp' }, { weights: { momentum: 1 } },
    { excludeST: true }, { maxPerIndustry: 3 }, { costBps: 0 }, { rebalance: 'weekly' }, { topN: 20 }, { to: '' }, { to: '2026-02-30' },
    { screen: { ...spec.screen, mvMin: 1 } }, { screen: { ...spec.screen, q: '银行' } }]) {
    assert.equal(parseEditPrefill(multiFactorHref({ ...spec, ...patch }).split('?')[1], 'multifactor'), undefined)
  }
  const old = prefillFromScreener({ ...spec.screen, factorWeights: { momentum: 1 } })
  assert.deepEqual(replayPrefill(old), { weights: { momentum: 1 }, screen: filters['ma200-up'] })
})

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
