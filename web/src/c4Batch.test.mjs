import test from 'node:test'
import assert from 'node:assert/strict'
import { benchmarkMessage, carriedFromScreener, cleanWeights, defaultMultiFactorSpec, multiFactorHref, parsePrefill, prefillFromScreener, summaryTiles, totalWeight, MF_FACTORS } from './multiFactor.ts'
import { SCREENER_INIT } from './screenerFilters.ts'
import { requestTimeoutMs, LONG_TIMEOUT_MS, QUEUED_TIMEOUT_MS } from './api/timeouts.ts'

test('全收益缺口只让与它重叠的回测等待，补齐后解除', () => {
  const p = { message: '对照数据正在补，约 2 分钟', from: '2005-01-04', to: '2023-12-25' }
  assert.equal(benchmarkMessage(p, { from: '2023-12-26', to: '' }), '')
  assert.equal(benchmarkMessage(p, { from: '2023-12-25', to: '' }), p.message)
  assert.equal(benchmarkMessage({}, { from: '2023-12-25', to: '' }), '')
  const separated = { ...p, from: '2022-12-30', to: '2025-01-02', gaps: [['2022-12-30', '2022-12-30'], ['2025-01-02', '2025-01-02']] }
  assert.equal(benchmarkMessage(separated, { from: '2023-11-01', to: '2024-11-29' }), '')
  assert.match(benchmarkMessage(separated, { from: '2025-01-02', to: '' }), /2025-01-02/)
  assert.equal(benchmarkMessage({ ...separated, fullDay: '2024-12-31' }, { from: '2023-01-01', to: '' }), '')
})

test('多因子回测按北京日历减三年，闰日回退到二月末', () => {
  assert.equal(defaultMultiFactorSpec(new Date('2026-12-23T17:00:00Z')).from, '2023-12-24')
  assert.equal(defaultMultiFactorSpec(new Date('2024-02-29T10:00:00Z')).from, '2021-02-28')
})

test('多因子默认方案与权重清洗', () => {
  const spec = defaultMultiFactorSpec(new Date('2026-12-05T00:00:00Z'))
  assert.equal(spec.from, '2023-12-05')
  assert.equal(spec.rebalance, 'monthly')
  assert.equal(spec.topN, 10)
  assert.ok(spec.excludeST)
  assert.equal(totalWeight(spec.weights), 100)
  assert.deepEqual(cleanWeights({ value: 30, magic: 50, pb: -1, momentum: 200 }), { value: 30, momentum: 100 })
  assert.equal(MF_FACTORS.length, 7)
})

test('选股器带入多因子回测：权重、成交额下限与 TopN 经 URL 预填并严格解析', () => {
  const prefill = prefillFromScreener({ factorWeights: { value: 40, quality: 30, dividend: 0, growth: 0, momentum: 30, lowVol: 0 }, amtMin: '5000' }, 25)
  assert.deepEqual(prefill, { weights: { value: 40, quality: 30, momentum: 30 }, minAvgAmount: 5000, topN: 25 })
  const href = multiFactorHref(prefill)
  assert.match(href, /^#\/strategy\/edit\?kind=multifactor&mf=/)
  const raw = new URLSearchParams(href.split('?')[1]).get('mf')
  assert.deepEqual(parsePrefill(raw), prefill)
  assert.equal(parsePrefill('{bad'), undefined)
  assert.deepEqual(parsePrefill(JSON.stringify({ weights: { evil: 1 }, topN: 999, minAvgAmount: -1, maxPerIndustry: 2 })), { maxPerIndustry: 2 })
  assert.equal(multiFactorHref(), '#/strategy/edit?kind=multifactor')
  assert.deepEqual(prefillFromScreener(undefined), {})
  assert.deepEqual(prefillFromScreener({ amtMin: '' }, 0), {})
})

test('选股器 TopN 夹到多因子引擎的 3–50 区间', () => {
  assert.equal(prefillFromScreener({}, 1).topN, 3)
  assert.equal(prefillFromScreener({}, 100).topN, 50)
  assert.equal(prefillFromScreener({}, 12.7).topN, 12)
})

test('选股条件作为 spec.screen 随链接带到回测页并严格解析（WP-8b）', () => {
  const filter = { ...SCREENER_INIT, pePctMax: '20', industry: '880471', aboveMa200: '1', amtMin: '5000', asOf: '2024-01-02', kind: 'all', sort: 'pe' }
  const prefill = prefillFromScreener(filter, 15)
  // 成交额下限按近 20 日日均带入 minAvgAmount，不再按单日成交额重复过滤；类别、截面日期与排序不是股票池条件
  assert.deepEqual(prefill, { minAvgAmount: 5000, topN: 15, screen: { pePctMax: 20, mvMin: 50, industry: '880471', aboveMa200: '1' } })
  const raw = new URLSearchParams(multiFactorHref(prefill).split('?')[1]).get('mf')
  assert.deepEqual(parsePrefill(raw), prefill)
  assert.equal(new URLSearchParams(multiFactorHref(prefill).split('?')[1]).get('screen'), null)
  // URL 里的条件只接受已知键与合法取值
  assert.deepEqual(parsePrefill(JSON.stringify({ topN: 10, screen: { peMax: '25', evil: 1, aboveMa200: 'yes', watched: 'true', q: ' 银行 ', mvMin: 'abc' } })), { topN: 10, screen: { peMax: 25, q: '银行' } })
  assert.deepEqual(parsePrefill(JSON.stringify({ topN: 10, screen: { kind: 'fund' } })), { topN: 10 })
})

test('结果摘要卡片', () => {
  const tiles = summaryTiles({ cagr: 0.12, benchCAGR: 0.01, excessCAGR: 0.11, vol: 0.2, maxDD: -0.3, sharpe: 0.6, infoRatio: null, annualTurnover: 10.1, totalCost: 0.14 })
  assert.equal(tiles.length, 9)
  assert.deepEqual(tiles[0], ['年化收益', '12.00%'])
  assert.deepEqual(tiles[6], ['信息比率', '—'])
  assert.deepEqual(tiles[7], ['年化单边换手', '10.10 倍'])
})

test('多因子回测与模拟盘多因子建仓走长超时', () => {
  assert.equal(requestTimeoutMs('/api/multifactor/backtest?run=1'), QUEUED_TIMEOUT_MS)
  assert.equal(requestTimeoutMs('/api/sim/accounts/1/from-multifactor'), LONG_TIMEOUT_MS)
})

test('回测页只说明实际带入的参数', () => {
  assert.deepEqual(carriedFromScreener(undefined), [])
  assert.deepEqual(carriedFromScreener({ topN: 20 }), ['持股数量 20'])
  assert.deepEqual(carriedFromScreener({ weights: { value: 1 }, minAvgAmount: 3000, topN: 8 }), ['综合打分权重', '成交额下限', '持股数量 8'])
  assert.deepEqual(carriedFromScreener({ topN: 8, screen: { peMin: 5, peMax: 20, mvMin: 50 } }), ['持股数量 8', '选股条件 2 项'])
})

test('parsePrefill keeps a full replay spec (range, rebalance, weighting, costs) and drops bad values', () => {
  const full = { from: '2023-12-11', to: '2026-12-10', rebalance: 'monthly', weighting: 'equal', excludeST: true, costBps: 10, stampDutyBps: 5, minAvgAmount: 0, maxPerIndustry: 0, weights: { pb: 100 } }
  assert.deepEqual(parsePrefill(JSON.stringify(full)), full)
  assert.deepEqual(parsePrefill(JSON.stringify({ from: '2023/12/11', to: 20261210, rebalance: 'daily', weighting: 'cap', excludeST: 'yes', costBps: 999, topN: 10 })), { topN: 10 })
  assert.deepEqual(carriedFromScreener({ topN: 10, from: '2023-12-11' }), ['持股数量 10', '回测区间 2023-12-11 起'])
})
