import type { CalendarEvent, EventChecks } from '../../api/types'
import { eventDay, isPredictionEvent } from './calendarFilter.ts'

export function calendarChecks(items: CalendarEvent[], checks: EventChecks, today: string) {
  const end = new Date(Date.parse(today) + 7 * 86400000).toISOString().slice(0, 10)
  const counts = { cn: 0, us: 0 }
  for (const item of items) {
    const day = eventDay(item)
    if (day < today || day >= end || isPredictionEvent(item)) continue
    counts[item.kind === 'us' ? 'us' : 'cn']++
  }
  return (['cn', 'us'] as const).filter(market => checks[market]).map(market => {
    const check = checks[market], n = counts[market]
    const ms = Date.parse(check?.checkedAt ?? '')
    const checked = Number.isFinite(ms)
    const stamp = checked ? new Date(ms + 8 * 3600000).toISOString().slice(0, 16).replace('T', ' ') : ''
    const verified = checked && check?.verified
    const time = stamp ? `${verified ? '最近检查' : '检查'} ${stamp.slice(stamp.startsWith(today.slice(0, 4)) ? 5 : 0)}` : '还没核实'
    const hits = verified ? `命中 ${n} 条` : n ? `${n} 条` : '—'
    const status = checked && !verified ? ' · 还没核实' : ''
    return { market, label: market === 'cn' ? 'A 股' : '美股', text: `${time}${status} · 未来 7 天 ${hits}` }
  })
}
