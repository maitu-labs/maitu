import '../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { bannerProblems, bannerText, fixQueue, fixSummary, runFixQueue } from './dataBannerModel.ts'

const { DataBannerView } = await import('./DataBanner.tsx')

const dom = (domain, patch = {}) => ({ domain, label: domain, group: '证券与日线', status: 'stale', coverage: null, affects: [], fix: { action: `fix-${domain}`, label: '补齐' }, ...patch })
const health = (domains, patch = {}) => ({ generatedAt: '', status: 'stale', problems: domains.length, critical: false, initializing: false, expected: '2026-12-18', domains, ...patch })

test('bannerProblems / bannerText：只列问题；最多写 3 个名字；critical 模式只在核心数据出问题时出现', () => {
  const h = health([dom('全市场日线'), dom('北向资金', { group: '核心指标', status: 'missing' }), dom('行业分类'), dom('资讯', { status: 'ok' }), dom('财报', { syncing: true })])
  const problems = bannerProblems(h)
  assert.deepEqual(problems.map((d) => d.domain), ['北向资金', '全市场日线', '行业分类'], 'core first, healthy and syncing excluded')
  assert.equal(bannerText(problems), '3 项数据待修复：北向资金、全市场日线、行业分类')
  assert.equal(bannerText([...problems, dom('期权')]), '4 项数据待修复：北向资金、全市场日线、行业分类 等')
  assert.equal(bannerText([]), '')
  assert.deepEqual(bannerProblems(h, 'critical'), [])
  assert.equal(bannerProblems({ ...h, critical: true }, 'critical').length, 3)
  assert.deepEqual(bannerProblems(null), [])
})

test('fixQueue skips problems without a fix and de-duplicates shared actions', () => {
  const q = fixQueue([dom('a'), dom('b', { fix: undefined }), dom('c', { fix: { action: 'fix-a', label: '补齐' } }), dom('d')])
  assert.deepEqual(q.map((d) => d.domain), ['a', 'd'])
})

test('runFixQueue calls the repair endpoint one after another and keeps going after a failure', async () => {
  const log = []
  let inFlight = 0
  const fix = async (d) => {
    inFlight++
    assert.equal(inFlight, 1, 'never two repairs at the same time')
    log.push(`start ${d.domain}`)
    await new Promise((r) => setTimeout(r, 5))
    inFlight--
    if (d.domain === 'b') throw new Error('冷却中')
    return `已开始 ${d.domain}`
  }
  const steps = []
  const results = await runFixQueue([dom('a'), dom('b'), dom('c')], fix, (done) => steps.push(done))
  assert.deepEqual(log, ['start a', 'start b', 'start c'])
  assert.deepEqual(steps, [1, 2, 3])
  assert.deepEqual(results.map((r) => r.ok), [true, false, true])
  assert.equal(results[1].text, '冷却中')
  assert.equal(fixSummary(results), '已开始修复 2 项，1 项没有启动：b')
  assert.equal(fixSummary(results.filter((r) => r.ok)), '已开始修复 2 项，完成后横幅自动消失')
  assert.equal(fixSummary([]), '没有可以自动修复的项，请看详情')
})

test('DataBannerView: hidden when healthy; shows the count, “修复全部” and “详情”', () => {
  const r = (props) => ReactDOMServer.renderToStaticMarkup(React.createElement(DataBannerView, props))
  assert.equal(r({ health: health([dom('a', { status: 'ok' })], { problems: 0 }) }), '')
  assert.equal(r({ health: null }), '')
  const markup = r({ health: health([dom('全市场日线'), dom('北向资金', { fix: undefined })]), detailsHref: '#/system/data' })
  assert.match(markup, /data-ux-block="data-banner" data-problems="2"/)
  assert.match(markup, /2 项数据待修复：全市场日线、北向资金/)
  assert.match(markup, />修复全部<\/button>/)
  assert.match(markup, /<a class="btn btn-ghost h-6 px-2 text-xs" href="#\/system\/data">详情<\/a>/)
  const running = r({ health: health([dom('a'), dom('b')]), progress: { done: 1, total: 2 }, detailsHref: '#/system/data' })
  assert.match(running, /disabled=""[^>]*>.*修复中 1\/2/)
  const noFix = r({ health: health([dom('a', { fix: undefined })]), detailsHref: '#/system/data' })
  assert.doesNotMatch(noFix, /修复全部/)
})
