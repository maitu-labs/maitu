import assert from 'node:assert/strict'
import test from 'node:test'
import { initialVisibleFrom, klineTooltipPrice, klineTooltipVol, klineVisibleRange, knownVolume, tradeFocusBounds } from './kline.ts'

test('initialVisibleFrom shows the latest 250 bars by default and a whole US 1-minute session when asked', () => {
  assert.equal(initialVisibleFrom(1000), 750)
  assert.equal(initialVisibleFrom(100), 0)
  // 美股 1 分钟常规时段 390 根：默认只显示后 250 根（北京时间 00:50 以后），整段显示从 0 开始。
  assert.equal(initialVisibleFrom(390), 140)
  assert.equal(initialVisibleFrom(390, 390), 0)
})

test('knownVolume hides the volume of a live bar built from price ticks', () => {
  assert.equal(knownVolume(12.5), 12.5)
  assert.equal(knownVolume(0), 0)
  assert.equal(knownVolume(Number.NaN), null)
})

test('tradeFocusBounds returns inclusive dates and handles missing ranges', () => {
  const data = { dates: ['2026-01-01', '2026-01-02', '2026-01-03'], tradeFocus: { from: '2026-01-02', to: '2026-01-03', open: false } }
  assert.deepEqual(tradeFocusBounds(data), { first: 1, last: 2 })
  assert.equal(tradeFocusBounds({ dates: data.dates, tradeFocus: { from: '2027-01-01', to: '2027-01-02', open: false } }), undefined)
})

test('klineVisibleRange tolerates unset option and missing dataZoom', () => {
  const dates = ['2026-01-01', '2026-01-02', '2026-01-03']
  assert.equal(klineVisibleRange(undefined, dates), null)
  assert.equal(klineVisibleRange(null, dates), null)
  assert.equal(klineVisibleRange({}, dates), null)
  assert.equal(klineVisibleRange({ dataZoom: [] }, dates), null)
  assert.equal(klineVisibleRange({ dataZoom: [{ start: 0, end: 100 }] }, dates), null)
  assert.equal(klineVisibleRange({ dataZoom: [{ startValue: 0, endValue: 2 }] }, []), null)
})

test('klineVisibleRange maps zoom values to clamped date bounds', () => {
  const dates = ['2026-01-01', '2026-01-02', '2026-01-03']
  assert.deepEqual(klineVisibleRange({ dataZoom: [{ startValue: 0, endValue: 2 }] }, dates), { from: '2026-01-01', to: '2026-01-03' })
  assert.deepEqual(klineVisibleRange({ dataZoom: [{ startValue: -5, endValue: 99 }] }, dates), { from: '2026-01-01', to: '2026-01-03' })
  assert.deepEqual(klineVisibleRange({ dataZoom: [{ startValue: 1.2, endValue: 1.8 }] }, dates), { from: '2026-01-02', to: '2026-01-03' })
  assert.equal(klineVisibleRange({ dataZoom: [{ startValue: 2, endValue: 1 }] }, dates), null)
})

test('klineTooltipPrice formats prices at symbol precision and maps candlestick arrays', () => {
  assert.equal(klineTooltipPrice(5.301109829789465, 2), '5.30')
  assert.equal(klineTooltipPrice(59525.812345, 2), '59525.81')
  assert.equal(klineTooltipPrice(0.000123456789, 6), '0.000123')
  assert.equal(klineTooltipPrice([5.301109829789465, 5.4, null, 5.2], 2), '5.30  5.40  —  5.20')
  assert.equal(klineTooltipPrice(null, 2), '—')
  assert.equal(klineTooltipPrice('-', 2), '—')
})

test('klineTooltipVol follows the fmtVol convention with and without unit', () => {
  assert.equal(klineTooltipVol(123456789), '1.23 亿股')
  assert.equal(klineTooltipVol(53000), '5 万股')
  assert.equal(klineTooltipVol(12345.678, 'BTC'), '12346 BTC')
  assert.equal(klineTooltipVol(0.123456789, 'BTC'), '0.1235 BTC')
  assert.equal(klineTooltipVol(null, 'BTC'), '—')
})

test('klineUpdateMode: live bar updates in place, a new bar appends, anything else resets', async () => {
  const { klineUpdateMode } = await import('./kline.ts')
  const shape = (n, first, last, beforeLast, extra = 'MA5') => ({ n, first, last, beforeLast, extra, data: { dates: [..."abcd"].slice(0, n), close: [1, 2, 3, 4].slice(0, n), lines: [] } })
  const prev = shape(3, 'a', 'c', 'b')
  assert.equal(klineUpdateMode(null, prev), 'full')
  assert.equal(klineUpdateMode(prev, shape(3, 'a', 'c', 'b')), 'last')
  assert.equal(klineUpdateMode(prev, shape(4, 'a', 'd', 'c')), 'append')
  assert.equal(klineUpdateMode(prev, shape(5, 'z', 'c', 'b')), 'full', 'older history loaded on the left')
  assert.equal(klineUpdateMode(prev, shape(3, 'a', 'c', 'b', 'MA5,MA20')), 'full', 'indicator set changed')
  assert.equal(klineUpdateMode(prev, shape(4, 'a', 'e', 'd')), 'full', 'gap: more than one new bar')
  assert.equal(klineUpdateMode(prev, shape(3, 'a', 'd', 'c')), 'full', 'window shifted')
  assert.equal(klineUpdateMode(shape(0, '', '', ''), shape(1, 'a', 'a', '')), 'full')
})

test('history corrections force a redraw even if timestamps match, live updates stay incremental', async () => {
  const { klineUpdateMode } = await import('./kline.ts')
  const shape = (close, patch = {}) => ({
    n: close.length, first: '1', last: String(close.length), beforeLast: String(close.length - 1), extra: 'MA',
    data: { dates: close.map((_, i) => String(i + 1)), close, lines: [{ name: 'MA', data: close }], volume: close, ...patch },
  })
  const old = shape([10, 11])
  assert.equal(klineUpdateMode(old, shape([10, 12, 13])), 'full')
  assert.equal(klineUpdateMode(old, shape([10, 11], { volume: [20, 11] })), 'full')
  assert.equal(klineUpdateMode(old, shape([10, 11], { lines: [{ name: 'MA', data: [9, 11] }] })), 'full')
  assert.equal(klineUpdateMode(old, shape([10, 13])), 'last')
  assert.equal(klineUpdateMode(old, shape([10, 11, 12])), 'append')
})
