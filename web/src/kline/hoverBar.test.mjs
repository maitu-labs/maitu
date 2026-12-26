import assert from 'node:assert/strict'
import test from 'node:test'
import {
  amountText, axisMarks, dateLabel, direction, hoverBarAt, hoverRows, infoBoxSide, signedPctText, signedPriceText,
  timeShareRows, volText, volumeText,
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
  const marks = axisMarks({ high: 87.9, low: 84.1, close: 85.13 }, 2)
  assert.deepEqual(marks.map((m) => [m.key, m.price, m.tag]), [['high', 87.9, '高'], ['low', 84.1, '低']])
  // 靠得很近也两个都标（错位交给图表库），不丢掉低价
  assert.equal(axisMarks({ high: 10.2, low: 10.19, close: 10.195 }, 2).length, 2)
})

test('axisMarks: a flat bar (same price at display precision) merges into one label', () => {
  assert.deepEqual(axisMarks({ high: 10.001, low: 10.004, close: 10 }, 2).map((m) => [m.key, m.tag]), [['high', '高=低']])
  assert.equal(axisMarks({ high: 10.001, low: 10.004, close: 10 }, 3).length, 2)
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

// 历史分时卡片：指数的量柱是成交额（万元），加密是币数；不传 volume 时仍是 A 股的“手”。
test('timeShareRows: optional volume scale for index amount and crypto coins', () => {
  const idx = timeShareRows({ price: 3500, vol: 2.9e9, base: 3577.62 }, 2, { scale: 1e-4, unit: '万元', label: '成交额' }, '点位')
  assert.deepEqual(idx.map(row => row.label), ['点位', '涨跌', '涨跌幅', '成交额'])
  assert.deepEqual(idx.at(-1), { label: '成交额', value: '290,000 万元' })
  const btc = timeShareRows({ price: 90000, avg: 89900, vol: 12.3456, base: 89000 }, 2, { scale: 1, unit: 'BTC', label: '量' })
  assert.deepEqual(btc.at(-1), { label: '成交量', value: '12.3 BTC' })
  assert.equal(volText(52.00000000000001), '52')
  assert.equal(volText(0.012345), '0.0123')
  assert.equal(volText(Number.NaN), '—')
})

test('hoverBarAt uses the prevClose column when given: an ex-dividend day in unadjusted mode shows the real +1%, not −9%', async () => {
  const { prevCloseColumn } = await import('../pages/watch/liveModel.ts')
  // 不复权收盘 100 → 91（每股分红后除权）；后复权价 200 → 202，实际涨 1%
  const close = [100, 91]
  const prevClose = prevCloseColumn(close, [200, 202])
  near(prevClose[1], 91 / 1.01)
  const withCol = hoverBarAt({ dates: ['2026-06-19', '2026-06-22'], close, open: [99, 90.5], high: [101, 92], low: [98, 90], prevClose }, 1)
  assert.equal(signedPctText(withCol.pct), '+1.00%')
  near(withCol.amplitude, (92 - 90) / (91 / 1.01))
  const rows = hoverRows(withCol, 2)
  assert.equal(rows.find((r) => r.label === '涨跌幅').value, '+1.00%')
  assert.equal(rows.find((r) => r.label === '涨跌幅').tone, 'up')
  // 没有前收列时退回上一根收盘（原来的错数）
  assert.equal(signedPctText(hoverBarAt({ dates: ['a', 'b'], close }, 1).pct), '−9.00%')
  // 前收列里这一根算不出（复权价缺失）：涨跌、涨跌幅、振幅都是“—”，不给错数
  const missing = hoverBarAt({ dates: ['a', 'b'], close, high: [101, 92], low: [98, 90], open: [99, 90.5], prevClose: [null, null] }, 1)
  assert.equal(missing.change, null)
  assert.equal(missing.pct, null)
  assert.equal(missing.amplitude, null)
})

test('hoverRows calls the live last bar 现价 instead of 收盘', () => {
  const b = hoverBarAt(data, 1)
  assert.ok(hoverRows(b, 2, { live: true }).some((r) => r.label === '现价'))
  assert.ok(!hoverRows(b, 2, { live: true }).some((r) => r.label === '收盘'))
  assert.ok(hoverRows(b, 2).some((r) => r.label === '收盘'))
})
