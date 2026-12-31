import type { MyDayQuote, MyDayRow, MyDaySpeed } from '../../api/types'

export type SpeedWindow = 0 | 5 | 30
export const speedKey = 'mt-myday-speed'
export const speedWindow = (v: string | null): SpeedWindow => v === '5' ? 5 : v === '30' ? 30 : 0
export type SpeedFrame = {
  day: string
  at: number
  items: Map<string, MyDaySpeed>
  rankedAt: number
  order: Map<string, number>
}

const key = (r: { kind: string; code: string }) => r.kind + ':' + r.code
const value = (s: MyDaySpeed, minutes: SpeedWindow) => minutes === 5 ? s.five : s.thirty

export function rankSpeed(frame: SpeedFrame, minutes: SpeedWindow): SpeedFrame {
  const ranked = [...frame.items].filter(([, s]) => value(s, minutes) != null)
  ranked.sort(([, a], [, b]) => value(b, minutes)! - value(a, minutes)!)
  return { ...frame, rankedAt: frame.at, order: new Map(ranked.map(([k], i) => [k, i])) }
}

// 每次推送都是全量名单。缺报时撤掉旧数字，不能从上次的帧里补。
export function speedFrame(prev: SpeedFrame | null, minutes: SpeedWindow, quotes: MyDayQuote[], asOf: string) {
  const day = asOf.slice(0, 10)
  const at = Date.parse(asOf)
  if (prev && at < prev.at) return prev
  const items = new Map<string, MyDaySpeed>()
  for (const q of quotes) {
    if (q.speed && !q.noTrade && !q.quoteNote && q.price > 0 && q.time.startsWith(day)) items.set(key(q), q.speed)
  }
  const frame = { day, at, items, rankedAt: prev?.rankedAt ?? 0, order: prev?.order ?? new Map<string, number>() }
  return minutes && (!prev || prev.day !== day || at - prev.rankedAt >= 30_000 || !prev.order.size)
    ? rankSpeed(frame, minutes) : frame
}

export function speedRows(rows: MyDayRow[], order: Map<string, number>) {
  const rank = (r: MyDayRow) => order.get(key(r)) ?? order.size
  return [...rows].sort((a, b) => rank(a) - rank(b))
}

export function rowSpeed(row: MyDayRow, minutes: SpeedWindow, frame?: SpeedFrame | null) {
  if (!minutes) return null
  const s = !row.quoteNote && !row.noTrade && row.price != null && row.quoteTime?.startsWith(frame?.day ?? '') ? frame?.items.get(key(row)) : null
  const change = s && value(s, minutes)
  const tip = !s ? '暂无当日有效成交快照，恢复后自动更新。'
    : change == null ? `从 ${s.from} 开始有数，还不足 ${minutes} 个交易分钟。`
      : `截至 ${s.at}，按交易所快照计算近 ${minutes} 个交易分钟的涨跌，午休不计。`
  return { minutes, change, tip }
}
