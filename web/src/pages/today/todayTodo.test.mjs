// v11-P2：今天要做什么——待处理提案一行、仓位建议的依据一句话、“我的”里的异动写最近一条。
import '../../test/registerTsx.mjs'
import assert from 'node:assert/strict'
import test from 'node:test'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { strategyVerdict } from '../../strategyVerdict.ts'
import { proposalTodoText, reasonLine } from './todayModel.ts'

const { PositionPanel } = await import('./PositionPanel.tsx')
const { MyDayItem } = await import('./MyDayPanel.tsx')
const { ProposalTodo } = await import('./ProposalTodo.tsx')
const { StrategyCard } = await import('../strategy/library/StrategyCard.tsx')
const h = React.createElement
const html = (el) => ReactDOMServer.renderToStaticMarkup(el)

const proposal = (over = {}) => ({ id: 10, accountId: 1, strategy: '估值档持仓', signalDate: '2026-12-25', orders: 1, ...over })

test('待处理提案：有才写一行，没有时什么都不渲染', () => {
  assert.equal(proposalTodoText([]), null)
  assert.equal(proposalTodoText(undefined), null)
  assert.equal(html(h(ProposalTodo, { items: [], onChanged() {} })), '')
  assert.deepEqual(proposalTodoText([proposal()]), { head: '1 条提案待处理', names: '估值档持仓', title: '估值档持仓 · 12-25 收盘后生成 · 1 笔委托' })
  assert.equal(proposalTodoText([proposal(), proposal({ id: 11, strategy: '200 日均线择时' }), proposal({ id: 12, accountId: 2 })]).names, '估值档持仓、200 日均线择时')
  assert.match(html(h(ProposalTodo, { items: [proposal()], onChanged() {} })), /1 条提案待处理.*估值档持仓.*预览/)
})

const strategy = (over = {}) => ({
  key: 'builtin:thermo-valuation', kind: 'thermo', kindLabel: '大盘择时', source: 'builtin', name: '估值档持仓', summary: '便宜满仓', target: { kind: 'index', code: '000300', name: '沪深300' },
  specVersion: 'v', uses: ['thermo'], editable: false, copyable: true, homeable: true, hidden: false, home: true, homeStale: false, origin: null, bindings: [],
  backtest: { available: true, from: '2014-01-02', to: '2026-12-25', split: '2021-01-01', cagr: 0.0593, benchCagr: 0.0406, oosCagr: -0.0137, oosBenchCagr: -0.0489, maxDD: -0.297, trades: 6, turnover: 0.46, benchmark: '沪深300 买入持有', dataTo: '2026-12-25' },
  check: { status: 'unsupported', dataTo: '2026-12-25' }, live: { tracking: true, recorded: 0, matured: 0, minSamples: 30, verdict: 'collecting' }, ...over,
})
const overview = { last: { date: '2026-12-25', tS: 30.6, tier: 'cheap', v: 14.3, erp: 0.0611, t: [27, 72, 10, 6] }, position: { weight: 1, base: 1, overlay: 0, tier: 'cheap', rule: 'valuation' }, params: { weights: [1, 1, 1, 1] } }
const panel = (over) => html(h(PositionPanel, { data: overview, error: '', onFix() {}, fixBusy: false, fixMessage: '', ...over }))
const said = (markup, block) => new RegExp(`${block}[^>]*>\\s*<b[^>]*>([^<]*)</b>(?:<span[^>]*>)?([^<]*)<`).exec(markup)?.slice(1)

test('仓位建议的依据和策略库卡片一字不差，不再写“上线 0/30”', () => {
  const cardActions = { onCopy() {}, onHide() {}, onDelete() {}, onActivate() {}, onBind() {} }
  for (const item of [strategy(), strategy({ backtest: null, pending: true }), strategy({ backtest: { ...strategy().backtest, cagr: 0.01 } })]) {
    const verdict = strategyVerdict(item)
    const home = panel({ strategy: item })
    assert.deepEqual(said(home, 'advice-verdict'), [verdict.label, verdict.text])
    assert.deepEqual(said(html(h(StrategyCard, { item, actions: cardActions })), 'strat-verdict'), [verdict.label, verdict.text])
    assert.doesNotMatch(home, /回测超额|0\/30/)
  }
  assert.match(panel({ strategyNote: '这条规则的回测暂时读不到' }), /这条规则的回测暂时读不到/)
  assert.doesNotMatch(panel({}), /advice-verdict/, '没有对应的策略时不留空位')
})

test('“我的”异动：标签写最近一条和总条数，悬停写带价格的原句，时间和内容不说两遍', () => {
  const unusual = { kind: 'unusual', tone: 'down', text: '14:32 大单卖出 1.8 万手 等 23 条', detail: '8.98 元大单卖出 1.8 万手（共 23 条盘中异动）', sev: 2, time: '14:32' }
  assert.equal(reasonLine(unusual, ''), '14:32 8.98 元大单卖出 1.8 万手（共 23 条盘中异动）')
  assert.equal(reasonLine({ kind: 'move', text: '跌停' }, '12-24'), '12-24 跌停')
  assert.equal(reasonLine({ kind: 'news', text: '公告：复牌', detail: '公告全文标题', time: '10:00' }, ''), '10:00 公告：复牌 公告全文标题')
  const row = { kind: 'stock', code: '601398', name: '工商银行', group: 'watch', price: 8.96, preClose: 8.83, pct: 0.0147, sev: 2, flagged: true, reasons: [unusual] }
  assert.match(html(h(MyDayItem, { row, today: '2026-12-25', blankDay: '' })), />14:32 大单卖出 1\.8 万手 等 23 条</)
})
