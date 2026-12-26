// 资讯与事件日历。

export type EventChecks = Partial<Record<'cn' | 'us', { checkedAt?: string; verified: boolean }>>

export type CalendarDigest = { at: string; lines: string[] }
export type CalendarReminders = { enabled: boolean; recent: CalendarDigest[] | null }
export type CalendarEvent = { id: string | number; dateLabel?: string; kind?: string; code?: string; name?: string; type?: string; title: string; series?: string; date?: string; start?: string; end?: string; source?: string; closed?: boolean }
export type EventSyncKindReport = { kind: string; label: string; fetched: number; kept: number; inserted: number; error?: string }
export type EventSyncReport = { scope: 'watchlist' | 'market'; codes: number; inserted: number; kinds: EventSyncKindReport[]; message?: string; startedAt: string; finishedAt: string }
export type NewsItem = {
  id: string; source: string; ts: number; title: string; content: string; url: string; codes: string[]; tags: string[]; importance: number; clusterId: string; market: string; firstSeen: number; sources: string[]; llmSentiment?: string; llmSectors?: string[]; llmConfidence?: number
  // V11：规则分类、已读、与我相关（自选或持仓）、关联证券代码 → 名称（缺名时没有该键）
  category?: string; read?: boolean; mine?: boolean; names?: Record<string, string>
  /** 个股资讯里并进这一条的其他来源的 id。 */
  mergedIds?: string[]
}
export type NewsCount = { total: number; unread: number; important: number; urgent: number; unreadNotable: number }
export type NewsCounts = { windowStart: number; all: NewsCount; mine: NewsCount; categories: Record<string, NewsCount>; notableSince: number }
export type NewsNotifyConfigDTO = { thresholds: Record<string, number>; mineBoost?: boolean | null; perMinute: number; quietStart: string; quietEnd: string }
// ---- v4 P10：资讯 AI 摘要与影响判断（方案 7.4，决策 D4）----
export type NewsAIDirection = '利好' | '利空' | '中性' | '不确定'
export type NewsAITarget = { type: 'stock' | 'industry'; code: string; name: string }
/** 模型给出、已通过校验的摘要；只有 AI 生效（模型已配置且开关打开）时接口才返回。 */
export type NewsAIDigest = { summary: string; targets: NewsAITarget[]; direction: NewsAIDirection; evidence: string; newsId: string; at: number }
export type NewsItemWithAI = NewsItem & { ai?: NewsAIDigest }
export type NewsAIStatus = { configured: boolean; llmTags: boolean; enabled: boolean; reason?: string }
export type NewsAIHorizon = { horizon: number; n: number; hitRate: number | null; avgExcess: number | null }
export type NewsAITrack = { count: number; since?: string; minSamples: number; horizon: number; sufficient: boolean; horizons: NewsAIHorizon[]; text: string; basis: string }
export type NewsAIResp = NewsAIStatus & { track: NewsAITrack }
export type NewsTodayTop = { items: NewsItemWithAI[]; total: number; watching: number; since: number; ai: NewsAIStatus }
// ---- v5 W7：资讯页日历“全市场”范围（GET /api/calendar/events?scope=market）----
export type MarketCalendarResp = { from: string; to: string; scope: 'market'; truncated: boolean; limit: number; syncAvailable?: boolean; syncedAt?: string; items: CalendarEvent[] }
/** v8-G3：事件日历里的美股财报（kind=us）带美东日期的展示文字；date 是用来排序、过滤的北京日期。 */
export type CalendarEventUS = CalendarEvent & { dateLabel?: string }
