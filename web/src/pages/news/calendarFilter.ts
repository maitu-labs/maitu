// v5 W7（方案 6.5）：资讯页“日历”标签的默认过滤与按周分组。纯函数，可被 node --test 直接导入。
// 默认“自选 + 持仓 · 今天以后”：范围由接口决定（/api/calendar/events 不带 codes 时只返回自选、组合与模拟盘持仓的公司事件），
// 这里只做两件事：去掉预测市场事件（它们在 Polymarket 页里看），去掉今天以前的事件。
// 排序直接用 eventCalendarView.sortEvents（只读调用，不改那个文件）。
import type { CalendarEvent } from '../../api/types'
import { eventFilterKey, sortEvents } from '../../eventCalendarView.ts'

const DAY_MS = 86_400_000
const BJ_OFFSET = 8 * 3600_000

/** 北京时间的今天（YYYY-MM-DD）。和首页“本周与我相关的事件”同一个口径。 */
export function bjToday(now: number): string {
  return new Date(now + BJ_OFFSET).toISOString().slice(0, 10)
}

/** 事件日期（YYYY-MM-DD）：公司事件用 date，没有时取 start 的日期部分。 */
export function eventDay(item: Pick<CalendarEvent, 'date' | 'start'>): string {
  return String(item.date ?? item.start ?? '').slice(0, 10)
}

/** 预测市场事件（没有 type、带 series）不进日历。 */
export function isPredictionEvent(item: CalendarEvent): boolean {
  return eventFilterKey(item) === 'polymarket'
}

export type CalendarFilterOptions = {
  /** 今天（北京时间 YYYY-MM-DD），由调用方传入，便于测试。 */
  today: string
  /** 为 true 时保留今天以前的事件（“含已过去”）；默认 false。 */
  includePast?: boolean
}

/** 日历默认过滤：去掉预测市场事件和（默认）今天以前的事件，再按日期排序。日期缺失的事件只在“含已过去”时出现。 */
export function calendarEvents(items: CalendarEvent[] | null | undefined, { today, includePast = false }: CalendarFilterOptions): CalendarEvent[] {
  const kept = (items ?? []).filter((item) => !isPredictionEvent(item) && (includePast || eventDay(item) >= today))
  return sortEvents(kept)
}

function dayNumber(day: string): number | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(day)
  if (!m) return null
  return Math.floor(Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3])) / DAY_MS)
}

function dayString(n: number): string {
  return new Date(n * DAY_MS).toISOString().slice(0, 10)
}

/** 所在周的周一（YYYY-MM-DD）；日期不合法时返回空串。 */
export function weekStart(day: string): string {
  const n = dayNumber(day)
  if (n === null) return ''
  const dow = new Date(n * DAY_MS).getUTCDay() // 0 = 周日
  return dayString(n - ((dow + 6) % 7))
}

export type CalendarWeek = {
  /** 周一日期；日期不合法的事件归到 key 为空串的“日期未知”组。 */
  key: string
  /** 例如“本周 · 12-14 – 12-20”“下周 · 12-21 – 12-27”“12-28 – 01-03”。 */
  label: string
  /** 默认是否展开：本周和下周（覆盖首页“7 天内”的窗口）展开，其余折叠。 */
  open: boolean
  items: CalendarEvent[]
}

/**
 * 按自然周（周一到周日，北京日历日）分组。输入应已排序；输出保持顺序。
 * 默认展开本周和下周；这两周都没有事件时展开第一组，首屏不至于全折叠。
 */
export function groupByWeek(items: CalendarEvent[], today: string): CalendarWeek[] {
  const thisWeek = weekStart(today)
  const thisWeekN = dayNumber(thisWeek)
  const groups: CalendarWeek[] = []
  for (const item of items) {
    const key = weekStart(eventDay(item))
    const last = groups[groups.length - 1]
    if (last && last.key === key) { last.items.push(item); continue }
    const startN = dayNumber(key)
    let label = '日期未知'
    let open = false
    if (startN !== null) {
      const range = `${dayString(startN).slice(5)} – ${dayString(startN + 6).slice(5)}`
      const offset = thisWeekN === null ? NaN : (startN - thisWeekN) / 7
      label = offset === 0 ? `本周 · ${range}` : offset === 1 ? `下周 · ${range}` : offset === -1 ? `上周 · ${range}` : range
      open = offset === 0 || offset === 1
    }
    groups.push({ key, label, open, items: [item] })
  }
  if (groups.length > 0 && !groups.some((g) => g.open)) groups[0].open = true
  return groups
}

/** 日历范围：自选 + 持仓（默认，接口不带参数）、全市场（接口 scope=market，今天起最多 500 条）。 */
export type CalendarRange = 'mine' | 'market'
export const CALENDAR_RANGES: readonly { value: CalendarRange; label: string }[] = [
  { value: 'mine', label: '自选 + 持仓' },
  { value: 'market', label: '全市场' },
]

/** 面板元信息（“范围 + 时间”，不超过 12 个字）：如“12 条 · 今天起”“前 500 条 · 今天起”“30 条 · 近 30 天起”。 */
export function calendarMeta({ count, includePast = false, truncated = false }: { count: number; includePast?: boolean; truncated?: boolean }): string {
  return `${truncated ? '前 ' : ''}${count} 条 · ${includePast ? '近 30 天起' : '今天起'}`
}
