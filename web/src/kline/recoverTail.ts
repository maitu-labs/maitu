type Timed = { t: number }
type Page<T> = { bars: T[]; more: boolean; next: number }

/** A 股用 offset，加密用最早时间作游标。逆向取到断线前的最后一根，限制一次恢复的页数。 */
export async function recoverTail<T extends Timed>(anchor: number, page: (cursor: number) => Promise<Page<T>>, limit = 8) {
  let cursor = 0
  const seen = new Map<number, T>()
  for (let i = 0; i < limit; i++) {
    const { bars, next, more } = await page(cursor)
    for (const bar of bars) if (!seen.has(bar.t)) seen.set(bar.t, bar)
    if (!bars.length || !anchor || bars[0].t <= anchor || !more || next === cursor) break
    cursor = next
  }
  return { bars: [...seen.values()].sort((a, b) => a.t - b.t), gap: !!anchor && !seen.has(anchor) }
}

/** REST 修正历史量价，保留请求启动后新收到或更新的 K 线。 */
export function mergeTail<T extends Timed>(current: T[], before: T[], fresh: T[]) {
  const byTime = new Map(before.map(b => [b.t, b]))
  const merged = new Map(current.map(b => [b.t, b]))
  for (const b of fresh) {
    const existing = merged.get(b.t)
    if (!existing || existing === byTime.get(b.t)) merged.set(b.t, b)
  }
  return [...merged.values()].sort((a, b) => a.t - b.t)
}
