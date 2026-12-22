import assert from 'node:assert/strict'
import test from 'node:test'
import {
  bjShortDate, bjShortTime, currencyUnit, epsHiddenNote, estimateLine, estimateStatusLine, estimateTitle, finCaption, finCell, finColumns, finStaleLine, fmtBigMoney, fmtPctPoint, fmtPerShare,
  fmtYi, newsFootnote, stickyTab, withUSResearchTabs,
} from './usResearchModel.ts'

const q = (over = {}) => ({ periodEnd: '2026-09-26', revenue: null, revenueYoY: null, netIncome: null, netIncomeYoY: null, eps: null, roe: null, grossMargin: null, currency: 'USD', ...over })

test('v8-G3b: money follows the returned currency (never defaults to USD) and percentages are not multiplied again', () => {
  assert.equal(fmtBigMoney(114477000000, 'USD'), '1,144.77 亿美元', 'Y6: AAPL 2026-09-26 single quarter')
  assert.equal(fmtBigMoney(271519000000, 'CNY'), '2,715.19 亿元人民币', 'BABA reports in CNY: say RMB in full next to USD prices')
  assert.equal(fmtBigMoney(48000000, 'USD'), '4,800 万美元')
  assert.equal(fmtBigMoney(1e9, 'XYZ'), '10.00 亿 XYZ', 'unknown currency is written as its code')
  assert.equal(fmtBigMoney(null, 'USD'), '')
  assert.equal(fmtBigMoney(Number.NaN, 'USD'), '')
  assert.equal(fmtYi(114477000000), '1,144.77')
  assert.equal(fmtPerShare(2.35, 'USD'), '$2.35')
  assert.equal(fmtPerShare(-0.4, 'USD'), '-$0.40')
  assert.equal(fmtPerShare(15.01, 'CNY'), '15.01 元人民币')
  assert.equal(fmtPerShare(3.1, ''), '3.10', 'no currency → bare number, not $')
  assert.equal(fmtPctPoint(7.9, true), '+7.9%', '7.9 means 7.9% (server already sends percentages)')
  assert.equal(fmtPctPoint(-3.25, true), '-3.3%')
  assert.equal(fmtPctPoint(46.2), '46.2%')
  assert.equal(fmtPctPoint(null), '')
  assert.equal(currencyUnit('HKD'), '港元')
  assert.equal(currencyUnit(undefined), '')
})

test('v8-G3b: dates are Beijing dates', () => {
  assert.equal(bjShortDate('2026-12-21T13:00:00Z'), '12-21')
  assert.equal(bjShortDate('2026-12-21T17:00:00Z'), '12-22', '17:00 UTC is next day in Beijing')
  assert.equal(bjShortDate(''), '')
  assert.equal(bjShortDate('nope'), '')
  assert.equal(bjShortTime(Date.parse('2026-12-21T20:58:15+08:00')), '12-21 20:58')
  assert.equal(bjShortTime(0), '')
})

test('v8-G3b: consensus line writes only the parts it has; nothing → no line', () => {
  const full = {
    period: '2026-12-31', epsEstimate: 2.35, revenueEstimate: 138000000000, currency: 'USD',
    ratings: { strongBuy: 6, buy: 20, hold: 12, sell: 3, strongSell: 3 }, targetMean: 310, targetHigh: 360, targetLow: 200, targetCurrency: 'USD',
    asOf: '2026-12-20T02:00:00Z', source: 'yahoo',
  }
  assert.equal(estimateLine(full), '一致预期（Yahoo，12-20）：本季 EPS 预期（经调整）$2.35 · 营收 1,380.00 亿美元 · 评级 买入 26 / 持有 12 / 卖出 6 · 目标均价 $310.00')
  // BABA（adr）：预期按每份 ADS、是 CNY，目标价是 USD
  assert.equal(
    estimateLine({ ...full, epsEstimate: 15.01, revenueEstimate: 280000000000, currency: 'CNY', targetMean: 190, targetCurrency: 'USD', ratings: null }, true),
    '一致预期（Yahoo，12-20）：本季 EPS 预期（每份 ADS，经调整）15.01 元人民币 · 营收 2,800.00 亿元人民币 · 目标均价 $190.00',
  )
  // 口径的长说明只在悬停里
  assert.match(estimateTitle(full), /经调整口径.*GAAP EPS 不同；对应财季结束于 2026-12-31$/)
  assert.doesNotMatch(estimateTitle(full), /ADS/)
  assert.match(estimateTitle(full, true), /按每份 ADS 计/)
  assert.equal(estimateTitle(null), '')
  assert.equal(estimateLine({ ...full, epsEstimate: null, revenueEstimate: null, ratings: { strongBuy: 0, buy: 0, hold: 1, sell: 0, strongSell: 0 }, targetMean: null }),
    '一致预期（Yahoo，12-20）：评级 买入 0 / 持有 1 / 卖出 0')
  assert.equal(estimateLine({ epsEstimate: null, revenueEstimate: null, targetMean: null, targetHigh: null, targetLow: null, ratings: null }), '')
  assert.equal(estimateLine(null), '')
})

test('v8-G3b: a column that is empty in every quarter is not shown; cells never show 0 for missing values', () => {
  const rows = [q({ revenue: 114477000000, revenueYoY: 7.9, eps: 1.85 }), q({ periodEnd: '2026-06-27', revenue: 94036000000, eps: null })]
  assert.deepEqual(finColumns(rows).map((c) => c.label), ['营收', '营收同比', 'EPS（GAAP）'])
  const [rev, yoy, eps] = finColumns(rows)
  assert.equal(finCell(rows[0], rev, true), '1,144.77')
  assert.equal(finCell(rows[0], rev, false), '1,144.77 亿美元', 'mixed currencies → unit in every cell')
  assert.equal(finCell(rows[0], yoy, true), '+7.9%')
  assert.equal(finCell(rows[1], yoy, true), '', 'missing → blank, not 0 or —')
  assert.equal(finCell(rows[1], eps, true), '')
  assert.deepEqual(finColumns([q()]), [])
  assert.equal(finCell(rows[0], eps, true), '$1.85', 'EPS is only listed for USD reporters: $ in the cell')
  assert.match(eps.title, /GAAP/)
})

test('v8-G3b: caption names unit, source and fetch date; a failed refresh keeps the old table and says why', () => {
  const r = { code: 'AAPL', available: true, quarters: [q({ revenue: 1 })], currency: 'USD', source: 'eastmoney', fetchedAt: '2026-12-21T13:00:00Z' }
  assert.equal(finCaption(r), '金额单位：亿美元 · 东财 · 12-21 取')
  assert.equal(finCaption({ ...r, currency: '' }), '东财 · 12-21 取', 'mixed currencies → unit is in the cells')
  assert.equal(finCaption({ ...r, currency: 'CNY' }), '金额单位：亿元人民币 · 东财 · 12-21 取', 'BABA: say RMB explicitly next to a USD price column')
  assert.equal(finStaleLine(r), '')
  assert.equal(finStaleLine({ ...r, state: { status: 'failed', reason: '东财 F10 暂时不可用', failedSince: '2026-12-28T01:00:00Z' } }),
    '最近一次没取到（12-28 起）：东财 F10 暂时不可用；下面是 12-21 取到的数据')
})

test('v8-G3b: news footnote always says it is name-matched and may include passing mentions', () => {
  assert.equal(newsFootnote({ code: 'AAPL', available: true, items: [], name: '苹果', dropped: 6 }), '按名称“苹果”匹配，可能含顺带提及 · 来源腾讯 · 已滤掉 6 条')
  assert.equal(newsFootnote({ code: 'AAPL', available: true, items: [], name: '苹果' }), '按名称“苹果”匹配，可能含顺带提及 · 来源腾讯')
  assert.equal(newsFootnote({ code: 'ACU', available: false, items: [] }), '')
  assert.equal(newsFootnote(null), '')
})

test('v8-G3b: research tabs go between readbar and notes (概况、K 线读盘、财务、资讯、笔记)', () => {
  const base = [{ key: 'overview', label: '概况' }, { key: 'readbar', label: 'K 线读盘' }, { key: 'notes', label: '笔记' }]
  assert.deepEqual(withUSResearchTabs(base, { financials: true, news: true }).map((t) => t.label), ['概况', 'K 线读盘', '财务', '资讯', '笔记'])
  assert.deepEqual(withUSResearchTabs(base, { financials: false, news: true }).map((t) => t.label), ['概况', 'K 线读盘', '资讯', '笔记'])
  assert.deepEqual(withUSResearchTabs(base, { financials: false, news: false }).map((t) => t.label), ['概况', 'K 线读盘', '笔记'])
  assert.deepEqual(withUSResearchTabs([{ key: 'readbar', label: 'K 线读盘' }], { financials: true, news: false }).map((t) => t.key), ['readbar', 'financials'])
  assert.equal(base.length, 3, 'input is not mutated')
})

test('v8-G3b: a tab that arrives late (news after 800 ms) never steals the selection', () => {
  const t0 = [{ key: 'overview' }, { key: 'readbar' }, { key: 'notes' }]
  const t1 = [{ key: 'overview' }, { key: 'readbar' }, { key: 'news' }, { key: 'notes' }]
  // 用户上次停在“资讯”：这只的资讯还没到 → 退到第一个并落定；资讯到了也不跳
  let r = stickyTab(null, 'AAPL', 'news', t0)
  assert.deepEqual(r, { tab: 'overview', settle: true })
  const settled = { code: 'AAPL', tab: r.tab }
  assert.deepEqual(stickyTab(settled, 'AAPL', 'news', t1), { tab: 'overview', settle: false })
  // 用户停在“K 线读盘”：资讯到了仍是 K 线读盘
  assert.deepEqual(stickyTab({ code: 'AAPL', tab: 'readbar' }, 'AAPL', 'readbar', t1), { tab: 'readbar', settle: false })
  // 换一只：重新落定；记住的页签这次就有则用它
  assert.deepEqual(stickyTab(settled, 'BABA', 'news', t1), { tab: 'news', settle: true })
  // 落定的页签消失（资讯过滤后为空）：退到用户记住的或第一个
  assert.deepEqual(stickyTab({ code: 'AAPL', tab: 'news' }, 'AAPL', 'readbar', t0), { tab: 'readbar', settle: true })
  // “财务”读库很快：用户记住它且还在取数中 → 先显示第一个、不落定；取到后回到“财务”
  const f1 = [{ key: 'overview' }, { key: 'readbar' }, { key: 'financials' }, { key: 'notes' }]
  r = stickyTab(null, 'AAPL', 'financials', t0, ['financials'])
  assert.deepEqual(r, { tab: 'overview', settle: false })
  assert.deepEqual(stickyTab(null, 'AAPL', 'financials', f1, []), { tab: 'financials', settle: true })
  assert.deepEqual(stickyTab(null, 'X', null, []), { tab: null, settle: false })
})

test('v8-G3b follow-up: EPS hidden note and consensus status only say what is true', () => {
  assert.equal(epsHiddenNote('adr'), 'EPS 按普通股计，与每份 ADS 的预期不可比，未列出')
  assert.equal(epsHiddenNote('currency'), '财报币种与股价不同，EPS 未列出', 'TSM: do not claim it is an ADS')
  assert.equal(epsHiddenNote(undefined), '')
  assert.equal(estimateStatusLine(undefined), null, 'never synced / pending / ok → nothing')
  assert.deepEqual(estimateStatusLine({ kind: 'none' }), { text: '没有一致预期', title: '没有分析师覆盖这只股票（Yahoo 没有一致预期）', warn: false })
  assert.deepEqual(estimateStatusLine({ kind: 'failed', since: '2026-12-23T01:00:00Z', lastOk: '2026-12-22T09:00:00Z', reason: '插件的上游暂时不可用' }),
    { text: '一致预期暂时取不到（12-23 起）· 上次取到：12-22', title: '插件的上游暂时不可用', warn: true })
  assert.equal(estimateStatusLine({ kind: 'failed', since: '2026-12-23T01:00:00Z' }).text, '一致预期暂时取不到（12-23 起）', 'no previous data → no “上次取到”')
})
