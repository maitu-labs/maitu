import assert from 'node:assert/strict'
import test from 'node:test'
import {
  amountText, axisMarks, dateLabel, direction, hoverBarAt, hoverRows, infoBoxSide, nudgeLabel, signedPctText, signedPriceText,
  timeShareRows, volumeText,
} from './hoverBar.ts'

const near = (a, b, eps = 1e-9) => assert.ok(Math.abs(a - b) < eps, `${a} ≈ ${b}`)

const data = {
  dates: ['2026-12-07', '2026-12-08', '2026-12-09'],
  open: [80, 86, 85.5], high: [86.4, 87.9, 86], low: [79.5, 84.1, 85], close: [86, 85.13, 85.5],
  volume: [1.2e7, 9.8e6, null], amount: [1.0e9, 8.4e8, null],
}

test('hoverBarAt: change, pct and amplitude are measured against the previous bar close', () => {
  const b = hoverBarAt(data, 1)
  assert.equal(b.date, '2026-12-08')
  assert.equal(b.prevClose, 86)
  near(b.change, -0.87)
  near(b.pct, 85.13 / 86 - 1)
  near(b.amplitude, (87.9 - 84.1) / 86)
  assert.equal(b.volume, 9.8e6)
  assert.equal(b.amount, 8.4e8)
})

test('hoverBarAt: the first loaded bar has no previous close, so change, pct and amplitude stay empty (open is not substituted)', () => {
  const b = hoverBarAt(data, 0)
  assert.equal(b.prevClose, null)
  assert.equal(b.change, null)
  assert.equal(b.pct, null)
  assert.equal(b.amplitude, null)
  assert.equal(b.high, 86.4)
})

test('hoverBarAt: close-only bars and line charts carry no open/high/low, volume or amplitude', () => {
  const b = hoverBarAt({ ...data, closeOnly: [false, true, false] }, 1)
  assert.equal(b.open, null)
  assert.equal(b.high, null)
  assert.equal(b.low, null)
  assert.equal(b.amplitude, null)
  assert.equal(b.volume, null)
  near(b.pct, 85.13 / 86 - 1)
  const line = hoverBarAt({ dates: data.dates, close: data.close, open: null, high: null, low: null, volume: null }, 2)
  assert.equal(line.high, null)
  assert.equal(line.volume, null)
  near(line.change, 0.37)
  assert.equal(hoverBarAt(data, 5), null)
  assert.equal(hoverBarAt(data, -1), null)
})

test('hoverBarAt: missing (null / NaN) volume and amount become null instead of 0', () => {
  const b = hoverBarAt(data, 2)
  assert.equal(b.volume, null)
  assert.equal(b.amount, null)
  assert.equal(hoverBarAt({ ...data, volume: [1, Number.NaN, 1] }, 1).volume, null)
})

test('axisMarks: high and low go on the axis; open and close stay in the info box', () => {
  const marks = axisMarks({ high: 87.9, low: 84.1, close: 85.13 }, 2, (p) => (90 - p) * 20)
  assert.deepEqual(marks.map((m) => [m.key, m.price, m.tag]), [['high', 87.9, '高'], ['low', 84.1, '低']])
})

test('axisMarks: a flat bar or labels closer than one label height merge into one', () => {
  assert.deepEqual(axisMarks({ high: 10.001, low: 10.004, close: 10 }, 2).map((m) => m.tag), ['高=低'])
  const merged = axisMarks({ high: 10.2, low: 10.1, close: 10.15 }, 2, (p) => (11 - p) * 100) // 10 px apart
  assert.equal(merged.length, 1)
  assert.equal(merged[0].tag, '高/低')
  assert.equal(merged[0].price, 10.2)
  assert.equal(axisMarks({ high: 10.2, low: 10.1, close: 10.15 }, 2, (p) => (11 - p) * 400).length, 2) // 40 px apart
  // 坐标暂时算不出（不在可见价位范围）时不合并
  assert.equal(axisMarks({ high: 10.2, low: 10.1, close: 10.15 }, 2, () => null).length, 2)
})

test('axisMarks: close-only bars and line charts mark the close only', () => {
  assert.deepEqual(axisMarks({ high: null, low: null, close: 12.3 }, 2), [{ key: 'close', price: 12.3, tag: '收' }])
})

test('infoBoxSide keeps the box on the other half from the mouse', () => {
  assert.equal(infoBoxSide(100, 800), 'right')
  assert.equal(infoBoxSide(399, 800), 'right')
  assert.equal(infoBoxSide(400, 800), 'left')
  assert.equal(infoBoxSide(790, 800), 'left')
  assert.equal(infoBoxSide(10, 0), 'left')
})

test('nudgeLabel moves a label out from under the crosshair label, away from it, and flips at the edges', () => {
  assert.equal(nudgeLabel(100, 200, 19, 10, 300), 100)
  assert.equal(nudgeLabel(100, null, 19, 10, 300), 100)
  assert.equal(nudgeLabel(195, 200, 19, 10, 300), 181)
  assert.equal(nudgeLabel(205, 200, 19, 10, 300), 219)
  assert.equal(nudgeLabel(15, 20, 19, 10, 300), 39, 'no room above: go below')
  assert.equal(nudgeLabel(295, 290, 19, 10, 300), 271, 'no room below: go above')
})

test('direction colours prices against the previous close', () => {
  assert.equal(direction(10, 9), 'up')
  assert.equal(direction(8, 9), 'down')
  assert.equal(direction(9, 9), 'flat')
  assert.equal(direction(9, null), 'flat')
})

test('signed text helpers: minus sign, no negative zero', () => {
  assert.equal(signedPctText(0.0123), '+1.23%')
  assert.equal(signedPctText(-0.004), '−0.40%')
  assert.equal(signedPctText(-0.00001), '0.00%')
  assert.equal(signedPctText(null), '—')
  assert.equal(signedPriceText(-0.87, 2), '−0.87')
  assert.equal(signedPriceText(0.001, 2), '0.00')
  assert.equal(signedPriceText(1.5, 3), '+1.500')
})

test('volumeText and amountText follow shares / currency units', () => {
  assert.equal(volumeText(123456789), '1.23 亿股')
  assert.equal(volumeText(9.8e6), '980 万股')
  assert.equal(volumeText(53000), '5.30 万股')
  assert.equal(volumeText(800), '800 股')
  assert.equal(volumeText(12.345678, 'BTC'), '12.35 BTC')
  assert.equal(volumeText(null), '—')
  assert.equal(amountText(8.4e8, '元'), '8.40 亿元')
  assert.equal(amountText(5.2e5, '美元'), '52.00 万美元')
  assert.equal(amountText(512, '元'), '512 元')
  assert.equal(amountText(null, '元'), '—')
})

test('dateLabel adds the weekday to daily dates and leaves minute labels alone', () => {
  assert.equal(dateLabel('2026-12-08'), '2026-12-08 周二')
  assert.equal(dateLabel('2026-12-08 10:31'), '2026-12-08 10:31')
})

test('hoverRows lists OHLC, change, pct, amplitude, volume and amount in that order', () => {
  const rows = hoverRows(hoverBarAt(data, 1), 2, { currency: '元' })
  assert.deepEqual(rows.map((r) => r.label), ['开盘', '最高', '最低', '收盘', '涨跌', '涨跌幅', '振幅', '成交量', '成交额'])
  assert.deepEqual(rows.map((r) => r.value), ['86.00', '87.90', '84.10', '85.13', '−0.87', '−1.01%', '4.42%', '980 万股', '8.40 亿元'])
  assert.deepEqual(rows.map((r) => r.tone), ['flat', 'up', 'down', 'down', 'down', 'down', undefined, undefined, undefined])
  // 没有成交额（美股、加密）时不显示这一行；只有收盘价的根只有收盘与涨跌
  assert.ok(!hoverRows(hoverBarAt({ ...data, amount: null }, 1), 2).some((r) => r.label === '成交额'))
  const closeOnly = hoverRows(hoverBarAt({ ...data, closeOnly: [false, true, false] }, 1), 2)
  assert.deepEqual(closeOnly.map((r) => r.label), ['收盘', '涨跌', '涨跌幅'])
})

test('timeShareRows: price, change against the base, average and volume in lots', () => {
  const rows = timeShareRows({ price: 10.5, avg: 10.4, vol: 123400, base: 10 }, 2)
  assert.deepEqual(rows.map((r) => [r.label, r.value]), [['价格', '10.50'], ['涨跌', '+0.50'], ['涨跌幅', '+5.00%'], ['均价', '10.40'], ['成交量', '1,234 手']])
  assert.deepEqual(timeShareRows({ price: 10.5, base: 0 }, 2).map((r) => r.value), ['10.50', '—', '—'])
})
