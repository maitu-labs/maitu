import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

// 盘中实测回归：Lightweight Charts 的 fixRightEdge / fitContent 只按有值的点算右边界，
// 开盘不久的分时会被挤到最右侧一小段（全天空白槽被忽略）。分时图必须显式把可见范围设成全部分钟槽。
test('time-share chart pins the visible range to all session slots instead of fitting to data', () => {
  const src = readFileSync(new URL('./TimeShareChart.tsx', import.meta.url), 'utf8')
  assert.equal(/fix(Right|Left)Edge\s*:/.test(src), false, 'edge locks clamp the axis to the last real point')
  assert.equal(src.includes('fitContent()'), false, 'fitContent ignores trailing whitespace slots')
  assert.match(src, /setVisibleLogicalRange\(\{ from: 0, to: Math\.max\(1, slots\.length - 1\) \}\)/)
})

test('v5 W11: the right-axis note lives in an ⓘ (L1), only estimate notes stay in the legend', () => {
  const src = readFileSync(new URL('./TimeShareChart.tsx', import.meta.url), 'utf8')
  assert.doesNotMatch(src, /<span className="note">右轴/, 'no resident axis note')
  assert.match(src, /<HoverTip tip=\{`右轴是相对/)
  assert.match(src, /aria-label="坐标轴说明"/)
})

test('a new snapshot time refreshes the canvas crosshair label together with the legend', () => {
  const src = readFileSync(new URL('./TimeShareChart.tsx', import.meta.url), 'utf8')
  assert.match(src, /setLegend\(legendRef\.current\(hoverRef\.current\)\)\s+priceRef\.current\?\.applyOptions\(\{\}\)\s+\}, \[slotLabel\]\)/)
})

// 图表库默认每个槽至少 0.5 像素，五日 1200 个槽（加密单日 1440 个）在手机上放不下，会被截成最近两天。
test('五日和加密单日在手机宽度也放得下全部分钟槽', () => {
  const src = readFileSync(new URL('./TimeShareChart.tsx', import.meta.url), 'utf8')
  const spacing = Number(src.match(/minBarSpacing: ([\d.]+)/)?.[1] ?? 0.5)
  assert.ok(spacing * 1440 <= 200, `每槽至少 ${spacing} 像素，1440 个槽要 ${spacing * 1440} 像素`)
})

test('量区间只挂看盘分时和五日，历史浮卡保留换日键；闲置时不常驻结果或画布', () => {
  const read = path => readFileSync(new URL(path, import.meta.url), 'utf8')
  const panel = read('../pages/watch/ChartPanel.tsx')
  assert.equal(panel.match(/<TimeShareChart [^>]*range=/g)?.length, 2)
  assert.match(panel, /period === 'ts' \|\| period === '5d'[\s\S]*?aria-pressed=\{rangeOn\}[\s\S]*?>量区间<\/button>/)
  assert.doesNotMatch(read('./DayMinuteCard.tsx'), /<TimeShareChart [^>]*range=|MinuteRange/)
  assert.match(read('./TimeShareChart.tsx'), /range && measure[\s\S]*?\? <MinuteRange[\s\S]*?: <StableLegend/)
  assert.doesNotMatch(read('./TimeShareChart.tsx'), /点此量区间|w-range-start/)
  assert.doesNotMatch(read('./MinuteRange.tsx'), /api\.|useMinuteFeed|fetch\(/)
})
