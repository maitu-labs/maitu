import '../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { collectingTip, liveCollectingCell, liveRecordCell, signalEvidence } from './trackOverviewModel.ts'

const { SignalEvidence } = await import('./SignalEvidence.tsx')
const now = new Date('2026-12-31T01:00:00Z')
const preset = {
  group: 'screener', kind: 'screener', label: '便宜的大公司',
  backtest: { available: true, n: 36, unit: '期', from: '2024-01-02', to: '2026-12-31',
    avgExcess: .086, annual: true, maxDD: -.12, baseline: '沪深300 全收益', verdict: 'win' },
  live: { recorded: 15, matured: 9, minSamples: 30, verdict: 'collecting' },
}
const event = (patch = {}) => ({
  group: 'event', kind: 'unusual', backtest: { available: false },
  live: { recorded: 41, matured: 30, entryDays: 1, minSamples: 30, avgExcess: -.004, verdict: 'lose', ...patch },
})

test('手机回测、上线分行，回撤和口径在展开内，保留推送控件', () => {
  const html = renderToStaticMarkup(React.createElement(SignalEvidence, { row: preset, horizon: 5, push: React.createElement('button', {}, '推送关') }))
  const [summary, extra] = html.split('<details>')
  assert.match(summary, /data-evidence="backtest"[^]*36 期 · 年化超额 \+8.6 点/)
  assert.match(summary, /data-evidence="live"[^]*5 日 · 已记录 15 次 · 到期 9\/30/)
  assert.doesNotMatch(summary, /回撤|命中率/)
  assert.match(extra, /更多指标[^]*2024-01-02 至 2026-12-31[^]*最大回撤 −12.0%[^]*推送关/)
  const updating = signalEvidence({ ...preset, backtest: { ...preset.backtest, updating: true } }, 5, now)
  assert.match(updating.backtest, /正在更新 · 截至 2026-12-31/)
})

test('30 条同日事件仍按 30 次判断，29 次不展示比率，旧响应不猜天数', () => {
  assert.equal(liveRecordCell(event(), 5, now).sub, '覆盖 1 个入场日')
  assert.equal(liveRecordCell(event({ entryDays: undefined }), 5, now).sub, undefined)
  const view = signalEvidence(event(), 5, now)
  assert.equal(view.backtest, '没有历史回放')
  assert.equal(view.live, '5 日 · 到期 30 次 · 覆盖 1 个入场日')
  assert.equal(view.performance, '平均超额 −0.4% · 跑输')
  assert.match(view.liveDetail, /按方向/)
  const few = signalEvidence(event({ matured: 29, entryDays: 2 }), 20, now)
  assert.match(few.live, /20 日.*29\/30.*覆盖 2 个入场日/)
  assert.doesNotMatch(few.live + few.performance, /跑输|−0.4%/)
  const zero = signalEvidence(event({ avgExcess: 0, verdict: 'unknown' }), 5, now)
  assert.match(zero.live, /平均超额 0.0%/)
  assert.doesNotMatch(zero.live, /跑赢|跑输|基准暂不可用/)
})

test('待重算或缺基准时，悬停和更多指标只报记录数和原因', () => {
  for (const note of ['规则更新，正在重算', '缺少沪深300 全收益（含分红）的中证实值']) {
    const live = { recorded: 31, matured: 0, note, firstDue: '2026-06-09', minSamples: 30, verdict: 'unknown' }
    const expected = `上线：已记录 31 次。${note}`
    for (const row of [
      { ...preset, live },
      { ...preset, group: 'strategy', kind: 'strategy', live: { ...live, matured: 30, excessN: 30, estimated: 2 } },
    ]) {
      assert.equal(collectingTip(row, 20, now), expected)
      assert.equal(liveRecordCell(row, 20, now).tip, expected)
      assert.equal(liveCollectingCell(row, 20, now).tip, expected)
      assert.equal(signalEvidence(row, 20, now).liveDetail, expected)
    }
  }
})

test('零到期、重算、策略可比不足不混成结论', () => {
  const waiting = signalEvidence({ ...preset, live: { ...preset.live, matured: 0 } }, 20, now)
  assert.equal(waiting.live, '记录积累中 · 20 日')
  assert.doesNotMatch(waiting.live, /0\/30|0.0%/)
  const updating = signalEvidence(event({ note: '正在重算' }), 5, now)
  assert.match(updating.live, /正在重算/)
  assert.doesNotMatch(updating.live + updating.performance, /跑输|−0.4%/)
  const strategy = { ...preset, group: 'strategy', kind: 'strategy',
    live: { recorded: 45, matured: 35, minSamples: 30, hitN: 30, hits: 18, hitRate: .6, excessN: 29, verdict: 'win', avgExcess: .03 } }
  const result = signalEvidence(strategy, 60, now)
  assert.match(result.live, /到期 35 · 可比 29\/30/)
  assert.doesNotMatch(result.live + result.performance, /3.0%|跑赢/)
  assert.match(result.liveDetail, /命中 18\/30/)
})
