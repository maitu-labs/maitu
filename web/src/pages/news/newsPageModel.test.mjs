import test from 'node:test'
import assert from 'node:assert/strict'
import { publishedAt, topWindow, changeText, groupByTime, newsRouteHash, newsTabHash, parseNewsRoute, parseNewsTab, stepSelection } from './newsPageModel.ts'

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

// ---- v7 N1：新资讯自动并入 ----

test('auto refresh: new events go on top, known ones stay in place, older pages are kept', async () => {
  const { mergeHead } = await import('./newsPageModel.ts')
  const current = [{ id: 'b', clusterId: 'cb' }, { id: 'c' }, { id: 'old1' }, { id: 'old2' }]
  const head = [{ id: 'n2' }, { id: 'n1', clusterId: 'cn1' }, { id: 'b2', clusterId: 'cb', sources: 2 }, { id: 'c' }]
  const r = mergeHead(current, head)
  assert.deepEqual(r.items.map(i => i.id), ['n2', 'n1', 'b2', 'c', 'old1', 'old2'], '新事件在前；同簇换了代表条目原位替换；已加载的更早资讯保留')
  assert.deepEqual(r.added, ['n2', 'n1'])
  // 没有新事件：列表原样返回（不触发重渲染、不跳动）。
  const same = mergeHead(current, [{ id: 'b', clusterId: 'cb' }].map(() => current[0]))
  assert.equal(same.items, current)
  assert.deepEqual(same.added, [])
  // 首页里重复的事件只保留一条。
  assert.deepEqual(mergeHead([], [{ id: 'x', clusterId: 'k' }, { id: 'y', clusterId: 'k' }]).items.map(i => i.id), ['x'])
})

test('auto refresh: merges only at the top of the list; below that only the count floats (no jump)', async () => {
  const { canMergeNow, AUTO_MERGE_TOP_PX } = await import('./newsPageModel.ts')
  assert.equal(canMergeNow(0), true)
  assert.equal(canMergeNow(AUTO_MERGE_TOP_PX), true)
  assert.equal(canMergeNow(AUTO_MERGE_TOP_PX + 1), false)
  assert.equal(canMergeNow(800), false)
})

test('auto refresh: the detail on the right keeps showing what it showed before new items arrived', async () => {
  const { effectiveSelection } = await import('./newsPageModel.ts')
  // 没有显式选中：默认第一条。
  assert.equal(effectiveSelection('', '', ['a', 'b']), 'a')
  // 并入 n1 之前显示的是 a（钉住）：并入后仍显示 a，不会换成新来的 n1。
  assert.equal(effectiveSelection('', 'a', ['n1', 'a', 'b']), 'a')
  // 显式选中优先；钉住的那条不在列表里了就回到第一条。
  assert.equal(effectiveSelection('b', 'a', ['n1', 'a', 'b']), 'b')
  assert.equal(effectiveSelection('', 'gone', ['n1', 'a']), 'n1')
  assert.equal(effectiveSelection('', '', []), '')
})

test('auto refresh: live items are matched against the current category and level', async () => {
  const { matchesFeed } = await import('./newsPageModel.ts')
  assert.equal(matchesFeed({ category: 'all', level: 0 }, { category: 'macro', importance: 0 }), true)
  assert.equal(matchesFeed({ category: 'all', level: 2 }, { category: 'macro', importance: 1 }), false)
  assert.equal(matchesFeed({ category: 'mine', level: 0 }, { category: 'macro', importance: 2, mine: true }), true)
  assert.equal(matchesFeed({ category: 'mine', level: 0 }, { category: 'macro', importance: 2 }), false)
  assert.equal(matchesFeed({ category: 'macro', level: 0 }, { category: 'industry', importance: 2 }), false)
  assert.equal(matchesFeed({ category: 'macro', level: 0 }, { category: 'macro', importance: 2 }), true)
})

test('new-news hints float over the list (absolute) and never push the list down', async () => {
  const { readFileSync } = await import('node:fs')
  const css = readFileSync(new URL('./news.css', import.meta.url), 'utf8')
  assert.match(css, /\.news-list \{[^}]*position: relative;/)
  assert.match(css, /\.news-fresh \{[^}]*position: absolute;/)
  assert.match(css, /\.news-row-new \{/)
  const page = readFileSync(new URL('./NewsPage.tsx', import.meta.url), 'utf8')
  assert.match(page, /有 \{fresh\} 条新资讯 · 点击刷新/, '关掉自动刷新时沿用点击刷新')
  assert.match(page, /aria-label="关闭新资讯提示"/, '悬浮提示可以关掉')
})

test('auto refresh: a full first page with no overlap replaces the list instead of leaving a gap', async () => {
  const { mergeHead } = await import('./newsPageModel.ts')
  const current = [{ id: 'o1' }, { id: 'o2' }, { id: 'o3' }]
  const head = [{ id: 'n1' }, { id: 'n2' }]
  // 满页（pageSize = 2）且一条都不重合：中间可能还有没取到的资讯，整表换成首页。
  assert.deepEqual(mergeHead(current, head, 2), { items: head, added: [], replaced: true })
  // 不满一页：新来的就是全部，照常插在前面。
  assert.deepEqual(mergeHead(current, head, 3).items.map(i => i.id), ['n1', 'n2', 'o1', 'o2', 'o3'])
  // 满页但有重合：接得上，照常并入。
  assert.deepEqual(mergeHead(current, [{ id: 'n1' }, { id: 'o1' }], 2).items.map(i => i.id), ['n1', 'o1', 'o2', 'o3'])
  // 当前是空列表：照常并入（不算替换）。
  assert.equal(mergeHead([], head, 2).replaced, undefined)
})

// ---- v7 N2：记住上次停留的分类；详情做减法 ----

test('news page remembers the last category unless the address says otherwise', async () => {
  const { storedNewsCategory, withRememberedCategory } = await import('./newsPageModel.ts')
  assert.equal(storedNewsCategory('macro'), 'macro')
  assert.equal(storedNewsCategory('mine'), 'mine')
  assert.equal(storedNewsCategory('bogus'), '')
  assert.equal(storedNewsCategory(null), '')
  assert.equal(new URLSearchParams(withRememberedCategory([], 'unread=1', 'macro')).get('category'), 'macro')
  assert.equal(withRememberedCategory([], 'category=all', 'macro'), 'category=all', '地址里写了分类（书签、通知、链接）照地址来')
  assert.equal(withRememberedCategory(['cls:1'], '', 'macro'), '', '打开某一条详情时不套用')
  assert.equal(withRememberedCategory([], '', ''), '')
})

test('news detail: no rule-summary box without AI, actions right under the title, related securities stream live', async () => {
  const { readFileSync } = await import('node:fs')
  const page = readFileSync(new URL('./NewsPage.tsx', import.meta.url), 'utf8')
  assert.match(page, /\{aiMode === 'ai' && <NewsAIDigest simAccount=\{simAccount\} item=\{item\} ai=\{ai\} \/>\}/, '没开 AI 摘要时不渲染复读正文的规则摘要框')
  const title = page.indexOf('className="news-detail-title"')
  const ops = page.indexOf('data-news-ops=""')
  const body = page.indexOf('className="news-content"')
  assert.ok(title > 0 && ops > title && ops < body, '去看盘、标为已读在标题下面、正文上面')
  assert.match(page.slice(ops, ops + 1200), /去看盘页/)
  assert.match(page.slice(ops, ops + 1200), /标为已读/)
  assert.match(page.slice(ops, ops + 1600), /data-jump="ai-settings"/, 'AI 摘要没开的原因是直达设置的链接')
  assert.match(page, /function DetailSecurities[\s\S]*?useQuoteFeed\(live\)/)
  assert.match(page, /data-live-price=\{String\(snap\.price\)\}/)
})

test('settings: “网页弹出与系统通知” is the first notify group; message center links straight to it', async () => {
  const { readFileSync } = await import('node:fs')
  const group = readFileSync(new URL('../../settings/NotifyGroup.tsx', import.meta.url), 'utf8')
  const first = group.indexOf('<SettingGroup')
  assert.match(group.slice(first, first + 200), /网页弹出与系统通知/)
  assert.ok(group.indexOf('网页弹出与系统通知') < group.indexOf('收盘后自动推送'))
  const center = readFileSync(new URL('../../ui/MessageCenter.tsx', import.meta.url), 'utf8')
  assert.match(center, /pageHref\('settings', \{ tab: 'notify', item: 'news\.notify\.thresholds' \}\)/)
})

// Fable 评审 #151 第 1 条：推流断开时详情里的实时价退回 30 秒报价，不停在最后一笔。
test('detail live prices fall back to the 30-second quote while the stream is reconnecting or offline', async () => {
  const { streamQuoteUsable } = await import('./newsPageModel.ts')
  assert.equal(streamQuoteUsable('connected'), true)
  assert.equal(streamQuoteUsable('connecting'), true)
  assert.equal(streamQuoteUsable('idle'), true)
  assert.equal(streamQuoteUsable('reconnecting'), false)
  assert.equal(streamQuoteUsable('offline'), false)
  const { readFileSync } = await import('node:fs')
  const page = readFileSync(new URL('./NewsPage.tsx', import.meta.url), 'utf8')
  assert.match(page, /const streaming = streamQuoteUsable\(useStreamStatus\(\)\)/)
  assert.match(page, /i < LIVE_SECS && streaming \? <LiveQuote [^>]*\/> : <QuoteChange quote=\{quotes\[code\]\} \/>/)
})

// Fable 评审 #151 建议 4：只记住用户自己点的分类；从通知、书签带着 category 进来不改记住的值。
test('only a category the user clicks is remembered', async () => {
  const { readFileSync } = await import('node:fs')
  const page = readFileSync(new URL('./NewsPage.tsx', import.meta.url), 'utf8')
  const writes = page.match(/writeStorage\(NEWS_CATEGORY_KEY/g) ?? []
  assert.equal(writes.length, 1, '只在一处写')
  assert.match(page, /onClick=\{\(\) => \{ writeStorage\(NEWS_CATEGORY_KEY, filter\); setRoute\(\{ category: filter, id: '' \}\) \}\}/)
})

test('从持仓动态进多标的资讯，详情、看盘和只看统计沿用所点持仓，不能注入无关代码', async () => {
  const { detailCodes } = await import('./newsPageModel.ts')
  const state = parseNewsRoute(['cls:1'], 'fromCode=002594', false)
  assert.equal(state.fromCode, '002594')
  assert.match(newsRouteHash(state), /fromCode=002594/)
  assert.equal(parseNewsRoute([], 'fromCode=002594', true).fromCode, undefined)
  assert.equal(parseNewsRoute(['cls:1'], 'fromCode=bogus', false).fromCode, undefined)
  const codes = ['300695', 'sz002594', '002594']
  assert.deepEqual(detailCodes(codes, state.fromCode), ['002594', '300695'])
  assert.deepEqual(detailCodes(codes, '600519'), ['300695', '002594'])
  assert.deepEqual(detailCodes(codes), ['300695', '002594'])
})

test('头条按返回窗口标日期，上午可跨到昨天，中午起只看当天', () => {
  const now = Date.parse('2026-12-26T10:00:00+08:00')
  assert.equal(topWindow(now - 86400000, now), '近 24 小时')
  assert.equal(topWindow(Date.parse('2026-12-26T00:00:00+08:00'), now + 7200000), '今天')
  assert.equal(publishedAt({ ts: Date.parse('2026-12-25T14:37:00+08:00') }, true), '12-25 14:37')
})

test('最新一条、列表和头条都按发布时间，不用首次采集时间', () => {
  const item = { ts: Date.parse('2026-12-26T07:39:21+08:00'), firstSeen: Date.parse('2026-12-26T07:41:00+08:00') }
  assert.equal(publishedAt(item), '07:39')
  assert.equal(publishedAt(item, true), '12-26 07:39')
})
