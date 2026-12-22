// v7-W3（方案 2.1、8.3）：事件日历的两处小改，纯函数，行为测试见 eventCalendarRecent.test.mjs。
// 1. 表里的证券点进看盘（A 股、场内 ETF、场外基金、指数；其余类别不渲染链接）；
// 2. “自选 + 持仓 · 今天以后”为 0 条时，下面接着显示同一批证券近 14 天已发生的事件。
import type { CalendarEvent } from './api/types'
import { eventDay, isPredictionEvent } from './pages/news/calendarFilter.ts'
import { isQuoteTarget, isUSTarget, quoteHash } from './quoteTargets.ts'
import { usPageHref } from './pages/us/usPageRoute.ts'

export const RECENT_DAYS = 14

const DAY_MS = 86_400_000

function shiftDay(day: string, delta: number): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(day)
  if (!m) return ''
  return new Date(Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3])) + delta * DAY_MS).toISOString().slice(0, 10)
}

/** 近 days 天（不含今天）已发生的事件，最近的在前；预测市场事件和日期缺失的事件不算。 */
export function recentPastEvents(items: CalendarEvent[] | null | undefined, today: string, days = RECENT_DAYS): CalendarEvent[] {
  const from = shiftDay(today, -days)
  if (!from) return []
  return (items ?? [])
    .filter((item) => !isPredictionEvent(item))
    .map((item) => ({ item, day: eventDay(item) }))
    .filter(({ day }) => day >= from && day < today)
    .sort((a, b) => (a.day < b.day ? 1 : a.day > b.day ? -1 : 0))
    .map(({ item }) => item)
}

/** 日历里一只证券的看盘地址；没有类别时按股票。不是看盘页能打开的证券返回空串。v8-G3：美股财报（kind=us）进美股页。 */
export function eventQuoteHref(item: Pick<CalendarEvent, 'kind' | 'code'>): string {
  if (item.kind === 'us') return item.code && isUSTarget('us', item.code) ? usPageHref(item.code) : ''
  const kind = item.kind || 'stock'
  const code = item.code ?? ''
  return code && isQuoteTarget(kind, code) ? quoteHash({ kind, code }) : ''
}
