import test from 'node:test'
import assert from 'node:assert/strict'
import { NOT_DIGESTED_NOTE, RULE_SUMMARY_CHARS, aiStatusTag, digestView, horizonLine, ruleDigest, todayTopLine, trackShort } from './newsAIModel.ts'

const longBody = '中国人民银行决定于 12 月 15 日下调金融机构存款准备金率 0.5 个百分点，释放长期资金约 1 万亿元，以支持实体经济，保持流动性合理充裕，并引导市场利率下行。'
const digest = { summary: '央行降准 0.5 个百分点', targets: [{ type: 'industry', code: '881155', name: '银行' }], direction: '利好', evidence: '下调金融机构存款准备金率 0.5 个百分点', newsId: 'a:1', at: 1 }

test('ruleDigest takes the first 60 characters of the body and the rule category', () => {
  const rule = ruleDigest({ title: '央行降准', content: longBody, category: 'macro' })
  assert.equal(Array.from(rule.summary).length, RULE_SUMMARY_CHARS + 1)
  assert.ok(rule.summary.endsWith('…'))
  assert.ok(rule.summary.startsWith('中国人民银行决定'))
  assert.equal(rule.category, '宏观')
  assert.deepEqual(ruleDigest({ title: '只有标题', content: '', category: 'industry' }), { summary: '只有标题', category: '行业' })
})

test('digestView without a model shows the rule summary and never a direction', () => {
  const off = { configured: false, llmTags: true, enabled: false, reason: '还没有配置 AI 模型' }
  const view = digestView({ title: '央行降准', content: longBody, category: 'macro', ai: digest }, off)
  assert.equal(view.mode, 'rule')
  assert.equal(view.note, '还没有配置 AI 模型')
  assert.ok(!('direction' in view))
})

test('digestView with AI on shows the digest, and explains why a plain item has none', () => {
  const on = { configured: true, llmTags: true, enabled: true }
  const view = digestView({ title: '央行降准', content: longBody, ai: digest }, on)
  assert.equal(view.mode, 'ai')
  assert.equal(view.directional, true)
  assert.equal(view.evidence, digest.evidence)
  const plain = digestView({ title: '普通快讯', content: '' }, on)
  assert.equal(plain.mode, 'rule')
  assert.equal(plain.note, NOT_DIGESTED_NOTE)
  assert.equal(digestView({ title: 'x', ai: { ...digest, direction: '不确定' } }, on).directional, false)
})

test('trackShort says “no track record” until the sample is sufficient', () => {
  assert.equal(trackShort(null), '战绩读取中')
  const thin = { count: 12, minSamples: 30, horizon: 5, sufficient: false, horizons: [{ horizon: 5, n: 3, hitRate: null, avgExcess: null }], text: '', basis: '' }
  assert.equal(trackShort(thin), '尚无战绩（已累计 12 次）')
  const enough = { ...thin, count: 80, sufficient: true, horizons: [{ horizon: 5, n: 64, hitRate: 0.516, avgExcess: 0.001 }] }
  assert.equal(trackShort(enough), '过去 64 次方向对了 52%')
})

test('horizonLine reports samples before rates', () => {
  assert.equal(horizonLine({ horizon: 1, n: 4, hitRate: null, avgExcess: null }, 30), '1 日：已到期 4 次，满 30 次后给出比率')
  assert.equal(horizonLine({ horizon: 20, n: 40, hitRate: 0.45, avgExcess: -0.0123 }, 30), '20 日：40 次，方向对了 45%，平均超额 −1.23%')
})

test('todayTopLine prefers the AI summary and falls back to the headline', () => {
  const on = { configured: true, llmTags: true, enabled: true }
  assert.deepEqual(todayTopLine({ title: '【央行降准】正文', ai: digest }, on), { text: '央行降准 0.5 个百分点', mode: 'ai' })
  assert.deepEqual(todayTopLine({ title: '【央行宣布降准】正文' }, null), { text: '央行宣布降准', mode: 'rule' })
})

test('aiStatusTag turns the not-enabled reason into a short tag with a settings link', () => {
  assert.equal(aiStatusTag(null), null)
  assert.equal(aiStatusTag({ configured: true, llmTags: true, enabled: true }), null)
  assert.deepEqual(aiStatusTag({ configured: false, llmTags: true, enabled: false, reason: '还没有配置 AI 模型' }), { label: '未配置 AI', title: '还没有配置 AI 模型', href: '#/system/settings?tab=ai' })
  assert.deepEqual(aiStatusTag({ configured: true, llmTags: false, enabled: false }), { label: 'AI 摘要未开', title: '资讯 AI 摘要没有生效', href: '#/system/settings?tab=ai&item=news.llmTags' })
  assert.equal(aiStatusTag({ configured: true, llmTags: true, enabled: false, reason: '今日额度已用完' }).href, '')
})
