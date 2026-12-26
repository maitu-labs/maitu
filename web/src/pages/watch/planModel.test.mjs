import '../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { decisionTone, decisionWord, limitWarnings, planModeText, planSections, riskFootText, riskLevels, riskQty, riskRows, riskUnit } from './planModel.ts'

const { RiskMapView } = await import('./RiskMapCard.tsx')

const risk = (patch = {}) => ({
  entry: 10, atr: 0.4, stop: 9.4, risk: 0.6, target1: 10.9, target2: 11.8,
  shares: 1600, riskAmount: 960, positionValue: 16000, positionPct: 16, cappedByCash: false,
  limitUp: 11, limitDown: 9, stopBelowLimit: false, target1AboveLimit: false, target2AboveLimit: true,
  settings: { account: 100000, riskPct: 1, atrMult: 1.5, target1R: 1.5, target2R: 3 },
  ...patch,
})

test('plan points split by section prefix; unknown points go to extra', () => {
  const { sections, extra } = planSections(['价位：参考入场 10 元[F1]。', '理由: 趋势 20 分[F2]。', ' 下一步 ：看下一根。', '随便写的'])
  assert.deepEqual(sections.map((s) => s.title), ['价位', '理由', '下一步'])
  assert.equal(sections[1].text, '趋势 20 分[F2]。')
  assert.deepEqual(extra, ['随便写的'])
  assert.deepEqual(planSections(null), { sections: [], extra: [] })
})

test('decision word is the earliest of 可买 / 观望 / 放弃', () => {
  assert.equal(decisionWord('观望（置信度 55 分[F1]）：暂不可买'), '观望')
  assert.equal(decisionWord('放弃：高波动'), '放弃')
  assert.equal(decisionWord('还行'), '')
  assert.equal(decisionTone('可买'), 'ok')
  assert.equal(decisionTone('观望'), 'warn')
  assert.equal(decisionTone('放弃'), 'muted')
})

test('risk rows, limit warnings and chart levels', () => {
  const rows = riskRows(risk())
  assert.deepEqual(rows.map((r) => r.label), ['参考入场', '止损', '第一目标', '第二目标', '每股风险', '仓位'])
  assert.equal(rows[1].value, '9.40（−6.0%）')
  assert.equal(rows[3].tone, 'warn') // 第二目标高于涨停价
  assert.equal(rows[5].value, '1,600 股')
  assert.match(rows[5].hint, /占账户 16\.0%/)
  assert.equal(riskRows(risk({ shares: 0 }))[5].value, '不够一手')
  assert.deepEqual(riskRows(null), [])
  assert.deepEqual(limitWarnings(risk()), ['第二目标高于下一交易日涨停价 11.00：一个交易日内到不了'])
  assert.equal(limitWarnings(risk({ stopBelowLimit: true, target1AboveLimit: true })).length, 2)
  assert.deepEqual(limitWarnings(risk({ limitUp: 0 })), [])
  assert.deepEqual(riskLevels(risk()).map((l) => `${l.title}:${l.price}`), ['入场:10', '止损:9.4', '目标1:10.9', '目标2:11.8'])
  assert.deepEqual(riskLevels(null), [])
})

test('risk-based quantity: whole lots, capped by cash, zero when not enough', () => {
  assert.equal(riskQty({ equity: 100000, cash: 100000, price: 10, risk: 0.6, riskPct: 1 }), 1600)
  assert.equal(riskQty({ equity: 100000, cash: 5000, price: 10, risk: 0.6, riskPct: 1 }), 500)
  assert.equal(riskQty({ equity: 10000, cash: 10000, price: 1500, risk: 120, riskPct: 1 }), 0)
  assert.equal(riskQty({ equity: 100000, cash: 100000, price: 10, risk: 0, riskPct: 1 }), 0)
  assert.equal(planModeText({ mode: 'ai', model: 'm1' }), 'AI · m1')
  assert.equal(planModeText({ mode: 'rule' }), '规则版')
})

const readbar = (patch = {}) => ({
  code: '600519', kind: 'stock', name: '贵州茅台', asOf: '2026-12-11', pending: false, stale: false,
  reading: { candle: {}, recent: { candles: [] } }, facts: [], notes: [], lines: ['x'],
  risk: risk(), plan: { decision: 'WAIT', label: '观望', blocks: ['score_unverified'], missing: ['评分尚未经回测验证，仅作描述'] },
  scoreStatus: 'pending', scoreStatusText: '评分尚未经回测验证，仅作描述',
  ...patch,
})

const plan = {
  kind: 'stock_plan', subject: '600519:2026-12-11:abc', label: '风险地图与交易计划', mode: 'rule',
  headline: '观望（置信度 55 分[F1]）：评分尚未经回测验证，仅作描述[F2]。',
  points: ['价位：参考入场 10 元[F3]。', '理由：趋势 20 分[F4]。', '顾虑：<b>量能</b>只有 6 分[F5]。', '下一步：看下一根日 K。'],
  text: '', cites: [], facts: [{ id: 'F1', label: '交易计划｜置信度', value: 55, unit: '分' }], notes: [], external: [],
  configured: false, pending: false, fallback: '还没有配置 AI 模型', factsHash: 'h',
}

test('risk map view shows decision, numbers, warnings and the unverified note; escapes text', () => {
  const html = ReactDOMServer.renderToStaticMarkup(React.createElement(RiskMapView, { data: readbar(), plan, kind: 'stock' }))
  assert.match(html, /data-ux-block="risk-map"/)
  assert.match(html, /data-decision="观望"/)
  assert.match(html, /评分尚未经回测验证，仅作描述：结论最多是“观望”/)
  assert.match(html, /9\.40（−6\.0%）/)
  assert.match(html, /1,600 股/)
  assert.match(html, /第二目标高于下一交易日涨停价/)
  assert.match(html, /理由/)
  assert.doesNotMatch(html, /<b>量能<\/b>/)
  assert.doesNotMatch(html, /可买/)
  assert.match(html, /规则版/)
})

test('risk map view without ATR and without data', () => {
  const r = (props) => ReactDOMServer.renderToStaticMarkup(React.createElement(RiskMapView, { kind: 'stock', plan: null, ...props }))
  assert.equal(r({ data: null }), '')
  assert.match(r({ data: readbar({ risk: null }) }), /算不出 ATR/)
  assert.match(r({ data: readbar({ scoreStatusText: '' , plan: { decision: 'LONG', label: '可买', blocks: [], missing: [] } }) }), /data-decision="可买"/)
})

// 方案 U3：美股风险地图（美元、1 股起买、没有涨跌停）。
test('US risk rows use dollars and single-share lots', () => {
  const us = risk({ entry: 187.5, atr: 3, stop: 183, risk: 4.5, target1: 194.25, target2: 201, shares: 22, riskAmount: 99, positionValue: 4125, positionPct: 41.25,
    limitUp: 0, limitDown: 0, target2AboveLimit: false, settings: { account: 10000, accountUsd: 10000, riskPct: 1, atrMult: 1.5, target1R: 1.5, target2R: 3 } })
  const unit = riskUnit('USD')
  assert.deepEqual(unit, { money: '美元', lot: 1 })
  assert.deepEqual(riskUnit('CNY'), { money: '元', lot: 100 })
  const rows = riskRows(us, 2, unit)
  assert.deepEqual(rows.filter(r => r.alert).map(r => r.alert), [
    { threshold: 183, op: 'lte' }, { threshold: 194.25, op: 'gte' }, { threshold: 201, op: 'gte' },
  ])
  const cheap = riskRows({ ...us, stop: 0.7532, target1: Infinity, target2: -1 }, 2, unit)
  assert.equal(cheap[1].alert.threshold, 0.7532)
  assert.match(cheap[1].value, /^0\.7532/)
  assert.equal(cheap.filter(r => r.alert).length, 1)
  assert.ok(riskRows(us).every(r => !r.alert))
  assert.equal(rows[5].value, '22 股')
  assert.match(rows[5].hint, /约亏 99 美元/)
  assert.equal(riskRows({ ...us, shares: 0 }, 2, unit)[5].value, '不够 1 股')
  assert.deepEqual(limitWarnings(us), [])
  assert.equal(riskFootText(us, unit), '按账户 10,000 美元、每笔风险 1%、止损 1.5 倍 ATR 计算，1 股起买，按股向下取整')
  assert.equal(riskFootText(risk()), '按账户 100,000 元、每笔风险 1%、止损 1.5 倍 ATR 计算，100 股一手向下取整')
  // 卡片：美元口径、调整参数指向美股账户规模、没有涨跌停提示。
  const data = { code: 'NVDA', kind: 'us', name: '英伟达', market: 'US', currency: 'USD', tradable: true, asOf: '2026-12-16', risk: us,
    plan: { decision: 'WAIT', label: '观望', blocks: ['score_unverified'], missing: ['评分尚未经回测验证，仅作描述'] },
    scoreStatus: 'pending', scoreStatusText: '评分尚未经回测验证，仅作描述', pending: false, stale: false,
    reading: { candle: {}, score: { total: 60, factors: [], complete: true } }, facts: [], notes: [], lines: ['阳线'] }
  const html = ReactDOMServer.renderToStaticMarkup(React.createElement(RiskMapView, { data, plan: null, kind: 'us' }))
  const actionHTML = (fields) => ReactDOMServer.renderToStaticMarkup(React.createElement(RiskMapView, {
    data: { ...data, tradable: true, ...fields }, plan: null, kind: 'us', onAlert() {},
  }))
  assert.equal(actionHTML({}).match(/aria-label="按[^"]+设价格告警/g)?.length, 3)
  for (const fields of [{ stale: true }, { currency: 'CNY' }, { tradable: false }]) {
    assert.doesNotMatch(actionHTML(fields), /设价格告警/)
  }
  assert.doesNotMatch(html, /设价格告警/)
  assert.match(html, /10,000 美元/)
  assert.match(html, /riskMap\.accountUsd/)
  assert.match(html, /没有涨跌停/)
  assert.doesNotMatch(html, /100 股一手/)
  assert.doesNotMatch(html, /可买/)
})
