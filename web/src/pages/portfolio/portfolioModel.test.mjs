import test from 'node:test'
import assert from 'node:assert/strict'
import {
  confirmRebalanceText, groupHoldingsBySource, holdingFeed, holdingSources, orderSourceLabel, outOfTargetHoldings, parsePortfolioTab,
  portfolioSegments, portfolioTabQuery, proposalTitle, sourceText, todayTodo, untouchedHoldings, untouchedText,
} from './portfolioModel.ts'
import { holdingRows } from '../../simHoldings.ts'

const positions = [
  { code: '510300', kind: 'fund', qty: 30000, cost: 120000, price: 4.078, priceDate: '2026-12-18', value: 122340, pnl: 2340 },
  { code: '000333', kind: 'stock', qty: 1000, cost: 93380, price: 93.3, priceDate: '2026-12-18', value: 93300, pnl: -80 },
  { code: '000651', kind: 'stock', qty: 1500, cost: 59670, price: 39.57, priceDate: '2026-12-18', value: 59355, pnl: -315 },
]
const names = { '510300': '沪深300ETF', '000333': '美的集团', '000651': '格力电器' }
const order = (o) => ({ id: 1, kind: 'stock', placedDate: '2026-12-10', source: 'manual', status: 'filled', side: 'buy', ...o })

test('?tab= picks follow / review, anything else is the holdings tab', () => {
  assert.equal(parsePortfolioTab(''), 'holdings')
  assert.equal(parsePortfolioTab('tab=follow'), 'follow')
  assert.equal(parsePortfolioTab('?tab=review&code=600519'), 'review')
  assert.equal(parsePortfolioTab('tab=plans'), 'holdings', 'target portfolios have their own route #/portfolio/plans')
  assert.equal(parsePortfolioTab(null), 'holdings')
  assert.equal(portfolioTabQuery('holdings'), '')
  assert.equal(portfolioTabQuery('follow'), 'tab=follow')
})

test('segments: 持仓 ｜ 策略跟踪 ｜ 复盘, plus 目标组合 only once a portfolio exists (v5 rule kept)', () => {
  const on = { simOn: true, portfolioOn: true }
  assert.deepEqual(portfolioSegments({ current: 'holdings', portfolios: 0, ...on }).map((s) => s.label), ['持仓', '策略跟踪', '复盘'])
  assert.deepEqual(portfolioSegments({ current: 'review', portfolios: 2, ...on }).map((s) => s.label), ['持仓', '策略跟踪', '复盘', '目标组合'])
  assert.deepEqual(portfolioSegments({ current: 'plans', portfolios: 0, ...on }).map((s) => s.key), ['holdings', 'follow', 'review', 'plans'], 'stays while on the plans page')
  assert.deepEqual(portfolioSegments({ current: 'plans', portfolios: 3, simOn: false, portfolioOn: true }), [], 'sim module off: one page only, no segment bar')
  assert.deepEqual(portfolioSegments({ current: 'holdings', portfolios: 3, simOn: true, portfolioOn: false }).map((s) => s.key), ['holdings', 'follow', 'review'])
})

test('order source: strategy name when the order carries one, else 手工 / 调仓 / 策略调仓', () => {
  assert.equal(orderSourceLabel({ source: 'manual' }), '手工')
  assert.equal(orderSourceLabel({ source: 'rebalance' }), '调仓')
  assert.equal(orderSourceLabel({ source: 'strategy' }), '策略调仓')
  assert.equal(orderSourceLabel({ source: 'strategy', strategyName: ' 均线择时 ' }), '均线择时')
})

test('holding sources: everything is 手工 before orders carry a strategy key (W1a)', () => {
  const src = holdingSources(positions, [order({ code: '510300', qty: 30000, source: 'strategy' })])
  for (const p of positions) {
    assert.deepEqual(src.get(p.code).map((s) => s.label), ['手工'])
    assert.equal(src.get(p.code)[0].qty, p.qty)
  }
  assert.equal(sourceText(src.get('510300')), '手工')
  assert.equal(sourceText(undefined), '手工')
})

test('holding sources: strategy owns its net filled qty, capped at the position; the rest is 手工', () => {
  const orders = [
    order({ code: '510300', qty: 25000, strategyKey: 'cs:1', strategyName: '均线择时' }),
    order({ code: '510300', qty: 5000, side: 'sell', strategyKey: 'cs:1', strategyName: '均线择时' }),
    order({ code: '510300', qty: 10000, strategyKey: 'cs:1', status: 'pending' }), // 未成交不算
    order({ code: '000333', qty: 5000, strategyKey: 'cs:2', strategyName: '多因子' }), // 名下超过持仓：最多算到持仓
  ]
  const src = holdingSources(positions, orders)
  const etf = src.get('510300')
  assert.deepEqual(etf.map((p) => [p.label, p.qty]), [['均线择时', 20000], ['手工', 10000]])
  assert.ok(Math.abs(etf[0].value - 122340 * 2 / 3) < 1e-6)
  assert.ok(Math.abs(etf[0].value + etf[1].value - 122340) < 1e-6)
  assert.equal(sourceText(etf), '均线择时 + 手工')
  assert.deepEqual(src.get('000333').map((p) => [p.label, p.qty]), [['多因子', 1000]])
  assert.deepEqual(src.get('000651').map((p) => p.label), ['手工'])
})

test('group by source: strategies first by value, 手工 last; split rows keep totals', () => {
  const equity = 1000000
  const rows = holdingRows(positions, equity, names)
  const src = holdingSources(positions, [order({ code: '510300', qty: 20000, strategyKey: 'cs:1', strategyName: '均线择时' })])
  const groups = groupHoldingsBySource(rows, src, equity)
  assert.deepEqual(groups.map((g) => g.label), ['均线择时', '手工'])
  assert.deepEqual(groups[1].rows.map((r) => r.code), ['510300', '000333', '000651'])
  const total = groups.reduce((s, g) => s + g.value, 0)
  assert.ok(Math.abs(total - positions.reduce((s, p) => s + p.value, 0)) < 1e-6)
  assert.ok(Math.abs(groups[0].weight - 122340 * 2 / 3 / equity) < 1e-12)
  assert.equal(groups[0].rows[0].qty, 20000)
  assert.ok(Math.abs(groups[0].rows[0].avgCost - 4) < 1e-12)
})

test('today todo: pending proposals in proposal mode, pending orders oldest first', () => {
  const proposals = [
    { id: 1, strategyId: 3, signalDate: '2026-12-17', mode: 'proposal', status: 'pending', plan: { targets: [], orders: [], note: '' } },
    { id: 2, strategyId: 3, signalDate: '2026-12-18', mode: 'proposal', status: 'pending', plan: { targets: [], orders: [], note: '' } },
    { id: 3, strategyId: 3, signalDate: '2026-12-18', mode: 'auto_sim', status: 'pending', plan: { targets: [], orders: [], note: '' } },
    { id: 4, strategyId: 3, signalDate: '2026-12-18', mode: 'proposal', status: 'submitted', plan: { targets: [], orders: [], note: '' } },
  ]
  const orders = [order({ id: 9, code: '000333', status: 'pending', placedDate: '2026-12-18' }), order({ id: 8, code: '000651', status: 'pending', placedDate: '2026-12-17' }), order({ id: 7, code: '510300' })]
  const todo = todayTodo(proposals, orders)
  assert.deepEqual(todo.proposals.map((p) => p.id), [2, 1])
  assert.deepEqual(todo.pendingOrders.map((o) => o.id), [8, 9])
  assert.deepEqual(todayTodo(null, undefined), { proposals: [], pendingOrders: [] })
  assert.equal(proposalTitle(proposals[0], { 3: '均线择时' }), '策略「均线择时」')
  assert.equal(proposalTitle({ ...proposals[0], strategyName: '轮动' }), '策略「轮动」')
  assert.equal(proposalTitle(proposals[0]), '策略「策略 #3」')
})

test('holding feed: events first, then held-code news newest first, max 5, no duplicate titles', () => {
  const events = [
    { id: 1, date: '2026-12-22', code: '000333', tag: '分红', title: '美的集团 10 派 30', past: false },
    { id: 2, date: '2026-12-15', code: '000651', tag: '机构调研', title: '2 家机构调研', past: true },
  ]
  const ts = (d) => Date.parse(`${d}T10:00:00+08:00`)
  const news = [
    { id: 'a', ts: ts('2026-12-17'), title: '旧闻', codes: ['sz000333'], importance: 1 },
    { id: 'b', ts: ts('2026-12-18'), title: '格力公告回购', codes: ['sz000651'], importance: 2, url: 'https://example.com/b' },
    { id: 'c', ts: ts('2026-12-19'), title: '与持仓无关', codes: ['600000'], importance: 3 },
    { id: 'd', ts: ts('2026-12-16'), title: '美的集团 10 派 30', codes: ['000333'], importance: 1 },
    { id: 'e', ts: ts('2026-12-15'), title: '再旧', codes: ['000333'], importance: 1 },
    { id: 'f', ts: ts('2026-12-14'), title: '最旧', codes: ['000333'], importance: 1 },
  ]
  const feed = holdingFeed(events, news, ['000333', '000651'], names)
  assert.deepEqual(feed.map((f) => f.title), ['美的集团 10 派 30', '2 家机构调研', '格力公告回购', '旧闻', '再旧'])
  assert.deepEqual(feed.map((f) => f.type), ['event', 'event', 'news', 'news', 'news'])
  assert.equal(feed[0].name, '美的集团')
  assert.equal(feed[0].date, '12-22')
  assert.equal(feed[1].tone, 'muted')
  assert.equal(feed[2].date, '12-18')
  assert.equal(feed[2].code, '000651')
  assert.equal(feed[2].tag, '重要')
  assert.equal(holdingFeed([], [], []).length, 0)
})

test('out-of-target holdings: from the backend field when present (W1a), else derived from sell orders outside targets', () => {
  const plan = {
    plan: { targets: [{ Code: '510300', Kind: 'fund', Weight: 1 }], orders: [{ code: '000333', side: 'sell', qty: 1000 }, { code: '000651', side: 'sell', qty: 1500 }, { code: '510300', side: 'buy', qty: 100 }], note: '' },
    strategy: null,
  }
  const legacy = outOfTargetHoldings(plan, positions, names)
  assert.equal(legacy.legacy, true)
  assert.deepEqual(legacy.items.map((h) => h.code), ['000333', '000651'])
  assert.equal(legacy.value, 93300 + 59355)
  const scoped = outOfTargetHoldings({ ...plan, plan: { ...plan.plan, orders: [plan.plan.orders[2]] }, outOfTarget: [{ code: '000333', qty: 1000, value: 93300 }] }, positions, names)
  assert.equal(scoped.legacy, false)
  assert.deepEqual(scoped.items, [{ code: '000333', name: '美的集团', qty: 1000, value: 93300 }])
  assert.deepEqual(outOfTargetHoldings(null, positions), { items: [], value: 0, legacy: false })
  const none = outOfTargetHoldings({ ...plan, plan: { ...plan.plan, orders: [plan.plan.orders[2]] } }, positions, names)
  assert.equal(none.items.length, 0)
  assert.equal(none.legacy, false)
})

test('untouched holdings and the one-line text', () => {
  const left = untouchedHoldings([{ code: '510300' }], positions, names)
  assert.deepEqual(left.map((h) => h.code), ['000333', '000651'])
  assert.equal(untouchedText(left), '美的集团 000333、格力电器 000651')
  assert.deepEqual(untouchedHoldings([], positions, names, ['000333']).map((h) => h.code), ['510300', '000651'])
  const many = [1, 2, 3, 4].map((i) => ({ code: `00000${i}`, name: '', qty: 1, value: 1 }))
  assert.equal(untouchedText(many), '000001、000002、000003 等 4 只')
  assert.equal(untouchedText([]), '')
})

test('confirm button text says 模拟 and how many outside-target holdings it sells', () => {
  assert.equal(confirmRebalanceText(3, 0), '确认提交 3 笔模拟委托')
  assert.equal(confirmRebalanceText(5, 2), '确认模拟调仓（含卖出 2 只目标之外的持仓）')
})
