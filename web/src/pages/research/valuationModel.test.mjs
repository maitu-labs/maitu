import assert from 'node:assert/strict'
import test from 'node:test'
import { readFileSync } from 'node:fs'
import { VALUATION_TABS, readValuationRoute } from './valuationModel.ts'

const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8')

test('valuation page has a “历史” tab that ?tab=history opens (v5 plan 5.3: #/research/history → ?tab=history)', () => {
  assert.ok(VALUATION_TABS.some((tab) => tab.key === 'history' && tab.label === '历史'))
  assert.equal(readValuationRoute('#/research/valuation?tab=history').tab, 'history')
  assert.equal(readValuationRoute('#/research/valuation?tab=nope').tab, 'market')
  assert.equal(readValuationRoute('#/research/valuation').tab, 'market')
  assert.deepEqual(readValuationRoute('#/research/valuation?tab=brief&date=2026-12-17&revision=3'), { tab: 'brief', date: '2026-12-17', revision: '3' })
  assert.equal(readValuationRoute('#/research/valuation?tab=brief&date=12-17').date, '')
})

test('the history tab reuses the old history page charts without the page shell', () => {
  const history = read('../../History.tsx')
  const body = history.slice(history.indexOf('export function HistoryCharts'))
  assert.ok(body.length > 0, 'History.tsx exports HistoryCharts')
  assert.match(body, /<ERPChart modelERP=\{modelERP\} \/>/, '股债利差历史在标签里，并带模型分位并排对照')
  assert.doesNotMatch(body, /<h1|className="sub|className="page"/, '标签里不再有页面标题和介绍句')
  const page = read('./ValuationPage.tsx')
  assert.match(page, /lazy\(\(\) => import\('\.\.\/\.\.\/History'\)/, '历史图表按需加载')
  assert.match(page, /section === 'history' && <Suspense/)
})

test('when today’s temperature is missing it falls back to the previous day: 33.9°（12-17，今日缺数据）', async () => {
  const { temperatureFallback, scoreDayFor } = await import('./valuationModel.ts')
  const last = { date: '2026-12-18', tS: null }
  const prev = { date: '2026-12-17', tS: 33.94 }
  const label = temperatureFallback(last, prev, ['融资买入额'])
  assert.deepEqual(label, { value: '33.9°', date: '12-17', note: '12-17，今日缺数据', title: '今日缺融资买入额，先显示上一交易日 2026-12-17 的温度；数据到齐后自动更新' })
  assert.match(temperatureFallback(last, prev).title, /^今日有指标尚未发布/)
  assert.equal(temperatureFallback({ date: '2026-12-18', tS: 40 }, prev), null, '今天算出来了就不用回落')
  assert.equal(temperatureFallback(last, { date: '2026-12-17', tS: null }), null, '上一交易日也没有时不编数')
  // 和首页“今日”的仓位卡同一口径：同一个数、同一个日期。
  const { temperatureFallback: homeFallback } = await import('../today/todayModel.ts')
  const home = homeFallback(prev, { reason: '', missing: ['融资买入额'], fix: { action: 'sync-core', label: '' } })
  assert.ok(home.text.includes(label.value) && home.text.includes(label.date), `首页 ${home.text} 与估值页 ${label.value}（${label.date}）一致`)

  assert.equal(scoreDayFor({ date: 'd', tS: 50 }, prev).tS, 50)
  assert.equal(scoreDayFor(last, prev), prev)
  assert.equal(scoreDayFor(last, { date: 'p', tS: null }), null)
  assert.equal(scoreDayFor(undefined, undefined), null)
})

test('the derivation tab writes one reason line instead of “T_s = —°”', async () => {
  const { modelMissingReason } = await import('./valuationModel.ts')
  assert.equal(modelMissingReason(['全市场流通市值', '融资买入额'], 'x'), '今日缺数据（缺全市场流通市值、融资买入额）')
  assert.equal(modelMissingReason([], '最新交易日的温度还没算出来'), '最新交易日的温度还没算出来')
  const page = read('./ValuationPage.tsx')
  assert.match(page, /（\{tempFallback\.note\}）/, '概况里写“33.9°（12-17，今日缺数据）”')
  assert.doesNotMatch(page, /\{fmt\(d\.tS\)\}°|fmt\(d\.tS, 1, '°'\)|fmt\(x\.score, 0, '°'\)/, '不再拼出“—°”')
  assert.doesNotMatch(page, /暂时算不出|<span className="text-\[var\(--warn\)\]">缺数据<\/span>/, '卡片里不再重复一份缺数据警告')
  assert.equal(page.match(/<DataBlockedNotice /g)?.length, 1, '缺数据警告只在顶部横幅出现一次')
  assert.doesNotMatch(page, /<p className="sub/, '页面标题下没有介绍句')
})
