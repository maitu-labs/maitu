import type { NewsItem } from './api'

export type NewsMergeResult = { items: NewsItem[]; added: NewsItem[]; upgraded: NewsItem[] }
export type NewsFilter = { market: string; important: boolean; watched: boolean; kind: 'flash' | 'announcement' }
export type NewsPushSettings = { enabled: boolean; minImportance: number; watchedMinImportance: number; quietStart: string; quietEnd: string; dryRun?: boolean }

export function mergeNewsItems(current: NewsItem[], incoming: NewsItem[], limit = 300): NewsMergeResult {
  const byID = new Map(current.map(item => [item.id, item]))
  const added: NewsItem[] = []
  const upgraded: NewsItem[] = []
  for (const item of incoming) {
    const previous = byID.get(item.id)
    if (!previous) added.push(item)
    else if (item.importance > previous.importance) upgraded.push(item)
    byID.set(item.id, item)
  }
  return { items: [...byID.values()].sort((a, b) => b.ts - a.ts || b.id.localeCompare(a.id)).slice(0, limit), added, upgraded }
}

export function newsCursor(items: NewsItem[]): { firstSeen: number; id: string } | null {
  if (items.length === 0) return null
  const last = items[items.length - 1]
  return { firstSeen: last.firstSeen || last.ts, id: last.id }
}

export function olderCursor(items: NewsItem[]): { ts: number; id: string } | null {
  if (items.length === 0) return null
  const last = items[items.length - 1]
  return { ts: last.ts, id: last.id }
}

export function matchesNewsFilter(item: NewsItem, filter: NewsFilter): boolean {
  if (filter.market && item.market !== filter.market) return false
  if (filter.important && item.importance < 2) return false
  const announcement = item.tags.includes('announcement')
  if (filter.kind === 'announcement') return announcement
  return !announcement || item.importance >= 2
}

export function needsServerRefill(item: NewsItem, filter: NewsFilter): boolean {
  if (filter.watched) return true
  return filter.kind === 'flash' && item.tags.includes('announcement') && item.importance < 2
}

export function planIngest(incoming: NewsItem[], seenIDs: Set<string>, { countUnread = false }: { countUnread?: boolean } = {}): { fresh: NewsItem[]; critical: NewsItem | null } {
  const fresh = incoming.filter(item => !seenIDs.has(item.id))
  let critical: NewsItem | null = null
  if (countUnread) {
    for (const item of fresh) if (item.importance === 3) critical = item
  }
  return { fresh, critical }
}

export function summaryRequestCursor(summary: { minFirstSeen: number }): string | undefined { return summary.minFirstSeen > 0 ? `${summary.minFirstSeen - 1},` : undefined }

// planRefillStep 补拉循环的单步决策：筛选切换（generation 变化）或组件停止后，
// 进行中的旧筛选响应必须丢弃，不能写进新列表；满页继续翻页，短页结束。
export function planRefillStep({ stopped, generation, currentGeneration, count }: { stopped: boolean; generation: number; currentGeneration: number; count: number }): 'discard' | 'done' | 'continue' {
  if (stopped || generation !== currentGeneration) return 'discard'
  return count < 50 ? 'done' : 'continue'
}

// RL0a：请求查询串只由 URLSearchParams 编码一次，调用方不得再 encodeURIComponent，
// 否则后端 URL.Query 解码一次后 id 仍含 %3A，SQL 字节比较使游标永不前进。
export type NewsQueryOptions = { limit?: number; since?: number; after?: string; before?: string; market?: string; minImportance?: number; watched?: boolean; kind?: 'flash' | 'announcement'; collapse?: 'cluster'; codes?: string[]; category?: string; q?: string; unread?: boolean; id?: string; sources?: string[] }

export function newsQuery(opts: NewsQueryOptions = {}): string {
  const q = new URLSearchParams()
  q.set('limit', String(opts.limit ?? 50))
  if (opts.since) q.set('since', String(opts.since))
  if (opts.after) q.set('after', opts.after)
  if (opts.before) q.set('before', opts.before)
  if (opts.market) q.set('market', opts.market)
  if (opts.minImportance) q.set('minImportance', String(opts.minImportance))
  if (opts.watched) q.set('watched', '1')
  if (opts.kind) q.set('kind', opts.kind)
  if (opts.collapse) q.set('collapse', opts.collapse)
  if (opts.category) q.set('category', opts.category)
  if (opts.q && opts.q.trim()) q.set('q', opts.q.trim())
  if (opts.unread) q.set('unread', '1')
  if (opts.id) q.set('id', opts.id)
  if (opts.sources?.length) q.set('sources', opts.sources.join(','))
  const codes = [...new Set((opts.codes ?? []).filter((code) => /^\d{6}$/.test(code)))].slice(0, 50)
  if (codes.length) q.set('codes', codes.join(','))
  return q.toString()
}

// 新闻来源链接只允许 http / https（新闻是不可信文本，禁止 javascript: 等伪协议）。
export function safeExternalURL(value: string): string {
  return typeof value === 'string' && /^https?:\/\//i.test(value.trim()) ? value.trim() : ''
}

/**
 * 场内基金代码段（前端唯一的一份，v7-W7 跟进合并）：沪 50/51/52/56/58，深 15/16/18。
 * A 股股票（60/68、00/30、北交所 4/8/92）和指数都不以这些开头，所以 52（沪市新 ETF 段）、18（深市封闭式基金）加进来
 * 只会把原来误判成股票的基金认对。Go 侧对应 internal/quote/tdxunit.go 的 TDXFundCode（按市场判断）。
 */
const EXCHANGE_FUND_PREFIX = /^(15|16|18|50|51|52|53|55|56|58)/

/** 6 位代码是不是场内基金（手输 #/watch/stock/510300 时按场内基金打开）。 */
export const isExchangeFundCode = (code: string): boolean => /^\d{6}$/.test(code) && EXCHANGE_FUND_PREFIX.test(code)

// 证券代码 → 看盘类别（场内基金前缀）。
export function newsCodeKind(code: string): 'fund' | 'stock' {
  return EXCHANGE_FUND_PREFIX.test(code) ? 'fund' : 'stock'
}

// RL0a 无进展保护：游标未前进、本页没有任何新 id、或达到单次补拉页数上限时立即结束。
export function refillProgress({ prevCursor, nextCursor, freshCount, pages, maxPages = 20 }: { prevCursor: string; nextCursor: string; freshCount: number; pages: number; maxPages?: number }): 'stop' | 'continue' {
  if (!nextCursor || nextCursor === prevCursor || freshCount === 0 || pages >= maxPages) return 'stop'
  return 'continue'
}

// N7 突发新闻推送设置：旧配置没有 news.push 键时按默认值处理，绝不因此开启推送。
export const defaultNewsPush: NewsPushSettings = { enabled: false, minImportance: 3, watchedMinImportance: 2, quietStart: '', quietEnd: '' }

export function readNewsPush(cfg: unknown): NewsPushSettings {
  return { ...defaultNewsPush, ...((cfg as { news?: { push?: Partial<NewsPushSettings> } } | null | undefined)?.news?.push ?? {}) }
}

// withNewsPush 只替换 news.push，保留 news 其余字段与整个配置，避免整包保存时丢失 news 配置。
export function withNewsPush<T extends { news?: object }>(cfg: T, push: NewsPushSettings): T {
  return { ...cfg, news: { ...cfg.news, push: { ...push } } }
}

export function newsMarkerDate(ts: number, tradingDates: string[]): string | null {
  const parts = new Intl.DateTimeFormat('en-US', { timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit' }).formatToParts(new Date(ts))
  const values = Object.fromEntries(parts.filter(part => part.type !== 'literal').map(part => [part.type, part.value]))
  const date = `${values.year}-${values.month}-${values.day}`
  return tradingDates.find(item => item >= date) ?? null
}

// newsLLMLabel 把可选 LLM 标签拼成纯文本小标签（利好/利空 + 最多 3 个板块）；
// 中性、无标签或字段非法时返回空串，调用方不渲染。
export function newsLLMLabel(item: { llmSentiment?: string; llmSectors?: string[] } | null | undefined): string {
  const sentiment = item?.llmSentiment
  if (sentiment !== '利好' && sentiment !== '利空') return ''
  const sectors = Array.isArray(item!.llmSectors)
    ? item!.llmSectors.filter(s => typeof s === 'string' && s.trim() !== '').slice(0, 3)
    : []
  return sectors.length > 0 ? `${sentiment} · ${sectors.join(' / ')}` : sentiment
}

// V11：很多源把整段正文塞进标题（“【要点】正文……”）。列表、通知与详情统一拆成“标题 + 正文”：
// 标题以【…】开头且括号内 4–60 个字时取括号内文字作标题，其余作正文；否则标题原样、正文为与标题不同的 content。
// 正文开头与标题重复的部分去掉，避免同一句话显示两遍。
export function newsHeadline(item: { title?: string; content?: string }): { headline: string; body: string } {
  const title = (item.title ?? '').trim()
  const content = (item.content ?? '').trim()
  const text = title || content
  const bracket = /^【([^】]{4,60})】\s*([\s\S]*)$/.exec(text)
  let headline = text
  let body = title && content !== title ? content : ''
  if (bracket) {
    headline = bracket[1].trim()
    const rest = bracket[2].trim()
    if (!body || body === text) body = rest
  }
  for (const prefix of [`【${headline}】`, headline]) {
    if (body.startsWith(prefix)) body = body.slice(prefix.length).replace(/^[。，、：:,.;；\s]+/, '').trim()
  }
  return { headline, body }
}
