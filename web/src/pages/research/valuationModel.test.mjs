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

test('today and research say the same sentence when today has no temperature (v7 H3)', async () => {
  const { temperatureMissingLine } = await import('../../temperature.ts')
  const { scoreDayFor } = await import('./valuationModel.ts')
  const last = { date: '2026-12-18', tS: null }
  const prev = { date: '2026-12-17', tS: 33.94 }
  const blocked = { reason: 'x', missing: ['全A流通市值', '融资买入额'], dims: ['交投热度', '两融杠杆'], fix: { action: 'sync-core', label: '补齐' } }
  const line = temperatureMissingLine(prev, blocked)
  assert.equal(line.text, '今日温度未算出（缺交投热度、两融杠杆）· 上一交易日 12-17：33.9°')
  assert.match(line.title, /上一交易日的温度只作参考/)
  assert.equal(temperatureMissingLine(prev, { missing: ['融资买入额'] }).text, '今日温度未算出（缺融资买入额）· 上一交易日 12-17：33.9°')
  assert.equal(temperatureMissingLine({ date: '2026-12-17', tS: null }, blocked).text, '今日温度未算出（缺交投热度、两融杠杆）', '上一交易日也没有时不编数')
  assert.equal(temperatureMissingLine(undefined, undefined).text, '今日温度未算出（有指标尚未发布）')
  // 两页调用同一个函数、传同样的参数（上一交易日 + 接口的 temperatureBlocked），所以输出同一句。
  const home = read('../today/PositionPanel.tsx')
  const research = read('./ValuationPage.tsx')
  assert.ok(home.includes('temperatureMissingLine(data?.prev, data?.temperatureBlocked)'), '首页仓位卡调用 temperatureMissingLine')
  assert.ok(research.includes('temperatureMissingLine(data.prev, data.temperatureBlocked)'), '研究页估值概况调用 temperatureMissingLine')
  for (const page of [home, research]) {
    assert.match(page, /\{tempMissing\??\.text\}/, '页面上显示的就是这一句')
    assert.doesNotMatch(page, /temperatureFallback|temperatureUnavailable/, '不再有各自的旧写法')
  }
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
  assert.doesNotMatch(page, /\{fmt\(d\.tS\)\}°|fmt\(d\.tS, 1, '°'\)|fmt\(x\.score, 0, '°'\)/, '不再拼出“—°”')
  assert.doesNotMatch(page, /暂时算不出|<span className="text-\[var\(--warn\)\]">缺数据<\/span>/, '卡片里不再重复一份缺数据警告')
  assert.equal(page.match(/<DataBlockedNotice /g)?.length, 1, '缺数据警告只在顶部横幅出现一次')
  assert.doesNotMatch(page, /<p className="sub/, '页面标题下没有介绍句')
})
