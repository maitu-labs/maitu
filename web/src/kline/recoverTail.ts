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

/** 慢源可能先给出包含锚点的旧库存。只有最新应收盘的一根也已返回，才算追上。
 * 等待期间实时推送可以继续，但不能用新活动根替代断线前的锚点。 */
export async function recoverClosedTail<T extends Timed>(anchor: number, duration: number, page: (cursor: number) => Promise<Page<T>>,
  { now = Date.now, wait = (ms: number) => new Promise<void>(resolve => setTimeout(resolve, ms)), signal }:
  { now?: () => number; wait?: (ms: number) => Promise<void>; signal?: AbortSignal } = {}) {
  const delays = [2000, 6000, 15000]
  for (let i = 0; ; i++) {
    signal?.throwIfAborted()
    const result = await recoverTail(anchor, page)
    const expected = (Math.floor(now() / duration) - 1) * duration
    const bars = result.bars.filter(b => b.t <= expected)
    const last = bars.at(-1)?.t ?? 0
    const stale = last < expected
    // 最新一段已跨过锚点却没补到它，或中间有整根缺失。继续追旧锚只会重复翻相同的页。
    const historyGap = (result.gap && last > anchor) ||
      bars.some((b, j) => j > 0 && b.t > anchor && b.t - bars[j - 1].t > duration)
    if (historyGap || !stale || i >= delays.length) {
      const nextAnchor = historyGap ? Math.max(last, anchor) : stale ? anchor : 0
      return { bars, historyGap, nextAnchor, gap: historyGap || stale }
    }
    await wait(delays[i])
  }
}
