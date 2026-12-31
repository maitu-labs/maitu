import test from 'node:test'
import assert from 'node:assert/strict'
import { reviewPeriod, attributionDifference } from './reviewRange.ts'

const view = {
  cutoff: '2026-12-26', account: { cash: 100 },
  state: { equity: 135, curve: ['2026-11-26', '2026-12-01', '2026-12-17', '2026-12-22', '2026-12-25']
    .map((date, i) => ({ date, equity: [90, 99, 120, 125, 135][i] })) },
  bench: [100, 115, 120, 123, 132],
}

test('周末按本周一以前最后收盘算，月初同理，假期不假造交易日', () => {
  const w = reviewPeriod(view, 'week')
  assert.equal(w.baseDate, '2026-12-17')
  assert.equal(w.from, '2026-12-22')
  assert.equal(w.base, 120)
  assert.equal(w.ret, .125)
  assert.ok(Math.abs(w.excess - .025) < 1e-9)
  assert.deepEqual(w.bench, [120, 123, 132])
  assert.equal(w.curve.length, 3)
  const m = reviewPeriod(view, 'month')
  assert.equal(m.baseDate, '2026-11-26')
  assert.equal(m.ret, .5)
  assert.ok(Math.abs(m.excess - .18) < 1e-9)
  assert.equal(reviewPeriod(view, 'all').base, 100)
  assert.equal(reviewPeriod({ ...view, cutoff: '2026-12-28' }, 'week').empty, true)
})

test('区间内开户用初始资金，缺基准不伪造超额，无收盘不显示收益', () => {
  const start = reviewPeriod({ ...view, state: { ...view.state, curve: view.state.curve.slice(3) }, bench: [0,132] }, 'week')
  assert.equal(start.base, 100)
  assert.equal(start.excess, null)
  assert.equal(reviewPeriod({ ...view, state: { curve: [] } }, 'week').empty, true)
})

test('所有股票按显示到分的净盈亏对账，清仓股、负数和第 13 只均参与，差额不摊回', () => {
  const items = Array.from({ length: 12 }, () => ({ realized: 1.02, unrealized: -.02 }))
  items.push({ realized: -5.005, unrealized: 0 })
  assert.equal(attributionDifference(items, 6.99), 0)
  assert.equal(attributionDifference(items, 7), .01)
  assert.equal(attributionDifference(items, 6.98), -.01)
})

const closeTo = (actual, expected) => assert.ok(Math.abs(actual - expected) < 1e-8, `${actual} ≠ ${expected}`)
const dates = ['2026-12-25', '2026-12-28', '2026-12-29', '2026-12-30', '2026-12-31']
function replay(equities, cash, bench, initial = equities[0]) {
  const curve = equities.map((equity, i) => ({ date: dates[i], equity, cash: cash[i] }))
  return {
    cutoff: '2027-01-01', replayVersion: 'a', account: { cash: initial }, bench,
    state: { curve, asOf: curve.at(-1).date, equity: equities.at(-1) },
  }
}
const sample = replay(
  [998451.33, 996605.33, 998088.33, 1001285.33, 1001311.33],
  Array(5).fill(656223.33), [3902.84, 3899.96, 3912.01, 3950.52, 3985.80], 1000000,
)

test('按上周末起算，实际仓位下沪深300 涨 0.726704%，两项原精度合计等于超额', () => {
  const { baseDate, split, excess } = reviewPeriod(sample, 'week')
  assert.equal(baseDate, dates[0])
  closeTo(split.weighted, .00726704)
  closeTo(split.position, -.01398928)
  closeTo(split.other, -.00440260)
  assert.ok(Math.abs(split.position + split.other - excess) < 1e-14)
  assert.equal(reviewPeriod(sample, 'month').empty, true)
  assert.match(reviewPeriod(sample, 'all').split.reason, /开户/)
})

test('逐日用上一收盘仓位连乘，途中调仓不追溯；全现金、满仓和领先时保留符号', () => {
  const period = cash => reviewPeriod(replay([100,110,130], cash, [100,110,121]), 'all')
  const { split } = period([50,0,130])
  closeTo(split.weighted, 1.05 * 1.1 - 1)
  closeTo(split.position, -.055)
  closeTo(split.other, .145)
  closeTo(period([100,110,130]).split.weighted, 0)
  closeTo(period([0,0,130]).split.position, 0)
  const down = reviewPeriod(replay([100,102], [50,20], [100,90]), 'all')
  closeTo(down.split.position, .05)
  closeTo(down.split.other, .07)
})

test('曲线和基准同时缺一天，恒半仓不能把 100 → 110 → 100 算成零收益', () => {
  const full = replay([100,100,100], [50,50,50], [100,110,100])
  closeTo(reviewPeriod(full, 'week').split.weighted, 1.05 * (1 - .5 / 11) - 1)
  const p = reviewPeriod({
    ...full, replayMissingDays: [dates[1]], bench: [100,100],
    state: { ...full.state, curve: [full.state.curve[0], full.state.curve[2]] },
  }, 'week')
  assert.equal(p.ret, 0)
  assert.equal(p.benchRet, 0)
  assert.equal(p.split.weighted, undefined)
  assert.match(p.split.reason, /2026-12-28/)
})

test('区间核对包括漏掉的上期末和末尾交易日，早于共同起点的缺口不影响本周', () => {
  const week = { ...sample, state: { ...sample.state, curve: [{ ...sample.state.curve[0], date: '2026-12-24' }, ...sample.state.curve.slice(1)] } }
  assert.match(reviewPeriod({ ...week, replayMissingDays: [dates[0]] }, 'week').split.reason, /2026-12-25/)
  const earlier = { ...sample, replayMissingDays: ['2026-12-24'] }
  closeTo(reviewPeriod(earlier, 'week').split.weighted, .00726704)
  assert.match(reviewPeriod(earlier, 'all').split.reason, /2026-12-24/)
  const short = replay([100,101,102], [50,50,50], [100,101,102])
  assert.match(reviewPeriod({ ...short, replayMissingDays: dates.slice(3) }, 'week').split.reason, /2026-12-30.*2026-12-31/)
  const empty = reviewPeriod({ ...replay([100], [50], [100]), replayMissingDays: [dates[1]] }, 'week')
  assert.equal(empty.empty, true)
  assert.match(empty.calendarIssue, /2026-12-28/)
  assert.match(reviewPeriod({ ...sample, replayCalendarUnavailable: true }, 'week').split.reason, /交易日历/)
})

test('缺中间基准保留原首尾收益；非法仓位、不同回放终点和不足两点不拆解', () => {
  const valid = replay([100,110,130], [50,0,0], [100,110,121])
  for (const bench of [[100,0,121],[100,null,121],[100,NaN,121],[100,Infinity,121],[100,121]]) {
    const p = reviewPeriod({ ...valid, bench }, 'all')
    assert.match(p.split.reason, /沪深300/)
    closeTo(p.ret, .3)
    if (bench.length === 3) closeTo(p.excess, .09)
  }
  for (const cash of [-1, 111, null, NaN, Infinity]) {
    assert.match(reviewPeriod(replay([100,110,130], [50,cash,0], valid.bench), 'all').split.reason, /仓位/)
  }
  assert.match(reviewPeriod({ ...valid, state: { ...valid.state, equity: 131 } }, 'all').split.reason, /回放/)
  assert.match(reviewPeriod(replay([100], [100], [100]), 'all').split.reason, /两/)
})

test('差距行区分落后、领先、持平；两项带符号，缺数据可展开原因，没逐票贡献不显示跳转', async () => {
  await import('../../test/registerTsx.mjs')
  const { createElement } = await import('react')
  const { renderToStaticMarkup } = await import('react-dom/server')
  const { ReviewGap } = await import('./ReviewTab.tsx')
  const html = (period, onShow) => renderToStaticMarkup(createElement(ReviewGap, { period, onShow }))
  const week = reviewPeriod(sample, 'week')
  const out = html(week, () => {})
  assert.match(out, /落后 1\.84 个百分点.*仓位影响 −1\.40.*其余 −0\.44，查看逐票贡献.*其余 −0\.44 ›/)
  assert.doesNotMatch(out, /0\.73%|现金收益/)
  assert.doesNotMatch(html(week), /查看逐票贡献|›/)
  assert.match(html(reviewPeriod(replay([100,102], [50,20], [100,90]), 'all')), /领先 12\.00 个百分点.*仓位影响 \+5\.00.*其余 \+7\.00/)
  const tied = html(reviewPeriod(replay([100,110,121], [0,0,0], [100,110,121]), 'all'))
  assert.match(tied, /与沪深300 持平.*仓位影响 0\.00.*其余 0\.00/)
  assert.doesNotMatch(tied, /[+−]0\.00/)
  const missing = html(reviewPeriod(sample, 'all'))
  assert.match(missing, /<details.*暂无法拆解超额.*开户首日/)
  assert.doesNotMatch(missing, /仓位影响|其余|百分点/)
})
