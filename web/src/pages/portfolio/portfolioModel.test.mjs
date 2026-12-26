import test from 'node:test'
import assert from 'node:assert/strict'
import {
  NOTHING_TODO, groupHoldingsBySource, recentTradingStart, holdingFeed, newsMentionsFund, holdingSources, orderSourceLabel, parsePortfolioTab,
  planScopeInfo, portfolioSegments, portfolioTabQuery, proposalTitle, sourceText, todayTodo, outsideSellCodes, rebalanceRequest, unconfirmedOutsideSells,
  ESTIMATED_PHASES, basisBadge, basisTip, livePollMs, estimatedBadge, feedNote, matchDateText, matchSentence, priceHeader, shownChange, shownPrice, atCloseNote, atCloseTip, atCloseWhy } from './portfolioModel.ts'
import { sellFraction } from '../../sellFraction.ts'
import { holdingRows } from './simHoldings.ts'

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

test('holding sources: positions with no owned entry are all 手工', () => {
  for (const owned of [undefined, null, {}]) {
    const src = holdingSources(positions, owned)
    for (const p of positions) {
      assert.deepEqual(src.get(p.code).map((s) => [s.label, s.qty]), [['手工', p.qty]])
    }
  }
  assert.equal(sourceText(holdingSources(positions, {}).get('510300')), '手工')
  assert.equal(sourceText(undefined), '手工')
})

test('holding sources read the backend owned qty: position minus the strategies is 手工; capped at the position', () => {
  const owned = {
    '510300': [{ strategyKey: 'cs:1', strategyName: '均线择时', qty: 20000 }],
    '000333': [{ strategyKey: 'mf:2', strategyName: '多因子', qty: 800 }, { strategyKey: 'cs:3', strategyName: '', qty: 600 }], // 合计超过持仓 1000：截到持仓
    '000651': [{ strategyKey: 'cs:1', strategyName: '均线择时', qty: 0 }],
  }
  const src = holdingSources(positions, owned)
  const etf = src.get('510300')
  assert.deepEqual(etf.map((p) => [p.label, p.qty]), [['均线择时', 20000], ['手工', 10000]])
  assert.ok(Math.abs(etf[0].value - 122340 * 2 / 3) < 1e-6)
  assert.ok(Math.abs(etf[0].value + etf[1].value - 122340) < 1e-6)
  assert.equal(sourceText(etf), '均线择时 + 手工')
  assert.deepEqual(src.get('000333').map((p) => [p.label, p.qty]), [['多因子', 800], ['cs:3', 200]], '没有名字时写 key；合计截到持仓，没有手工部分')
  assert.deepEqual(src.get('000651').map((p) => p.label), ['手工'])
})

test('group by source: strategies first by value, 手工 last; split rows keep totals', () => {
  const equity = 1000000
  const rows = holdingRows(positions, equity, names)
  const src = holdingSources(positions, { '510300': [{ strategyKey: 'cs:1', strategyName: '均线择时', qty: 20000 }] })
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
  assert.deepEqual(todayTodo(null, undefined), { proposals: [], pendingOrders: [], empty: true })
  assert.equal(todo.empty, false)
  assert.equal(proposalTitle(proposals[0], { 3: '均线择时' }), '策略「均线择时」')
  assert.equal(proposalTitle({ ...proposals[0], strategyName: '轮动' }), '策略「轮动」')
  assert.equal(proposalTitle(proposals[0]), '策略「策略 #3」')
})

// 2026-12-19 是周六（北京时间上午）。
const NOW = new Date('2026-12-19T02:00:00Z')
const ts = (d) => Date.parse(`${d}T10:00:00+08:00`)

test('recent 3 trading days skip weekends; a weekday today counts as one', () => {
  assert.equal(recentTradingStart(NOW, 3), '2026-12-16', '周六：周三、周四、周五')
  assert.equal(recentTradingStart(new Date('2026-12-21T02:00:00Z'), 3), '2026-12-17', '周一：周四、周五、周一')
  assert.equal(recentTradingStart(new Date('2026-12-17T02:00:00Z'), 1), '2026-12-17')
})

test('feed: today-and-later events first (nearest first), then held-code news from the last 3 trading days, max 5, no duplicate titles', () => {
  const events = [
    { id: 1, date: '2026-12-29', code: '000651', tag: '解禁', title: '格力解禁', past: false },
    { id: 2, date: '2026-12-22', code: '000333', tag: '分红', title: '美的集团 10 派 30', past: false },
    { id: 3, date: '2026-12-19', code: '000333', tag: '财报', title: '今天的事件', past: false },
  ]
  const news = [
    { id: 'a', ts: ts('2026-12-17'), title: '周四新闻', codes: ['sz000333'], importance: 1 },
    { id: 'b', ts: ts('2026-12-18'), title: '格力公告回购', codes: ['sz000651'], importance: 2, url: 'https://example.com/b' },
    { id: 'c', ts: ts('2026-12-18'), title: '与持仓无关', codes: ['600000'], importance: 3 },
    { id: 'd', ts: ts('2026-12-16'), title: '美的集团 10 派 30', codes: ['000333'], importance: 1 },
    { id: 'e', ts: ts('2026-12-16'), title: '周三新闻', codes: ['000333'], importance: 1 },
  ]
  const feed = holdingFeed(events, news, ['000333', '000651'], names, 5, NOW)
  assert.deepEqual(feed.map((f) => f.title), ['今天的事件', '美的集团 10 派 30', '格力解禁', '格力公告回购', '周四新闻'])
  assert.deepEqual(feed.map((f) => f.type), ['event', 'event', 'event', 'news', 'news'])
  assert.equal(feed[1].name, '美的集团')
  assert.equal(feed[1].date, '12-22')
  assert.equal(feed[3].date, '12-18')
  assert.equal(feed[3].code, '000651')
  assert.equal(feed[3].tag, '重要')
  assert.deepEqual(holdingFeed(events, news, ['000333', '000651'], names, 10, NOW).map((f) => f.title).slice(-1), ['周三新闻'], '3 个交易日的第一天（周三）还在')
  assert.equal(holdingFeed([], [], []).length, 0)
})

test('v6.1 P2-4 feed: an ETF only gets its own events and news naming it; market news tagged on the ETF stays out', () => {
  const events = [{ id: 7, date: '2026-12-22', code: '510300', tag: '分红', title: '沪深300ETF 收益分配', past: false }]
  const news = [
    { id: 'm1', ts: ts('2026-12-18'), title: 'A 股收盘：沪深300 收跌 0.8%，两市成交额 1.2 万亿', codes: ['510300'], importance: 2 },
    { id: 'm2', ts: ts('2026-12-18'), title: '两市成交额连续 3 日破万亿', codes: ['sh510300'], importance: 1 },
    { id: 'f1', ts: ts('2026-12-17'), title: '沪深300ETF 今日净流入 12 亿元', codes: ['510300'], importance: 1 },
    { id: 'f2', ts: ts('2026-12-17'), title: '510300 份额创新高', codes: ['510300'], importance: 1 },
    { id: 's1', ts: ts('2026-12-17'), title: '美的集团与沪深300ETF 双双走强', codes: ['510300', '000333'], importance: 1 },
  ]
  const feed = holdingFeed(events, news, ['510300', '000333'], names, 10, NOW, 3, ['510300'])
  assert.deepEqual(feed.map((f) => f.title), ['沪深300ETF 收益分配', '沪深300ETF 今日净流入 12 亿元', '510300 份额创新高', '美的集团与沪深300ETF 双双走强'])
  assert.equal(feed[3].code, '000333', '同时关联股票和 ETF 的资讯记在股票上')
  // 不传 funds 时行为不变（旧调用照旧收全部关联资讯）。
  assert.equal(holdingFeed(events, news, ['510300'], names, 10, NOW).filter((f) => f.type === 'news').length, 5)
  assert.equal(newsMentionsFund('华泰柏瑞沪深300ETF分红', '510300', '沪深300ETF华泰柏瑞'), true)
  assert.equal(newsMentionsFund('沪深300 收跌', '510300', '沪深300ETF华泰柏瑞'), false)
  assert.equal(newsMentionsFund('今天 ETF 普涨', '518880', 'ETF'), false, '名称太短不按名称认')
})

test('feed: past events and news older than 3 trading days are left out; an all-old feed is empty', () => {
  const events = [
    { id: 1, date: '2026-12-15', code: '002594', tag: '机构调研', title: '比亚迪 机构调研', past: true },
    { id: 2, date: '2026-12-18', code: '000333', tag: '分红', title: '昨天除息', past: false }, // 早于今天，即使没标 past 也不放
  ]
  const news = [{ id: 'x', ts: ts('2026-12-15'), title: '周二旧闻', codes: ['000333'], importance: 2 }]
  assert.deepEqual(holdingFeed(events, news, ['000333', '002594'], names, 5, NOW), [])
})

test('todo counts only pending proposals and pending orders: a feed alone still says “nothing to do”', () => {
  const todo = todayTodo([{ id: 1, strategyId: 3, signalDate: '2026-12-18', mode: 'proposal', status: 'dismissed', plan: { targets: [], orders: [], note: '' } }], [order({ code: '510300' })])
  const feed = holdingFeed([{ id: 9, date: '2026-12-22', code: '000333', tag: '分红', title: '美的分红', past: false }], [], ['000333'], names, 5, NOW)
  assert.equal(feed.length, 1, '有持仓动态')
  assert.equal(todo.empty, true, '但没有待办')
  assert.equal(NOTHING_TODO, '今天没有要处理的事')
})

test('preview scope info: top-level fields first, then the ones inside plan (proposal plan_json); nothing invented', () => {
  const plan = { targets: [], orders: [], note: '按组合调仓', protected: [{ code: '000333', name: '美的集团', qty: 1000, value: 93300 }], outOfTarget: [{ code: '000651', name: '格力电器', qty: 1500, value: 59355 }] }
  const fromPlan = planScopeInfo({ plan })
  assert.deepEqual(fromPlan.protected.map((h) => h.code), ['000333'])
  assert.deepEqual(fromPlan.outOfTarget.map((h) => h.code), ['000651'])
  assert.equal(fromPlan.strategyName, undefined)
  const top = planScopeInfo({ plan: { ...plan, strategyName: '旧名' }, strategyName: '均线择时', allocPct: 0.3, protected: [] })
  assert.equal(top.strategyName, '均线择时')
  assert.equal(top.allocPct, 0.3)
  assert.deepEqual(top.protected, [], '顶层给了空数组就用空数组')
  assert.deepEqual(planScopeInfo({ plan: { targets: [], orders: [], note: '' } }), {}, '后端没给就不推算')
})

test('v6-W7（W5b 评审）：调仓抽屉的请求体只在勾选“同时卖出”时带 confirmSellOthers', () => {
  assert.deepEqual(rebalanceRequest('advice', { proxy: '510300', portfolioId: 3, sellOthers: true }), { followAdvice: true, strategyCode: '510300' })
  assert.deepEqual(rebalanceRequest('portfolio', { proxy: '510300', portfolioId: 3, sellOthers: false }), { portfolioId: 3, useThermometer: false })
  assert.deepEqual(rebalanceRequest('thermo_pf', { proxy: '510300', portfolioId: 3, sellOthers: false }), { portfolioId: 3, useThermometer: true })
  assert.deepEqual(rebalanceRequest('portfolio', { proxy: '510300', portfolioId: 3, sellOthers: true }), { portfolioId: 3, useThermometer: false, confirmSellOthers: true })
})

test('v6-W7（W5b 评审）：确认按钮按实际的目标之外卖单数；没勾选却有这类卖单时前端拦下', () => {
  const outside = [{ code: '000333' }, { code: '600519' }, { code: '601318' }]
  const orders = [{ code: '510300', side: 'buy' }, { code: '000333', side: 'sell' }, { code: '000333', side: 'sell' }, { code: '600519', side: 'sell' }]
  assert.deepEqual(outsideSellCodes(orders, outside), ['000333', '600519'], '3 只目标之外，清单里只卖了 2 只')
  assert.deepEqual(outsideSellCodes([{ code: '510300', side: 'sell' }], outside), [], '目标之内的卖单不算')
  assert.deepEqual(unconfirmedOutsideSells(orders, outside, true), [], '勾选了：放行')
  assert.deepEqual(unconfirmedOutsideSells(orders, outside, false), ['000333', '600519'], '没勾选却有：拦下')
  assert.deepEqual(unconfirmedOutsideSells([{ code: '510300', side: 'buy' }], outside, false), [])
})

// ---------- v7 W6：持仓页盘中 ----------

test('match date reads as month-day with the weekday, in Beijing calendar terms', () => {
  assert.equal(matchDateText('2026-12-22'), '12-22（周二）')
  assert.equal(matchDateText('2026-12-21'), '12-21（周一）')
  assert.equal(matchDateText('2026-10-08'), '10-08（周四）')
  assert.equal(matchDateText(''), '')
  assert.equal(matchDateText('12-22'), '')
  assert.equal(matchSentence('2026-12-22'), '12-22（周二）收盘价成交')
  assert.equal(matchSentence(undefined), '下一交易日收盘成交', 'same meaning while the date is loading')
})

test('sell fractions round down to whole lots, “全部” keeps odd lots', () => {
  assert.equal(sellFraction(1500, 0.5), 700)
  assert.equal(sellFraction(1500, 0.25), 300)
  assert.equal(sellFraction(1550, 1), 1550, 'all = every sellable share, odd lot included')
  assert.equal(sellFraction(30000, 0.5), 15000)
  assert.equal(sellFraction(150, 0.5), 0, 'half of 150 is under one lot')
  assert.equal(sellFraction(0, 0.5), 0)
  assert.equal(sellFraction(1000, 0.5, 200), 400)
})

test('estimated badge, price header and the unpriced note', () => {
  assert.equal(estimatedBadge('2026-12-21T09:31:05+08:00'), '盘中估算 09:31')
  assert.equal(estimatedBadge(''), '盘中估算')
  assert.equal(priceHeader(true, '2026-12-18'), '成本 / 现价')
  assert.equal(priceHeader(false, '2026-12-18'), '成本 / 收盘价（12-18）')
  assert.equal(priceHeader(false, ''), '成本 / 收盘价')
  assert.equal(atCloseNote(0), '')
  assert.equal(atCloseNote(2), '2 只按收盘价计')
  assert.equal(atCloseTip([{ code: '510300', name: '沪深300ETF', reason: 'suspect' }, { code: '000651', name: '格力电器', reason: 'halted' }, { code: '000333', name: '美的集团' }], '2026-12-18'),
    '沪深300ETF 报价待核、格力电器 停牌：按上一个收盘价（12-18）计入市值和总资产，今日盈亏不计')
  assert.equal(atCloseTip([{ code: '000333', name: '美的集团' }], '2026-12-18'), '')
  assert.match(atCloseWhy('exrights'), /除权/)
  assert.equal(atCloseWhy(undefined), '')
  assert.ok(ESTIMATED_PHASES.has('open') && ESTIMATED_PHASES.has('lunch') && !ESTIMATED_PHASES.has('auction') && !ESTIMATED_PHASES.has('closed'))
})

// v9 L13-A（v7 终审 P2-19）
test('basis badge and polling through the day', () => {
  const live = (time, basis) => ({ asOf: `2026-12-22T${time}+08:00`, basis, day: basis ? '2026-12-22' : undefined })
  assert.equal(basisBadge(live('10:31:05', 'live')), '盘中估算 10:31')
  assert.equal(basisBadge(live('16:00:00', 'close')), '收盘 15:00')
  assert.equal(basisBadge(live('19:00:00', 'daily')), '收盘 12-22')
  assert.match(basisTip('close'), /15:00 的收盘报价/)
  assert.match(basisTip('daily'), /已入库/)
  assert.equal(livePollMs('pre', live('09:00:00')), null)
  assert.equal(livePollMs('open', null), 5000)
  assert.equal(livePollMs('lunch', live('12:00:00', 'live')), 5000)
  assert.equal(livePollMs('closed', live('15:00:01', 'live')), 5000, '收盘价可能晚几秒出来')
  assert.equal(livePollMs('closed', live('15:05:59', 'close')), 5000)
  assert.equal(livePollMs('closed', live('15:06:00', 'close')), 60_000, '等日线入库')
  assert.equal(livePollMs('closed', live('16:00:00')), 60_000, '收盘报价暂时取不到也继续试')
  assert.equal(livePollMs('closed', live('19:00:00', 'daily')), null)
  assert.equal(livePollMs('holiday', live('10:00:00')), null)
})

test('收盘后甲已有日线、乙缺报时继续轮询，乙也补齐日线后停止', () => {
  const partial = { asOf: '2026-12-22T16:00:00+08:00', basis: 'daily', waiting: 1 }
  assert.equal(livePollMs('closed', partial), 60_000)
  assert.equal(livePollMs('closed', { ...partial, basis: 'close', waiting: 0 }), 60_000, '乙只恢复了收盘报价')
  assert.equal(livePollMs('closed', { ...partial, waiting: 0 }), null)
})

test('shown price: push first, the 5-second poll when the stream is down, nothing when suspect', () => {
  const push = { price: 93.88, preClose: 93.3, time: '2026-12-21 10:00:03' }
  const row = { price: 93.86, preClose: 93.3, quoted: true, quoteTime: '2026-12-21 10:00:00' }
  assert.deepEqual(shownPrice(push, false, row), { price: 93.88, preClose: 93.3, time: '2026-12-21 10:00:03', from: 'push', suspect: false })
  assert.equal(shownPrice(push, true, row).from, 'poll', 'stream down → server price, which keeps updating')
  assert.equal(shownPrice(null, false, row).price, 93.86, 'not subscribed (over the cap) → server price')
  assert.equal(shownPrice(push, false, { ...row, quoted: false, suspect: true }).suspect, true)
  assert.equal(shownPrice({ ...push, suspect: true, price: 0 }, false, row).price, null)
  assert.equal(shownPrice(null, false, { price: null, preClose: null, quoted: false }).from, 'none')
  assert.equal(shownPrice(push, false, { price: null, preClose: null, quoted: false, reason: 'halted' }).price, null, 'valued at close → no live price next to a close-based value')
})

test('today change says 无成交 instead of 0.00% when nothing has traded today', () => {
  const still = { price: 93.3, preClose: 93.3, time: '2026-12-21 10:00:03', open: 0, volume: 0 }
  const row = { price: 93.3, preClose: 93.3, quoted: true, quoteTime: '2026-12-21 10:00:00' }
  const change = (push, stalled, r) => shownChange('stock', shownPrice(push, stalled, r), push, r)
  assert.deepEqual(change(still, false, row), { state: 'noTrade', text: '无成交' }, 'pushed snapshot')
  assert.deepEqual(change(null, false, { ...row, noTrade: true }), { state: 'noTrade', text: '无成交' }, 'price from /live')
  assert.deepEqual(change(still, true, { ...row, noTrade: true }), { state: 'noTrade', text: '无成交' }, 'push down → /live')
  assert.deepEqual(change({ ...still, open: 93.1, volume: 500 }, false, row), { state: 'value', pct: 0 }, 'traded and flat is a real 0.00%')
  assert.deepEqual(change(null, false, row), { state: 'value', pct: 0 })
  assert.deepEqual(change({ ...still, halted: true }, false, row), { state: 'none' }, 'halted is written in the price cell')
  assert.deepEqual(change(null, false, { price: null, preClose: null, quoted: false }), { state: 'none' })
})

test('feed note says the push is down and whether prices still move', () => {
  assert.equal(feedNote(false, false, ['2026-12-21 10:00:00']), '')
  assert.equal(feedNote(true, false, ['2026-12-21 10:00:00']), '推送中断，改为每 5 秒刷新')
  assert.equal(feedNote(true, true, ['2026-12-21 10:41:07', '2026-12-21 10:40:59', undefined]), '推送中断，价格停在 10:41:07')
  assert.equal(feedNote(true, true, []), '推送中断，正在重连')
  assert.equal(feedNote(false, true, ['2026-12-21 10:41:07']), '刷新失败，价格停在 10:41:07')
})

test('source valuation splits money, preserves rates and never offers an account-wide sell', async () => {
  const { sourceValuation } = await import('./portfolioModel.ts')
  const row = { qty: 1000, value: 10000, pnl: 1000, dayPnL: 500, pnlPct: 0.1, sellable: 600 }
  const parts = [300, 700].map(q => sourceValuation(row, q))
  assert.deepEqual(parts.map(r => [r.qty, r.value, r.pnl, r.dayPnL, r.pnlPct, r.sellable]),
    [[300, 3000, 300, 150, 0.1, 0], [700, 7000, 700, 350, 0.1, 0]])
  assert.equal(sourceValuation({ ...row, dayPnL: null }, 300).dayPnL, null)
  assert.equal(sourceValuation(row, 1100), undefined)
})

test('manual order requires a confirmed symbol and a positive quantity', async () => {
  const { orderReady } = await import('./portfolioModel.ts')
  assert.equal(orderReady('000333', '新', 100), false)
  assert.equal(orderReady('', '', 100), false)
  assert.equal(orderReady('600000', '', 0), false)
  assert.equal(orderReady('600000', '', 100), true)
})

test('持仓动态的文章链接带原始资讯 id 和实际命中的持仓，标题不直跳站外', () => {
  const [item] = holdingFeed([], [{ id: 'cls:1/2', ts: NOW.getTime(), title: '两只股票', codes: ['300695', 'sz002594'], importance: 1, url: 'https://example.com/' }], ['002594'], {}, 5, NOW)
  assert.equal(item.newsHref, '#/news/cls%3A1%2F2?fromCode=002594')
})

test('周末预约保留原日排序，同时显示前一可交易日', () => {
  const e = { id: 1, date: '2026-10-31', dateLabel: '2026-10-31 · 前一交易日 10-30', code: '600519', tag: '财报预约', title: '贵州茅台 三季报', past: false }
  const feed = holdingFeed([e], [], ['600519'], {}, 5, new Date('2026-10-30T10:00:00+08:00'))
  assert.equal(feed[0].date, '10-31 · 前一交易日 10-30')
})
