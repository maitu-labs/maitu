import test from 'node:test'
import assert from 'node:assert/strict'
import {
  CATEGORY_GAP_MS, clusterKey, createLimiter, defaultNewsNotify, inQuietHours, notifyAllows, notifyTarget, planNotify, readNewsNotify,
  rememberSeen, securityNewsHref, sourceCount, toastSticky, withNewsNotify,
} from './notifyRules.ts'

// 与 internal/config/news_notify_test.go 的 TestNewsNotifyAllowsMatrix 一一对应：前后端阈值口径必须一致。
test('notifyAllows mirrors the Go threshold matrix', () => {
  const cases = [
    ['macro', 2, false, true],
    ['macro', 1, false, false],
    ['announcement', 2, false, true],
    ['industry', 2, false, false],
    ['industry', 3, false, true],
    ['industry', 2, true, true], // 与我相关降一级
    ['overseas', 1, true, true], // “与我相关”行 ≥一般
    ['crypto', 3, false, false],
    ['market', 3, false, true],
    ['', 3, false, true], // 未知分类按市场
    ['macro', 0, true, false],
  ]
  for (const [category, importance, mine, want] of cases) {
    assert.equal(notifyAllows(defaultNewsNotify, { id: 'x', category, importance, mine }), want, `${category}/${importance}/${mine}`)
  }
  const strict = { ...defaultNewsNotify, mineBoost: false, thresholds: { ...defaultNewsNotify.thresholds, mine: 0 } }
  assert.equal(notifyAllows(strict, { id: 'x', category: 'industry', importance: 2, mine: true }), false)
})

test('notifyAllows never pops intraday unusual-move flashes', () => {
  assert.equal(notifyAllows(defaultNewsNotify, { id: 'u', source: 'tdx_unusual', category: 'market', importance: 1, mine: true }), false)
})

test('readNewsNotify clamps values and keeps defaults for missing rows', () => {
  const cfg = readNewsNotify({ news: { notify: { thresholds: { macro: 9, industry: -2 }, perMinute: 50, mineBoost: false, quietStart: '22:00', quietEnd: '07:00' } } })
  assert.equal(cfg.thresholds.macro, 3)
  assert.equal(cfg.thresholds.industry, 0)
  assert.equal(cfg.thresholds.announcement, 2)
  assert.equal(cfg.perMinute, 10)
  // v7 N1：0 = 不限制，也是默认值；负数按不限制。
  assert.equal(defaultNewsNotify.perMinute, 0)
  assert.equal(readNewsNotify({ news: { notify: {} } }).perMinute, 0)
  assert.equal(readNewsNotify({ news: { notify: { perMinute: -3 } } }).perMinute, 0)
  assert.equal(readNewsNotify({ news: { notify: { perMinute: 3 } } }).perMinute, 3)
  assert.equal(cfg.mineBoost, false)
  assert.deepEqual(readNewsNotify(null), defaultNewsNotify)
  const merged = withNewsNotify({ news: { enabled: true, push: { enabled: true } }, other: 1 }, cfg)
  assert.equal(merged.other, 1)
  assert.equal(merged.news.enabled, true)
  assert.deepEqual(merged.news.push, { enabled: true })
  assert.equal(merged.news.notify.thresholds.macro, 3)
})

test('inQuietHours uses Beijing time and supports spanning midnight', () => {
  const at = (hm) => Date.parse(`2026-12-10T${hm}:00+08:00`)
  const cfg = { quietStart: '22:00', quietEnd: '08:00' }
  assert.equal(inQuietHours(cfg, at('23:30')), true)
  assert.equal(inQuietHours(cfg, at('07:59')), true)
  assert.equal(inQuietHours(cfg, at('08:00')), false)
  assert.equal(inQuietHours({ quietStart: '12:00', quietEnd: '13:00' }, at('12:30')), true)
  assert.equal(inQuietHours({ quietStart: '12:00', quietEnd: '' }, at('12:30')), false)
})

test('planNotify pops each cluster once, then only updates its source count', () => {
  const limiter = createLimiter()
  const now = 1_000_000
  assert.deepEqual(planNotify(limiter, { id: 'a:1', clusterId: 'c1', category: 'macro', importance: 2 }, now, 3), { action: 'pop', key: 'c1' })
  assert.deepEqual(planNotify(limiter, { id: 'b:1', clusterId: 'c1', category: 'macro', importance: 3 }, now + 1000, 3), { action: 'update', key: 'c1' })
})

test('planNotify limits one per category per minute and the global per-minute cap, merging the rest', () => {
  const limiter = createLimiter()
  const now = 2_000_000
  assert.equal(planNotify(limiter, { id: '1', category: 'macro', importance: 2 }, now, 3).action, 'pop')
  assert.equal(planNotify(limiter, { id: '2', category: 'macro', importance: 2 }, now + 10_000, 3).action, 'merge')
  assert.equal(planNotify(limiter, { id: '3', category: 'industry', importance: 3 }, now + 11_000, 3).action, 'pop')
  assert.equal(planNotify(limiter, { id: '4', category: 'overseas', importance: 3 }, now + 12_000, 3).action, 'pop')
  // 全局每分钟 3 条已满。
  assert.equal(planNotify(limiter, { id: '5', category: 'announcement', importance: 2 }, now + 13_000, 3).action, 'merge')
  // 与我相关按自己的“分类”限频，不和宏观抢名额。
  const mineLimiter = createLimiter()
  assert.equal(planNotify(mineLimiter, { id: '6', category: 'macro', importance: 2 }, now, 3).action, 'pop')
  assert.equal(planNotify(mineLimiter, { id: '7', category: 'macro', importance: 2, mine: true }, now + 1000, 3).action, 'pop')
  // 一分钟后名额恢复，同分类也能再弹。
  assert.equal(planNotify(limiter, { id: '8', category: 'macro', importance: 2 }, now + CATEGORY_GAP_MS + 13_001, 3).action, 'pop')
})

// v7 N1：不限制时没有全局上限，也没有“同分类 60 秒 1 条”，只保留同一事件只弹一次（多个来源只更新来源数）。
test('planNotify with no limit pops every new event and still dedupes clusters', async () => {
  const { PER_MINUTE_OPTIONS, perMinuteLabel } = await import('./notifyRules.ts')
  const limiter = createLimiter()
  const now = 3_000_000
  for (let i = 0; i < 12; i++) {
    assert.equal(planNotify(limiter, { id: `m${i}`, category: 'macro', importance: 2 }, now + i * 100, 0).action, 'pop', `#${i}`)
  }
  assert.deepEqual(planNotify(limiter, { id: 'other-source', clusterId: 'm3', category: 'macro', importance: 3 }, now + 5000, 0), { action: 'update', key: 'm3' })
  assert.equal(planNotify(limiter, { id: 'neg', category: 'macro', importance: 2 }, now + 6000, -1).action, 'pop', 'negative means no limit too')
  assert.equal(PER_MINUTE_OPTIONS[0], 0)
  assert.equal(perMinuteLabel(0), '不限制')
  assert.equal(perMinuteLabel(3), '3 条')
})

test('toast stickiness, targets and helpers', () => {
  assert.equal(toastSticky(3), true)
  assert.equal(toastSticky(2), false)
  assert.equal(notifyTarget({ id: 'cls:1', codes: ['600519'] }), '#/watch/stock/600519?news=cls%3A1')
  assert.equal(notifyTarget({ id: 'cls:2', codes: ['510300'] }), '#/watch/fund/510300?news=cls%3A2')
  assert.equal(notifyTarget({ id: 'cls:3', codes: [] }), '#/news/cls%3A3')
  assert.equal(securityNewsHref('000001'), '#/watch/stock/000001')
  assert.equal(clusterKey({ id: 'a', clusterId: '' }), 'a')
  assert.equal(clusterKey({ id: 'a', clusterId: 'c' }), 'c')
  assert.equal(sourceCount(['a', 'b', 'a']), 2)
  assert.equal(sourceCount([], 'x'), 1)
  assert.deepEqual(rememberSeen(['a', 'b', 'c'], 'a', 3), ['b', 'c', 'a'])
  assert.deepEqual(rememberSeen(['a', 'b', 'c'], 'd', 3), ['b', 'c', 'd'])
})

test('opening a notification folds the other sticky ones and drops the transient ones', async () => {
  const { foldAfterOpen } = await import('./notifyRules.ts')
  const toasts = [{ key: 'a', sticky: true }, { key: 'b', sticky: false }, { key: 'c', sticky: true }, { key: 'restore', sticky: true }]
  const folded = foldAfterOpen(toasts, 'c')
  assert.deepEqual(folded.toasts.map(t => t.key), ['a', 'restore'])
  assert.deepEqual([...folded.hidden].sort(), ['a', 'restore'])
})

test('a new notification only reveals itself, and is held back while the user is typing', async () => {
  const { revealOnPush } = await import('./notifyRules.ts')
  const hidden = new Set(['a', 'restore'])
  assert.deepEqual([...revealOnPush(hidden, { key: 'n', sticky: false }, false)].sort(), ['a', 'restore'])
  assert.deepEqual([...revealOnPush(hidden, { key: 'a', sticky: true }, false)], ['restore'])
  assert.equal(revealOnPush(hidden, { key: 'n', sticky: false }, true), null)
  assert.deepEqual([...revealOnPush(hidden, { key: 'u', sticky: true }, true)].sort(), ['a', 'restore', 'u'])
})

test('only one notification card is expanded at a time; single items win over digests', async () => {
  const { pickExpanded } = await import('./notifyRules.ts')
  const digest = { key: 'restore', sticky: true, kind: 'restore' }
  const older = { key: 'a', sticky: true, kind: 'item' }
  const newer = { key: 'b', sticky: false, kind: 'item' }
  const merged = { key: 'merged', sticky: false, kind: 'merged' }
  let r = pickExpanded([older, digest, newer, merged])
  assert.deepEqual(r.expanded.map(t => t.key), ['b'])
  assert.deepEqual(r.overflow.map(t => t.key), ['a', 'restore', 'merged'])
  r = pickExpanded([digest, merged])
  assert.deepEqual(r.expanded.map(t => t.key), ['merged'])
  r = pickExpanded([older])
  assert.deepEqual(r, { expanded: [older], overflow: [] })
  assert.equal(pickExpanded([older, newer, digest], 3).overflow.length, 0)
  // 带相关股票的单条资讯优先于更新的无股票资讯
  r = pickExpanded([older, newer], 1, (t) => t.key === 'a')
  assert.deepEqual(r.expanded.map(t => t.key), ['a'])
})

// v4 P18（复评 P2-1）：紧急通知 30 秒后收起；会盖住“不能挡”的区域时不浮出来，由顶栏铃铛提示。
test('urgent notices fold after 30s and dock when they would cover protected areas', async () => {
  const { URGENT_FOLD_MS, NOTIFY_AVOID_SELECTORS, NOTIFY_AVOID_WIDE_SELECTORS, boxesOverlap, notifyStackBox, shouldDockNotices } = await import('./notifyRules.ts')
  assert.equal(URGENT_FOLD_MS, 30_000)
  // 1280×800 首页：右栏“数据状态”一直到视口底部，右下角的通知会盖住它 → 收进顶栏
  const vp = { width: 1280, height: 800 }
  const stack = notifyStackBox(vp, 110)
  assert.deepEqual(stack, { left: 904, top: 674, right: 1264, bottom: 784 })
  const dataStatus = { left: 928, top: 628, right: 1258, bottom: 800 }
  assert.equal(shouldDockNotices(stack, [dataStatus], vp), true)
  // 1440×900：首屏三块都在通知上方 → 照常浮出来
  const wide = { width: 1440, height: 900 }
  assert.equal(shouldDockNotices(notifyStackBox(wide, 110), [{ left: 1080, top: 520, right: 1420, bottom: 760 }], wide), false)
  // 滚出视口的区域不算；没有尺寸的不算
  assert.equal(shouldDockNotices(stack, [{ left: 900, top: 900, right: 1200, bottom: 1000 }, { left: 1000, top: 700, right: 1000, bottom: 700 }], vp), false)
  // 贴边（4px 以内）也算挡住
  assert.equal(boxesOverlap({ left: 0, top: 0, right: 10, bottom: 10 }, { left: 12, top: 0, right: 20, bottom: 10 }), true)
  assert.equal(boxesOverlap({ left: 0, top: 0, right: 10, bottom: 10 }, { left: 20, top: 0, right: 30, bottom: 10 }), false)
  // 窄屏：两边各 8px、整宽
  assert.deepEqual(notifyStackBox({ width: 390, height: 844 }, 36), { left: 8, top: 800, right: 382, bottom: 836 })
  // 要避开的东西：设置页开关、云图图例、资讯详情关联证券（data-notify-avoid）；宽屏另加首页首屏三块（v5 没有数据状态卡）
  assert.ok(NOTIFY_AVOID_SELECTORS.some((s) => s.includes('role="switch"')))
  assert.ok(NOTIFY_AVOID_SELECTORS.includes('[data-ux-block="cloud-legend"]'))
  assert.ok(NOTIFY_AVOID_SELECTORS.includes('[data-notify-avoid]'))
  assert.deepEqual(NOTIFY_AVOID_WIDE_SELECTORS.map((s) => s.match(/"(.+)"/)[1]), ['market-strip', 'my-day', 'position'])
})

test('news detail marks its related securities as an area notices must not cover', async () => {
  const { readFileSync } = await import('node:fs')
  const src = readFileSync(new URL('./pages/news/NewsPage.tsx', import.meta.url), 'utf8')
  assert.match(src, /className="news-detail-secs" data-notify-avoid/)
  // v5 W2（方案 5.2）：紧急资讯改为顶栏下方的单行条，3 秒后收进消息中心；v7 N1 起是悬浮层（不占文档流）。
  const center = readFileSync(new URL('./ui/NotificationCenter.tsx', import.meta.url), 'utf8')
  assert.match(center, /NOTIFY_BAR_MS/)
  assert.match(center, /data-notify-placement="float"/)
})

// v4 P18 补充：首页宽屏会挡住首屏三块时，紧急通知改在右上角出一行（不是只亮铃铛）；其他页面会挡内容时仍收进铃铛；窄屏照常在底部一行。
test('home page shows a compact top-right notice instead of only the bell', async () => {
  const { noticePlacement } = await import('./notifyRules.ts')
  assert.equal(noticePlacement(false, 'overview', 1440), 'top', '首页宽屏不挡首屏三块时也是一行（视口高时卡片会盖住第三行的重要资讯）')
  assert.equal(noticePlacement(false, 'overview', 2560), 'top')
  assert.equal(noticePlacement(false, 'overview', 1690), 'top')
  assert.equal(noticePlacement(true, 'overview', 1440), 'top')
  assert.equal(noticePlacement(false, 'overview', 390), 'float', '窄屏首页照常在底部一行')
  // 一行提示钉在页面顶部：往下滚后看不到，改为收进铃铛（红点立即出现）；滚回顶部再出现。
  assert.equal(noticePlacement(false, 'overview', 1920, 600), 'bell')
  assert.equal(noticePlacement(false, 'overview', 1920, 20), 'top')
  assert.equal(noticePlacement(false, 'watch', 1920, 600), 'float', '其他页面不看滚动位置')
  assert.equal(noticePlacement(true, 'overview', 1280), 'top')
  assert.equal(noticePlacement(true, 'overview', 390), 'bell', '窄屏不会因首屏三块而 dock')
  assert.equal(noticePlacement(true, 'settings', 1440), 'bell')
  assert.equal(noticePlacement(true, 'cloud', 1440), 'bell')
  assert.equal(noticePlacement(false, 'watch', 390), 'float')
  // v5 W2（方案 5.2）：外壳不再按 noticePlacement 摆放，所有页面统一是顶栏正下方的 34px 单行条。
  // v7 N1（主人 2026-12-21）：这一行改为悬浮层（fixed，不占文档流），出现、消失时页面元素不移动；位置是视口底部居中（Fable 评审：顶栏下方压标签栏和修复提示，右上、右下盖涨跌家数、逐笔、快捷下单）。
  const { readFileSync } = await import('node:fs')
  const center = readFileSync(new URL('./ui/NotificationCenter.tsx', import.meta.url), 'utf8')
  assert.match(center, /className="notify-bar-row"[^>]*data-notify-placement="float"/)
  assert.doesNotMatch(center, /notify-stack/, 'no floating card stack any more')
  const css = readFileSync(new URL('./ui/shell.css', import.meta.url), 'utf8')
  assert.match(css, /\.notify-bar-row \{[^}]*position: fixed;[^}]*bottom: calc\(16px \+ var\(--notify-lift, 0px\)\);[^}]*justify-content: center;[^}]*pointer-events: none;/)
  assert.doesNotMatch(css, /\.notify-bar-row \{[^}]*\btop:/, 'not under the top bar any more')
  assert.match(css, /@keyframes notify-bar-in \{ from \{ opacity: 0; transform: translateY\(6px\)/, 'slides up from below')
  assert.doesNotMatch(css, /\.notify-bar-row \{[^}]*position: sticky;/, 'must not take space in the document flow')
  assert.match(css, /\.notify-bar \{[^}]*height: 34px;/)
  assert.match(css, /animation: notify-bar-timer 3s linear forwards;/)
})

// v7 N1 复查：全新浏览器环境里刷新页面不再把两小时前的旧资讯重新弹一遍。
test('planRestore: pops the best unseen item; a browser with no record pops nothing and only files them', async () => {
  const { planRestore, RESTORE_WINDOW_MS } = await import('./notifyRules.ts')
  const now = 10_000_000
  const items = [
    { id: 'a', importance: 2, category: 'macro', ts: now - 60_000 },
    { id: 'b', importance: 3, category: 'macro', ts: now - 120_000 },
    { id: 'm', importance: 1, category: 'macro', ts: now - 300_000, mine: true },
    { id: 'old', importance: 3, category: 'macro', ts: now - RESTORE_WINDOW_MS - 1 },
    { id: 'seen', importance: 3, category: 'macro', ts: now - 1000 },
  ]
  const all = () => true
  let r = planRestore(items, new Set(['seen']), now, all)
  assert.equal(r.pop.id, 'm', '与我相关优先')
  assert.deepEqual(r.rest.map(i => i.id), ['b', 'a'], '其次级别高、时间新；超出 2 小时和弹过的不算')
  r = planRestore(items, null, now, all)
  assert.equal(r.pop, null, '本浏览器没有任何弹过记录：不弹旧资讯')
  assert.deepEqual(r.rest.map(i => i.id), ['m', 'seen', 'b', 'a'])
  assert.deepEqual(planRestore(items, new Set(), now, item => item.id === 'a'), { pop: items[0], rest: [] })
  const { readFileSync } = await import('node:fs')
  const center = readFileSync(new URL('./ui/NotificationCenter.tsx', import.meta.url), 'utf8')
  assert.match(center, /if \(first\) \{ remember\(clusterKey\(first\)\); deliver\(first, \{ restore: true \}\) \}/, '恢复弹出的那一条立即记为弹过')
})

// v7 N1 复查（Fable）：合并条、汇总里只有 1 条时按这一条显示，不写“另有 1 条资讯”。
test('a merged notice with a single item shows that item, never “另有 1 条”', async () => {
  const { loneItem } = await import('./notifyRules.ts')
  assert.deepEqual(loneItem([{ id: 'a' }]), { id: 'a' })
  assert.equal(loneItem([{ id: 'a' }, { id: 'b' }]), undefined)
  assert.equal(loneItem([]), undefined)
  assert.equal(loneItem(undefined), undefined)
  const { readFileSync } = await import('node:fs')
  const center = readFileSync(new URL('./ui/NotificationCenter.tsx', import.meta.url), 'utf8')
  assert.match(center, /const single = \(toast\.kind === 'item' \? toast\.item : undefined\) \?\? loneItem\(toast\.items\)/)
  assert.match(center, /if \(sysMerged\.current\.count > 1\)/, '系统通知：合并里只有这 1 条时按单条弹')
  const bell = readFileSync(new URL('./ui/NewsBell.tsx', import.meta.url), 'utf8')
  assert.match(bell, /const lone = record\.item \? undefined : loneItem\(record\.merged\)/)
})

// v7 N1（Fable 评审建议 3）：一波快讯时，已有 2 条在排队，新到的一般级不再排队，直接收进消息中心；重要、紧急照常排队。
test('skipQueue: general items skip the queue once two are waiting; important and urgent always queue', async () => {
  const { skipQueue, QUEUE_GENERAL_LIMIT } = await import('./notifyRules.ts')
  assert.equal(QUEUE_GENERAL_LIMIT, 2)
  assert.equal(skipQueue(0, 1), false)
  assert.equal(skipQueue(1, 1), false)
  assert.equal(skipQueue(2, 1), true)
  assert.equal(skipQueue(5, 1), true)
  assert.equal(skipQueue(5, 2), false)
  assert.equal(skipQueue(5, 3), false)
  const { readFileSync } = await import('node:fs')
  const center = readFileSync(new URL('./ui/NotificationCenter.tsx', import.meta.url), 'utf8')
  assert.match(center, /if \(skipQueue\(Math\.max\(0, visible - max\), toast\.item\.importance\)\) return/)
})
