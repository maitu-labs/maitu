import assert from 'node:assert/strict'
import test from 'node:test'
import {
  amountCompare, amountCompareShort, applyQuotes, briefPhaseTitle, brokenRate, clockText, heatConclusion, limitConclusion, marketConclusion, moneyText,
  myDayConclusion, openingWarmup, pctText, positionPair, rowSummary, signedMoney, temperatureDimsNote, temperatureMissingDims, todayPhase, watchTrackText, bundleData,
} from './todayModel.ts'

const breadth = (over = {}) => ({ total: 5336, up: 3308, flat: 196, down: 1832, halted: 0, limitUp: 68, limitDown: 7, broken: 15, amountSH: 3e11, amountSZ: 3.284e11, amountBJ: 1e9, ...over })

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

test('watchworthy track text and clock text', () => {
  const item = { track: { excessCAGR: 0.041, from: '2014-01-02', to: '2026-12-10', rebalances: 155, liveN: 3, liveExcess: null } }
  assert.equal(watchTrackText(item), '方案回测年化超额 +4.1%（2014–2026，155 次调仓）')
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

test('temperature falls back to the previous trading day with date and reason', async () => {
  const { temperatureFallback } = await import('./todayModel.ts')
  const prev = { date: '2026-12-10', tS: 37.64 }
  const blocked = { reason: 'x', missing: ['全市场成交额'], fix: { action: 'sync-core', label: '补齐' } }
  assert.deepEqual(temperatureFallback(prev, blocked), { text: '温度 37.6°（12-10，今日缺数据）', title: '今日缺全市场成交额，先显示上一交易日 2026-12-10 的温度；数据到齐后自动更新' })
  assert.equal(temperatureFallback({ date: '2026-12-10', tS: null }, blocked), null)
  assert.equal(temperatureFallback(undefined, undefined), null)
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

// v7 H3：今天的温度没算出（缺两维及以上）时直说，不拿上一交易日的温度冒充今天（只放悬停里参考）。
test('today without a temperature says so and does not show yesterday as today', async () => {
  const { temperatureUnavailable } = await import('./todayModel.ts')
  const prev = { date: '2026-12-18', tS: 37.6 }
  const got = temperatureUnavailable(prev, { reason: 'x', missing: ['融资买入额', '全A流通市值'], dims: ['交投热度', '两融杠杆'], fix: { action: 'sync-core', label: '补齐' } })
  assert.equal(got.text, '今天的温度还没算出（缺交投热度、两融杠杆）')
  assert.doesNotMatch(got.text, /37\.6/)
  assert.match(got.title, /上一交易日 2026-12-18 为 37\.6°，仅供参考/)
  assert.equal(temperatureUnavailable(undefined, { reason: 'x', missing: ['全市场成交额'], fix: { action: 'sync-core', label: '补齐' } }).text, '今天的温度还没算出（缺全市场成交额）')
  assert.equal(temperatureUnavailable(undefined, undefined).text, '今天的温度还没算出（有指标尚未发布）')
})
