import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import {
  stripShowsWatchSearch,
  AI_SETTINGS_HREF, CLIENT_MARKS, DAILY_ROUTINE, NOTIFY_SETTINGS_HREF, ONBOARDING_ITEMS, POSITION_HELP_KEYS,
  RETURN_REFRESH_MS, itemDetail, markForClick, marksForRoute, onboardingPlacement, onboardingProgress, pendingMarks, QUOTE_MARK_RETRIES, shouldRefreshOnReturn, shouldRetryRouteMark, visibleItems, withMarks, checklistTitle } from './onboardingModel.ts'

const state = (done = {}, extra = {}) => ({ done, ready: true, facts: { watchCount: 0, alertCount: 0, notifyTuned: false, aiConfigured: false }, ...extra })

test('第一步只加一只，收起、隐藏和已完成时不重复上手条动作', () => {
  const next = onboardingProgress(state()).next
  assert.equal(next.title, '加 1 只自选')
  assert.equal(next.hrefLabel, '搜一只熟悉的股票')
  assert.doesNotMatch(next.href, /screener/)
  assert.equal(stripShowsWatchSearch(state()), true)
  for (const extra of [{ collapsed: true }, { dismissed: true }, { ready: false }]) {
    assert.equal(stripShowsWatchSearch(state({}, extra)), false)
  }
  assert.equal(stripShowsWatchSearch(state({ watchlist: '2026-12-31' })), false)
})

test('checklist has the 7 items of plan section 9 in order, AI optional', () => {
  assert.deepEqual(ONBOARDING_ITEMS.map((item) => item.key), ['watchlist', 'quote', 'position', 'cloud', 'screener', 'notify', 'ai'])
  assert.deepEqual(ONBOARDING_ITEMS.filter((item) => item.optional).map((item) => item.key), ['ai'])
  for (const item of ONBOARDING_ITEMS) {
    assert.ok(item.why.length >= 20, `${item.key} explains how it helps buy/sell decisions`)
    assert.match(item.href, /^#\//, `${item.key} links inside the app`)
  }
  // 设置项深链（P7 的 settingHref）：直接定位到那一行。
  assert.match(NOTIFY_SETTINGS_HREF, /item=news\.notify\.thresholds/)
  assert.match(AI_SETTINGS_HREF, /item=ai\.provider/)
})

test('items for pages that are not live yet (cloud) are hidden', () => {
  const withoutCloud = visibleItems(new Set(['overview', 'quote', 'screener', 'settings']))
  assert.ok(!withoutCloud.some((item) => item.key === 'cloud'))
  assert.equal(withoutCloud.length, 6)
  assert.equal(visibleItems(new Set(['cloud'])).length, 7)
})

test('progress counts required items only and points at the next one', () => {
  const items = visibleItems(new Set(['cloud']))
  let p = onboardingProgress(state(), items)
  assert.deepEqual([p.done, p.total, p.next?.key, p.complete], [0, 6, 'watchlist', false])
  p = onboardingProgress(state({ watchlist: 't', quote: 't', ai: 't' }), items)
  assert.deepEqual([p.done, p.total, p.next?.key], [2, 6, 'position'])
  p = onboardingProgress(state({ watchlist: 't', quote: 't', position: 't', cloud: 't', screener: 't', notify: 't' }), items)
  assert.deepEqual([p.done, p.complete, p.next?.key], [6, true, 'ai'], 'after the required ones, suggest the optional AI step')
  p = onboardingProgress(state({ watchlist: 't', quote: 't', position: 't', cloud: 't', screener: 't', notify: 't', ai: 't' }), items)
  assert.deepEqual([p.complete, p.next], [true, null])
  // done 为 null（旧响应）也不报错。
  assert.equal(onboardingProgress({ done: null }, items).done, 0)
})

test('placement: hidden while init runs or after dismissing, chip when collapsed, strip otherwise', () => {
  assert.equal(onboardingPlacement(undefined), 'hidden')
  assert.equal(onboardingPlacement(state({}, { ready: false })), 'hidden')
  assert.equal(onboardingPlacement(state({}, { dismissed: true })), 'hidden')
  assert.equal(onboardingPlacement(state({}, { collapsed: true })), 'chip')
  assert.equal(onboardingPlacement(state()), 'strip')
})

test('route marks: a concrete security on the watch page, any visit to the cloud page', () => {
  assert.deepEqual(marksForRoute('quote', '#/watch?kind=stock&code=600519'), ['quote'])
  assert.deepEqual(marksForRoute('quote', '#/watch'), [])
  assert.deepEqual(marksForRoute('quote', '#/watch?code=abc'), [])
  assert.deepEqual(marksForRoute('cloud', '#/cloud'), ['cloud'])
  assert.deepEqual(marksForRoute('overview', '#/today?code=600519'), [])
})

test('click marks: only the position help buttons and preset cards on the screener page', () => {
  for (const key of POSITION_HELP_KEYS) assert.equal(markForClick({ helpKey: key, page: 'overview' }), 'position')
  assert.equal(markForClick({ helpKey: 'market-strip', page: 'overview' }), null)
  assert.equal(markForClick({ preset: 'value', page: 'screener' }), 'screener')
  assert.equal(markForClick({ preset: 'value', page: 'overview' }), null)
  assert.equal(markForClick({ page: 'screener' }), null)
})

test('pending marks skip done, server-derived and duplicate keys; withMarks keeps existing stamps', () => {
  const s = state({ quote: '2026-12-01T00:00:00Z' })
  assert.deepEqual(pendingMarks(s, ['quote', 'cloud', 'cloud', 'watchlist', 'ai']), ['cloud'])
  assert.deepEqual([...CLIENT_MARKS].sort(), ['cloud', 'position', 'quote', 'screener'])
  const next = withMarks(s, ['quote', 'cloud'], 'now')
  assert.equal(next.done.quote, '2026-12-01T00:00:00Z')
  assert.equal(next.done.cloud, 'now')
  assert.equal(s.done.cloud, undefined, 'does not mutate the input')
})

test('item details come from server facts', () => {
  const facts = { watchCount: 2, alertCount: 0, notifyTuned: true, aiConfigured: false }
  assert.equal(itemDetail('watchlist', facts), '已有 2 只')
  assert.equal(itemDetail('notify', facts), '已调过通知阈值')
  assert.equal(itemDetail('notify', { ...facts, alertCount: 3 }), '已有 3 条告警')
  assert.equal(itemDetail('ai', facts), '没配置时各页显示规则摘要')
  assert.equal(itemDetail('quote', facts), '')
  assert.equal(itemDetail('watchlist', undefined), '')
})

test('daily routine covers before open, intraday and after close', () => {
  assert.deepEqual(DAILY_ROUTINE.map((step) => step.when), ['开盘前', '盘中', '收盘后'])
  for (const step of DAILY_ROUTINE) assert.match(step.href, /^#\//)
})

test('client marks match the server whitelist in internal/web/onboarding.go', async () => {
  const go = await readFile(new URL('../../../internal/web/onboarding.go', import.meta.url), 'utf8')
  const line = go.match(/onboardingClientMarks = map\[string\]bool\{([^}]*)\}/)
  assert.ok(line, 'whitelist found')
  const keys = [...line[1].matchAll(/onboard(\w+):/g)].map((m) => m[1].toLowerCase())
  assert.deepEqual(keys.sort(), [...CLIENT_MARKS].sort())
})

test('回到首页重取进度：有缓存且超过 10 秒才重取，第一次加载（没有缓存）不重取', () => {
  assert.equal(shouldRefreshOnReturn(0, 1_000_000), false)
  assert.equal(shouldRefreshOnReturn(1_000_000, 1_000_000 + RETURN_REFRESH_MS), false)
  assert.equal(shouldRefreshOnReturn(1_000_000, 1_000_000 + RETURN_REFRESH_MS + 1), true)
})

test('看盘页停留到点时还没有代码：每秒重看，最多 5 次；别的页面不重看', () => {
  assert.deepEqual(marksForRoute('quote', '#/watch'), [])
  assert.equal(shouldRetryRouteMark('quote', 0), true)
  assert.equal(shouldRetryRouteMark('quote', QUOTE_MARK_RETRIES), false)
  assert.equal(shouldRetryRouteMark('cloud', 0), false)
  assert.deepEqual(marksForRoute('quote', '#/watch?kind=stock&code=002594'), ['quote'])
})

test('L14 17: the checklist title counts the same items as the progress', () => {
  assert.equal(checklistTitle(visibleItems()), '上手 6 件事，另有 1 件可选')
  assert.equal(onboardingProgress(undefined).total, 6)
})
