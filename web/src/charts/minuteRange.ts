import { minuteSlotTime, type MinutePoint } from '../pages/watch/liveModel.ts'
import type { TsDay } from './TimeShareChart'

export type MinuteSelection = { date: string; a: number; b?: number; active: 'a' | 'b' }
export type MeasuredRange = {
  date: string; a: MinutePoint; b: MinutePoint; change: number; pct: number
  volume: number | null; preview: boolean
}

export function minuteLabel(date: string, i: number) {
  return new Date((minuteSlotTime(date, i) + 28800) * 1000).toISOString().slice(11, 16)
}

// 每次从最新的分时重取，保存的选区只有日期和槽号。补齐缺点或校准价格后原位重算。
export function minuteMap(day: TsDay) {
  return new Map(day.points.filter(p => p.price > 0 && Number.isFinite(p.price) && p.t === minuteSlotTime(day.date, p.i)).map(p => [p.i, p]))
}

export function pickMinute(prev: MinuteSelection | null, date: string, i: number): MinuteSelection {
  if (!prev) return { date, a: i, active: 'b' }
  const other = prev.active === 'a' ? prev.b : prev.a
  if (other == null || prev.date !== date) return { date, a: i, active: 'b' }
  return i < other ? { date, a: i, b: other, active: 'a' } : { date, a: other, b: i, active: 'b' }
}

export function measureMinutes(day: TsDay, selection: MinuteSelection, now: number, slotLabel?: (t: number) => string | null):
  { error: string; range?: never } | { range: MeasuredRange; error?: never } {
  if (day.date !== selection.date) return { error: '仅支持同日区间' }
  if (selection.b == null) return { error: '点图选择终点' }
  if (selection.a === selection.b) return { error: '请选不同的分钟' }
  const map = minuteMap(day)
  const a = map.get(selection.a), b = map.get(selection.b)
  if (!a || !b) return { error: '端点缺数据，请移动端点' }
  if (now < a.t || now < b.t - 60 || slotLabel?.(a.t) || slotLabel?.(b.t)?.includes('撮合')) return { error: '请从已成交的分钟起量' }
  let volume: number | null = 0
  // A 时刻的价格已包含 A 分钟的成交，量只算 (A,B]，午休没有槽。
  for (let i = a.i + 1; i <= b.i; i++) {
    const p = map.get(i)
    if (!p || !Number.isFinite(p.vol) || p.vol < 0) { volume = null; break }
    volume += p.vol
  }
  return { range: { date: day.date, a, b, change: b.price - a.price, pct: (b.price / a.price - 1) * 100,
    volume, preview: now < b.t || !!slotLabel?.(b.t) } }
}
