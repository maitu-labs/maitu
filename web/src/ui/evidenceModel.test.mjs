import '../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { citedIds, evidenceSegments, splitAnchor } from './evidenceModel.ts'

const { EvidenceText, EvidenceInline } = await import('./EvidenceText.tsx')
const h = React.createElement
const html = (el) => ReactDOMServer.renderToStaticMarkup(el)

/** 去掉 [F#] 后的原文（切段不能丢字、不能多字）。 */
const plain = (text) => text.replace(/\[\s*F\d+(?:\s*[,，、]\s*F\d+)*\s*\]/g, '')
const join = (segs) => segs.map((s) => s.type === 'marker' ? '' : s.text).join('')

test('splitAnchor：数字 + 单位、负号、粗体整对、没有数字时取最后几个字、跳过句末标点', () => {
  assert.deepEqual(splitAnchor('上涨 3,120 家'), ['上涨 ', '3,120 家', ''])
  assert.deepEqual(splitAnchor('，沪深成交额 1.71 万亿元'), ['，沪深成交额 ', '1.71 万亿元', ''])
  assert.deepEqual(splitAnchor('上证指数 −0.52%'), ['上证指数 ', '−0.52%', ''])
  assert.deepEqual(splitAnchor('超额 +2.09 个百分点'), ['超额 ', '+2.09 个百分点', ''])
  assert.deepEqual(splitAnchor('收盘涨 **+2.02%**'), ['收盘涨 ', '**+2.02%**', ''])
  assert.deepEqual(splitAnchor('**资金**流向电子'), ['**资金**', '流向电子', ''])
  assert.deepEqual(splitAnchor('估值偏贵。'), ['', '估值偏贵', '。'])
  assert.deepEqual(splitAnchor('今天的估值明显偏贵。'), ['今天的', '估值明显偏贵', '。'], 'at most 6 characters')
  assert.deepEqual(splitAnchor('处于近 5 年 91.2% 分位'), ['处于近 5 年 91.2% ', '分位', ''])
  assert.deepEqual(splitAnchor('现价 12.5'), ['现价 ', '12.5', ''])
  assert.deepEqual(splitAnchor('。'), ['。', '', ''])
  assert.deepEqual(splitAnchor(''), ['', '', ''])
})

test('evidenceSegments：引用挂到前面的数字，连续引用合并，开头的引用给出处标记，拼回去与原文一致', () => {
  const text = '上涨 3,120 家[F1]，沪深成交额 1.71 万亿元[F2、F3]。'
  const segs = evidenceSegments(text)
  assert.deepEqual(segs, [
    { type: 'text', text: '上涨 ' },
    { type: 'evidence', text: '3,120 家', ids: ['F1'] },
    { type: 'text', text: '，沪深成交额 ' },
    { type: 'evidence', text: '1.71 万亿元', ids: ['F2', 'F3'] },
    { type: 'text', text: '。' },
  ])
  assert.equal(join(segs), plain(text))
  assert.deepEqual(evidenceSegments('下跌[F1][F2]'), [{ type: 'evidence', text: '下跌', ids: ['F1', 'F2'] }])
  assert.deepEqual(evidenceSegments('[F4] 今天没有异动'), [{ type: 'marker', ids: ['F4'] }, { type: 'text', text: ' 今天没有异动' }])
  assert.deepEqual(evidenceSegments('偏贵。[F5]'), [{ type: 'evidence', text: '偏贵', ids: ['F5'] }, { type: 'text', text: '。' }])
  assert.deepEqual(evidenceSegments('没有引用的一句话'), [{ type: 'text', text: '没有引用的一句话' }])
  for (const t of ['观望（置信度 55 分[F1]）：暂不可买', 'PE(TTM) 28.41 倍[F1]，处于近 5 年 91.2% 分位[F2]。', '**资金**流向电子[F1]。', '[F1,F2]']) {
    assert.equal(join(evidenceSegments(t)), plain(t), t)
  }
  assert.deepEqual(citedIds('a[F2] b[F1、F2] c[F3]'), ['F2', 'F1', 'F3'])
})

const facts = [
  { id: 'F1', label: '上涨家数', value: 3120, unit: '家', asOf: '2026-12-11 15:00', source: '通达信全市场扫描' },
  { id: 'F2', label: '沪深成交额', value: 1.71e12, unit: '元', asOf: '2026-12-11 15:00', source: '交易所' },
]

test('EvidenceInline renders dotted anchors with a hidden source tip and no visible F chips', () => {
  const markup = html(h(EvidenceInline, { text: '上涨 3,120 家[F1]，成交 1.71 万亿元[F2]，另见[F9]。', facts }))
  assert.equal((markup.match(/data-evidence="/g) ?? []).length, 3)
  assert.match(markup, /data-evidence="F1">3,120 家<span role="tooltip" id="[^"]+" hidden=""><span class="mt-tip-row"><span class="mt-tip-label">上涨家数<\/span><span class="mt-tip-value mono">3,120 家<\/span><span class="mt-tip-meta">2026-12-11 15:00 · 通达信全市场扫描<\/span>/)
  assert.match(markup, /找不到这条依据/, 'an unknown id still gets a tip instead of disappearing')
  assert.doesNotMatch(markup, />F\d+</)
  assert.doesNotMatch(markup, /\[F\d/)
})

test('EvidenceText: basis toggle only when there are facts, the table only when opened', () => {
  const closed = html(h(EvidenceText, { headline: '上涨 3,120 家[F1]。', points: ['成交 1.71 万亿元[F2]。'], facts }))
  assert.match(closed, /data-evidence-toggle="" aria-expanded="false"|aria-expanded="false"[^>]*data-evidence-toggle/)
  assert.doesNotMatch(closed, /data-evidence-basis/)
  assert.doesNotMatch(closed, />F\d+</)
  const open = html(h(EvidenceText, { lines: ['上涨 3,120 家[F1]。'], facts, basisOpen: true, basis: { cites: ['F1'], mode: 'rule' } }))
  assert.match(open, /data-evidence-basis/)
  assert.match(open, /<td class="mono">F1<\/td>/, 'the opened basis table lists the ids (shown on demand)')
  assert.match(open, /规则摘要由上表数字按固定模板生成/)
  const none = html(h(EvidenceText, { lines: ['没有出处的一句话'], facts: [] }))
  assert.doesNotMatch(none, /依据/)
})

test('EvidenceText never injects HTML', async () => {
  const { readFileSync } = await import('node:fs')
  for (const file of ['./EvidenceText.tsx', './Term.tsx']) {
    const src = readFileSync(new URL(file, import.meta.url), 'utf8')
    assert.doesNotMatch(src, /dangerouslySetInnerHTML\s*=|\.innerHTML\s*=|__html/)
  }
  const markup = html(h(EvidenceInline, { text: '<img src=x onerror=alert(1)> 1.2%[F1]', facts }))
  assert.doesNotMatch(markup, /<img/)
})
