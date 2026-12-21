import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import {
  baseAssetOf, bigNumber, cardPosition, minuteDayHeader, minuteDayNotes, minuteDayVolume, neighborDate, utcDaySlots, weekdayLabel,
} from './dayMinuteModel.ts'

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
