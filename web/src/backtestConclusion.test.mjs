import test from 'node:test'
import assert from 'node:assert/strict'
import { backtestConclusion, spanText, thermoBaseline } from './backtestConclusion.ts'
import { GLOSSARY } from './glossary.ts'

test('结论第一句：区间、年化、与基线差几个百分点、最大回撤（方案 15.2 V14 的例句）', () => {
  const c = backtestConclusion({ subject: '「分层持仓」', from: '2014-01-02', to: '2026-12-10', cagr: 0.0361, maxDD: -0.2377, base: { label: '只看估值', cagr: 0.0618 } })
  assert.equal(c.text, '「分层持仓」 13 年（2014–2026）年化 +3.6%，比只看估值少 2.6 个百分点，最大回撤 −23.8%。')
  assert.equal(c.tone, 'lag')
  const beat = backtestConclusion({ from: '2020-01-02', to: '2024-12-31', cagr: 0.08, maxDD: -0.15, base: { label: '沪深300', cagr: 0.02 } })
  assert.equal(beat.text, '这个策略 5 年（2020–2024）年化 +8.0%，比沪深300多 6.0 个百分点，最大回撤 −15.0%。')
  assert.equal(beat.tone, 'beat')
})

test('差距很小写“差不多”；没有基准只说收益与回撤', () => {
  assert.match(backtestConclusion({ from: '2020-01-02', to: '2024-12-31', cagr: 0.05, maxDD: -0.1, base: { label: '沪深300', cagr: 0.0495 } }).text, /和沪深300差不多/)
  const alone = backtestConclusion({ subject: '这个组合', from: '2020-01-02', to: '2024-12-31', cagr: -0.01, maxDD: null })
  assert.equal(alone.text, '这个组合 5 年（2020–2024）年化 −1.0%。')
  assert.equal(alone.tone, 'neutral')
  assert.doesNotMatch(backtestConclusion({ from: '2020-01-02', to: '2024-12-31', cagr: 0.05, maxDD: -0.1, base: { label: '沪深300', cagr: null } }).text, /沪深300/)
})

test('数据不足或年化算不出时不给结论（交给数据不足提示）', () => {
  assert.equal(backtestConclusion({ from: '2020-01-02', to: '2024-12-31', cagr: 0.05, maxDD: -0.1, insufficient: true }), null)
  assert.equal(backtestConclusion({ from: '2020-01-02', to: '2024-12-31', cagr: null, maxDD: -0.1 }), null)
  assert.equal(backtestConclusion({ from: '2020-01-02', to: '2024-12-31', cagr: Number.NaN, maxDD: -0.1 }), null)
})

test('区间长度：一年半以上按整年，否则按月；同一年只写一次', () => {
  assert.equal(spanText('2026-01-05', '2026-07-01'), '6 个月（2026）')
  assert.equal(spanText('2025-01-02', '2026-12-01'), '2 年（2025–2026）')
  assert.equal(spanText('', '2026-01-01'), '')
  assert.equal(spanText('2026-02-01', '2025-01-01'), '')
})

test('温度计回测的对照基线：只看估值对照买入持有，买入持有不对照', () => {
  assert.deepEqual(thermoBaseline('layered'), { name: 'valuation', label: '只看估值' })
  assert.deepEqual(thermoBaseline('thermometer'), { name: 'valuation', label: '只看估值' })
  assert.deepEqual(thermoBaseline('valuation'), { name: 'hold', label: '买入持有' })
  assert.equal(thermoBaseline('hold'), null)
})

test('回测表里的术语都有白话解释', () => {
  for (const key of ['totalRet', 'cagr', 'maxDD', 'sharpe', 'sortino', 'calmar', 'infoRatio', 'turnover', 'exposure', 'switches']) {
    assert.ok(GLOSSARY[key] && GLOSSARY[key].length >= 10, key)
  }
})

test('KPI 标签到术语的映射都指向存在的解释', async () => {
  const { LABEL_TERMS } = await import('./glossary.ts')
  for (const [label, key] of Object.entries(LABEL_TERMS)) assert.ok(GLOSSARY[key], `${label} → ${key}`)
})

test('backtest comparison headers use plain words; the jargon stays in the hover text', async () => {
  const { readFile } = await import('node:fs/promises')
  const { LABEL_TERMS } = await import('./glossary.ts')
  const src = await readFile(new URL('./pages/strategy/backtest/Backtest.tsx', import.meta.url), 'utf8')
  for (const jargon of ['>Sortino<', '>Calmar<', '>信息比率<']) assert.ok(!src.includes(jargon), `header still says ${jargon}`)
  assert.equal(LABEL_TERMS['下跌风险比'], 'sortino')
  assert.equal(LABEL_TERMS['收益回撤比'], 'calmar')
  assert.equal(LABEL_TERMS['超额稳定度'], 'infoRatio')
  assert.match(GLOSSARY.sortino, /Sortino/)
})
