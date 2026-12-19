import test from 'node:test'
import assert from 'node:assert/strict'
import { changeText, groupByTime, newsRouteHash, newsTabHash, parseNewsRoute, parseNewsTab, stepSelection } from './newsPageModel.ts'

test('parseNewsRoute reads filters and falls back to mine or all', () => {
  assert.deepEqual(parseNewsRoute([], '', true), { category: 'mine', level: 0, unread: false, q: '', sources: [], id: '' })
  assert.equal(parseNewsRoute([], '', false).category, 'all')
  assert.equal(parseNewsRoute([], 'category=bogus', false).category, 'all')
  const state = parseNewsRoute(['cls:1'], 'category=macro&level=2&unread=1&q=%E9%99%8D%E5%87%86&sources=cls_telegraph,sina_724', true)
  assert.deepEqual(state, { category: 'macro', level: 2, unread: true, q: '降准', sources: ['cls_telegraph', 'sina_724'], id: 'cls:1' })
  assert.equal(parseNewsRoute([], 'level=9', true).level, 0)
})

test('newsRouteHash round-trips through parseNewsRoute', () => {
  const state = { category: 'announcement', level: 1, unread: true, q: '回购', sources: ['eastmoney_notice'], id: 'em:1' }
  const hash = newsRouteHash(state)
  assert.ok(hash.startsWith('#/news/em%3A1?'))
  const [path, query] = hash.slice(2).split('?')
  const rest = path.split('/').slice(1).map(decodeURIComponent)
  assert.deepEqual(parseNewsRoute(rest, query, false), state)
})

test('groupByTime buckets today by hour and older items by day (Beijing time)', () => {
  const now = Date.parse('2026-12-10T10:30:00+08:00')
  const items = [
    { id: 'a', ts: Date.parse('2026-12-10T10:21:00+08:00') },
    { id: 'b', ts: Date.parse('2026-12-10T10:05:00+08:00') },
    { id: 'c', ts: Date.parse('2026-12-10T09:58:00+08:00') },
    { id: 'd', ts: Date.parse('2026-12-09T23:10:00+08:00') },
    { id: 'e', ts: Date.parse('2026-12-08T08:00:00+08:00') },
  ]
  const groups = groupByTime(items, now)
  assert.deepEqual(groups.map(g => [g.label, g.items.map(i => i.id)]), [
    ['今天 10:00 以后', ['a', 'b']],
    ['今天 09:00 以后', ['c']],
    ['昨天', ['d']],
    ['12 月 8 日', ['e']],
  ])
})

test('stepSelection moves through the list and stops at the ends', () => {
  const ids = ['a', 'b', 'c']
  assert.equal(stepSelection(ids, '', 1), 'a')
  assert.equal(stepSelection(ids, '', -1), 'c')
  assert.equal(stepSelection(ids, 'a', 1), 'b')
  assert.equal(stepSelection(ids, 'c', 1), 'c')
  assert.equal(stepSelection(ids, 'a', -1), 'a')
  assert.equal(stepSelection([], 'a', 1), '')
})

test('changeText shows sign and arrow, not color only', () => {
  assert.equal(changeText(0.0261), '▲+2.61%')
  assert.equal(changeText(-0.0512), '▼−5.12%')
  assert.equal(changeText(0), '0.00%')
  assert.equal(changeText(Number.NaN), '')
})

test('newsNoteDraft targets the related security, trims the title and keeps the news out of the body', async () => {
  const { newsNoteDraft } = await import('./newsPageModel.ts')
  const item = { id: 'cls:1', ts: Date.parse('2026-12-10T10:21:00+08:00'), headline: '贵州茅台：拟回购股份'.repeat(20), category: 'announcement', sources: ['cls_telegraph'], url: 'https://example.com/a' }
  const stock = newsNoteDraft(item, '600519', { category: '公司公告', sources: '财联社' })
  assert.equal(stock.target, 'stock:600519')
  assert.equal(Array.from(stock.title).length, 120)
  assert.equal(stock.tags, '资讯,公司公告')
  assert.ok(stock.content.includes('来源：财联社 · 2026-12-10 10:21（北京时间）'))
  assert.ok(stock.content.includes('原文：https://example.com/a'))
  assert.ok(stock.content.endsWith('我的判断：'))
  assert.equal(newsNoteDraft(item, '510300', { category: '', sources: '财联社' }).target, 'fund:510300')
  const general = newsNoteDraft({ ...item, url: '' }, null, { category: '宏观', sources: '新浪' })
  assert.equal(general.target, 'general')
  assert.ok(!general.content.includes('原文：'))
})

// v4 P18（复评 P2-2）：资讯列表按请求参数进共享缓存；翻页游标不进 key（缓存的是第一页起的列表）。
test('news list cache key follows the request filters, not the paging cursor', async () => {
  const { newsListCacheKey } = await import('./newsPageModel.ts')
  const base = { category: 'mine', collapse: 'cluster', limit: 50 }
  assert.equal(newsListCacheKey(base), newsListCacheKey({ ...base, before: '1700000000000,abc' }))
  assert.notEqual(newsListCacheKey(base), newsListCacheKey({ ...base, category: 'all' }))
  assert.notEqual(newsListCacheKey(base), newsListCacheKey({ ...base, unread: true }))
  assert.notEqual(newsListCacheKey(base), newsListCacheKey({ ...base, q: '宁德' }))
  assert.match(newsListCacheKey(base), /^news-list:/)
})

test('news tab: only tab=calendar opens the calendar, and each tab has its own address', () => {
  assert.equal(parseNewsTab('tab=calendar'), 'calendar')
  assert.equal(parseNewsTab('category=mine&tab=calendar'), 'calendar')
  assert.equal(parseNewsTab(''), 'news')
  assert.equal(parseNewsTab('tab=bogus'), 'news')
  assert.equal(newsTabHash('calendar'), '#/news?tab=calendar')
  assert.equal(newsTabHash('news'), '#/news')
  // 资讯分段改写地址时不带 tab（停留在资讯）。
  assert.doesNotMatch(newsRouteHash(parseNewsRoute([], 'tab=calendar&category=all', false)), /tab=/)
})
