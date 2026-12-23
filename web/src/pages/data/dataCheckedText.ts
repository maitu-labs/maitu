import { bjClock, bjDate } from '../../fmt.ts'

/**
 * v7 W1：数据健康页头“日线应至 12-18 · 检查于 09:28”。以前写“检查于 {expected}”，expected 是日线应到的交易日，
 * 盘中看着像停在三天前；检查时间取接口的 generatedAt（北京时间时分，不是今天时带上日期）。
 */
export function healthCheckedText(health: { expected?: string; generatedAt?: string } | null | undefined, now: Date = new Date()): string {
  if (!health) return ''
  const parts: string[] = []
  if (health.expected) parts.push(`日线应至 ${health.expected.length === 10 ? health.expected.slice(5) : health.expected}`)
  const at = health.generatedAt ? new Date(health.generatedAt) : null
  if (at && Number.isFinite(at.getTime())) {
    const day = bjDate(at)
    parts.push(`检查于 ${day === bjDate(now) ? '' : `${day.slice(5)} `}${bjClock(at, false)}`)
  }
  return parts.join(' · ')
}
