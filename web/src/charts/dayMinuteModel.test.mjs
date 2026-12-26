import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import {
  baseAssetOf, bigNumber, cardPosition, minuteChartDays, minuteDayHeader, minuteDayNotes, minuteDayVolume, neighborDate, utcDaySlots, weekdayLabel,
} from './dayMinuteModel.ts'

test('指数分时排除校准与快照带来的伪均价，不改源数据、量柱和个股均价', () => {
  const days = [{ date: '2026-12-25', preClose: 3583.72, points: [
    { i: 0, price: 3557.74, avg: 3486.37, vol: 5486220000 },
    { i: 1, price: 3558, avg: 3558, vol: 10000 },
  ] }]
  const result = minuteChartDays(days, true)
  assert.deepEqual(result[0].points, days[0].points.map(p => ({ ...p, avg: 0 })))
  assert.equal(days[0].points[0].avg, 3486.37)
  assert.equal(minuteChartDays(days, false), days)
})

const cnDay = {
  market: 'cn', kind: 'stock', code: '600519', date: '2025-12-19', available: true, session: 'cn', source: 'tdx',
  preClose: 1407.04, preCloseNote: '除权除息日：昨收为除权参考价',
  open: 1410, high: 1412.45, low: 1401.01, close: 1410, change: 2.96, changePct: 0.2104, amplitude: 0.813,
  volume: 2650868, amount: 3733028352, hasAvg: true, volKind: 'shares', points: [],
}

test('weekdayLabel reads the calendar day regardless of the local time zone', () => {
  assert.equal(weekdayLabel('2026-12-21'), '周一')
  assert.equal(weekdayLabel('2025-12-19'), '周五')
  assert.equal(weekdayLabel('bad'), '')
})

test('utcDaySlots: 1440 minute opens of the UTC day (index i ↔ backend point i)', () => {
  const slots = utcDaySlots('2026-11-20')
  assert.equal(slots.length, 1440)
  assert.equal(slots[0], Date.UTC(2026, 10, 20) / 1000)
  assert.equal(slots[1439] - slots[0], 1439 * 60)
})

test('header: OHLC toned against the real pre close, change, amplitude, volume in lots and amount', () => {
  const cells = minuteDayHeader(cnDay, 2)
  const get = (label) => cells.find((c) => c.label === label)
  assert.deepEqual(cells.map((c) => c.label), ['开', '高', '低', '收', '涨跌', '涨跌幅', '振幅', '成交量', '成交额'])
  assert.equal(get('开').tone, 'up')
  assert.equal(get('低').tone, 'down')
  assert.equal(get('涨跌').value, '+2.96')
  assert.equal(get('涨跌幅').value, '+0.21%')
  assert.equal(get('振幅').value, '0.81%')
  assert.equal(get('成交量').value, '2.65 万手')
  assert.equal(get('成交额').value, '37.33 亿元')
  // 没有昨收时不写涨跌
  assert.deepEqual(minuteDayHeader({ ...cnDay, preClose: 0 }, 2).map((c) => c.label), ['开', '高', '低', '收', '成交量', '成交额'])
  // 指数只写成交额（量柱也是成交额）
  assert.equal(minuteDayHeader({ ...cnDay, kind: 'index', volKind: 'amount', hasAvg: false }, 2).some((c) => c.label === '成交量'), false)
  // 加密：成交量带币种
  const crypto = minuteDayHeader({ ...cnDay, market: 'crypto', volKind: 'base', volume: 12345.6, amount: 1.2e9 }, 2, 'BTC')
  assert.equal(crypto.find((c) => c.label === '成交量').value, '1.23 万 BTC')
})

test('volume scale for the chart: A-share default, index amount in 万元, crypto base coins', () => {
  assert.equal(minuteDayVolume({ volKind: 'shares' }), undefined)
  assert.deepEqual(minuteDayVolume({ volKind: 'amount' }), { scale: 1e-4, unit: '万元', label: '成交额' })
  assert.deepEqual(minuteDayVolume({ volKind: 'base' }, 'ETH'), { scale: 1, unit: 'ETH', label: '量' })
  assert.equal(baseAssetOf('BTCUSDT'), 'BTC')
  assert.equal(baseAssetOf('SOLFDUSD'), 'SOL')
  assert.equal(bigNumber(0), '—')
  assert.equal(bigNumber(12.345), '12.3')
})

test('cardPosition stays near the click and inside the viewport', () => {
  const size = { w: 620, h: 430 }, vp = { w: 1440, h: 900 }
  assert.deepEqual(cardPosition({ x: 100, y: 100 }, size, vp), { left: 112, top: 112 })
  // 右下放不下：翻到左上
  assert.deepEqual(cardPosition({ x: 1300, y: 800 }, size, vp), { left: 1300 - 12 - 620, top: 800 - 12 - 430 })
  // 视口比卡片还小：贴左上边
  assert.deepEqual(cardPosition({ x: 300, y: 300 }, size, { w: 500, h: 400 }), { left: 8, top: 8 })
})

test('neighborDate steps through the K-line dates and stops at the ends', () => {
  const dates = ['2026-12-17', '2026-12-18', '2026-12-21']
  assert.equal(neighborDate(dates, '2026-12-18', -1), '2026-12-17')
  assert.equal(neighborDate(dates, '2026-12-18', 1), '2026-12-21')
  assert.equal(neighborDate(dates, '2026-12-21', 1), null)
  assert.equal(neighborDate(dates, '2026-12-01', 1), null)
})

test('notes explain unadjusted prices, ex-rights pre close, index volume and the source', () => {
  const notes = minuteDayNotes({ ...cnDay, cached: true })
  assert.match(notes[0], /不复权/)
  assert.ok(notes.includes('除权除息日：昨收为除权参考价'))
  assert.ok(notes.includes('数据：通达信（本地缓存）'))
  assert.ok(minuteDayNotes({ ...cnDay, hasAvg: false, preCloseNote: undefined }).some((n) => n.includes('指数不画均价线')))
  assert.match(minuteDayNotes({ ...cnDay, market: 'crypto', source: 'binance' }).join(' '), /UTC 日.*VWAP.*币安/)
})

// 卡片只在 TradingView 渲染器的日 K 上由双击 / Enter 打开；不改它的悬停与坐标逻辑（只读订阅 dblclick）。
test('LwcKline exposes onBarActivate via a read-only dblclick subscription and Enter on the focused chart', () => {
  const src = readFileSync(new URL('../kline/LwcKline.tsx', import.meta.url), 'utf8')
  assert.match(src, /chart\.subscribeDblClick\(onDblClick\)/)
  assert.match(src, /chart\.unsubscribeDblClick\(onDblClick\)/)
  assert.match(src, /if \(!cb \|\| d\.times/, 'minute charts (with times) never open the card')
  assert.match(src, /e\.key !== 'Enter'/)
})

test('the card closes on Esc and outside pointer down, and never renders an empty chart for unavailable days', () => {
  const src = readFileSync(new URL('./DayMinuteCard.tsx', import.meta.url), 'utf8')
  assert.match(src, /e\.key === 'Escape'/)
  assert.match(src, /addEventListener\('pointerdown'/)
  assert.match(src, /!data\.available/)
  assert.match(src, /createPortal\(/)
})

// 当日实时分时：指数的量柱是成交额（后端已换成元），按万元显示并写“成交额”；个股、基金仍按手（不传，用图表默认）。
test('the live time-share panel shows index volume as amount, stocks keep lots', async () => {
  const { INDEX_AMOUNT_VOLUME } = await import('./dayMinuteModel.ts')
  assert.deepEqual(INDEX_AMOUNT_VOLUME, { scale: 1e-4, unit: '万元', label: '成交额' })
  const src = readFileSync(new URL('../pages/watch/ChartPanel.tsx', import.meta.url), 'utf8')
  assert.match(src, /volume=\{sec\.kind === 'index' \? INDEX_AMOUNT_VOLUME : undefined\}/)
})

// 按住 ← / → 连续换日时防抖：打开时立刻取，之后 150–200ms 内只取停下来的那一天。
test('the card debounces day switching but loads the first day at once', () => {
  const src = readFileSync(new URL('./DayMinuteCard.tsx', import.meta.url), 'utf8')
  const ms = Number(/const NAV_DEBOUNCE_MS = (\d+)/.exec(src)?.[1])
  assert.ok(ms >= 150 && ms <= 200, `debounce ${ms}ms`)
  assert.match(src, /setTimeout\(run, loadedOnce\.current \? NAV_DEBOUNCE_MS : 0\)/)
  assert.match(src, /clearTimeout\(timer\)/)
})

// 美股：美东常规时段（提前收盘日只到 13:00）、北京时间对照、量按股、未按拆股调整的说明。
test('US day: session slots, ET / Beijing span, shares and split notes', async () => {
  const { usSessionSlots, usSessionText, minuteDayHeader, minuteDayNotes, minuteDayVolume, US_SHARE_VOLUME } = await import('./dayMinuteModel.ts')
  const winterOpen = Date.UTC(2026, 10, 20, 14, 30) / 1000 // 2026-11-20 09:30 EST
  const slots = usSessionSlots({ sessionOpen: winterOpen, slots: 390 })
  assert.equal(slots.length, 390)
  assert.equal(slots[0], winterOpen + 60)
  assert.equal(slots[389], winterOpen + 390 * 60)
  assert.equal(usSessionText({ sessionOpen: winterOpen, slots: 390, tzOffset: -18000 }), '美东 09:30–16:00（北京时间 22:30–次日 05:00）')
  const summerOpen = Date.UTC(2026, 5, 12, 13, 30) / 1000 // 2026-06-12 09:30 EDT
  assert.equal(usSessionText({ sessionOpen: summerOpen, slots: 390, tzOffset: -14400 }), '美东 09:30–16:00（北京时间 21:30–次日 04:00）')
  const earlyOpen = Date.UTC(2026, 10, 27, 14, 30) / 1000 // 感恩节次日 13:00 收盘
  assert.equal(usSessionText({ sessionOpen: earlyOpen, slots: 210, tzOffset: -18000 }), '美东 09:30–13:00（北京时间 22:30–次日 02:00）')
  assert.equal(usSessionText({}), '')
  const us = {
    market: 'us', kind: 'us', code: 'KLAC', date: '2026-06-12', available: true, session: 'us', source: 'tdx-ex', sessionOpen: summerOpen, slots: 390, tzOffset: -14400,
    preClose: 241.164, preCloseNote: '拆股当天：昨收按拆股比例折算（1 拆 10）', open: 245, high: 256, low: 244, close: 254.54, change: 13.376, changePct: 5.546, amplitude: 4.98,
    volume: 10069200, amount: 2.5e9, hasAvg: true, volKind: 'shares', points: [],
  }
  const cells = minuteDayHeader(us, 2)
  assert.equal(cells.find((c) => c.label === '成交量').value, '1006.92 万股')
  assert.equal(cells.find((c) => c.label === '成交额').value, '25.00 亿美元')
  assert.equal(minuteDayVolume(us), US_SHARE_VOLUME)
  const notes = minuteDayNotes(us)
  assert.equal(notes[0], '美东 09:30–16:00（北京时间 21:30–次日 04:00）')
  assert.ok(!notes.some((n) => n.includes('实际成交价')), 'no scale note unless a split happened after this day')
  assert.ok(minuteDayNotes({ ...us, priceNote: '分时为当时的实际成交价；这一天之后发生过拆股，与按拆股前复权的日 K 刻度不同' }).some((n) => n.includes('刻度不同')))
  assert.ok(notes.includes('拆股当天：昨收按拆股比例折算（1 拆 10）'))
  assert.ok(notes.includes('数据：通达信扩展行情'))
  assert.ok(minuteDayNotes({ ...us, hasAvg: false }).includes('指数不画均价线与量柱'))
})

test('the US daily chart opens the day card through LwcKline without touching USTerminal', () => {
  const charts = readFileSync(new URL('../pages/us/USCharts.tsx', import.meta.url), 'utf8')
  assert.match(charts, /onBarActivate=\{day\.open\}/)
  const glue = readFileSync(new URL('../pages/us/USDayMinute.tsx', import.meta.url), 'utf8')
  assert.match(glue, /api\.usMinuteDay\(code, date, signal, retry\)/)
  assert.match(glue, /loadingText="正在依次尝试几台行情主站/)
  assert.match(glue, /datePrefix="美东"/)
})
