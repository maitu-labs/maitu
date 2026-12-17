import assert from 'node:assert/strict'
import test from 'node:test'
import { bjEtLabel, fmtSignedPct, fmtUSPrice, mergeQuoteIntoBars, mergeQuoteIntoDaily, usDisplayName, usQuoteStatus, usSourceLabel } from './usWatchModel.ts'

test('分钟 K 悬停：北京时间为主，附美东时间；夏令时按时区库换算，不写死时差', () => {
  // 冬令时：北京 12-18 22:31 = 美东 12-18 09:31
  assert.equal(bjEtLabel(Date.UTC(2026, 11, 18, 14, 31)), '北京 12-18 22:31 · 美东 09:31')
  // 夏令时：北京 06-17 21:30 = 美东 06-17 09:30
  assert.equal(bjEtLabel(Date.UTC(2026, 5, 17, 13, 30)), '北京 06-17 21:30 · 美东 09:30')
  // 跨日：北京 12-19 04:59 = 美东 12-18 15:59，美东带上日期
  assert.equal(bjEtLabel(Date.UTC(2026, 11, 18, 20, 59)), '北京 12-19 04:59 · 美东 12-18 15:59')
})

test('价格位数：≥1 美元两位、<1 美元四位；没有价格不显示 0', () => {
  assert.equal(fmtUSPrice(189.5), '189.50')
  assert.equal(fmtUSPrice(0.4321), '0.4321')
  assert.equal(fmtUSPrice(0), '')
  assert.equal(fmtUSPrice(undefined), '')
  assert.equal(fmtSignedPct(1.234), '+1.23%')
  assert.equal(fmtSignedPct(-0.5), '−0.50%')
  assert.equal(fmtSignedPct(undefined), '')
})

test('名称：插件名称优先，清单没同步时用兜底名，都没有为空', () => {
  assert.equal(usDisplayName('AAPL', '苹果'), '苹果')
  assert.equal(usDisplayName('SPX', ''), '标普500')
  assert.equal(usDisplayName('ZZZZ', ''), '')
})

test('实时报价并进分钟 K：同一根更新收盘与高低，跨周期新开一根，休市不动', () => {
  const m = 60_000
  const bars = [{ t: 0, o: 10, h: 11, l: 9, c: 10, v: 5 }, { t: m, o: 10, h: 10.5, l: 9.8, c: 10.2, v: 3 }]
  const same = mergeQuoteIntoBars(bars, { price: 10.8, ts: m + 30_000, session: 'regular' }, m)
  assert.deepEqual(same.at(-1), { t: m, o: 10, h: 10.8, l: 9.8, c: 10.8, v: 3 })
  assert.equal(same.length, 2)
  const next = mergeQuoteIntoBars(bars, { price: 10.1, ts: 3 * m + 5, session: 'regular' }, m)
  assert.deepEqual(next.at(-1), { t: 3 * m, o: 10.1, h: 10.1, l: 10.1, c: 10.1, v: 0 })
  assert.equal(mergeQuoteIntoBars(bars, { price: 12, ts: m + 1, session: 'closed' }, m), bars)
  assert.equal(mergeQuoteIntoBars(bars, { price: 12, ts: -5, session: 'regular' }, m), bars)
})

test('盘中把报价并成日 K 的今天这根（美东日期），收盘后不动', () => {
  const d = { dates: ['2026-12-16', '2026-12-17'], open: [1, 2], high: [2, 3], low: [1, 2], close: [1.5, 2.5], volume: [10, 20] }
  const today = mergeQuoteIntoDaily(d, { price: 2.8, date: '2026-12-18', open: 2.6, high: 2.9, low: 2.5, volume: 7, session: 'regular' })
  assert.deepEqual(today.dates, ['2026-12-16', '2026-12-17', '2026-12-18'])
  assert.deepEqual([today.open[2], today.high[2], today.low[2], today.close[2], today.volume[2]], [2.6, 2.9, 2.5, 2.8, 7])
  const same = mergeQuoteIntoDaily(d, { price: 3.5, date: '2026-12-17', session: 'regular' })
  assert.deepEqual([same.dates.length, same.close[1], same.high[1]], [2, 3.5, 3.5])
  assert.equal(mergeQuoteIntoDaily(d, { price: 9, date: '2026-12-18', session: 'closed' }), d)
})

test('报价状态：盘中写北京与美东时间，收盘后写已收盘与美东日期', () => {
  assert.deepEqual(usQuoteStatus({ ts: Date.UTC(2026, 11, 18, 14, 31), session: 'regular' }), { tone: 'live', text: '盘中 · 北京 22:31 · 美东 09:31' })
  assert.deepEqual(usQuoteStatus({ ts: Date.UTC(2026, 11, 17, 20, 59), session: 'closed', date: '2026-12-17' }), { tone: 'idle', text: '已收盘 · 美东 12-17' })
  assert.deepEqual(usQuoteStatus(null), { tone: 'idle', text: '' })
})

test('报价来源写中文或品牌名，认不出的原样显示', () => {
  assert.equal(usSourceLabel('yahoo'), 'Yahoo')
  assert.equal(usSourceLabel('tencent'), '腾讯')
  assert.equal(usSourceLabel('EastMoney'), '东财')
  assert.equal(usSourceLabel('polygon'), 'polygon')
  assert.equal(usSourceLabel(undefined), '')
})
