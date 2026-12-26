import '../../../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'

const { StrategyCard } = await import('./StrategyCard.tsx')
const actions = { onCopy() {}, onHide() {}, onDelete() {}, onActivate() {}, onBind() {} }
const item = (patch = {}) => ({
  key: 'builtin:x', kind: 'thermo', kindLabel: '大盘择时', source: 'builtin', name: '某策略', summary: '便宜时满仓', target: { kind: 'index', code: '000300', name: '沪深300' },
  specVersion: 'v', uses: ['thermo'], editable: false, copyable: true, homeable: true, hidden: false, home: false, homeStale: false, origin: null, bindings: [], live: null,
  backtest: { available: true, from: '2014-01-02', to: '2026-01-02', split: '2021-01-01', cagr: 0.08, benchCagr: 0.05, oosCagr: 0.04, oosBenchCagr: 0.02, maxDD: -0.2, benchMaxDD: -0.45, trades: 9, turnover: 1, benchmark: '沪深300 买入持有', dataTo: '2026-01-02' },
  check: { status: 'unsupported', reason: '大盘择时本轮不做体检', dataTo: '2026-01-02' }, ...patch,
})
const html = (patch) => ReactDOMServer.renderToStaticMarkup(React.createElement(StrategyCard, { item: item(patch), actions }))

test('卡片先写结论再写数字；不适用的体检、没跟踪的上线都不写', () => {
  const m = html()
  assert.match(m, /data-verdict="reference"/)
  assert.ok(m.indexOf('strat-verdict-label') < m.indexOf('<details'), '结论在数字前面')
  assert.match(m, /<details class="strat-card-more"><summary>看数字/, '数字默认收起')
  assert.match(m, /回测 2014–2026/)
  assert.match(m, /基准 −45\.0%/)
  assert.doesNotMatch(m, /不适用|未跟踪/)
  assert.match(m, /data-action="track"/)
})

test('在跟踪时写上线进度，不再给“开始跟踪”；体检有结果时写在数字里', () => {
  const m = html({ kind: 'rule', backtest: { ...item().backtest, benchMaxDD: undefined }, live: { tracking: true, matured: 3, minSamples: 30, verdict: 'collecting' }, check: { status: 'fail', headline: '某项：某原因', dataTo: '2026-01-02', backtest: { benchMaxDD: -0.4 } } })
  assert.match(m, /data-evidence="live">积累中 3\/30/)
  assert.doesNotMatch(m, /data-action="track"/)
  assert.match(m, /未通过体检/)
  assert.match(m, /基准 −40\.0%/)
})

test('已有账户绑定时直接修改跟踪，即使上线记录尚未返回', () => {
  const m = html({ bindings: [{ accountId: 2, allocPct: .3, mode: 'proposal' }] })
  assert.match(m, /修改跟踪/)
  assert.doesNotMatch(m, /开始跟踪/)
})

test('还没有回测：写暂无结论和原因，没有数字区', () => {
  const m = html({ backtest: null, pending: true })
  assert.match(m, /data-verdict="none"/)
  assert.match(m, /回测正在后台计算/)
  assert.doesNotMatch(m, /<details/)
})

test('内置策略重算时不展示旧年化、旧体检或数据日期', () => {
  const m = html({ kind: 'rule', pending: true, pendingNote: '规则更新，正在重算', check: { status: 'fail' } })
  assert.match(m, /data-verdict="none"/)
  assert.match(m, /规则更新，正在重算/)
  assert.doesNotMatch(m, /<details|未通过体检|数据截至|data-evidence="backtest"/)
})

test('旧大盘择时摘要等待重算，零回撤是有效值', () => {
  const backtest = item().backtest
  const m = html({ backtest: { ...backtest, benchMaxDD: undefined } })
  assert.match(m, /正在重算/)
  assert.doesNotMatch(m, /<details|data-evidence="backtest"/)
  assert.match(html({ backtest: { ...backtest, benchMaxDD: 0 } }), /基准 0\.0%/)
})

test('历史更正时说明只显示一次，旧数字和截止日可查', () => {
  const m = html({ kind: 'multifactor', pending: true, pendingNote: '数据有更正，正在重算', check: null })
  assert.match(m, /data-verdict="none"/)
  assert.match(m, /数据截至 2026-01-02/)
  assert.match(m, /看数字/)
  assert.equal(m.match(/数据有更正/g)?.length, 1)
})
