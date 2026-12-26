// v11-P2：今天要做什么——待处理提案一行、仓位建议的依据一句话、“我的”里的异动写最近一条。
import '../../test/registerTsx.mjs'
import assert from 'node:assert/strict'
import test from 'node:test'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { strategyVerdict } from '../../strategyVerdict.ts'
import { proposalCheckNote } from '../portfolio/portfolioModel.ts'
import { adviceBasis, proposalTodoText, reasonLine } from './todayModel.ts'

const { PositionPanel } = await import('./PositionPanel.tsx')
const { MyDayItem, holdingNote } = await import('./MyDayPanel.tsx')
const { ProposalTodo } = await import('./ProposalTodo.tsx')
const { ProposalPreview } = await import('../../ProposalPreview.tsx')
const { StrategyCard } = await import('../strategy/library/StrategyCard.tsx')
const h = React.createElement
const html = (el) => ReactDOMServer.renderToStaticMarkup(el)

test('持仓行显示盈亏金额并保留原因，其他标签不添金额，停牌不写占位 0', () => {
  const row = { kind: 'stock', code: '000333', name: '美的集团', group: 'hold', dayPnL: -960, price: 65, pct: -0.012, sev: 2, reasons: [{ kind: 'news', text: '公司公告' }] }
  const render = (showImpact, over) => html(h(MyDayItem, { row: { ...row, ...over }, today: '2026-12-25', blankDay: '', showImpact }))
  assert.match(render(true), /美的集团.*000333.*−960 元.*公司公告/)
  assert.doesNotMatch(render(false), /−960 元/)
  assert.doesNotMatch(render(true, { price: null, quoteNote: '停牌', dayPnL: 0 }), /myday-amount/)
})

test('部分持仓缺价时，合计等报价，不能把持仓写成空仓', () => {
  const partial = { count: 1, accounts: 1, available: false, note: '部分持仓暂时取不到报价' }
  assert.equal(holdingNote(partial), '等待报价')
  assert.equal(holdingNote(partial, true), '等待报价')
  assert.equal(holdingNote({ count: 0, accounts: 1, available: true }), '模拟盘空仓')
  assert.equal(holdingNote({ count: 0, accounts: 0, available: false }), '没有模拟盘账户')
  const restored = { count: 0, accounts: 1, available: false, pending: true }
  assert.equal(holdingNote(restored), '1 个模拟账户')
  assert.equal(holdingNote(restored, true), '待补齐数据')
})

const proposal = (over = {}) => ({ id: 10, accountId: 1, accountName: '主账户', strategy: '估值档持仓', signalDate: '2026-12-25', orders: 1, ...over })

test('待处理提案：有才写一行，没有时什么都不渲染', () => {
  assert.equal(proposalTodoText([]), null)
  assert.equal(proposalTodoText(undefined), null)
  assert.equal(html(h(ProposalTodo, { items: [], onChanged() {} })), '')
  assert.deepEqual(proposalTodoText([proposal()]), { head: '1 条提案待处理', names: '估值档持仓 · 主账户', title: '估值档持仓 · 主账户 · 12-25 收盘后生成 · 1 笔委托' })
  assert.equal(proposalTodoText([proposal(), proposal({ id: 12, accountId: 2, accountName: '小账户' })]).names, '估值档持仓 · 主账户、估值档持仓 · 小账户', '两个账户跟同一条策略也分得开')
  assert.equal(proposalTodoText([proposal(), proposal({ id: 12, accountId: 2 })]).names, '估值档持仓 · 主账户 #1、估值档持仓 · 主账户 #2', '账户同名时带账户号')
  assert.match(html(h(ProposalTodo, { items: [proposal()], onChanged() {} })), /1 条提案待处理.*估值档持仓.*预览/)
})

test('提案预览：标题写明账户名和账户号；换到另一份之前不能批准；写明出提案时的体检', () => {
  const full = (over = {}) => ({ id: 10, strategyId: -1, strategyName: '估值档持仓', signalDate: '2026-12-25', mode: 'proposal', status: 'pending', plan: { targets: [], orders: [{ code: '510300', side: 'buy', qty: 100 }], note: '' }, ...over })
  const view = (over) => html(h(ProposalPreview, { account: { id: 2, name: '小账户' }, proposal: full(), names: {}, onChanged() {}, onClose() {}, ...over }))
  const approve = (m) => /<button[^>]*btn-primary[^>]*>/.exec(m)[0]
  assert.match(view(), /小账户 #2 的调仓提案/)
  assert.doesNotMatch(approve(view()), /disabled/)
  assert.match(approve(view({ loading: true })), /disabled/)
  assert.match(view({ switcher: (busy) => h('i', null, `可换:${!busy}`) }), /可换:true/)
  assert.match(view({ proposal: full({ checkStatus: 'fail' }) }), /体检没通过。仍可批准/)
  assert.match(view({ proposal: full({ checkStatus: 'none' }) }), /还没体检/)
  assert.doesNotMatch(approve(view({ proposal: full({ checkStatus: 'fail' }) })), /disabled/, '只提醒，不拦人工批准')
  assert.equal(view({ proposal: full({ checkStatus: 'fail', reason: '这条策略体检未通过；今天改为提案审批，需要你确认' }) }).match(/体检/g).length, 1, '原因里写过的不说两遍')
  for (const s of ['pass', 'unsupported', undefined]) assert.equal(proposalCheckNote(s), '')
})

test('仓位和依据只有同一版参数才放在一起；对不上、读不到都写明并接着取，没有对应的策略留空', () => {
  const item = { specVersion: 'a' }
  assert.deepEqual(adviceBasis('a', { status: 'ok', item }), { item, note: '', retry: false })
  const changed = adviceBasis('b', { status: 'ok', item })
  assert.equal(changed.item, undefined, '旧依据不配新仓位')
  assert.match(changed.note, /还没对上/)
  assert.equal(changed.retry, true)
  const failed = adviceBasis('b', { status: 'failed', item })
  assert.equal(failed.item, undefined, '重取失败时也不拿旧的顶上')
  assert.match(failed.note, /读不到/)
  assert.deepEqual(adviceBasis('a', { status: 'failed', item }), { item, note: '', retry: true }, '同一版的旧依据照常显示')
  assert.match(adviceBasis('a', { status: 'failed' }).note, /读不到/)
  for (const s of [{ status: 'missing' }, { status: 'loading' }]) assert.deepEqual(adviceBasis('a', s), { note: '', retry: false })
  assert.deepEqual(adviceBasis(undefined, { status: 'ok', item }), { note: '', retry: false }, '仓位还没到')
})

const strategy = (over = {}) => ({
  key: 'builtin:thermo-valuation', kind: 'thermo', kindLabel: '大盘择时', source: 'builtin', name: '估值档持仓', summary: '便宜满仓', target: { kind: 'index', code: '000300', name: '沪深300' },
  specVersion: 'v', uses: ['thermo'], editable: false, copyable: true, homeable: true, hidden: false, home: true, homeStale: false, origin: null, bindings: [],
  backtest: { available: true, from: '2014-01-02', to: '2026-12-25', split: '2021-01-01', cagr: 0.0593, benchCagr: 0.0406, oosCagr: -0.0137, oosBenchCagr: -0.0489, maxDD: -0.297, benchMaxDD: -0.45, trades: 6, turnover: 0.46, benchmark: '沪深300 买入持有', dataTo: '2026-12-25' },
  check: { status: 'unsupported', dataTo: '2026-12-25' }, live: { tracking: true, recorded: 0, matured: 0, minSamples: 30, verdict: 'collecting' }, ...over,
})
const overview = { last: { date: '2026-12-25', tS: 30.6, tier: 'cheap', v: 14.3, erp: 0.0611, t: [27, 72, 10, 6] }, position: { weight: 1, base: 1, overlay: 0, tier: 'cheap', rule: 'valuation' }, params: { weights: [1, 1, 1, 1] } }
const panel = (over) => html(h(PositionPanel, { data: overview, error: '', onFix() {}, fixBusy: false, fixMessage: '', ...over }))
const said = (markup, block) => new RegExp(`${block}[^>]*>\\s*<b[^>]*>([^<]*)</b>(?:<span[^>]*>)?([^<]*)<`).exec(markup)?.slice(1)

test('仓位建议的依据和策略库卡片一字不差，不再写“上线 0/30”', () => {
  const cardActions = { onCopy() {}, onHide() {}, onDelete() {}, onActivate() {}, onBind() {} }
  for (const item of [strategy(), strategy({ backtest: { ...strategy().backtest, benchMaxDD: undefined } }), strategy({ backtest: null, pending: true }), strategy({ backtest: { ...strategy().backtest, cagr: 0.01 } })]) {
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
