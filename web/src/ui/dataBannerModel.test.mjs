import '../test/registerTsx.mjs'
import test from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import ReactDOMServer from 'react-dom/server'
import { bannerProblems, bannerText, failedFixes, fixNext, fixQueue, fixSummary, runFixQueue } from './dataBannerModel.ts'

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

test('fixQueue leaves out repairs that delete data (they need their own button)', () => {
  const q = fixQueue([dom('a'), dom('consistency.index-offdays', { fix: { action: 'repair.index-offdays', label: '清理非交易日行' } }), dom('d')])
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
  assert.equal(fixSummary(results), '已开始修复 2 项，1 项没有启动')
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

// v5 F2（复评 P2-7）：首次初始化期间由初始化进度横幅交代进度，数据横幅不同时出现。
test('bannerProblems is empty while the first-run initialization is running', () => {
  const h = health([dom('全市场日线'), dom('北向资金', { group: '核心指标', status: 'missing' })], { initializing: true })
  assert.deepEqual(bannerProblems(h), [])
  assert.deepEqual(bannerProblems({ ...h, critical: true }, 'critical'), [])
  assert.equal(bannerProblems({ ...h, initializing: false }).length, 2, 'shown again once initialization ends')
})

// v5 F2（复评 P2-5）：没有启动的项要写原因（后端白话）和下一步按钮，不能只列名字。
test('runFixQueue keeps the HTTP status; fixNext picks retry / setting / plugins / details', async () => {
  const fail = (status, message) => Object.assign(new Error(message), { status })
  const results = await runFixQueue([dom('indices.cn'), dom('crypto.klines'), dom('stocks.valuation'), dom('x')], async (d) => {
    if (d.domain === 'indices.cn') throw fail(409, '后台正在运行其他同步任务，等它结束后再点一次“补齐指数”')
    if (d.domain === 'crypto.klines') throw fail(503, '加密行情模块没有开启')
    if (d.domain === 'stocks.valuation') throw fail(400, '没有配置估值数据源（通达信 tdx），无法补齐')
    throw new Error('网络没有连上')
  })
  assert.deepEqual(results.map((r) => r.status), [409, 503, 400, undefined])
  assert.deepEqual(fixNext(results[0]), { kind: 'retry' })
  assert.deepEqual(fixNext(results[1]), { kind: 'setting', key: 'module.crypto' })
  assert.deepEqual(fixNext(results[2]), { kind: 'details' }, 'data source config is not a settings-page switch')
  assert.deepEqual(fixNext(results[3]), { kind: 'retry' }, 'network failure: try again')
  // 设置页里打不开的（启动参数关掉资讯、没有后台任务）只给“看详情”；服务正在重启给“重试”。
  assert.deepEqual(fixNext({ domain: 'news.sources', label: 'n', ok: false, text: '资讯抓取已关闭（启动参数 -news=off），开启后才能立即拉取', status: 503 }), { kind: 'details' })
  assert.deepEqual(fixNext({ domain: 'indices.cn', label: 'i', ok: false, text: '这台实例没有启用后台任务，无法补齐指数', status: 503 }), { kind: 'details' })
  assert.deepEqual(fixNext({ domain: 'boards.industry', label: 'b', ok: false, text: '服务正在关闭或重启，稍后再点一次', status: 503 }), { kind: 'retry' })
  assert.deepEqual(fixNext({ domain: 'plugin:ths-finance', label: 'p', ok: false, text: 'x', status: 503 }), { kind: 'plugins' })
  assert.deepEqual(fixNext({ domain: 'stocks.crosscheck', label: 'c', ok: false, text: '这项修复在当前运行模式下不可用', status: 503 }), { kind: 'details' })
  assert.equal(fixNext({ domain: 'a', label: 'a', ok: true, text: '已开始' }), null)
  assert.deepEqual(failedFixes(results).map((f) => f.result.domain), ['indices.cn', 'crypto.klines', 'stocks.valuation', 'x'])
  assert.deepEqual(failedFixes(null), [])
})

test('DataBannerView lists each fix that did not start with its reason and a next-step button', () => {
  const r = (props) => ReactDOMServer.renderToStaticMarkup(React.createElement(DataBannerView, props))
  const h = health([dom('indices.cn', { label: '境内宽基指数' }), dom('crypto.klines', { label: '加密行情' }), dom('stocks.daily', { label: '全市场日线' })])
  const results = [
    { domain: 'stocks.daily', label: '全市场日线', ok: true, text: '已开始' },
    { domain: 'indices.cn', label: '境内宽基指数', ok: false, text: '后台正在运行其他同步任务，等它结束后再点一次“补齐指数”', status: 409 },
    { domain: 'crypto.klines', label: '加密行情', ok: false, text: '加密行情模块没有开启，到设置里开启后再同步', status: 503 },
    { domain: 'gone', label: '已修好', ok: false, text: 'x', status: 409 },
  ]
  const markup = r({ health: h, results, summary: '已开始修复 1 项，3 项没有启动', onRetry: () => {}, detailsHref: '#/system/data' })
  assert.match(markup, /class="mt-data-banner has-fails"/)
  assert.match(markup, /class="mt-data-banner-fails"/)
  assert.match(markup, /<b>境内宽基指数<\/b><span class="mt-data-banner-why">后台正在运行其他同步任务/)
  assert.match(markup, />重试<\/button>/)
  assert.match(markup, /<b>加密行情<\/b>.*href="#\/system\/settings\?[^"]*module\.crypto[^"]*"[^>]*>去设置开启<\/a>/)
  assert.doesNotMatch(markup, /已修好/, 'items no longer in the problem list are not shown')
  const running = r({ health: h, results, progress: { done: 0, total: 2 } })
  assert.doesNotMatch(running, /mt-data-banner-fails/, 'hidden while a new round is running')
  assert.doesNotMatch(r({ health: h, results: null }), /has-fails/)
})

test('订正除权乘数需要单独点击，不随修复全部启动', () => {
  assert.deepEqual(fixQueue([dom('consistency.multipliers', { fix: { action: 'repair.multipliers', label: '核对并修复' } })]), [])
})
