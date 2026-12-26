import test from 'node:test'
import assert from 'node:assert/strict'
import { contributionNote, attributionGap, benchmarkGapNote } from './portfolioView.ts'

test('全收益对照有缺口时说明缺失日期', () => {
  assert.equal(benchmarkGapNote(), '')
  assert.match(benchmarkGapNote('2024-01-03'), /沪深300 全收益（含分红）缺少 2024-01-03.*暂不显示对照和超额/)
})

test('contributionNote 区分买入持有与再平衡口径', () => {
  assert.match(contributionNote({ rebalances: 0 }), /买入持有/)
  assert.match(contributionNote({ rebalances: 3 }), /逐日/)
  assert.doesNotMatch(contributionNote({ rebalances: 3, totalCost: 0 }), /交易成本/)
  assert.match(contributionNote({ rebalances: 3, totalCost: 0.0123 }), /交易成本 1\.23%/)
})

test('attributionGap 校验贡献扣成本后与总收益守恒', () => {
  assert.ok(Math.abs(attributionGap([0.1, 0.05], 0.01, 0.14)) < 1e-12)
  assert.equal(attributionGap(undefined, undefined, 0), 0)
})

test('v5 W10: 持仓页分段——目标组合有组合时才出现，只剩一段时不渲染', async () => {
  const { portfolioSegments } = await import('./portfolioView.ts')
  const on = { simOn: true, portfolioOn: true }
  assert.deepEqual(portfolioSegments({ current: 'sim', portfolios: 0, ...on }), [], 'no target portfolio yet: no segment bar')
  assert.deepEqual(portfolioSegments({ current: 'sim', portfolios: 2, ...on }).map((s) => s.label), ['模拟盘', '目标组合'])
  assert.deepEqual(portfolioSegments({ current: 'portfolio', portfolios: 0, ...on }).map((s) => s.key), ['sim', 'portfolio'], 'stays while you are on the plans page')
  assert.deepEqual(portfolioSegments({ current: 'sim', portfolios: 3, simOn: true, portfolioOn: false }), [], 'module off hides the segment')
  assert.deepEqual(portfolioSegments({ current: 'portfolio', portfolios: 3, simOn: false, portfolioOn: true }), [])
})

test('v5 W10: 账户费率参数收进 ⓘ，年化样本写成进度', async () => {
  const { simParamsText, sampleProgress } = await import('./portfolioView.ts')
  const text = simParamsText({ commissionRate: 0.00025, minCommission: 5, stampDuty: 0.0005, slippageBps: 2, maxOrderAmount: 0, checkPriceLimit: true }, '2026-12-18')
  assert.equal(text, '佣金万 2.5、最低 5 元、印花税万 5、滑点 2 bp、启用涨跌停约束；按 2026-12-18 前的日线撮合')
  assert.match(simParamsText({ commissionRate: 0.0003, minCommission: 5, stampDuty: 0.0005, slippageBps: 0, maxOrderAmount: 200000 }), /单笔上限 200,000 元$/)
  assert.equal(sampleProgress(3, 20), '已运行 3/20 个交易日')
  assert.equal(sampleProgress(25, 20), '已运行 20/20 个交易日')
})
