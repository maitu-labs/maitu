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
