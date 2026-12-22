import assert from 'node:assert/strict'
import test from 'node:test'
import {
  bjShortDate, bjShortTime, currencyUnit, epsHiddenNote, estimateLine, estimateStatusLine, estimateTitle, finCaption, finCell, finColumns, finEmptyLine, finNextAsk, finStaleLine, fmtBigMoney, fmtPctPoint, fmtPerShare,
  fmtYi, newsFootnote, pendingTabs, stickyTab, withUSResearchTabs, FIN_DWELL_MS, FIN_MAX_POLLS, FIN_POLL_MS, NEWS_WAIT_MS,
} from './usResearchModel.ts'
import { fmtUSMarketCap } from './usValuationModel.ts'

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
  assert.equal(estimateLine(full), '一致预期（Yahoo，12-20）：本季 EPS 预期（分析师口径）$2.35 · 营收 1,380.00 亿美元 · 评级 买入 26 / 持有 12 / 卖出 6 · 目标均价 $310.00')
  // BABA（adr）：预期按每份 ADS、是 CNY，目标价是 USD
  assert.equal(
    estimateLine({ ...full, epsEstimate: 15.01, revenueEstimate: 280000000000, currency: 'CNY', targetMean: 190, targetCurrency: 'USD', ratings: null }, true),
    '一致预期（Yahoo，12-20）：本季 EPS 预期（每份 ADS，分析师口径）15.01 元人民币 · 营收 2,800.00 亿元人民币 · 目标均价 $190.00',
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
  assert.deepEqual(estimateStatusLine({ kind: 'failed', since: '2026-12-23T01:00:00Z', lastOk: '2026-12-22T09:00:00Z', reason: '插件的上游暂时不可用' }),
    { text: '一致预期暂时取不到（12-23 起）· 上次取到：12-22', title: '插件的上游暂时不可用', warn: true })
  assert.equal(estimateStatusLine({ kind: 'failed', since: '2026-12-23T01:00:00Z' }).text, '一致预期暂时取不到（12-23 起）', 'no previous data → no “上次取到”')
})

// ---- v8 G7 ----

test('P2-5：新台币、港元、日元、欧元等写中文，估值也用同一张表；不认识的仍写代码', () => {
  assert.equal(fmtBigMoney(1711868000000, 'TWD'), '17,118.68 亿新台币')
  assert.deepEqual(['HKD', 'JPY', 'EUR', 'KRW', 'DKK', 'CAD'].map(currencyUnit), ['港元', '日元', '欧元', '韩元', '丹麦克朗', '加元'])
  assert.equal(currencyUnit('XYZ'), ' XYZ')
  assert.equal(finCaption({ quarters: [], currency: 'TWD', source: 'eastmoney' }), '金额单位：亿新台币 · 东财')
  assert.equal(fmtUSMarketCap(3.2e12, 'TWD'), '3.2 万亿新台币')
  assert.equal(fmtUSMarketCap(3.2e12, 'CNY'), '3.2 万亿元')
})

test('P2-1：记住的是“资讯”时先不落定，资讯到了就选它；等过时限或确认没有才退到第一个', () => {
  const base = [{ key: 'overview', label: '概况' }, { key: 'readbar', label: 'K 线读盘' }]
  const withNews = [...base, { key: 'news', label: '资讯' }]
  assert.deepEqual(pendingTabs(undefined, undefined, true), ['financials', 'news'])
  assert.deepEqual(pendingTabs(null, undefined, true), ['news'])
  assert.deepEqual(pendingTabs(null, undefined, false), [], '等过 3 秒')
  assert.deepEqual(pendingTabs(null, null, true), [], '确认没有资讯')
  assert.ok(NEWS_WAIT_MS > 800, '要比停留的 800 毫秒长')
  // 刷新或换一只：先显示概况但不落定 → 资讯到了选资讯
  assert.deepEqual(stickyTab(null, 'AAPL', 'news', base, pendingTabs(null, undefined, true)), { tab: 'overview', settle: false })
  assert.deepEqual(stickyTab(null, 'AAPL', 'news', withNews, pendingTabs(null, {}, true)), { tab: 'news', settle: true })
  // 等过时限落定在概况，之后资讯才到也不抢
  const late = stickyTab(null, 'AAPL', 'news', base, pendingTabs(null, undefined, false))
  assert.deepEqual(late, { tab: 'overview', settle: true })
  assert.deepEqual(stickyTab({ code: 'AAPL', tab: late.tab }, 'AAPL', 'news', withNews, []), { tab: 'overview', settle: false })
  // 记住的是别的页签时不受影响
  assert.deepEqual(stickyTab(null, 'AAPL', 'readbar', base, ['news']), { tab: 'readbar', settle: true })
})

test('P2-2：停留后才让服务端取，只带一次；取的过程中隔几秒再问，有上限', () => {
  const r = (over) => ({ code: 'TSM', available: true, quarters: [], ...over })
  assert.deepEqual(finNextAsk(r({ pending: true, needsFetch: true }), 0, false), { delay: FIN_DWELL_MS, ensure: true })
  assert.deepEqual(finNextAsk(r({ pending: true, needsFetch: true }), 1, true), { delay: FIN_POLL_MS, ensure: true })
  assert.deepEqual(finNextAsk(r({ pending: true }), 1, true), { delay: FIN_POLL_MS, ensure: false }, '只差一致预期')
  assert.equal(finNextAsk(r({ pending: true, needsFetch: true }), FIN_MAX_POLLS, true), null)
  assert.equal(finNextAsk(r({}), 0, false), null)
  assert.deepEqual(finNextAsk(r({ needsFetch: true }), 0, false), { delay: FIN_DWELL_MS, ensure: true }, '有旧数据、过了 7 天：顺带刷新一次')
  assert.equal(finNextAsk(r({ needsFetch: true }), 1, true), null, '不为刷新反复问')
})

test('P2-2：没有季度表时写一行说明', () => {
  const r = (over) => ({ code: 'TSM', available: true, quarters: [], ...over })
  assert.equal(finEmptyLine(r({ pending: true }), true), '正在取季度财务…')
  assert.equal(finEmptyLine(r({ pending: true }), false), '季度财务这次没取到，稍后再打开会重新取')
  assert.equal(finEmptyLine(r({ state: { status: 'failed', reason: '插件的上游限流' } }), false), '季度财务暂时取不到：插件的上游限流')
  assert.equal(finEmptyLine(r({ estimate: { epsEstimate: 1 } }), false), '没有查到这只股票的季度财务')
  assert.equal(finEmptyLine(r({}), false), '没有查到这只股票的季度财务和一致预期')
  assert.equal(finEmptyLine(r({ quarters: [{ periodEnd: '2026-09-30' }] }), false), '')
})

test('P2-4：插件不再提供时，旧数据写“上次取到”', () => {
  const q = [{ periodEnd: '2026-09-30' }, { periodEnd: '2026-06-30' }]
  assert.equal(finStaleLine({ code: 'A', available: true, quarters: q, fetchedAt: '2026-12-21T13:00:00Z', state: { status: 'unsupported', reason: 'x' } }), '季度财务不再更新 · 上次取到：12-21')
  assert.deepEqual(estimateStatusLine({ kind: 'unsupported', lastOk: '2026-12-22T09:00:00Z', reason: '当前的美股插件不提供一致预期' }), { text: '一致预期不再更新 · 上次取到：12-22', title: '当前的美股插件不提供一致预期', warn: true })
})
