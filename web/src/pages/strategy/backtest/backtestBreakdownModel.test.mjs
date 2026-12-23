import test from 'node:test'
import assert from 'node:assert/strict'
import { breakdownSummary, matchesTrackConfig, noRebalanceText, rebalanceText, yearCells } from './backtestBreakdownModel.ts'

const years = [
  { year: '2014', ret: 0.05, bench: 0.1, days: 120, partial: true },
  { year: '2015', ret: 0.3, bench: 0.06, days: 244, partial: false },
  { year: '2016', ret: -0.08, bench: -0.11, days: 244, partial: false },
  { year: '2017', ret: 0.1, bench: 0.2, days: 244, partial: false },
  { year: '2018', ret: 0.02, bench: 0.0203, days: 30, partial: true },
]

test('按年：策略、基准与差（百分点），最好 / 最差只在整年里挑', () => {
  const cells = yearCells(years)
  assert.deepEqual(cells.map((c) => c.year), ['2014', '2015', '2016', '2017', '2018'])
  assert.equal(cells[1].ret, '+30.0%')
  assert.equal(cells[1].diff, '+24.0')
  assert.equal(cells[1].tone, 'beat')
  assert.equal(cells[3].diff, '−10.0')
  assert.equal(cells[3].tone, 'lag')
  assert.equal(cells[4].tone, 'tie', '差不到 0.05 个百分点算持平')
  assert.deepEqual(cells.filter((c) => c.best).map((c) => c.year), ['2015'])
  assert.deepEqual(cells.filter((c) => c.worst).map((c) => c.year), ['2016'], '不满一年的 2014 不参与最好最差')
  assert.equal(cells[0].partial, true)
})

test('没有基准时显示“—”，只有一个整年时不标最差', () => {
  const cells = yearCells([{ year: '2020', ret: 0.1, bench: null, days: 244, partial: false }])
  assert.equal(cells[0].bench, '—')
  assert.equal(cells[0].diff, '—')
  assert.equal(cells[0].best, true)
  assert.equal(cells[0].worst, false)
})

test('一句话：跑赢跑输几年、最好最差的一年', () => {
  const b = { benchName: '沪深300价格指数', years, rebalances: 12, top: [], worst: null }
  assert.equal(breakdownSummary(b), '5 个年度里跑赢沪深300价格指数 2 年、跑输 3 年；最好 2015 年 +30.0%；最差 2016 年 −8.0%')
  assert.equal(breakdownSummary({ years: [], rebalances: 0, top: [], worst: null }), '区间太短，拆不出按年收益')
})

test('调仓白话：建仓、清仓、调整，带同期基准', () => {
  assert.equal(rebalanceText({ date: '2015-06-12', until: '2015-09-01', from: 0.8, to: 0.3, ret: 0.123, bench: -0.201 }, '沪深300'),
    '2015-06-12 仓位 80% → 30%，持有到 2015-09-01：策略 +12.3%，同期沪深300 −20.1%')
  assert.equal(rebalanceText({ date: '2014-01-02', until: '2014-05-06', from: 0, to: 0.5, ret: 0.02, bench: null }),
    '2014-01-02 建仓到 50%，持有到 2014-05-06：策略 +2.0%')
  assert.equal(rebalanceText({ date: '2018-01-29', until: '2019-01-04', from: 1, to: 0, ret: 0, bench: -0.25 }, '沪深300'),
    '2018-01-29 从 100% 清仓，持有到 2019-01-04：策略 0.0%，同期沪深300 −25.0%')
  assert.match(noRebalanceText({ years: [], rebalances: 1, top: [], worst: null }), /只建仓一次/)
  assert.match(noRebalanceText({ years: [], rebalances: 8, top: [], worst: null }), /没有一次调仓之后是赚钱的/)
})

test('只有“线上生效参数 + 默认设置”的回测才和 AI 解释同一份', () => {
  const cfg = { from: '2014-01-01', to: '', split: '2021-01-01', horizons: [20], maeWindow: 60, costBps: 5, execLag: 1, riskFree: 'fixed', cashYield: 'none', benchmark: 'price' }
  assert.equal(matchesTrackConfig(cfg, true), true)
  assert.equal(matchesTrackConfig(cfg, false), false, '试验参数')
  assert.equal(matchesTrackConfig({ ...cfg, costBps: 10 }, true), false)
  assert.equal(matchesTrackConfig({ ...cfg, split: '2020-01-01' }, true), false)
  assert.equal(matchesTrackConfig({ ...cfg, benchmark: 'total_return' }, true), false)
  assert.equal(matchesTrackConfig({ ...cfg, cashYield: 'fixed' }, true), false)
  assert.equal(matchesTrackConfig(undefined, true), false)
})
