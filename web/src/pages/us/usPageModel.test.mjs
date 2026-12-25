import assert from 'node:assert/strict'
import test from 'node:test'
import {
  fmtSignedChange, fmtVolume, overnightItems, parseUSGroup, pendingUSStatus, pickUSGroup, upDownCount, US_GROUPS, usBoardMeta, usQuoteStats,
  usNextOpenLine, usNextSpecialLine, usNextSpecialText, usQuoteTopics, usReadbarCards, usReady, usRefName, usRow, usRows, usRulesLine, usSessionLine, usTodayText,
} from './usPageModel.ts'
import { usResearchSkip } from './usResearchModel.ts'

const quote = (over = {}) => ({ symbol: 'QQQ', price: 677.9, prevClose: 667.39, change: 10.51, pct: 1.57, open: 664.88, high: 678, low: 663.33, volume: 64_390_000, ts: 1, date: '2026-12-18', delayed: false, session: 'closed', ...over })

test('v5 W4: left-column groups follow plan 5.5 (自选 / 指数 / 中概 / ETF) and reuse the host overnight code lists', () => {
  assert.deepEqual(US_GROUPS.map((g) => g.label), ['自选', '指数', '中概', 'ETF'])
  assert.deepEqual(US_GROUPS.find((g) => g.key === 'index').items.map((r) => r.code), ['SPX', 'NDX', 'DJI', 'IXIC', 'SOX'])
  assert.deepEqual(US_GROUPS.find((g) => g.key === 'china').items.map((r) => r.code), ['BABA', 'PDD', 'JD', 'BIDU', 'NIO', 'BILI'])
  assert.equal(parseUSGroup('china'), 'china')
  assert.equal(parseUSGroup('nope'), null)
  assert.equal(pickUSGroup('etf', 3), 'etf', 'remembered group wins')
  assert.equal(pickUSGroup(null, 2), 'watch', 'has watchlist → open it')
  assert.equal(pickUSGroup(null, null), 'watch', 'watchlist still loading → stay on it')
  assert.equal(pickUSGroup(null, 0), 'index', 'empty watchlist → indices')
})

test('v5 W4: a row prefers the live quote, then the overnight close, and never invents a price or a 0%', () => {
  const ref = { code: 'QQQ', name: '' }
  const live = usRow(ref, quote(), { code: 'QQQ', name: '纳指100ETF', close: 600, prevClose: 590, pct: 1.69, date: '2026-12-17' })
  assert.deepEqual({ price: live.price, value: live.value, pct: live.pct, from: live.from, name: live.name }, { price: '677.90', value: 677.9, pct: 1.57, from: 'live', name: '纳指100ETF' })
  const night = usRow(ref, undefined, { code: 'QQQ', name: '', close: 600, prevClose: 590, pct: 1.69, date: '2026-12-17' })
  assert.deepEqual({ price: night.price, pct: night.pct, from: night.from }, { price: '600.00', pct: 1.69, from: 'overnight' })
  const none = usRow(ref, undefined, undefined)
  assert.deepEqual({ price: none.price, value: none.value, pct: none.pct, from: none.from }, { price: '', value: null, pct: null, from: 'none' })
  const noPrev = usRow(ref, quote({ prevClose: undefined, pct: 0 }))
  assert.equal(noPrev.pct, null, 'without prevClose the change is unknown, not 0%')
  const rows = usRows([{ code: 'SPX', name: '' }, { code: 'NDX', name: '' }], { SPX: quote({ symbol: 'SPX', pct: -0.4 }) }, [{ code: 'NDX', name: '纳斯达克100', close: 21000, prevClose: 20800, pct: 0.96, date: '2026-12-18' }])
  assert.deepEqual(rows.map((r) => [r.code, r.from]), [['SPX', 'live'], ['NDX', 'overnight']])
  assert.deepEqual(upDownCount([...rows, none]), { up: 1, down: 1, known: 2 })
  assert.equal(usRefName('AAPL', '', '  ', 'Apple'), 'Apple')
  assert.equal(usRefName('BABA'), '阿里巴巴', 'falls back to the built-in name only when the plugin gave none')
})

test('v5 W4: /api/us/overnight is only used while it says show=true', () => {
  const data = { show: true, installed: true, date: '2026-12-18', groups: [{ key: 'china', label: '中概股', items: [{ code: 'BABA', name: '阿里巴巴', close: 83.64, prevClose: 83.58, pct: 0.07, date: '2026-12-18' }] }] }
  assert.equal(overnightItems(data, 'china').length, 1)
  assert.deepEqual(overnightItems(data, 'index'), [])
  assert.deepEqual(overnightItems({ ...data, show: false }, 'china'), [])
  assert.deepEqual(overnightItems(null, 'china'), [])
})

test('v5 W4: board meta is “range + time” and at most 12 characters', () => {
  assert.equal(usBoardMeta([quote({ session: 'regular' }), undefined]), '盘中')
  assert.equal(usBoardMeta([quote({ date: '2026-12-17' }), quote({ date: '2026-12-18' })]), '美东 12-18 收盘')
  assert.equal(usBoardMeta([undefined], '2026-12-18'), '美东 12-18 收盘')
  assert.equal(usBoardMeta([undefined]), '')
  assert.ok('美东 12-18 收盘'.length <= 12)
})

test('v5 W4: quote-head stats show only the fields the plugin returned — no “—”, no volume for indices, no PE / 52-week', () => {
  const full = usQuoteStats(quote(), false)
  assert.deepEqual(full.map((s) => s.label), ['开盘', '最高', '最低', '昨收', '成交量'])
  assert.equal(full.find((s) => s.key === 'volume').value, '6439 万股')
  assert.deepEqual(usQuoteStats(quote(), true).map((s) => s.key), ['open', 'high', 'low', 'prevClose'], 'index: no volume cell at all')
  assert.deepEqual(usQuoteStats(quote({ open: undefined, high: 0, low: undefined, volume: 0 }), false).map((s) => s.key), ['prevClose'])
  assert.deepEqual(usQuoteStats(null, false), [])
  for (const s of full) assert.doesNotMatch(s.value, /—|^0/)
  assert.equal(fmtVolume(123_456_789), '1.23 亿股')
  assert.equal(fmtVolume(800), '800 股')
  assert.equal(fmtVolume(0), '')
  assert.equal(fmtSignedChange(10.512, 2), '+10.51')
  assert.equal(fmtSignedChange(-0.3, 4), '−0.3000')
  assert.equal(fmtSignedChange(undefined, 2), '')
})

test('v5 W4: the two-line session strip comes from the status API (today + rules)', () => {
  const today = { date: '2026-12-18', open: true, openAt: '2026-12-18 22:30', closeAt: '2026-12-19 05:00', trading: false }
  assert.equal(usSessionLine(today), '美东 12-18 · 开市 · 北京 22:30–05:00')
  assert.equal(usSessionLine({ ...today, trading: true }), '美东 12-18 · 交易中 · 北京 22:30–05:00')
  assert.equal(usSessionLine({ ...today, earlyClose: '13:00', closeAt: '2026-11-28 02:00' }), '美东 12-18 · 13:00 提前收盘 · 北京 22:30–02:00')
  assert.equal(usSessionLine({ date: '2026-12-25', open: false, reason: '圣诞节' }), '美东 12-25 · 休市（圣诞节）')
  assert.equal(usSessionLine(null), '')
  const rules = { name: '美股', currency: 'USD', tz: 'America/New_York', session: '…', lotSize: 1, priceLimit: false, sameDaySell: true }
  assert.equal(usRulesLine(rules), '1 股起 · 无涨跌停 · 当天可卖 · 美元')
  assert.equal(usTodayText({ date: '2026-12-25', open: false, reason: '圣诞节' }), '休市（圣诞节）')
  assert.equal(usTodayText({ ...today, trading: true }), '开市，北京时间 12-18 22:30 开盘、12-19 05:00 收盘 · 正在交易')
})

test('下一个休市日或提前收盘日：抽屉一直写，时段条只在 7 天以内写', () => {
  const today = { date: '2026-12-24', open: true, earlyClose: '13:00' }
  const xmas = { date: '2026-12-25', open: false, reason: '圣诞节' }
  assert.equal(usNextSpecialText(xmas), '美东 12-25（周五）休市：圣诞节')
  assert.equal(usNextSpecialLine(today, xmas), '美东 12-25 · 休市（圣诞节）')
  const early = { date: '2026-11-27', open: true, earlyClose: '13:00', reason: '感恩节次日', openAt: '2026-11-27 22:30', closeAt: '2026-11-28 02:00' }
  assert.equal(usNextSpecialText(early), '美东 11-27（周五）13:00 提前收盘：感恩节次日，北京时间 11-28 02:00 收盘')
  assert.equal(usNextSpecialLine({ date: '2026-11-26', open: false }, early), '美东 11-27 · 13:00 提前收盘（感恩节次日）')
  assert.equal(usNextSpecialLine({ date: '2026-11-19', open: true }, early), '', '8 天以后的不占时段条')
  assert.equal(usNextSpecialText(undefined), '')
  assert.equal(usNextSpecialLine(today, undefined), '')
})

const candle = (over = {}) => ({
  date: '2026-12-18', open: 664.88, high: 678, low: 663.33, close: 677.9, volume: 1, direction: 'bull', bodyPct: 89.4, upperWickPct: 1, lowerWickPct: 9,
  closePosPct: 100, rangeAtr: 1, rangePct: 2.2, changePct: 1.57, gapPct: 0, prevHigh: 667.68, prevLow: 660, closedAbovePrevHigh: true, closedBelowPrevLow: false,
  pattern: 'NONE', relVol: 1.13, ...over,
})
const reading = (over = {}) => ({ candle: candle(), recent: { candles: [], bull: 3, bear: 2, flat: 0, unknown: 0, changePct: 5.83 }, ...over })

test('v5 W4: the four readbar cards (design 04) only use readbar API fields and drop what is missing', () => {
  const cards = usReadbarCards(reading())
  assert.deepEqual(cards.map((c) => [c.key, c.label, c.value, c.tone]), [
    ['shape', '形态与实体', '阳线 · 实体 89%', 'up'],
    ['volume', '量比（较 20 日均量）', '1.13 倍', ''],
    ['level', '关键位', '收破前高 667.68', 'up'],
    ['recent', '近 5 日', '3 阳 2 阴 · +5.83%', 'up'],
  ])
  assert.equal(usReadbarCards(reading({ candle: candle({ pattern: 'BULLISH_ENGULFING' }) }))[0].value, '阳包阴 · 实体 89%', 'pattern names use the backend label map')
  const sparse = usReadbarCards(reading({
    candle: candle({ direction: undefined, relVol: null, closedAbovePrevHigh: null, closedBelowPrevLow: null }),
    recent: { candles: [], bull: 0, bear: 0, flat: 0, unknown: 2, changePct: null },
  }))
  assert.deepEqual(sparse, [], 'no fake cards when the API has no values')
  assert.equal(usReadbarCards(reading({ candle: candle({ closedAbovePrevHigh: false, closedBelowPrevLow: true }) }))[2].value, '收破前低 660.00')
  assert.equal(usReadbarCards(reading({ candle: candle({ closedAbovePrevHigh: false }) }))[2].value, '收在前一日高低之间')
  assert.deepEqual(usReadbarCards(null), [])
})

test('v5 W4: plugin state, bottom tabs and live topics', () => {
  assert.equal(usReady({ state: 'ready', available: false }), true, 'ready without a quote still shows the terminal (quoteError in the head)')
  assert.equal(usReady({ state: 'plugin_missing', available: false }), false)
  assert.equal(usReady({ state: 'something-new' }), false)
  assert.equal(usReady(null), false)
  // 下方页签的解析与回退见 ui/bottomTabsModel.test.mjs（v8-G2）
  assert.equal(usQuoteTopics('QQQ', ['QQQ', 'SPY'], ['SPX']), 'us:quote:QQQ,us:quote:SPY,us:quote:SPX')
})

test('switching codes shows the new security at once: nothing of the previous one leaks into the interim status', () => {
  const prev = {
    kind: 'us', code: 'AAPL', market: 'US', state: 'ready', available: true, source: 'us-market', watched: true, quote: quote({ symbol: 'AAPL' }), quoteError: '旧的错误',
    security: { code: 'AAPL', name: '苹果', nameEn: 'Apple Inc.', type: 'stock' }, rules: { name: '美股' }, today: { date: '2026-12-18', open: true },
  }
  const qqq = pendingUSStatus(prev, 'QQQ')
  assert.equal(qqq.code, 'QQQ')
  assert.deepEqual(qqq.security, { code: 'QQQ', name: '纳指100ETF', nameEn: '', type: 'etf' })
  assert.equal(usResearchSkip(qqq.security.type), true, 'an ETF has no 财务 tab from the first frame')
  assert.deepEqual([qqq.quote, qqq.watched, qqq.quoteError], [undefined, undefined, undefined])
  assert.deepEqual([qqq.rules, qqq.today, qqq.source, usReady(qqq)], [prev.rules, prev.today, 'us-market', true], 'market-wide parts stay, the three columns stay mounted')
  assert.equal(pendingUSStatus(prev, 'SPX').security.type, 'index')
  assert.equal(pendingUSStatus(prev, 'MSFT').security, undefined, 'unknown type is not guessed from the previous security')
  assert.equal(pendingUSStatus(prev, 'MSFT', new Error('网络断了')).quoteError, '网络断了')
})

test('休市时写下一个开市日和北京时间的开盘时刻，开市的日子不写', () => {
  const xmas = { date: '2026-12-25', open: false, reason: '圣诞节' }
  const monday = { date: '2026-12-28', open: true, openAt: '2026-12-28 22:30', closeAt: '2026-12-29 05:00' }
  assert.equal(usNextOpenLine(xmas, monday), '美东 12-28（周一）· 北京 12-28 22:30 开盘')
  assert.equal(usNextOpenLine({ date: '2026-12-26', open: false }, monday), '美东 12-28（周一）· 北京 12-28 22:30 开盘', '普通周末也写')
  assert.equal(usNextOpenLine({ date: '2026-11-26', open: false }, { date: '2026-11-27', open: true, earlyClose: '13:00', openAt: '2026-11-27 22:30' }), '美东 11-27（周五）· 北京 11-27 22:30 开盘 · 13:00 提前收盘')
  assert.equal(usNextOpenLine({ date: '2026-12-24', open: true }, monday), '')
  assert.equal(usNextOpenLine(xmas, undefined), '')
})
