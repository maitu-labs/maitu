// P10-A2：事件日历展示用纯函数（无 DOM / 网络依赖），行为测试见 eventCalendarView.test.mjs。
import type { CalendarEvent, CalendarEventUS, EventSyncReport } from './api'
import { usPageHref } from './pages/us/usPageRoute.ts'
import { isQuoteTarget, isUSTarget, quoteHash } from './quoteTargets.ts'

export const EVENT_TYPE_LABELS: Record<string, string> = {
  earnings_forecast: '业绩预告',
  lockup: '限售解禁',
  holder_trade: '股东增减持',
  buyback: '股票回购',
  institution_survey: '机构调研',
  dividend: '除权除息',
  us_earnings: '美股财报', // v8-G3：自选美股的财报日（kind=us）
}

export const SYNC_SCOPES: { value: 'watchlist' | 'market'; label: string }[] = [
  { value: 'watchlist', label: '自选 + 持仓' },
  { value: 'market', label: '全市场近期' },
]

// 事件类型中文名；Polymarket 事件（无 type、有 series）归为「预测市场」，CSV 自定义类型原样返回。
export function eventTypeLabel(item: CalendarEvent | null | undefined): string {
  if (!item) return '—'
  if (!item.type) return item.series ? '预测市场' : '其他'
  return EVENT_TYPE_LABELS[item.type] ?? item.type
}

// 筛选键：公司事件用 type，预测市场统一为 'polymarket'。
export function eventFilterKey(item: CalendarEvent | null | undefined): string {
  if (!item?.type) return item?.series ? 'polymarket' : 'other'
  return item.type
}

// 由当前事件生成筛选选项（含数量），按固定类型顺序在前、其余按名称排序。
export function eventTypeOptions(items: CalendarEvent[] | null | undefined): { value: string; label: string }[] {
  const counts = new Map<string, number>()
  for (const item of items ?? []) {
    const key = eventFilterKey(item)
    counts.set(key, (counts.get(key) ?? 0) + 1)
  }
  const order = [...Object.keys(EVENT_TYPE_LABELS), 'polymarket']
  const keys = [...counts.keys()].sort((a, b) => {
    const ia = order.indexOf(a), ib = order.indexOf(b)
    if (ia >= 0 || ib >= 0) return (ia < 0 ? 99 : ia) - (ib < 0 ? 99 : ib)
    return a.localeCompare(b)
  })
  return [{ value: 'all', label: `全部（${(items ?? []).length}）` }, ...keys.map((key) => ({
    value: key,
    label: `${key === 'polymarket' ? '预测市场' : key === 'other' ? '其他' : EVENT_TYPE_LABELS[key] ?? key}（${counts.get(key)}）`,
  }))]
}

export function filterEvents(items: CalendarEvent[] | null | undefined, filter: string): CalendarEvent[] {
  const list = items ?? []
  if (!filter || filter === 'all') return list
  return list.filter((item) => eventFilterKey(item) === filter)
}

export function sortEvents(items: CalendarEvent[] | null | undefined): CalendarEvent[] {
  return [...(items ?? [])].sort((a, b) => String(a.date ?? a.start ?? '').localeCompare(String(b.date ?? b.start ?? '')))
}

// 同步结果摘要：新增条数 + 失败子源（不把失败的子源当成功）。
export function syncSummary(report: EventSyncReport | null | undefined): string {
  if (!report) return ''
  if (report.message) return report.message
  const failed = (report.kinds ?? []).filter((k) => k.error)
  const ok = (report.kinds ?? []).length - failed.length
  let text = `同步完成：新增 ${report.inserted ?? 0} 条事件（${ok} 类成功`
  text += failed.length ? `，${failed.map((k) => k.label || k.kind).join('、')}失败）` : '）'
  if (report.scope === 'watchlist' && report.codes) text += `，覆盖自选与持仓 ${report.codes} 只`
  return text
}

// v4 P16（方案 7.7）：来源列写中文，不直接显示 eastmoney_events、local 这类内部标识。
export const EVENT_SOURCE_LABELS: Record<string, string> = {
  eastmoney_events: '东财事件',
  local: '本地（分红记录）',
  csv: 'CSV 导入',
  polymarket: 'Polymarket',
}

/** 来源中文名；预测市场事件没有 source 字段时按 Polymarket；未知来源原样返回（通常是插件自带的中文名）。 */
export function eventSourceLabel(item: Pick<CalendarEvent, 'source' | 'series'> | null | undefined): string {
  const source = (item?.source ?? '').trim()
  if (!source) return item?.series ? 'Polymarket' : ''
  return EVENT_SOURCE_LABELS[source.toLowerCase()] ?? source
}

// ---- v8-G3：事件日历里的美股财报（kind=us）----

/** 日期列的文字：美股财报写美东日期（“美东 01-28”，接口给的 dateLabel），其余照旧写日期。 */
export function eventDateText(item: CalendarEventUS, day: string): string {
  return item.kind === 'us' && item.dateLabel ? item.dateLabel : day
}

/** 证券点进去的地址：美股进美股页，A 股、基金、指数进看盘；别的类别不给链接（空串）。 */
export function eventSecurityHref(item: Pick<CalendarEvent, 'kind' | 'code'>): string {
  if (item.kind === 'us') return item.code && isUSTarget('us', item.code) ? usPageHref(item.code) : ''
  const kind = item.kind || 'stock' // 与 eventCalendarRecent.eventQuoteHref 同口径（这里不引它：它经 calendarFilter 反过来引本文件）
  const code = item.code ?? ''
  return code && isQuoteTarget(kind, code) ? quoteHash({ kind, code }) : ''
}
