import '../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { factValue, fallbackNote, formatCount, formatMoney, formatSigned, insightBadge, insightTitle, shouldPoll, shouldReloadEmpty, shortTime, splitCites } from './aiInsightModel.ts'

const { AIInsightView } = await import('./AIInsight.tsx')

const NOW = new Date('2026-12-11T15:30:00+08:00')

const facts = [
  { id: 'F1', label: '上涨家数', value: 3120, unit: '家', asOf: '2026-12-11 15:00', source: '通达信全市场扫描' },
  { id: 'F2', label: '沪深成交额', value: 1.712e12, unit: '元', asOf: '2026-12-11 15:00', source: '通达信全市场扫描' },
  { id: 'F3', label: '上证指数（指数涨跌幅）', value: -0.52, unit: '%', asOf: '2026-12-11 15:00', source: '实时行情（腾讯）' },
]

const insight = (patch = {}) => ({
  kind: 'market_brief', subject: 'cn', label: '今日市场一句话', mode: 'rule',
  headline: '上涨 3,120 家[F1]，沪深成交额 1.71 万亿元[F2]。', points: ['指数：上证指数 −0.52%[F3]。'],
  text: '', cites: ['F1', 'F2', 'F3'], facts, notes: ['数据健康提示：财报不完整'], external: [],
  pending: false, configured: false, fallback: '还没有配置 AI 模型', factsHash: 'abc', createdAt: '2026-12-11T15:00:00+08:00',
  ...patch,
})

test('splitCites separates text and citation markers', () => {
  assert.deepEqual(splitCites('上涨 3,120 家[F1]，成交 1.71 万亿元[F2、F3]。'), [
    { type: 'text', text: '上涨 3,120 家' },
    { type: 'cite', ids: ['F1'] },
    { type: 'text', text: '，成交 1.71 万亿元' },
    { type: 'cite', ids: ['F2', 'F3'] },
    { type: 'text', text: '。' },
  ])
  assert.deepEqual(splitCites('没有引用'), [{ type: 'text', text: '没有引用' }])
  assert.deepEqual(splitCites('[F1,F2]'), [{ type: 'cite', ids: ['F1', 'F2'] }])
})

test('fact values match the backend Display format', () => {
  assert.equal(formatMoney(1.712e12), '1.71 万亿元')
  assert.equal(formatMoney(4.61e10), '461 亿元')
  assert.equal(formatMoney(3.2e9), '32 亿元')
  assert.equal(formatMoney(5e6), '500 万元')
  assert.equal(formatMoney(-4.61e10), '−461 亿元')
  assert.equal(formatSigned(2.09), '+2.09')
  assert.equal(formatSigned(-3.3), '−3.30')
  assert.equal(formatSigned(0.001), '0.00')
  assert.equal(formatCount(1234567), '1,234,567')
  assert.equal(factValue(facts[0]), '3,120 家')
  assert.equal(factValue(facts[2]), '−0.52%')
  assert.equal(factValue({ id: 'F9', label: '电子行业成交额', value: 461, unit: '亿元' }), '461 亿元')
  assert.equal(factValue({ id: 'F9', label: '差值', value: -3.3, unit: '百分点' }), '−3.30 个百分点')
  assert.equal(factValue({ id: 'F9', label: '领涨行业', value: 0, unit: '', text: '电子' }), '电子')
})

test('badge, fallback note and polling', () => {
  assert.equal(insightBadge(insight(), NOW), '规则摘要')
  assert.equal(insightBadge(insight({ mode: 'ai', model: 'deepseek-chat', createdAt: '2026-12-11T14:32:00+08:00' }), NOW), 'AI 解读 · deepseek-chat · 生成于 14:32')
  assert.equal(shortTime('2026-12-10T14:32:00+08:00', NOW), '12-10 14:32')
  assert.equal(fallbackNote(insight()), '')
  assert.equal(fallbackNote(insight({ configured: true, fallback: '今天这个位置的 AI 额度已用完' })), '今天这个位置的 AI 额度已用完')
  assert.equal(fallbackNote(insight({ configured: true, pending: true, fallback: '' })), 'AI 解读生成中，先显示规则摘要')
  assert.equal(shouldPoll(insight({ pending: true }), 0), true)
  assert.equal(shouldPoll(insight({ pending: true }), 20), false)
  assert.equal(shouldPoll(insight({ mode: 'ai', pending: false }), 0), false)
  assert.equal(shouldPoll(null, 0), false)
})

const render = (props) => ReactDOMServer.renderToStaticMarkup(React.createElement(AIInsightView, { title: '今日市场一句话', now: NOW, ...props }))

test('rule card shows the rule badge, focusable citations with original values and a link to configure AI', () => {
  const html = render({ insight: insight() })
  assert.match(html, /data-insight-mode="rule"/)
  assert.match(html, />规则摘要</)
  assert.match(html, /配置 AI 后可得到更完整的解读/)
  assert.match(html, /href="#\/system\/settings\?tab=ai"/)
  assert.doesNotMatch(html, /重新生成/, 'regenerate only when a model is configured')
  assert.equal((html.match(/role="tooltip"/g) ?? []).length, 3)
  // v5 D2a：引用挂到前面的数字上（淡虚线、可聚焦），悬停看名称 · 原值 · 时间 · 来源；正文里不再有 F 角标。
  assert.match(html, /<span tabindex="0" aria-describedby="[^"]+" class="[^"]*mt-evidence[^"]*" data-evidence="F2">1\.71 万亿元/)
  assert.match(html, /沪深成交额<\/span><span class="mt-tip-value mono">1\.71 万亿元<\/span>/)
  assert.match(html, /2026-12-11 15:00 · 通达信全市场扫描/)
  assert.doesNotMatch(html, /\[F1\]/, 'markers are not left as raw text')
  assert.doesNotMatch(html, />F\d+</, 'no visible F chips while the basis is closed')
})

test('ai card shows model and time, regenerate, basis table and stays plain text', () => {
  const html = render({
    insight: insight({ mode: 'ai', configured: true, model: 'deepseek-chat', createdAt: '2026-12-11T14:32:00+08:00', fallback: '', removed: 1,
      external: ['<img src=x onerror=alert(1)> 外部标题'], points: ['**资金**流向电子[F1]。'] }),
    basisOpen: true,
  })
  assert.match(html, /AI 解读 · deepseek-chat · 生成于 14:32/)
  assert.match(html, /重新生成/)
  assert.match(html, /<strong[^>]*>资金<\/strong>/)
  assert.match(html, /核对时删掉了 1 句/)
  assert.match(html, /数据健康提示：财报不完整/)
  assert.doesNotMatch(html, /<img/)
  assert.match(html, /&lt;img src=x onerror=alert\(1\)&gt; 外部标题/)
})

test('empty, loading and error states', () => {
  assert.match(render({ insight: insight({ empty: true, reason: '正在扫描全市场行情' }) }), /正在扫描全市场行情/)
  assert.match(render({ insight: null }), /animate-pulse/)
  assert.match(render({ insight: null, error: new Error('HTTP 500') }), /解读加载失败/)
  assert.match(render({ insight: insight({ configured: true, pending: true, fallback: '' }) }), /AI 解读生成中…/)
})

test('AIInsight never injects HTML', () => {
  const src = readFileSync(new URL('./AIInsight.tsx', import.meta.url), 'utf8')
  assert.doesNotMatch(src, /dangerouslySetInnerHTML\s*=|\.innerHTML\s*=|__html/)
})

// v4 P18（复评 P2-11）：没配模型时卡片标题不写“AI”（回测页“AI 解释”→“收益拆解”）。
test('insight card title drops “AI” when no model is configured', () => {
  assert.equal(insightTitle('AI 解释：这段收益为什么是这样', '收益拆解：这段收益为什么是这样', insight()), '收益拆解：这段收益为什么是这样')
  assert.equal(insightTitle('AI 解释：这段收益为什么是这样', '收益拆解：这段收益为什么是这样', null), '收益拆解：这段收益为什么是这样')
  assert.equal(insightTitle('AI 解释：这段收益为什么是这样', '收益拆解：这段收益为什么是这样', insight({ configured: true, mode: 'ai' })), 'AI 解释：这段收益为什么是这样')
  assert.equal(insightTitle('云图一句话', undefined, insight()), '云图一句话')
  const rule = ReactDOMServer.renderToStaticMarkup(React.createElement(AIInsightView, { title: 'AI 解读这张表', ruleTitle: '这张表说明了什么', insight: insight(), now: NOW }))
  assert.match(rule, /这张表说明了什么/)
  assert.doesNotMatch(rule, /AI 解读这张表/)
  const ai = ReactDOMServer.renderToStaticMarkup(React.createElement(AIInsightView, { title: 'AI 解读这张表', ruleTitle: '这张表说明了什么', insight: insight({ configured: true, mode: 'ai' }), now: NOW }))
  assert.match(ai, /AI 解读这张表/)
})

test('cards whose title says “AI” also give a rule-mode title', () => {
  for (const file of ['../pages/strategy/backtest/Backtest.tsx', '../pages/strategy/StrategyHome.tsx', '../pages/cloud/CloudSidebar.tsx', '../pages/portfolio/Sim.tsx', '../pages/crypto/CryptoPerpView.tsx']) {
    const src = readFileSync(new URL(file, import.meta.url), 'utf8')
    for (const m of src.matchAll(/<AIInsightCard\b[^>]*>/g)) {
      if (/title="[^"]*AI/.test(m[0])) assert.match(m[0], /ruleTitle="[^"]*"/, `${file}: ${m[0]}`)
    }
  }
})

test('卡片写着“数据没准备好”时，页面数据一到就重新取一次；已有内容时不跟着刷新', () => {
  const empty = { empty: true }
  assert.equal(shouldReloadEmpty(empty, '', '2026-12-24T21:44:00+08:00'), true, '云图画出来了，一句话还停在旧进度')
  assert.equal(shouldReloadEmpty(empty, '2026-12-24T21:44:00+08:00', '2026-12-24T21:44:00+08:00'), false, '同一份数据取过了，不反复取')
  assert.equal(shouldReloadEmpty(empty, '', ''), false, '页面数据也还没到')
  assert.equal(shouldReloadEmpty({ empty: false }, '', 'x'), false, '盘中每分钟换一次数据，不能每次都去要解读')
  assert.equal(shouldReloadEmpty(null, '', 'x'), false, '第一次还没取回来')
})
