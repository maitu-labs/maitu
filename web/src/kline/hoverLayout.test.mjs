import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { barIndexByKey, extent, priceAxisTexts, volumeAxisTexts, widestNumber, widestStepped } from './hoverLayout.ts'

test('extent skips gaps and spans several columns', () => {
  assert.deepEqual(extent([null, 3, NaN], undefined, [-1, 9]), { min: -1, max: 9 })
  assert.equal(extent([null, NaN]), null)
  assert.equal(extent(), null)
})

test('widestNumber: no value in the column formats longer than the reserved text', () => {
  const cols = [[9.8, 100.12, 43], [-12.3, 9.8, null], [0.01, -0.5], [null, null]]
  for (const col of cols) {
    const reserved = widestNumber(col, 2)
    for (const v of col) assert.ok((v === null ? '—' : v.toFixed(2)).length <= reserved.length, `${v} fits ${reserved}`)
  }
  assert.equal(widestNumber([-12.3, 9.8], 2), '-12.30')
  assert.equal(widestNumber([], 2), '—')
})

test('widestStepped: the unit switch can make a bigger number shorter, so each step keeps its own widest text', () => {
  const shares = (x) => (x >= 1e8 ? `${(x / 1e8).toFixed(2)} 亿股` : `${(x / 1e4).toFixed(0)} 万股`)
  assert.equal(widestStepped([9999e4, 1.2e8, 5e4], shares, [1e8]), '9999 万股')
  const vols = [9999e4, 1.2e8, 12.5e8, 5594e4, 0]
  const reserved = widestStepped(vols, shares, [1e8])
  for (const v of vols) assert.ok(shares(v).length <= reserved.length)
  // 小数币量：零单独一档，不挡住很小的数（0.01230 比 0.000 长）
  assert.equal(widestStepped([0, 0.0123, 50], (v) => v.toPrecision(4), [Number.MIN_VALUE, 1e4]), '0.01230')
  assert.equal(widestStepped(null, shares, [1e8]), '')
})

test('priceAxisTexts covers the labels at the padded ends of the scale, including a negative low end', () => {
  assert.deepEqual(priceAxisTexts({ min: 30, max: 62.9 }, 2), ['00.00', '00.00'])
  // 高点 95 上方的留边会到 100 以上，光标标签多一位
  assert.deepEqual(priceAxisTexts({ min: 60, max: 95 }, 2), ['00.00', '000.00'])
  assert.deepEqual(priceAxisTexts({ min: 2, max: 62 }, 2), ['-00.00', '00.00'])
  assert.deepEqual(priceAxisTexts({ min: 60000, max: 90000 }, 0), ['00000', '00000'])
  assert.deepEqual(priceAxisTexts(null, 2), [])
})

test('volumeAxisTexts reserves the top unit and a negative three-digit label of the unit below (the pane bottom sits under zero)', () => {
  assert.deepEqual(volumeAxisTexts(98e6), ['000.00M', '-000.00K'])
  assert.deepEqual(volumeAxisTexts(1.2e6), ['0.00M', '-000.00K'])
  assert.deepEqual(volumeAxisTexts(98e6, 0), ['00.00M', '000.00K'], 'an axis without a cursor label needs no room for the minus sign')
  assert.deepEqual(volumeAxisTexts(300), ['000.00'])
  assert.deepEqual(volumeAxisTexts(0.4), ['0.00'])
  assert.deepEqual(volumeAxisTexts(0), [])
})

test('barIndexByKey maps the crosshair key back to the bar for daily and intraday data', () => {
  const daily = { dates: ['2026-12-10', '2026-12-11', '2026-12-18'] }
  assert.equal(barIndexByKey(daily, '2026-12-11'), 1)
  assert.equal(barIndexByKey(daily, '2026-12-12'), -1)
  assert.equal(barIndexByKey(daily, null), -1)
  const minute = { dates: ['a', 'b'], times: [1000, 1300], tz: 28800 }
  assert.equal(barIndexByKey(minute, String(1300 + 28800)), 1)
  assert.equal(barIndexByKey({ dates: ['a'], times: [1000] }, String(1000 + 28800)), 0)
})

test('both charts size the legend from the sizer and reserve the axis width, never from the hovered bar', () => {
  for (const file of ['./LwcKline.tsx', '../charts/TimeShareChart.tsx']) {
    const src = readFileSync(new URL(file, import.meta.url), 'utf8')
    assert.match(src, /<StableLegend /, file)
    assert.match(src, /reserveAxisWidth\(chart, 'right'/, file)
    assert.match(src, /frameCommitter</, file)
  }
  const css = readFileSync(new URL('../styles.css', import.meta.url), 'utf8')
  assert.match(css, /\.legend-stable > \.legend-stable-live \{ position: absolute; inset: 0; \}/)
})
