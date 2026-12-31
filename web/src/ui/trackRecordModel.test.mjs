import '../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { backtestText, compactTrackView, liveDays, liveText, trackRecordView } from './trackRecordModel.ts'

const { TrackRecordChipView } = await import('./TrackRecordChip.tsx')

const NOW = new Date('2026-12-10T10:00:00+08:00')

test('个股事件用到期次数，与覆盖日数分开，不把上线自然天数当作覆盖日数', () => {
  const live = { count: 31, n: 30, horizon: 5, since: '2026-10-12', avgExcess: -.004, entryDays: 1 }
  const data = { kind: 'unusual', sufficient: true, minSamples: 30, live }
  assert.equal(liveText(data, NOW), '到期 30 次 · 5 日平均超额 −0.4%')
  const waiting = { ...data, sufficient: false, live: { ...live, n: 0 } }
  assert.equal(liveText(waiting, NOW), '上线记录积累中 · 已记录 31 次')
  assert.equal(liveText({ ...waiting, live: { ...waiting.live, note: '正在重算' } }, NOW), '正在重算')
})

const position = (patch = {}) => ({
  kind: 'position',
  subject: 'CN',
  horizon: 20,
  backtest: {
    kind: 'position', from: '2014-01-02', to: '2026-12-09', excess: -0.025,
    strategy: { name: 'layered', label: '估值底仓 + 温度加减仓', cagr: 0.036, totalRet: 0.579, maxDD: -0.238 },
    baseline: { name: 'valuation', label: '只看估值', cagr: 0.061, totalRet: 1.17, maxDD: -0.3 },
    hold: { name: 'hold', label: '买入持有', cagr: 0.045, totalRet: 0.72, maxDD: -0.45 },
  },
  live: { count: 5, n: 0, since: '2026-12-04', horizon: 20, hitRate: null, avgRet: null, avgExcess: null, maxDD: null },
  sufficient: false,
  verdict: 'lags_baseline',
  minSamples: 30,
  ...patch,
})

test('仓位建议跑输估值基线：直接写出差距，并用 warn 色', () => {
  const v = trackRecordView(position(), NOW)
  assert.equal(v.tone, 'warn')
  assert.equal(v.backtest, '回测 2014–2026 年化 +3.6% · 跑输估值基线 2.5 个百分点')
  assert.equal(v.live, '上线 7 天 · 到期样本 0/30（已记录 5 次，满了才算比率）', 'v5 W11: progress counts matured samples (n), not recorded signals (count)')
  assert.match(v.title, /只看估值：年化 \+6\.1%/)
})

test('跑赢基线、上线样本充足时给出比率', () => {
  const data = position({
    verdict: 'beats_baseline', sufficient: true,
    backtest: { ...position().backtest, excess: 0.012 },
    live: { count: 40, n: 32, since: '2026-06-01', horizon: 20, hitRate: 0.5625, avgRet: 0.01, avgExcess: -0.004, maxDD: -0.03 },
  })
  const v = trackRecordView(data, NOW)
  assert.equal(v.tone, 'ok')
  assert.match(v.backtest, /跑赢估值基线 1\.2 个百分点/)
  assert.equal(v.live, '上线 193 天 · 32 次 · 20 日平均超额 −0.4% · 命中 56%')
})

test('没有回测与没有上线记录时说清原因，不出现 0 或“—”', () => {
  const data = position({ backtest: null, reason: '核心指标历史还没同步完，暂时没有回测', verdict: 'insufficient', live: { count: 0, n: 0, horizon: 20, hitRate: null, avgRet: null, avgExcess: null, maxDD: null } })
  assert.equal(backtestText(data), '回测：核心指标历史还没同步完，暂时没有回测')
  assert.equal(liveText(data, NOW), '上线跟踪：收盘后开始自动记录')
  assert.equal(trackRecordView(data, NOW).tone, 'muted')
  assert.equal(backtestText({ ...data, reason: undefined }), '回测：无历史回放')
})

test('择时与选股方案的回测文案', () => {
  const timing = position({ kind: 'timing', backtest: { kind: 'timing', from: '2014-01-02', to: '2026-12-09', excess: -0.004, signals: 18, hitRate: 0.61, horizon: 20 } })
  assert.equal(backtestText(timing), '回测 2014–2026 共 18 次信号 · 20 日方向命中 61% · 比任意一天买入少 0.4 个百分点')
  const screener = position({ kind: 'screener', backtest: { kind: 'screener', from: '2023-12-01', to: '2026-12-09', excess: 0.031, strategy: { name: 'garp', label: 'GARP', cagr: 0.08, totalRet: 0.3, maxDD: -0.2 } } })
  assert.equal(backtestText(screener), '回测 2023–2026 年化 +8.0% · 跑赢沪深300 全收益（含分红） 3.1 个百分点')
})

test('liveDays：含当天、非法日期返回 null', () => {
  assert.equal(liveDays('2026-12-10', NOW), 1)
  assert.equal(liveDays('2026-12-04', NOW), 7)
  assert.equal(liveDays('bad', NOW), null)
  assert.equal(liveDays(undefined, NOW), null)
})

test('TrackRecordChipView 带 data-ux-block 标记与 verdict', () => {
  const html = ReactDOMServer.renderToStaticMarkup(React.createElement(TrackRecordChipView, { data: position(), now: NOW }))
  assert.match(html, /data-ux-block="track-record"/)
  assert.match(html, /data-verdict="lags_baseline"/)
  assert.match(html, /border-\[var\(--warn\)\]/)
  assert.match(html, /跑输估值基线 2\.5 个百分点/)
})

test('V14b：默认规则改为只看估值后，仓位战绩对照买入持有，首页说明规则', async () => {
  const { positionRuleNote } = await import('./trackRecordModel.ts')
  const data = position({
    verdict: 'beats_baseline',
    backtest: {
      kind: 'position', from: '2014-01-02', to: '2026-12-10', excess: 0.019,
      strategy: { name: 'valuation', label: '只看估值', cagr: 0.062, totalRet: 1.18, maxDD: -0.297 },
      baseline: { name: 'hold', label: '买入持有', cagr: 0.043, totalRet: 0.73, maxDD: -0.467 },
    },
  })
  assert.equal(backtestText(data), '回测 2014–2026 年化 +6.2% · 跑赢买入持有 1.9 个百分点')
  assert.match(positionRuleNote('valuation'), /只看估值/)
  assert.equal(positionRuleNote(''), '')
  assert.equal(positionRuleNote(undefined), '')
})

test('选股方案战绩带“复算”链接：原样方案带进多因子回测页，没有方案时不给链接', () => {
  const spec = { from: '2023-12-11', to: '2026-12-10', weights: { value: 100 }, rebalance: 'monthly', topN: 10, weighting: 'equal', excludeST: true,
    minAvgAmount: 0, maxPerIndustry: 0, costBps: 10, stampDutyBps: 5, screen: { kind: 'stock', mvMin: 200, peMin: 0, peMax: 15 } }
  const data = position({ kind: 'screener', subject: 'big-value', verdict: 'beats_baseline',
    backtest: { kind: 'screener', from: '2023-12-12', to: '2026-12-10', excess: 0.025, periods: 37, picked: 35, spec,
      strategy: { name: 'big-value', label: '便宜的大公司', cagr: 0.08, totalRet: 0.26, maxDD: -0.21 }, baseline: { name: 'hs300', label: '沪深300', cagr: 0.055, totalRet: 0.17, maxDD: 0 } } })
  const view = trackRecordView(data, NOW)
  assert.match(view.title, /37 次调仓，其中 35 次选出股票/)
  const mf = view.replay
  assert.ok(mf)
  // 默认值（成交额下限 3000 万、单行业 3 只）与方案不同的字段必须显式带上，回测页才会与卡片同口径
  assert.equal(mf.from, '2023-12-11')
  assert.equal(mf.to, '2026-12-10')
  assert.equal(mf.minAvgAmount, 0)
  assert.equal(mf.maxPerIndustry, 0)
  assert.deepEqual(mf.weights, { value: 100 })
  assert.equal(mf.screen.peMax, 15)
  assert.equal(mf.screen.peMin, 0, '下限 0（剔除亏损股）不能在链接里丢掉')
  const html = ReactDOMServer.renderToStaticMarkup(React.createElement(TrackRecordChipView, { data, now: NOW }))
  assert.match(html, />复算 ›</)
  const noSpec = position({ kind: 'screener', backtest: { kind: 'screener', from: '2023-12-01', to: '2026-12-09', excess: 0.031 } })
  assert.equal(trackRecordView(noSpec, NOW).replay, undefined)
})

test('v6 紧凑战绩徽章：回测超额 + 上线进度；样本够了写上线超额；悬停是完整战绩', () => {
  // v5 W11：进度是到期样本 n（这里记录了 5 次、一次都没到期），不是记录次数 count。
  const short = compactTrackView(position(), NOW)
  assert.equal(short.text, '回测超额 −2.5%')
  assert.equal(short.progress, null)
  assert.equal(short.tone, 'warn')
  assert.match(short.title, /^回测 2014–2026 年化 \+3\.6% · 跑输估值基线 2\.5 个百分点/)
  const half = compactTrackView(position({ live: { ...position().live, count: 563, n: 12 } }), NOW)
  assert.equal(half.text, '回测超额 −2.5% · 上线 12/30', 'recorded 563, matured 12')
  assert.deepEqual(half.progress, { count: 12, min: 30 })
  const ok = compactTrackView(position({ verdict: 'beats_baseline', sufficient: true, backtest: { ...position().backtest, excess: 0.105 },
    live: { count: 40, n: 32, since: '2026-06-01', horizon: 20, hitRate: 0.62, avgRet: 0.01, avgExcess: 0.004, maxDD: null } }), NOW)
  assert.equal(ok.text, '回测超额 +10.5% · 上线 +0.4%')
  // v6（方案 4.6 第 5 条、原则 17）：回测的数字前面写“回测”，上线的写“上线”，各只出现一次；不再出现“年化 / 样本”。
  for (const text of [short.text, half.text, ok.text]) {
    assert.ok(text.startsWith('回测超额 '), text)
    assert.equal((text.match(/回测/g) ?? []).length, 1, text)
    assert.equal((text.match(/上线/g) ?? []).length, text === short.text ? 0 : 1, text)
    assert.doesNotMatch(text, /年化|样本/, text)
  }
  assert.equal(ok.progress, null)
  const noBt = compactTrackView(position({ backtest: null, live: { ...position().live, count: 0 } }), NOW)
  assert.equal(noBt.text, '暂无结论')
  const html = ReactDOMServer.renderToStaticMarkup(React.createElement(TrackRecordChipView, { data: position(), now: NOW, compact: true }))
  assert.match(html, /data-ux-block="track-record"/)
  assert.match(html, /data-compact=""/)
  assert.match(html, />回测超额 −2\.5%</)
  assert.doesNotMatch(html, /role="progressbar"|0\/30/)
  assert.doesNotMatch(html, /复算/, 'the compact chip has no inline links')
})
