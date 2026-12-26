import assert from 'node:assert/strict'
import test from 'node:test'
import { presetVersion, rankPresets } from './presetRanking.ts'
import { PRESETS } from '../../screenerPresets.ts'
import { backtestConclusion } from '../../backtestConclusion.ts'

const record = (id, excess, n = 0) => ({
  status: 'matched', subject: id, live: { count: 24, n }, minSamples: 30,
  backtest: { kind: 'screener', from: '2023-12-25', to: '2026-12-25', excess, periods: 37, spec: { presetId: id },
    strategy: { label: id, cagr: 0.05 + excess, maxDD: -0.1 }, baseline: { label: '沪深300', cagr: 0.05 } },
})

test('只展示同口径且达到共用跑赢门槛的方案，按年化超额降序', () => {
  const { winners, more } = rankPresets({
    garp: record('garp', 0.0011, 7), 'ma200-up': record('ma200-up', 0.05), 'big-value': record('big-value', -0.2),
    'low-pct': record('low-pct', 0.0009), 'deep-pb': record('garp', 0.4),
    'etf-mom': { status: 'unsupported' }, 'dividend-low-vol': { status: 'insufficient' },
  })
  assert.deepEqual(winners.map((v) => v.p.id), ['ma200-up', 'garp'])
  assert.equal(winners[0].label, '只供参考')
  assert.equal(winners[0].period, '2023–2026')
  assert.deepEqual(winners[0].factors, ['momentum'])
  assert.match(winners[0].result, /回测年化跑赢 5.0 个百分点/)
  assert.doesNotMatch(winners[0].tip + winners[0].result, /0\/30/)
  assert.match(winners[1].result, /上线 7\/30/)
  assert.equal(more.length + winners.length, PRESETS.length)
  const row = (id) => more.find((v) => v.p.id === id)
  assert.equal(row('big-value').label, '不建议')
  assert.match(row('big-value').result, /跑输/)
  assert.match(row('dividend-low-vol').result, /样本不足/)
  assert.match(row('low-pct').result, /持平/)
  for (const id of ['deep-pb', 'etf-mom']) {
    assert.match(row(id).result, /口径不同/)
    assert.doesNotMatch(row(id).result + row(id).tip, /跑赢|跑输/)
  }
})

test('没有跑赢的方案或尚无回测，保留全部入口且说明不同原因', () => {
  const { winners, more, empty } = rankPresets({ garp: record('garp', -0.01) })
  assert.deepEqual(winners, [])
  assert.equal(more.length, 7)
  assert.match(empty, /暂无方案跑赢/)
  assert.match(rankPresets({}).empty, /暂无可与沪深300 全收益/)
})

test('正负 0.1 个百分点及以内都持平，警告随回测展示', () => {
  for (const delta of [-0.001, -0.0005, 0, 0.0005, 0.001]) {
    const row = record('garp', delta)
    row.backtest.warnings = ['历史 ST 按现在的名称判断']
    const { winners, more } = rankPresets({ garp: row })
    assert.equal(winners.length, 0)
    const view = more.find((v) => v.p.id === 'garp')
    assert.match(view.result, /持平/)
    assert.match(view.tip, /历史 ST/)
    assert.doesNotMatch(view.tip, /跑输|跑赢/)
  }
})

test('复算沿用卡片的年化差舍入和正负 0.1 个百分点的含边界判断', () => {
  for (const delta of [-0.0011, -0.0010000001, -0.001, 0, 0.001, 0.0010000001, 0.0011]) {
    const row = record('garp', delta)
    const { winners, more } = rankPresets({ garp: row })
    const card = [...winners, ...more].find(v => v.p.id === 'garp')
    const conclusion = backtestConclusion({ cagr: row.backtest.strategy.cagr, base: row.backtest.baseline, inclusiveTie: true })
    assert.equal(conclusion.tone, card.result.includes('持平') ? 'neutral' : delta > 0 ? 'beat' : 'lag', String(delta))
  }
})

test('同一天行情补数或日历订正都让旧方案失效，筛选条件变化不重复取卡片', () => {
  const result = { asOf: '2026-12-25', backtestVersion: 'a', calendarRevision: 4 }
  const key = presetVersion(result)
  assert.equal(presetVersion({ ...result, filters: { industry: '880301' } }), key)
  assert.notEqual(presetVersion({ ...result, backtestVersion: 'b' }), key)
  assert.notEqual(presetVersion({ ...result, calendarRevision: 5 }), key)
})

test('对照补齐和回测重算期间只刷新批量结果，完成后停止', () => {
  const message = '对照数据正在补，约 2 分钟'
  const active = rankPresets({ garp: { status: 'error', benchmark: message } })
  assert.equal(active.empty, message)
  assert.equal(active.refresh, true)
  assert.equal(rankPresets({ garp: { status: 'pending' } }).refresh, true)
  assert.equal(rankPresets({ garp: record('garp', 0.08) }).refresh, false)
})

test('触屏展开回测摘要可核对持股范围、调仓时间、年化、回撤和基准，口径不符不带旧成绩', () => {
  const item = record('big-value', 0.12)
  Object.assign(item.backtest.spec, { topN: 10, weighting: 'equal', rebalance: 'monthly' })
  item.backtest.note = '按选股页条件与排序取前 10 只等权，首日和月末选股，次日收盘调仓。'
  const { winners, more } = rankPresets({ 'big-value': item, garp: item })
  assert.deepEqual(winners[0].detail.split('\n'), [
    '年化 17.0% · 最大回撤 10.0%',
    '沪深300 年化 5.0%（含分红）',
    '每月选前 10 只等权，2023-12 至 2026-12',
  ])
  assert.match(winners[0].tip, /前 10 只等权.*月末/)
  assert.equal(more.find((v) => v.p.id === 'garp').detail, undefined)
})
