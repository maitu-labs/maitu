import '../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'

const { default: FactorResearchPanel, factorResearchInsufficient, missingFactorSentence } = await import('./FactorResearchPanel.tsx')
const h = React.createElement
const html = (element) => ReactDOMServer.renderToStaticMarkup(element)

const zeroFactor = (key, label) => ({ key, label, months: 0, rankIc: 0, ir: 0, turnover: 0, quintiles: [0, 0, 0, 0, 0], decay: Array(12).fill(0), sampleCount: 0 })
const base = { asOf: '', from: '2015-01-01', to: '2026-12-10', samples: 0 }

test('backend sufficient:false shows the insufficient state with next steps instead of a zero wall', () => {
  const research = { ...base, sufficient: false, reason: '因子研究需要至少 300 只股票 × 24 个月的复权日线，当前只有 0 个月满足（单月最多 4 只股票）', stocks: 4, eligibleMonths: 0, factors: [] }
  const markup = html(h(FactorResearchPanel, { research }))
  assert.match(markup, /data-state="insufficient"/)
  assert.match(markup, /单月最多 4 只股票/)
  for (const label of ['缺什么', '影响', '怎么补', '预计']) assert.match(markup, new RegExp(`<dt[^>]*>${label}</dt>`))
  assert.match(markup, /<button type="button" class="btn btn-primary">开始回填全市场日线<\/button>/)
  assert.match(markup, /href="#\/data">查看同步进度<\/a>/)
  assert.doesNotMatch(markup, /<table|0\.000|样本 0 行/)
})

test('a legacy all-zero payload without the flag is still treated as insufficient', () => {
  const research = { ...base, factors: [zeroFactor('value', '价值'), zeroFactor('pb', 'PB')] }
  assert.equal(factorResearchInsufficient(research), true)
  const markup = html(h(FactorResearchPanel, { research }))
  assert.match(markup, /data-state="insufficient"/)
  assert.match(markup, /各因子的统计全部为 0/)
})

test('sufficient results keep the factor table', () => {
  const research = { ...base, samples: 480000, sufficient: true, factors: [{ ...zeroFactor('dividend', '红利'), months: 130, rankIc: 0.041, ir: 0.52, sampleCount: 480000 }] }
  assert.equal(factorResearchInsufficient(research), false)
  const markup = html(h(FactorResearchPanel, { research }))
  assert.match(markup, /<table/)
  assert.match(markup, /样本 480,000 行/)
  assert.doesNotMatch(markup, /data-state="insufficient"/)
})

test('factors that never had a month of data collapse into one sentence instead of zero rows', () => {
  const live = (key, label) => ({ ...zeroFactor(key, label), months: 150, rankIc: 0.09, ir: 0.6, sampleCount: 100000 })
  const research = { ...base, samples: 108128, sufficient: true, factors: [zeroFactor('value', '价值'), zeroFactor('pb', 'PB'), zeroFactor('quality', '质量'), zeroFactor('dividend', '红利'), live('lowVol', '低波'), live('momentum', '动量')] }
  assert.equal(missingFactorSentence(research.factors), '价值、PB、质量、红利 暂时算不出：缺个股估值（PE/PB）、财报、财报与现金分红')
  const markup = html(h(FactorResearchPanel, { research }))
  assert.equal(markup.split('<tbody>')[1].split('<tr').length - 1, 2, '只剩有数据的低波、动量两行')
  assert.match(markup, /价值、PB、质量、红利 暂时算不出/)
  assert.match(markup, /href="#\/data">去数据同步<\/a>/)
  assert.equal(missingFactorSentence([live('lowVol', '低波')]), '')
})

test('sufficient results lead with a one-sentence conclusion and chart, the raw table folds into details', () => {
  const dividend = { ...zeroFactor('dividend', '红利'), months: 130, rankIc: 0.052, ir: 0.6, hitRate: 0.7, quintiles: [0.002, 0.004, 0.005, 0.007, 0.009], sampleCount: 480000 }
  const momentum = { ...zeroFactor('momentum', '动量'), months: 130, rankIc: 0.01, quintiles: [0.005, 0.005, 0.005, 0.005, 0.006], sampleCount: 480000 }
  const markup = html(h(FactorResearchPanel, { research: { ...base, samples: 480000, sufficient: true, factors: [dividend, momentum] } }))
  assert.match(markup, /data-ux-block="factor-conclusion"/)
  assert.match(markup, /「红利」因子最管用：得分前 20% 的股票每年比后 20% 多赚约 8\.4%，130 个月里有 91 个月有效/)
  assert.match(markup, /<figure[^>]*aria-label="各因子前 20% 与后 20% 股票的年化收益差"/)
  assert.match(markup, /\+8\.4%\/年/)
  const conclusionAt = markup.indexOf('factor-conclusion')
  const detailsAt = markup.indexOf('<details')
  assert.ok(conclusionAt > 0 && detailsAt > conclusionAt, '结论在明细之前')
  assert.ok(markup.indexOf('<table') > detailsAt, '原表折叠在明细里')
  assert.match(markup, /五分位组合月均收益/)
})

test('v5 W9: column abbreviations explain themselves on hover; the long paragraph above the table is gone', () => {
  const dividend = { ...zeroFactor('dividend', '红利'), months: 130, rankIc: 0.052, ir: 0.6, hitRate: 0.7, quintiles: [0.002, 0.004, 0.005, 0.007, 0.009], sampleCount: 480000 }
  const markup = html(h(FactorResearchPanel, { research: { ...base, samples: 480000, sufficient: true, factors: [dividend] } }))
  assert.match(markup, /data-term="rankIc"/)
  assert.match(markup, /data-term="factorIr"/)
  assert.doesNotMatch(markup, /IR：Rank IC 的稳定程度，越高越稳。换手：/, '明细上方不再常驻一段说明')
  assert.match(markup, /data-help-key|help-tip-btn/, '面板标题旁有 ⓘ')
})

test('从选股方案跳转时只强调对应研究因子', () => {
  const factors = ['momentum', 'lowVol'].map((key) => ({ ...zeroFactor(key, key), months: 30, rankIc: 0.05, ir: 0.5 }))
  const markup = html(h(FactorResearchPanel, { research: { ...base, sufficient: true, factors }, focus: 'momentum' }))
  assert.match(markup, /aria-current="true" data-factor="momentum"/)
  assert.doesNotMatch(markup, /aria-current="true" data-factor="lowVol"/)
})
