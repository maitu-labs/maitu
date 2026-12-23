import test from 'node:test'
import assert from 'node:assert/strict'
import { factorConclusion, persistMonths, spanText, summarizeFactor } from './factorResearchModel.ts'

// quintiles 是月均收益：Q5−Q1 = 0.7% / 月 ≈ 每年 8.4%
const factor = (key, label, over = {}) => ({
  key, label, months: 120, rankIc: 0, ir: 0, hitRate: 0.5, turnover: 0.3,
  quintiles: [0.002, 0.004, 0.005, 0.007, 0.009], decay: Array(12).fill(0), sampleCount: 300000, ...over,
})

test('the strongest effective factor leads the one-sentence conclusion with strength and persistence', () => {
  const dividend = factor('dividend', '红利', { rankIc: 0.048, ir: 0.6, hitRate: 0.75, decay: [0.05, 0.04, 0.03, 0.02, 0.01, 0, 0, 0, 0, 0, 0, 0] })
  const lowVol = factor('lowVol', '低波', { rankIc: 0.062, ir: 0.5, hitRate: 0.7, quintiles: [0, 0.003, 0.005, 0.008, 0.01], decay: Array(12).fill(0.04) })
  const out = factorConclusion([dividend, lowVol, factor('growth', '成长', { rankIc: 0.01 })])
  assert.equal(out.best.key, 'lowVol')
  assert.equal(out.headline, '过去 10 年「低波」因子最管用：得分前 20% 的股票每年比后 20% 多赚约 12.0%，120 个月里有 84 个月有效，选出后一年内都还在起作用。')
  assert.equal(out.detail, '另外有效的：红利（有效，每年多赚约 8.4%）。成长效果较弱。')
  assert.deepEqual(out.bars.map((b) => b.key), ['lowVol', 'dividend', 'growth'])
})

test('no factor above the threshold says so instead of crowning one', () => {
  const out = factorConclusion([factor('value', '价值', { rankIc: 0.012 }), factor('quality', '质量', { rankIc: 0.02 })])
  assert.equal(out.best, null)
  assert.match(out.headline, /^过去 10 年没有哪个因子明显有效/)
  assert.doesNotMatch(out.headline, /最管用/)
})

test('a factor that works in reverse is called out as reverse, not effective', () => {
  const momentum = factor('momentum', '动量', { rankIc: -0.045, quintiles: [0.01, 0.008, 0.006, 0.004, 0.002], decay: [-0.04, -0.03, -0.01, 0, 0, 0, 0, 0, 0, 0, 0, 0] })
  const s = summarizeFactor(momentum)
  assert.equal(s.tier, 'reverse')
  assert.equal(s.persistMonths, 2)
  const out = factorConclusion([momentum])
  assert.equal(out.best, null)
  assert.match(out.detail, /动量要反着看：得分高的股票之后反而跑输（前 20% 每年比后 20% 少赚约 9\.6%）/)
})

test('missing hitRate (old cache) omits the month count; months without data are ignored', () => {
  const value = factor('value', '价值', { rankIc: 0.04, hitRate: undefined, decay: [0.04, 0.001, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0] })
  const out = factorConclusion([value, factor('pb', 'PB', { months: 0 })])
  assert.equal(out.headline, '过去 10 年「价值」因子最管用：得分前 20% 的股票每年比后 20% 多赚约 8.4%，效果主要在选出后的第 1 个月，需要每月换仓。')
  assert.equal(out.bars.length, 1)
  assert.deepEqual(factorConclusion([factor('pb', 'PB', { months: 0 })]), { headline: '', detail: '', best: null, bars: [] })
})

test('factors without data are not called weak (test machine: only low-vol and momentum have data)', () => {
  const lowVol = factor('lowVol', '低波', { months: 154, rankIc: 0.092, hitRate: 0.708, quintiles: [0.0086, 0.0153, 0.0192, 0.0197, 0.02], decay: Array(12).fill(0.1) })
  const momentum = factor('momentum', '动量', { months: 151, rankIc: -0.085, quintiles: [0.0219, 0.0197, 0.018, 0.0153, 0.0055], decay: Array(12).fill(-0.08) })
  const out = factorConclusion([factor('value', '价值', { months: 0 }), lowVol, momentum])
  assert.equal(out.headline, '过去 13 年「低波」因子最管用：得分前 20% 的股票每年比后 20% 多赚约 13.7%，154 个月里有 109 个月有效，选出后一年内都还在起作用。')
  assert.equal(out.detail, '动量要反着看：得分高的股票之后反而跑输（前 20% 每年比后 20% 少赚约 19.7%）。')
})

test('persistence and span helpers', () => {
  assert.equal(persistMonths([0.02, 0.016, 0.014, 0.03]), 2)
  assert.equal(persistMonths([-0.02, -0.02], -1), 2)
  assert.equal(spanText(18), '过去 18 个月')
  assert.equal(spanText(30), '过去 3 年')
})
