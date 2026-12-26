import test from 'node:test'
import assert from 'node:assert/strict'
import { holdingEventsView, holdingRows, holdingsSummary, planRejections, rebalancePlacedMessage, rebalanceProblem } from './simHoldings.ts'
import { quotaBars, quotaTone } from './simRisk.ts'

const positions = [
  { code: '510300', kind: 'fund', qty: 10000, cost: 40000, price: 4.2, priceDate: '2026-12-11', value: 42000, pnl: 2000 },
  { code: '000858', kind: 'stock', qty: 600, cost: 78000, price: 125, priceDate: '2026-12-11', value: 75000, pnl: -3000 },
]

test('holdingRows sorts by value and derives avg cost, pnl% and weight', () => {
  const rows = holdingRows(positions, 200000, { '000858': '五粮液', '510300': '沪深300ETF' })
  assert.deepEqual(rows.map((r) => r.code), ['000858', '510300'])
  assert.equal(rows[0].name, '五粮液')
  assert.equal(rows[0].avgCost, 130)
  assert.ok(Math.abs(rows[0].pnlPct - (-3000 / 78000)) < 1e-12)
  assert.equal(rows[0].weight, 0.375)
  assert.equal(holdingRows(null, 0).length, 0)
  const zero = holdingRows([{ ...positions[0], qty: 0, cost: 0 }], 0)
  assert.equal(zero[0].avgCost, null)
  assert.equal(zero[0].pnlPct, null)
  assert.equal(zero[0].weight, null, 'no equity → no fake 0% weight')
})

test('holdingsSummary totals value, pnl and position vs cash', () => {
  const s = holdingsSummary(holdingRows(positions, 200000), 200000, 83000)
  assert.equal(s.count, 2)
  assert.equal(s.value, 117000)
  assert.equal(s.pnl, -1000)
  assert.ok(Math.abs(s.pnlPct - (-1000 / 118000)) < 1e-12)
  assert.equal(s.positionPct, 0.585)
  assert.equal(s.cashPct, 0.415)
  assert.equal(holdingsSummary([], 0, 0).positionPct, null)
})

test('quotaBars follow the backend usage; limit 0 means unlimited instead of 0/0', () => {
  const bars = quotaBars({ date: '2026-12-11', halted: false, dailyBuy: 240000, maxDailyBuy: 300000, dailyOrders: 5, maxDailyOrders: 5,
    maxPositionPct: 30, equity: 1e6, positions: [{ code: '000858', kind: 'stock', value: 150000, pct: 15 }] }, { '000858': '五粮液' })
  assert.deepEqual(bars.map((b) => b.key), ['dailyBuy', 'position', 'dailyOrders'])
  assert.equal(bars[0].ratio, 0.8)
  assert.equal(bars[0].tone, 'warn')
  assert.equal(bars[0].usedText, '24.00 万元')
  assert.match(bars[0].remainText, /还能买入约 6\.00 万元/)
  assert.equal(bars[1].ratio, 0.5)
  assert.equal(bars[1].tone, 'ok')
  assert.match(bars[1].remainText, /五粮液 000858 还能加到 30%/)
  assert.equal(bars[2].tone, 'bad')
  assert.equal(bars[2].remainText, '今日委托笔数已用完')

  const free = quotaBars({ date: '2026-12-11', halted: false, dailyBuy: 0, maxDailyBuy: 0, dailyOrders: 0, maxDailyOrders: 0, maxPositionPct: 0, equity: 1e6, positions: [] })
  for (const bar of free) {
    assert.equal(bar.ratio, null)
    assert.equal(bar.tone, 'none')
    assert.equal(bar.limitText, '不限')
    assert.ok(!/NaN|undefined/.test(bar.usedText + bar.remainText), bar.key)
  }
  assert.equal(free[1].usedText, '空仓')
  assert.deepEqual(quotaBars(null), [])
  assert.equal(quotaTone(1), 'bad')
  assert.equal(quotaTone(0.79), 'ok')
})

test('planRejections lists only the orders the pre-check rejects', () => {
  assert.deepEqual(planRejections({ checks: ['', '当日累计买入约 0 元，加上本笔 99000 元超过单日上限 5000 元', ''] }), [{ index: 1, reason: '当日累计买入约 0 元，加上本笔 99000 元超过单日上限 5000 元' }])
  assert.deepEqual(planRejections({ checks: [] }), [])
  assert.deepEqual(planRejections(null), [])
})

test('rebalanceProblem turns server reasons into what happened and what to do', () => {
  assert.equal(rebalanceProblem('还有待成交的委托，等它们成交或撤单后再调仓').kind, 'pending')
  assert.equal(rebalanceProblem('估值档未知（缺沪深300 市盈率或国债收益率历史），暂不能给出仓位建议，请先补齐核心指标').kind, 'valuation')
  assert.equal(rebalanceProblem('本地没有 510300 的日线，无法估算调仓数量').kind, 'nodata')
  const risk = rebalanceProblem('模拟委托未通过风控：第 1 笔（买入 510300 1000）：超过单日上限')
  assert.equal(risk.kind, 'risk')
  assert.equal(risk.detail, '第 1 笔（买入 510300 1000）：超过单日上限')
  assert.equal(rebalanceProblem('boom').detail, 'boom')
})

test('rebalancePlacedMessage confirms ids, risk pass and when it fills', () => {
  assert.equal(rebalancePlacedMessage([7, 8], 2), '已提交 2 笔调仓委托（#7、#8），全部通过核心风控 · 状态：待撮合，下一交易日收盘成交')
  assert.equal(rebalancePlacedMessage([9], 1, '2026-12-22'), '已提交 1 笔调仓委托（#9），全部通过核心风控 · 状态：待撮合，12-22（周二）收盘价成交')
  assert.match(rebalancePlacedMessage([], 3), /^已提交 3 笔调仓委托，/)
})

test('holdingEventsView puts upcoming events first and keeps a little recent history', () => {
  const now = new Date('2026-12-11T02:00:00Z') // 北京时间 12-11 10:00
  const items = [
    { id: 1, code: '000858', date: '2026-12-20', title: '解禁', type: 'lockup' },
    { id: 2, code: '510300', date: '2026-12-11', title: '今天', type: 'dividend' },
    { id: 3, code: '000858', date: '2026-12-08', title: '上周', type: 'holder_trade' },
    { id: 4, code: '000858', date: '2026-11-20', title: '太早', type: 'holder_trade' },
    { id: 5, series: 'pm', start: '2026-12-12', title: '预测市场' },
  ]
  const view = holdingEventsView(items, now)
  assert.deepEqual(view.rows.map((r) => r.id), [2, 1, 3])
  assert.deepEqual(view.rows.map((r) => r.past), [false, false, true])
  assert.equal(view.upcoming.length, 2)
  assert.deepEqual(holdingEventsView(null, now).rows, [])
})

test('holdingEventsView falls back to the latest past events when nothing is upcoming', () => {
  const now = new Date('2026-12-11T02:00:00Z')
  const items = [
    { id: 1, code: '000858', date: '2026-11-20', title: 'a', type: 'buyback' },
    { id: 2, code: '000333', date: '2026-11-25', title: 'b', type: 'institution_survey' },
    { id: 3, code: '000651', date: '2026-11-15', title: 'c', type: 'institution_survey' },
    { id: 4, code: '002594', date: '2026-11-12', title: 'd', type: 'institution_survey' },
  ]
  const view = holdingEventsView(items, now)
  assert.deepEqual(view.rows.map((r) => r.id), [2, 1, 3])
  assert.ok(view.rows.every((r) => r.past))
  assert.equal(view.upcoming.length, 0)
})

test('v5 W10: 归因图纵轴写名称 + 代码，没有名称时只写代码', async () => {
  const { attributionAxisLabel } = await import('./simHoldings.ts')
  assert.equal(attributionAxisLabel('000858', '五粮液'), '五粮液\n{code|000858}')
  assert.equal(attributionAxisLabel('000651', ''), '000651')
  assert.equal(attributionAxisLabel('000651', undefined), '000651')
  assert.equal(attributionAxisLabel('600519', 'X{D}|贵州茅台'), 'XD贵州茅台\n{code|600519}', 'rich-text syntax characters are stripped')
})

test('v6 W5: 持仓页按钮文字带“模拟”；“持仓”分段是资产条 → 风控一行 → 持仓表 + 今日待办 + 快捷下单，“复盘”分段是净值 → 复盘医生 → 归因 → 交易记录 → 行为统计', async () => {
  const { readFileSync } = await import('node:fs')
  const read = (f) => readFileSync(new URL(f, import.meta.url), 'utf8')
  const src = read('./Sim.tsx')
  const drawer = read('./RebalanceDrawer.tsx')
  const quick = read('./SimQuickOrder.tsx')
  const review = read('./ReviewTab.tsx')
  assert.match(drawer, /data-ux-block="rebalance"[\s\S]{0,200}模拟调仓/, '页头菜单写“模拟调仓”')
  assert.match(read('../../ProposalPreview.tsx'), /批准并提交模拟委托/)
  assert.match(drawer, /rebalanceConfirmText\(sellOthers, outsideSells\.length\)/, '确认按钮用 RebalancePreview 的文字，N 按清单里实际的目标之外卖单只数（v6-W7）')
  assert.match(drawer, /unconfirmedOutsideSells\(/, '提交前的前端防线：没勾选却有目标之外的卖单时不提交')
  assert.match(drawer, /if \(withOthers\) setSellOthers\(false\)/, '勾选后重新测算失败时复位勾选')
  assert.match(quick, />模拟买入</)
  assert.match(quick, />模拟卖出</)
  const at = (text, needle, from = 0) => { const i = text.indexOf(needle, from); assert.ok(i >= 0, needle); return i }
  const holdingsTab = src.slice(at(src, '<AssetStrip'), at(src, '{drawer && view'))
  const order = ['<AssetStrip ', '<SimRiskPanel', '<HoldingsTable', '<TodayTodo', '<SimQuickOrder'].map((n) => at(holdingsTab, n))
  assert.deepEqual([...order].sort((x, y) => x - y), order, '资产条 → 风控 → 持仓 → 今日待办 → 快捷下单')
  const followTab = src.slice(at(src, "tab === 'follow' ?"), at(src, "tab === 'review' ?"))
  assert.match(followTab, /<SimFollowPanel/)
  assert.doesNotMatch(src, /SimMultiFactorPanel/, 'v6-W7：独立的多因子调仓面板删掉，多因子方案在策略跟踪的绑定列表里')
  assert.doesNotMatch(holdingsTab, /<SimFollowPanel|<SimMultiFactorPanel|<ReviewTab|<HoldingsNews|<SimHoldingEvents/, '持仓分段里没有策略跟随、多因子、净值、归因面板')
  const body = review.slice(at(review, 'export default function ReviewTab'))
  const steps = ['<NavPanel', '<AIInsightCard kind="portfolio_doctor"', '<AttributionChart', '<Orders', '<SimJournalPanel'].map((n) => at(body, n))
  assert.deepEqual([...steps].sort((x, y) => x - y), steps, '净值 → 复盘医生 → 归因 → 交易记录 → 行为统计')
  assert.equal((src + review).match(/<AIDiagnosePortfolioButton/g)?.length, 1, '“AI 复盘医生”按钮只在复盘分段留一处')
  assert.doesNotMatch(src, /<p className="sub/, '页面标题下不再有介绍句')
})

test('v6 W5: 持仓页的评审标记与 W0 的 README 第 6 节一致', async () => {
  const { readFileSync } = await import('node:fs')
  const read = (f) => readFileSync(new URL(f, import.meta.url), 'utf8')
  const all = ['./PortfolioSegment.tsx', './Sim.tsx', './SimJournal.tsx', './HoldingsTab.tsx', './TodayTodo.tsx',
    './SimQuickOrder.tsx', './ReviewTab.tsx', './RebalanceDrawer.tsx'].map(read).join('\n')
  for (const key of ['portfolio-tabs', 'asset-bar', 'holdings', 'today-todo', 'quick-order', 'rebalance', 'review-curve', 'review-doctor', 'review-attribution', 'review-orders', 'review-journal']) {
    assert.match(all, new RegExp(`data-ux-block="${key}"`), key)
  }
  const drawer = read('./RebalanceDrawer.tsx')
  // v6 W5b：抽屉和提案预览的内容都是 W1a 的 ui/RebalancePreview（自带 data-rebalance-preview 与“不会动 / 目标之外”两块），测算走 planSimRebalanceScoped。
  for (const file of [drawer, read('../../ProposalPreview.tsx')]) assert.equal(file.match(/<RebalancePreview\b/g)?.length, 1)
  assert.match(drawer, /api\.planSimRebalanceScoped\(/)
  assert.doesNotMatch(drawer, /api\.planSimRebalance\(/)
})

test('v5 W10: a funds shortage that mentions pending buys is a risk rejection, not “orders queued”', async () => {
  const { rebalanceProblem } = await import('./simHoldings.ts')
  const p = rebalanceProblem('模拟委托未通过风控：第 1 笔（买入 600519 1000000）：可用资金不足：约需 1400000000.00 元，可用 656223.33 元（已扣除待成交买单）')
  assert.equal(p.kind, 'risk')
  assert.match(p.detail, /可用资金不足/)
  assert.equal(rebalanceProblem('还有待成交的委托，等它们成交或撤单后再调仓').kind, 'pending')
})

test('收盘和实时持仓都固定同一证券列，买卖仍按该行代码预填', async () => {
  const { readFileSync } = await import('node:fs')
  const source = readFileSync(new URL('./HoldingsTab.tsx', import.meta.url), 'utf8')
  assert.equal(source.match(/<td className="pinned-security"><SecName layout=\{narrow \? 'stack' : 'inline'\} code=\{p.code\}/g)?.length, 2)
  assert.equal(source.match(/onTrade\(\{ code: p.code, name: p.name, kind: p.kind, side: '(buy|sell)'/g)?.length, 2)
})

test('模拟持仓和复盘的超额标签在悬浮提示中说明价格指数口径', async () => {
  const { readFileSync } = await import('node:fs')
  for (const [file, label] of [['HoldingsTab', '总收益 · 超额'], ['ReviewTab', '净值与超额']]) {
    const source = readFileSync(new URL(`./${file}.tsx`, import.meta.url), 'utf8')
    assert.match(source, new RegExp(`<HoverTip tip=[^>]*沪深300 价格指数[^>]*>${label}</HoverTip>`))
  }
})

test('实披记录不再列入持仓待办，即使报告落款是次日', () => {
  const row = { type: 'report_published', code: '600519', date: '2026-10-31' }
  const view = holdingEventsView([row], new Date('2026-10-30T19:30:00+08:00'))
  assert.equal(view.upcoming.length, 0)
  assert.equal(view.rows[0].past, true)
})
