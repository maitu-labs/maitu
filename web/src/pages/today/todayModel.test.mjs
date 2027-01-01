import assert from 'node:assert/strict'
import test from 'node:test'
import {
  amountCompare, amountCompareShort, applyQuotes, briefPhaseTitle, brokenRate, clockText, heatConclusion, holdingImpact, impactOrder, myDayTabRows, limitConclusion, marketConclusion, moneyText,
  myDayConclusion, openingWarmup, pctText, positionPair, rowSummary, signedMoney, temperatureDimsNote, temperatureMissingDims, todayPhase, watchTrackText, bundleData,
} from './todayModel.ts'

const breadth = (over = {}) => ({ total: 5336, up: 3308, flat: 196, down: 1832, halted: 0, limitUp: 68, limitDown: 7, broken: 15, amountSH: 3e11, amountSZ: 3.284e11, amountBJ: 1e9, ...over })

test('今日摘要在首轮扫描失败、重试、成功时刷新，不必等快照时间变化', async () => {
  const { briefScanKey } = await import('./todayModel.ts')
  for (const market of [{ sufficient: false }, { sufficient: true, restored: true, asOf: 'yesterday' }]) {
    const scanning = briefScanKey({ ...market, scanning: true })
    const failed = briefScanKey({ ...market, scanFailed: true })
    assert.notEqual(failed, scanning)
    assert.notEqual(failed, briefScanKey(market))
    assert.notEqual(failed, briefScanKey({ ...market, scanFailed: true, scanning: true }))
    assert.notEqual(scanning, briefScanKey({ sufficient: true, asOf: 'today' }))
  }
  assert.equal(briefScanKey({ sufficient: true, asOf: 'today', scanning: true }), 'today')
})

test('today phase: initialization first, then the market clock', () => {
  assert.equal(todayPhase({ phase: 'open' }, true), 'init')
  assert.equal(todayPhase({ phase: 'auction' }, false), 'pre')
  assert.equal(todayPhase({ phase: 'closing' }, false), 'live')
  assert.equal(todayPhase({ phase: 'lunch' }, false), 'lunch')
  assert.equal(todayPhase({ phase: 'closed' }, false), 'post')
  assert.equal(todayPhase({ phase: 'holiday' }, false), 'holiday')
  assert.equal(todayPhase(undefined, false), 'post')
})

test('numbers: signed percent with a real minus sign, money in 亿 and 万亿', () => {
  assert.equal(pctText(0.0062), '+0.62%')
  assert.equal(pctText(-0.0512), '−5.12%')
  assert.equal(pctText(0), '0.00%')
  assert.equal(pctText(null), '')
  assert.equal(moneyText(6.284e11), '6,284 亿')
  assert.equal(moneyText(1.21e12), '1.21 万亿')
  assert.equal(signedMoney(3412), '+3,412 元')
  assert.equal(signedMoney(-12000), '−1.2 万')
})

test('amount comparison only claims "same time" when there is a comparable curve', () => {
  assert.equal(amountCompare({ today: 6.284e11, comparable: true, prevSame: 5.786e11 }).text, '比上一交易日同时 多 8.61%')
  assert.equal(amountCompare({ today: 6e11, comparable: false, prevTotal: 1.1e12 }).text, '上一交易日全天 1.10 万亿')
  assert.equal(amountCompare({ today: 6e11, comparable: false }).text, '')
  // v4 P8：本地日线兜底的上一交易日全天：盘中只给全天，收盘后（final）才比全天。
  assert.equal(amountCompare({ today: 6e11, comparable: false, prevTotal: 1.1e12, prevSource: 'daily' }).text, '上一交易日全天 1.10 万亿')
  assert.deepEqual(amountCompare({ today: 1.21e12, comparable: false, prevTotal: 1.1e12, prevSource: 'daily', final: true }), { text: '比上一交易日全天 多 10.00%', tone: 'up' })
  assert.equal(amountCompare({ today: 1.21e12, comparable: true, prevSame: 1.0e12, prevTotal: 1.1e12, final: true }).text, '比上一交易日同时 多 21.00%')
})

test('opening five minutes: "开盘统计中" instead of a fake shrink (v7 W1)', () => {
  const amt = { today: 2.39e10, comparable: true, prevSame: 5.76e10, prevTotal: 1.6e12 }
  for (const asOf of ['2026-12-21T09:30:19+08:00', '2026-12-21T09:34:59+08:00']) {
    assert.deepEqual(amountCompareShort(amt, asOf), { text: '开盘统计中', title: '开盘头 5 分钟（9:30–9:35）和上一交易日同一时刻对不齐，9:35 起再比放量缩量', tone: 'flat' })
    assert.equal(amountCompare(amt, asOf).text, '开盘统计中')
  }
  assert.equal(amountCompareShort(amt, '2026-12-21T09:35:00+08:00').text, '缩量 −58.51%')
  assert.equal(amountCompareShort(amt).text, '缩量 −58.51%')
  // 收盘后或休市日（不可比、只比全天）不受这个窗口影响。
  assert.equal(amountCompareShort({ today: 1.21e12, comparable: false, prevTotal: 1.1e12, final: true }, '2026-12-19T09:31:00+08:00').text, '放量 +10.00%')
  assert.equal(openingWarmup('2026-12-21T09:29:59+08:00'), false)
  assert.equal(openingWarmup(''), false)
})

test('market and limit conclusions', () => {
  assert.equal(marketConclusion({ sufficient: true, breadth: breadth(), amount: { today: 6.284e11 } }), '涨多跌少：涨 3,308 家、跌 1,832 家，沪深成交 6,284 亿')
  assert.equal(marketConclusion({ sufficient: false }), '')
  assert.equal(limitConclusion(breadth()), '涨停 68 家、跌停 7 家，炸板率 18%')
  assert.equal(brokenRate(breadth({ limitUp: 0, broken: 0 })), null)
  assert.equal(limitConclusion(breadth({ limitUp: 0, broken: 0, limitDown: 0 })), '涨停 0 家、跌停 0 家')
})

test('heat conclusion lists leading and lagging industries', () => {
  const groups = [{ name: '通信', pct: 0.031 }, { name: '电池', pct: -0.028 }, { name: '银行', pct: 0.002 }, { name: '光伏', pct: -0.017 }]
  assert.deepEqual(heatConclusion(groups), { lead: '通信 +3.1%、银行 +0.2%', lag: '电池 −2.8%、光伏 −1.7%' })
})

const row = (code, name, sev, reasons, group = 'watch') => ({ kind: 'stock', code, name, group, price: 10, preClose: 10, pct: 0, sev, reasons: reasons.map((text) => ({ text, sev, kind: 'move', tone: '' })) })

test('my-day conclusion never leaves the panel blank', () => {
  assert.match(myDayConclusion({ counts: { mine: 0 }, rows: [] }), /还没有自选和持仓/)
  const quiet = { counts: { mine: 3 }, rows: [row('600519', '贵州茅台', 0, [], 'hold'), row('600036', '招商银行', 0, []), row('000001', '平安银行', 0, [])] }
  assert.equal(myDayConclusion(quiet), '自选 2 只、持仓 1 只今天都没有需要注意的情况。')
  const busy = { counts: { mine: 3 }, rows: [row('300750', '宁德时代', 3, ['告警：跌破 250', '跌破 60 日线'], 'hold'), row('600519', '贵州茅台', 2, ['异动 ×3']), row('000001', '平安银行', 0, [])] }
  assert.equal(myDayConclusion(busy), '1 只需要马上看（宁德时代 告警：跌破 250）；另有 1 只有小变化。')
  assert.equal(myDayConclusion(busy, 'watch'), '1 只需要看（贵州茅台 异动 ×3）。')
})

test('position pair: actual and HS300 advice side by side, no gap (v7 W1)', () => {
  const p = positionPair(0.69, 1)
  assert.equal(p.actual, '69%')
  assert.equal(p.advice, '沪深300 建议 100%')
  for (const s of [p.actual, p.advice, p.title]) assert.doesNotMatch(s, /个百分点|偏离|低 \d|高 \d/)
  assert.match(p.title, /不是整个账户的目标/)
  assert.deepEqual(positionPair(null, 0.8), { actual: '', advice: '沪深300 建议 80%', title: '沪深300 建议 80%：首页仓位规则对沪深300 一个指数给的仓位，不是整个账户的目标' })
  assert.deepEqual(positionPair(0.3, null), { actual: '30%', advice: '', title: '实仓 30%：模拟盘股票市值 ÷ 账户总资产' })
})

test('SSE quotes update price, change and holding P&L in place', () => {
  const d = { counts: { mine: 1 }, rows: [{ ...row('600519', '贵州茅台', 0, [], 'hold'), qty: 100, price: 1500, preClose: 1500, pct: 0 }], holdings: {} }
  const next = applyQuotes(d, [{ kind: 'stock', code: '600519', price: 1530, preClose: 1500, time: '2026-12-11 10:42:15' }])
  assert.notEqual(next, d)
  assert.equal(next.rows[0].price, 1530)
  assert.ok(Math.abs(next.rows[0].pct - 0.02) < 1e-9)
  assert.equal(next.rows[0].dayPnL, 3000)
  assert.equal(applyQuotes(next, [{ kind: 'stock', code: '600519', price: 1530, preClose: 1500, time: '' }]), next, 'unchanged quotes keep the same object')
})

test('候选上线记录优先说明重算和缺基准，零到期或已有 30 次都不报超额', () => {
  for (const liveN of [0, 30]) {
    const track = { liveAvailable: true, liveN, liveExcess: liveN ? 0.01 : null }
    assert.equal(watchTrackText({ track: { ...track, liveNote: '规则更新，正在重算' } }, 30), '上线 20 日 · 重算中')
    assert.equal(watchTrackText({ track: { ...track, liveNote: '缺少沪深300 全收益（含分红）的中证实值' } }, 30), '上线 20 日 · 缺基准')
  }
})

test('watchworthy track text and clock text', () => {
  const item = { track: { excessCAGR: 0.041, from: '2014-01-02', to: '2026-12-10', rebalances: 155, liveN: 3, liveExcess: null } }
  assert.equal(watchTrackText(item, 30), '上线记录暂不可用')
  item.track.liveAvailable = true
  assert.equal(watchTrackText(item, 30), '上线 20 日到期 3/30 · 积累中')
  item.track.liveN = 0
  assert.equal(watchTrackText(item, 30), '上线 20 日 · 暂无到期')
  item.track.liveAvailable = false
  assert.equal(watchTrackText(item, 30), '上线记录暂不可用')
  Object.assign(item.track, { liveN: 30, liveAvailable: true, liveExcess: 0 })
  assert.equal(watchTrackText(item, 30), '上线 20 日到期 30 次 · 平均超额 0.0%')
  assert.equal(clockText('2026-12-11T10:42:15+08:00', '2026-12-11'), '10:42:15')
  assert.equal(clockText('2026-12-10 15:00:03', '2026-12-11'), '12-10 15:00')
})

test('rows the server marks as not flagged (only routine big-order activity) count as quiet', () => {
  const d = { counts: { mine: 2 }, rows: [{ ...row('600519', '贵州茅台', 1, ['异动 ×4']), flagged: false }, { ...row('300750', '宁德时代', 2, ['大跌 5.4%']), flagged: true }] }
  assert.equal(myDayConclusion(d), '1 只需要看（宁德时代 大跌 5.4%）。')
})

test('holding totals follow live quotes (cash unchanged)', () => {
  const r = (code, qty, price, preClose) => ({ kind: 'stock', code, name: code, group: 'hold', qty, price, preClose, pct: price / preClose - 1, value: qty * price, dayPnL: qty * (price - preClose), sev: 0, reasons: [] })
  const d = { counts: { mine: 2 }, rows: [r('600519', 100, 1500, 1500), r('000333', 1000, 90, 90)], holdings: { available: true, count: 2, accounts: 1, value: 240000, dayPnL: 0, dayPnLPct: 0, equity: 1000000, stockWeight: 0.24 } }
  const next = applyQuotes(d, [{ kind: 'stock', code: '600519', price: 1530, preClose: 1500, time: '' }])
  assert.equal(next.holdings.value, 243000)
  assert.equal(next.holdings.dayPnL, 3000)
  assert.equal(next.holdings.equity, 1003000)
  assert.ok(Math.abs(next.holdings.stockWeight - 243000 / 1003000) < 1e-12)
})

test('金额排序只在点按时取绝对值，刷新换数据不换位置，失效报价排在有效的零后面', () => {
  const item = (code, dayPnL, more) => ({ group: 'hold', kind: 'stock', code, dayPnL, pct: 0.01, reasons: [], ...more })
  const a = item('000333', -960), b = item('510300', 320, { kind: 'fund' }), c = item('000651', -80, { flagged: true })
  const rows = [c, b, a, item('600000', -3000, { group: 'watch' }), item('600001', null), item('600002', 0)]
  const order = impactOrder(rows, '')
  const by = (rs, rank) => myDayTabRows(rs, 'hold', false, rank).rows.map((r) => [r.code, r.dayPnL])
  assert.deepEqual(by(rows, order), [['000333', -960], ['510300', 320], ['000651', -80], ['600002', 0], ['600001', null]])
  const changed = [{ ...b, dayPnL: 2300 }, c, a, item('600003', -5000)]
  assert.deepEqual(by(changed, order), [['000333', -960], ['510300', 2300], ['000651', -80], ['600003', -5000]])
  assert.equal(by(changed, impactOrder(changed, ''))[0][0], '600003')
  assert.equal(by(changed)[0][0], c.code)
  for (const over of [{ quoteNote: '停牌' }, { quoteNote: '报价待核' }, { noTrade: true }, { quoteTime: '2026-12-21 09:10:01' }]) {
    assert.equal(holdingImpact({ ...a, ...over }, ''), null)
  }
})

test('报价与昨收跨日同价也要换日，待核行的收盘估值不妨碍其他持仓更新合计', () => {
  const stock = { kind: 'stock', code: '000333', group: 'hold', qty: 100, price: 65, preClose: 64, value: 6500, dayPnL: 100, quoteTime: '2026-12-24 15:00:00' }
  const suspect = { ...stock, code: '000651', price: null, preClose: null, quoteNote: '报价待核', dayPnL: 0, value: 3000 }
  const d = { rows: [stock, suspect], holdings: { count: 2, available: true, value: 9500, equity: 10000 } }
  const q = { kind: 'stock', code: stock.code, price: 65, preClose: 65, time: '2026-12-25 10:00:00' }
  const next = applyQuotes(d, [q, { ...q, code: suspect.code }])
  assert.equal(next.rows[0].quoteTime, q.time)
  assert.equal(next.rows[1], suspect)
  assert.equal(next.holdings.dayPnL, 0)
  assert.equal(next.holdings.value, 9500)
  assert.equal(next.holdings.dayPnLPct, 0)
  const early = { ...next, rows: [{ ...next.rows[0], quoteTime: '2026-12-25 09:10:01' }, suspect] }
  assert.equal(applyQuotes(early, [q]).rows[0].quoteTime, q.time)
  assert.equal(applyQuotes(next, [{ ...q, price: 66, preClose: 0 }]), next)
})

test('blocked position card says why it failed and when it retries, without vague wording', async () => {
  const { blockedRemedy } = await import('./todayModel.ts')
  const now = new Date('2026-12-11T13:00:00Z')
  const fix = { action: 'sync-core', label: '补齐', estimate: '约 1–2 分钟' }
  assert.equal(blockedRemedy({ reason: '', missing: [], fix, cause: '中证官网：拒绝访问（403）', retryAt: '2026-12-11T13:20:00Z' }, now),
    '最近一次失败：中证官网：拒绝访问（403）；点“补齐”立即重试，否则21:20 自动重试')
  assert.equal(blockedRemedy({ reason: '', missing: [], fix }, now), '点“补齐”立即重试，否则每个交易日 17:30 收盘同步时自动重试')
  assert.equal(blockedRemedy({ reason: '', missing: [], fix, cause: '拒绝访问或限流，稍后会自动重试' }, now), '最近一次失败：拒绝访问或限流；点“补齐”立即重试，否则每个交易日 17:30 收盘同步时自动重试')
  // 重试时间已过：不写一个过去的时间
  assert.match(blockedRemedy({ reason: '', missing: [], fix, retryAt: '2026-12-11T12:00:00Z' }, now), /17:30/)
})


test('v4 P8: temperature computed without a dimension says so (empty-db breadth gap)', () => {
  const day = (t, tS = 46.9) => ({ date: '2026-12-11', tS, t })
  const w = [0.25, 0.25, 0.25, 0.25]
  assert.deepEqual(temperatureMissingDims(day([40, 50, null, 60]), w), ['市场广度'])
  assert.equal(temperatureDimsNote(temperatureMissingDims(day([40, 50, null, 60]), w)), '按三维计算（缺市场广度）')
  assert.deepEqual(temperatureMissingDims(day([40, 50, 55, 60]), w), [])
  // 权重为 0 的维度没启用，缺了也不算缺。
  assert.deepEqual(temperatureMissingDims(day([40, null, 55, 60]), [0.4, 0, 0.3, 0.3]), [])
  // 温度本身没算出来时不注明（由“暂时算不出”说明缺什么）。
  assert.deepEqual(temperatureMissingDims(day([40, 50, null, 60], null), w), [])
  assert.equal(temperatureDimsNote([]), '')
  assert.equal(temperatureDimsNote(['两融杠杆', '市场广度']), '按二维计算（缺两融杠杆、市场广度）')
})

test('v4 P8: bundle items fall back when missing or failed; row summary', () => {
  assert.deepEqual(bundleData({ path: '/api/home/market', data: { a: 1 } }), { a: 1 })
  assert.equal(bundleData({ path: '/api/home/market', error: '读取超时，稍后单独重试', status: 504 }), undefined)
  assert.equal(bundleData(undefined), undefined)
  assert.equal(bundleData({ path: '/x', data: null }), undefined)
  assert.equal(rowSummary({ reasons: [], summary: ' 大跌 6.1%：同行业半导体也跌 3.3% ' }), '大跌 6.1%：同行业半导体也跌 3.3%')
  assert.equal(rowSummary({ reasons: [{ text: '异动' }] }), '')
})

// v7 W1：9:25–9:30 速览的时段标签和顶栏一样写“即将开盘”；集合竞价写“集合竞价”；其他时段照旧。
test('brief phase tag follows the top bar before the open', () => {
  assert.equal(briefPhaseTitle({ label: '即将开盘' }, todayPhase({ phase: 'preopen' }, false)), '即将开盘')
  assert.equal(briefPhaseTitle({ label: '集合竞价' }, todayPhase({ phase: 'auction' }, false)), '集合竞价')
  assert.equal(briefPhaseTitle({ label: '盘前' }, todayPhase({ phase: 'pre' }, false)), '盘前')
  assert.equal(briefPhaseTitle({ label: '交易中' }, todayPhase({ phase: 'open' }, false)), '盘中')
  assert.equal(briefPhaseTitle(null, 'pre'), '今日')
})


// v9 L13-A（v7 终审 P2-2）：成交额格写明是哪天的；盘前看到的是上一交易日全天，不写凌晨那一轮的扫描时刻。
test('turnover cell names the day it belongs to across the day', async () => {
  const { amountWhen } = await import('./todayModel.ts')
  const cell = (dataDay, asOf, today) => amountWhen({ today: 1.36e12, comparable: false, dataDay }, asOf, today)
  assert.equal(cell('2026-12-21', '2026-12-22T01:05:47+08:00', '2026-12-22'), '12-21 全天', '盘前，凌晨扫的一轮')
  assert.equal(cell('2026-12-18', '2026-12-18T15:06:00+08:00', '2026-12-21'), '12-18 全天', '周一盘前，快照留在周五')
  assert.equal(cell('2026-12-22', '2026-12-22T10:06:21+08:00', '2026-12-22'), '10:06:21', '盘中')
  assert.equal(cell('2026-12-22', '2026-12-22T11:31:02+08:00', '2026-12-22'), '11:31:02', '午休')
  assert.equal(cell('2026-12-22', '2026-12-22T15:06:10+08:00', '2026-12-22'), '15:06:10', '收盘后')
  assert.equal(cell('2026-12-18', '2026-12-19T10:00:00+08:00', '2026-12-19'), '12-18 全天', '周六')
  assert.equal(amountWhen(undefined, '2026-12-22T10:06:21+08:00', '2026-12-22'), '10:06:21')
})

// v7 终审 P2-3：10:02 速览写“放量 1.48%”、成交额格写“缩量 −1.51%”。
test('the brief conflicts with the cells only when the direction is opposite', async () => {
  const { briefConflicts, briefClock } = await import('./todayModel.ts')
  const facts = (chg, up, down) => [{ label: '上涨家数', value: up }, { label: '下跌家数', value: down }, ...(chg == null ? [] : [{ label: '成交额较上一交易日同一时刻', value: chg }])]
  const market = (ratio, up, down, asOf = '2026-12-22T10:06:00+08:00') => ({ asOf, amount: { today: ratio * 1e12, comparable: true, prevSame: 1e12 }, breadth: { up, down, flat: 0 } })
  assert.equal(briefConflicts(facts(1.48, 3000, 1800), market(0.9849, 3000, 1800)), true)
  assert.equal(briefConflicts(facts(1.48, 3000, 1800), market(1.03, 2800, 2000)), false, '同方向，只是数值变了')
  assert.equal(briefConflicts(facts(1.48, 3000, 1800), market(1.03, 1800, 3000)), true, '涨跌家数反过来')
  assert.equal(briefConflicts(facts(null, 3000, 1800), market(0.9, 3000, 1800)), false, '速览没写放量缩量')
  assert.equal(briefConflicts(facts(1.48, 3000, 1800), market(0.42, 3000, 1800, '2026-12-22T09:31:00+08:00')), false, '开盘头 5 分钟格子不写方向')
  const closed = { asOf: '2026-12-22T15:06:00+08:00', amount: { today: 1.4e12, comparable: false, final: true, prevTotal: 1.36e12 }, breadth: { up: 3000, down: 1800, flat: 0 } }
  assert.equal(briefConflicts([{ label: '成交额较上一交易日全天', value: -2 }], closed), true, '收盘后比全天')
  assert.equal(briefConflicts([], closed), false)
  assert.equal(briefConflicts(facts(1, 1, 0), null), false)
  assert.equal(briefClock('2026-12-22 10:08', '2026-12-22'), '10:08')
  assert.equal(briefClock('2026-12-21 15:05', '2026-12-22'), '12-21 15:05')
  assert.equal(briefClock('', '2026-12-22'), '')
})

// 主实例 2026-12-23 08:57（盘前）：“持仓今日盈亏 +1,393 元”其实是 12-22 的。
test('holdings PnL names its day when the quotes are not from today', async () => {
  const { pastQuoteDay } = await import('./todayModel.ts')
  const hold = (quoteTime) => ({ group: 'hold', quoteTime })
  assert.equal(pastQuoteDay([hold('2026-12-22 16:14:21'), hold('2026-12-22 16:14:49')], '2026-12-23'), '2026-12-22', '盘前')
  assert.equal(pastQuoteDay([hold('2026-12-18 15:00:00'), hold('2026-12-23 09:20:03')], '2026-12-23'), '', '一只停牌，其余是今天的')
  assert.equal(pastQuoteDay([hold('2026-12-25 16:14:21')], '2026-12-26'), '2026-12-25', '周六')
  assert.equal(pastQuoteDay([hold(undefined)], '2026-12-23'), '')
  assert.equal(pastQuoteDay([{ group: 'watch', quoteTime: '2026-12-22 16:14:21' }], '2026-12-23'), '2026-12-22', '没有持仓时看自选')
  assert.equal(pastQuoteDay([hold('2026-12-22 16:14:21')], ''), '', '还不知道今天是哪天')
})

test('paused initialization stays visible on reopening even when health.initializing is false', async () => {
  const { showInitProgress } = await import('./todayModel.ts')
  assert.equal(showInitProgress(false, { state: 'paused' }), true)
  assert.equal(showInitProgress(false, { state: 'done' }), false)
  assert.equal(showInitProgress(true, { state: 'running' }), true)
})

test('核心历史待补齐时手动启动只显示一个入口，自动启动、暂停、正常使用和已完成都不显示', async () => {
  await import('../../test/registerTsx.mjs')
  const { createElement } = await import('react')
  const { renderToStaticMarkup } = await import('react-dom/server')
  const { showInitProgress } = await import('./todayModel.ts')
  const { initPollMs } = await import('../../initModel.ts')
  const { InitProgress } = await import('./InitProgress.tsx')
  const idle = { state: 'idle', needed: true, phases: [] }
  const auto = { ...idle, autoStarting: true }
  assert.equal(showInitProgress(false, idle), true)
  assert.equal(showInitProgress(false, { ...idle, needed: false }), false)
  assert.equal(initPollMs({ data: auto }, false), 5000)
  assert.equal(initPollMs({ data: idle }, false), null)
  for (const variant of ['compact', 'full']) {
    const render = status => renderToStaticMarkup(createElement(InitProgress, { status, variant }))
    assert.equal(render(idle).split('开始初始化').length, 2)
    assert.match(render(auto), /自动初始化/)
    for (const status of [auto, { ...idle, needed: false }, ...['running', 'paused', 'done'].map(state => ({ ...idle, state }))]) {
      assert.doesNotMatch(render(status), /开始初始化|定时任务未开启/)
    }
  }
})

test('a paused phase never claims to be running, in compact or full progress', async () => {
  await import('../../test/registerTsx.mjs')
  const { createElement } = await import('react')
  const { renderToStaticMarkup } = await import('react-dom/server')
  const { InitProgress } = await import('./InitProgress.tsx')
  const status = { state: 'paused', etaSec: 1234, phases: [{ key: 'stocks', label: '日线', unlocks: '历史截面', state: 'running', done: 43, total: 100 }] }
  for (const variant of ['compact', 'full']) {
    const html = renderToStaticMarkup(createElement(InitProgress, { status, variant }))
    assert.match(html, /继续/)
    assert.doesNotMatch(html, /进行中|animate-spin|预计还需|undefined/)
    assert.match(html, /43/)
  }
})

test('independent industry sync keeps running when initialization pauses and stale waiting disappears', async () => {
  await import('../../test/registerTsx.mjs')
  const { createElement } = await import('react')
  const { renderToStaticMarkup } = await import('react-dom/server')
  const { InitProgress } = await import('./InitProgress.tsx')
  const status = { state: 'paused', waiting: '稍后自动继续', phases: [
    { key: 'boards', label: '行业同步', state: 'running', estimate: '几分钟', done: 12, total: 100 },
  ] }
  for (const variant of ['compact', 'full']) {
    const html = renderToStaticMarkup(createElement(InitProgress, { status, variant }))
    assert.match(html, /进行中/)
    assert.match(html, /animate-spin/)
    assert.doesNotMatch(html, /稍后自动继续/)
  }
})

test('cold init request failure schedules a retry even if health is not initializing', async () => {
  const { initPollMs } = await import('../../initModel.ts')
  const { createQueryCache } = await import('../../hooks/queryCacheCore.ts')
  const cache = createQueryCache()
  await assert.rejects(cache.fetch('init-status', async () => { throw new Error('offline') }))
  const retry = initPollMs(cache.get('init-status'), false)
  assert.ok(retry >= 5000 && retry <= 30000)
  cache.set('init-status', { state: 'paused' })
  assert.equal(initPollMs(cache.get('init-status'), false), 5000)
  cache.set('init-status', { state: 'done' })
  assert.equal(initPollMs(cache.get('init-status'), false), null)
})

test('隔日只到一条报价时不能把昨天的五十元计入今天，补齐后恢复', () => {
  const a = { group: 'hold', kind: 'stock', code: '600000', qty: 100, price: 10, preClose: 9.5, value: 1000, dayPnL: 50, quoteTime: '2026-12-24 15:00:00' }
  const b = { ...a, code: '600001' }
  const d = { rows: [a, b], holdings: { count: 2, available: true, equity: 5000, value: 2000, dayPnL: 100 } }
  const q = { kind: 'stock', code: b.code, price: 10.1, preClose: 10, time: '2026-12-25 10:00:00' }
  const partial = applyQuotes(d, [q])
  assert.equal(partial.holdings.dayPnL, null)
  assert.equal(partial.holdings.dayPnLPct, null)
  assert.equal(partial.holdings.waiting, 1)
  assert.equal(holdingImpact(partial.rows[0], ''), null)
  const full = applyQuotes(partial, [{ ...q, code: a.code }])
  assert.ok(Math.abs(full.holdings.dayPnL - 20) < 1e-8)
  assert.equal(full.holdings.equity, 5020)
  assert.equal(applyQuotes(full, [{ ...q, price: 10, time: a.quoteTime }]), full)
})

test('推送改为除权或停牌只按收盘估值，恢复时重新计算', () => {
  const a = { group: 'hold', kind: 'stock', code: '600000', qty: 100, price: 10.1, preClose: 10, value: 1010, dayPnL: 10, quoteTime: '2026-12-25 10:00:00' }
  const d = { rows: [a], holdings: { count: 1, available: true, equity: 4010, value: 1010, dayPnL: 10 } }
  for (const quoteNote of ['今日除权', '停牌', '报价待核']) {
    const q = { kind: a.kind, code: a.code, price: 0, preClose: 0, time: a.quoteTime, close: 10, quoteNote }
    const blocked = applyQuotes(d, [q])
    assert.equal(blocked.holdings.value, 1000)
    assert.equal(blocked.holdings.dayPnL, null)
    assert.equal(blocked.rows[0].quoteNote, quoteNote)
    const next = applyQuotes(blocked, [{ ...q, quoteNote: '', price: 10.1, preClose: 10 }])
    assert.ok(Math.abs(next.holdings.dayPnL - 10) < 1e-8)
  }
})

test('同日正式日线优先于稍晚的报价，另一只缺报时暂停合计，下一交易日重新接收报价', () => {
  const make = (code, qty, price, preClose) => ({ group: 'hold', kind: 'stock', code, qty, price, preClose, value: qty * price,
    dayPnL: qty * (price - preClose), quoteTime: '2026-12-25 15:00:03' })
  const a = make('600000', 1000, 10.5, 10.2)
  const b = { ...make('510300', 10000, 4.1, 4.05), kind: 'fund' }
  const d = { rows: [a, b], holdings: { count: 2, available: true, value: 51500, equity: 61500, dayPnL: 800 } }
  const bar = { kind: a.kind, code: a.code, time: '2026-12-25 15:00:00', daily: true, price: 10.4, preClose: 10.2, quoteNote: '' }
  const partial = applyQuotes(d, [bar])
  assert.equal(partial.rows[0].quoteTime, bar.time)
  assert.equal(partial.rows[0].daily, true)
  assert.equal(Math.round(partial.holdings.dayPnL), 700)
  const late = { ...bar, daily: false, time: a.quoteTime, price: 10.5 }
  assert.equal(applyQuotes(partial, [late]), partial)
  const samePrice = applyQuotes(d, [{ ...bar, price: a.price }])
  assert.equal(samePrice.rows[0].daily, true)
  assert.equal(applyQuotes(samePrice, [{ ...late, price: 10.6 }]), samePrice)
  const missing = { kind: b.kind, code: b.code, quoteNote: '暂无报价', waiting: true, close: 4.05, price: 0, preClose: 0, time: '' }
  const gap = applyQuotes(partial, [missing])
  assert.equal(gap.holdings.waiting, 1)
  assert.equal(gap.holdings.dayPnL, null)
  assert.equal(gap.holdings.dayPnLPct, null)
  const full = applyQuotes(gap, [{ ...bar, kind: b.kind, code: b.code, price: b.price, preClose: b.preClose }])
  assert.equal(Math.round(full.holdings.dayPnL), 700)
  assert.equal(full.holdings.waiting, 0)
  const next = applyQuotes(full, [{ ...late, time: '2026-12-28 10:00:00' }])
  assert.equal(next.rows[0].price, 10.5)
  assert.equal(next.holdings.waiting, 1)
  assert.equal(next.holdings.dayPnL, null)
})
