// V11 资讯页的纯逻辑（可被 node --test 直接导入）：路由参数、时间分组、级别筛选、键盘上下条。
import { simAccountFromQuery } from '../../quoteTargets.ts'
import { bjClock, bjDateTime } from '../../fmt.ts'
import { CATEGORY_FILTERS, type NewsCategoryFilter } from '../../notifyRules.ts'
import { newsCodeKind, newsQuery, type NewsQueryOptions } from '../../newsLogic.ts'

export type LevelFilter = 0 | 1 | 2 | 3
export const LEVEL_OPTIONS: readonly { value: LevelFilter; label: string }[] = [
  { value: 0, label: '全部' }, { value: 1, label: '≥一般' }, { value: 2, label: '≥重要' }, { value: 3, label: '紧急' },
]

export type NewsPageState = { category: NewsCategoryFilter; level: LevelFilter; unread: boolean; q: string; sources: string[]; id: string; fromCode?: string; simAccount?: number }

/** v5 W7：资讯页的两个分段。日历标签的地址是 #/news?tab=calendar（原事件日历）。 */
export type NewsTab = 'news' | 'calendar'

/** 从地址的查询串读分段；只认 tab=calendar，其余都是“资讯”。 */
export function parseNewsTab(query: string): NewsTab {
  return new URLSearchParams(query).get('tab') === 'calendar' ? 'calendar' : 'news'
}

/** 分段的地址：资讯是 #/news，日历是 #/news?tab=calendar。 */
export function newsTabHash(tab: NewsTab): string {
  return tab === 'calendar' ? '#/news?tab=calendar' : '#/news'
}

/** 解析资讯页地址：#/news/<id>?category=&level=&unread=1&q=&sources=a,b。未知分类回落到“与我相关”或“全部”。 */
export function parseNewsRoute(rest: string[], query: string, hasMine: boolean): NewsPageState {
  const params = new URLSearchParams(query)
  const rawCategory = params.get('category') ?? ''
  const category = (CATEGORY_FILTERS as readonly string[]).includes(rawCategory) ? (rawCategory as NewsCategoryFilter) : hasMine ? 'mine' : 'all'
  const level = Number(params.get('level'))
  const fromCode = params.get('fromCode') ?? ''
  return {
    category,
    level: (level === 1 || level === 2 || level === 3 ? level : 0) as LevelFilter,
    unread: params.get('unread') === '1',
    q: (params.get('q') ?? '').slice(0, 64),
    sources: (params.get('sources') ?? '').split(',').map(s => s.trim()).filter(Boolean),
    id: rest[0] ?? '',
    ...(params.has('simAccount') ? { simAccount: simAccountFromQuery(params) } : {}),
    ...(rest[0] && /^\d{6}$/.test(fromCode) ? { fromCode } : {}),
  }
}

/** 资讯页地址（不含详情 id 以外的默认值）。 */
export function newsRouteHash(state: NewsPageState): string {
  const params = new URLSearchParams()
  params.set('category', state.category)
  if (state.id && state.fromCode) params.set('fromCode', state.fromCode)
  if (state.simAccount !== undefined) params.set('simAccount', String(state.simAccount))
  if (state.level) params.set('level', String(state.level))
  if (state.unread) params.set('unread', '1')
  if (state.q.trim()) params.set('q', state.q.trim())
  if (state.sources.length) params.set('sources', state.sources.join(','))
  return `#/news${state.id ? `/${encodeURIComponent(state.id)}` : ''}?${params.toString()}`
}

/** 只在原文的关联证券中提到前面，不能靠地址给新闻添加标的。 */
export function detailCodes(codes: string[], fromCode?: string): string[] {
  const unique = [...new Set(codes.map(code => code.replace(/^(sh|sz|bj)/i, '')).filter(code => /^\d{6}$/.test(code)))]
  if (!fromCode || !unique.includes(fromCode)) return unique
  return [fromCode, ...unique.filter(code => code !== fromCode)]
}

const DAY_MS = 86_400_000
const BJ_OFFSET = 8 * 3600_000

export function topWindow(since: number, received: number): string {
  return bjDay(since) < bjDay(received) ? '近 24 小时' : '今天'
}

export function publishedAt(item: { ts: number }, withDate = false): string {
  return withDate ? bjDateTime(item.ts, { year: false, seconds: false }) : bjClock(item.ts, false)
}

function bjDay(ts: number): number {
  return Math.floor((ts + BJ_OFFSET) / DAY_MS)
}

/**
 * 列表按时间分组（北京时间）：今天按整点（“10:00 以后”），昨天与更早按日期。
 * 输入已按时间倒序；输出保持顺序。
 */
export function groupByTime<T extends { ts: number }>(items: T[], now: number): { label: string; items: T[] }[] {
  const today = bjDay(now)
  const groups: { label: string; items: T[] }[] = []
  for (const item of items) {
    const day = bjDay(item.ts)
    let label: string
    if (day === today) {
      const hour = new Date(item.ts + BJ_OFFSET).getUTCHours()
      label = `今天 ${String(hour).padStart(2, '0')}:00 以后`
    } else if (day === today - 1) {
      label = '昨天'
    } else {
      const date = new Date(item.ts + BJ_OFFSET)
      label = `${date.getUTCMonth() + 1} 月 ${date.getUTCDate()} 日`
    }
    const last = groups[groups.length - 1]
    if (last && last.label === label) last.items.push(item)
    else groups.push({ label, items: [item] })
  }
  return groups
}

/** J/K 上下条：没有选中时 J 选第一条、K 选最后一条；到头停住。 */
export function stepSelection(ids: string[], current: string, delta: 1 | -1): string {
  if (ids.length === 0) return ''
  const index = ids.indexOf(current)
  if (index < 0) return delta > 0 ? ids[0] : ids[ids.length - 1]
  return ids[Math.min(ids.length - 1, Math.max(0, index + delta))]
}

/** 涨跌幅文本（输入为小数，0.0261 = +2.61%）：带正负号与箭头（色弱也能分辨），两位小数。 */
export function changeText(ratio: number): string {
  if (!Number.isFinite(ratio)) return ''
  const pct = ratio * 100
  const sign = pct > 0 ? '+' : pct < 0 ? '−' : ''
  const arrow = pct > 0 ? '▲' : pct < 0 ? '▼' : ''
  return `${arrow}${sign}${Math.abs(pct).toFixed(2)}%`
}

export type NewsNoteDraft = { target: string; title: string; content: string; tags: string }

/**
 * 从资讯生成研究笔记草稿（V11 详情页就地记笔记）。有关联证券时记到该证券（target 与看盘页笔记一致：kind:code），
 * 否则记到通用笔记。内容只放标题、来源、时间、原文链接与一行“我的判断”，不搬正文（正文在资讯里随时能看）。
 */
export function newsNoteDraft(
  item: { id: string; ts: number; headline: string; category?: string; sources: string[]; url?: string },
  code: string | null,
  labels: { category: string; sources: string },
): NewsNoteDraft {
  const time = new Date(item.ts + 8 * 3600_000).toISOString().slice(0, 16).replace('T', ' ')
  const lines = [`资讯：${item.headline}`, `来源：${labels.sources} · ${time}（北京时间）`]
  if (item.url) lines.push(`原文：${item.url}`)
  lines.push('', '我的判断：')
  return {
    target: code ? `${newsCodeKind(code)}:${code}` : 'general',
    title: Array.from(item.headline).slice(0, 120).join(''),
    content: lines.join('\n'),
    tags: ['资讯', labels.category].filter(Boolean).join(','),
  }
}

/** v4 P18（复评 P2-2）：资讯列表在共享缓存里的 key（按第一页的请求参数，与请求地址的查询串一致）。 */
export function newsListCacheKey(opts: NewsQueryOptions): string {
  return `news-list:${newsQuery({ ...opts, before: undefined })}`
}

// ---- v7 N1：新资讯自动并入列表 ----

/** 实时推来的一条资讯是否属于当前列表（分类与级别；搜索、来源、未读由重拉首页时服务端过滤）。 */
export function matchesFeed(state: Pick<NewsPageState, 'category' | 'level'>, item: { category?: string; importance: number; mine?: boolean }): boolean {
  if (state.level && item.importance < state.level) return false
  if (state.category === 'mine') return Boolean(item.mine)
  return state.category === 'all' || item.category === state.category
}

type HeadItem = { id: string; clusterId?: string }
const headKey = (item: HeadItem) => item.clusterId || item.id

/**
 * 把重新拉到的首页并入当前列表（不整表替换，已加载的更早资讯保留）：
 * - 首页里当前列表没有的事件（按 clusterId 判断）插在最前面，返回它们的 id 供高亮；
 * - 已有的事件原位更新（来源数、已读、级别可能变了），位置不动，避免列表跳动；
 * - 同一事件换了代表条目（id 变了）时也原位替换，不会出现两条；
 * - 首页满页（pageSize 条）且和当前列表一条都不重合：说明新来的超过一页，直接拼上去中间会断档（那一段既不显示、
 *   “加载更早”也补不回来），这时整表换成首页（replaced: true，调用方把“加载更早”打开），不高亮。
 */
export function mergeHead<T extends HeadItem>(current: T[], head: T[], pageSize = Infinity): { items: T[]; added: string[]; replaced?: boolean } {
  const byKey = new Map(head.map(item => [headKey(item), item]))
  const known = new Set(current.map(headKey))
  const fresh = head.filter(item => !known.has(headKey(item)))
  if (current.length > 0 && head.length >= pageSize && fresh.length === head.length) return { items: head, added: [], replaced: true }
  if (fresh.length === 0 && current.every(item => (byKey.get(headKey(item)) ?? item) === item)) return { items: current, added: [] }
  const seen = new Set<string>()
  const merged: T[] = []
  for (const item of [...fresh, ...current.map(item => byKey.get(headKey(item)) ?? item)]) {
    const key = headKey(item)
    if (seen.has(key)) continue
    seen.add(key)
    merged.push(item)
  }
  return { items: merged, added: fresh.map(item => item.id) }
}

/** 列表滚到离顶部这么近以内才直接并入；更往下时只累计条数（浮在列表上方的小条），回到顶部或点小条再并入，阅读位置不变。 */
export const AUTO_MERGE_TOP_PX = 24
export function canMergeNow(scrollTop: number): boolean {
  return scrollTop <= AUTO_MERGE_TOP_PX
}

/**
 * 没有显式选中时右侧显示的那一条：并入新资讯前先把当前显示的钉住，避免详情自己换成新来的第一条。
 * 筛选变了（重新加载）时清掉钉住的 id。
 */
export function effectiveSelection(routeId: string, pinned: string, ids: string[]): string {
  if (routeId) return routeId
  if (pinned && ids.includes(pinned)) return pinned
  return ids[0] ?? ''
}

// ---- v7 N2：资讯页记住上次停留的分类（只存在这个浏览器） ----

export const NEWS_CATEGORY_KEY = 'mt-news-category'

/** 记住的分类：不在分类列表里（被改坏、旧版本的值）时当作没有。 */
export function storedNewsCategory(raw: string | null | undefined): NewsCategoryFilter | '' {
  return raw && (CATEGORY_FILTERS as readonly string[]).includes(raw) ? (raw as NewsCategoryFilter) : ''
}

/**
 * 进资讯页时地址里没写分类、也不是打开某一条详情时，带上记住的分类；地址里写了的（书签、通知、别处的链接）照地址来。
 * 返回补好的查询串。
 */
export function withRememberedCategory(rest: string[], query: string, remembered: string): string {
  const params = new URLSearchParams(query)
  if (params.has('category') || rest[0] || !remembered) return query
  params.set('category', remembered)
  return params.toString()
}

/**
 * v7 N2（Fable 评审 #151 第 1 条）：资讯详情里前 3 只关联证券的推流现价什么时候能用。推流重连中或离线时快照停在最后一笔，
 * 这时退回列表那份 30 秒刷新一次的报价（只显示涨跌），不显示停住的推流现价。
 */
export function streamQuoteUsable(status: string): boolean {
  return status !== 'reconnecting' && status !== 'offline'
}
