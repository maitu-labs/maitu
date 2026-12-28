// 页面一直开着、报价换到新的一天时重取日线用的判断。可被 node --test 直接导入。

export type SeenDay = { key: string; day: string }

/**
 * 记下这只证券最近一次的报价日期，并判断是不是刚换到新的一天。
 * 换证券、第一次拿到日期、暂时没有日期都不算；日期变早（备用源给了旧快照）也不算，仍记着较新的那天。
 */
export function rollDay(prev: SeenDay, key: string, day: string): { seen: SeenDay; rolled: boolean } {
  if (prev.key !== key) return { seen: { key, day }, rolled: false }
  if (!day || day <= prev.day) return { seen: prev, rolled: false }
  return { seen: { key, day }, rolled: prev.day !== '' }
}

// 一个证券和历史区间共用同一取消信号。报价回跳或暂时消失时，前一天的补线仍需收尾。
export function dailyRequests(key: string) {
  const controller = new AbortController()
  let seen: SeenDay = { key, day: '' }
  return {
    signal: controller.signal,
    cancel: () => controller.abort(),
    rollover(day: string) {
      const next = rollDay(seen, key, day)
      seen = next.seen
      return next.rolled && !controller.signal.aborted ? controller.signal : undefined
    },
  }
}

type DateRange = { dates: readonly string[] }

/**
 * 重取回来的日线能不能换掉图上的：最后一天比图上新，最早一天不晚于图上的，
 * 而且等待期间没有翻出更早的历史（askedFirst 是发请求时图上最早的一天）。不满足就不动，图上的只多不少。
 */
export function canReplaceDaily(current: DateRange | null, next: DateRange, askedFirst: string): boolean {
  if (!current?.dates.length || !next.dates.length) return false
  const first = current.dates[0]
  return first === askedFirst && next.dates[0] <= first && next.dates[next.dates.length - 1] > current.dates[current.dates.length - 1]
}

// 过夜时日线可能仍截至昨天，只有接口确认的下一交易日发生变化。保留等待期间向左翻出的历史。
export function refreshDaily<T extends DateRange & { nextSession?: string; sessionWindow?: unknown }>(current: T | null, next: T, askedFirst: string) {
  if (canReplaceDaily(current, next, askedFirst)) return next
  const last = current?.dates.at(-1)
  if (current && last && last === next.dates.at(-1) && next.nextSession && next.nextSession > last && next.nextSession !== current.nextSession) {
    return { ...current, nextSession: next.nextSession, sessionWindow: next.sessionWindow }
  }
  return current
}

export type LogicalRange = { from: number; to: number }

/**
 * 整体重设数据之后可见范围放在哪里，画面不跳：
 * 左边多了历史就整体右移同样根数；右边多了新 K 线时，正看着最右侧的跟着走，在回看历史的不动。
 * oldFirstAt 是原来第一根在新数据里的位置（找不到为 undefined）。
 */
export function keepVisibleRange(prev: LogicalRange, o: { sameFirst: boolean; oldFirstAt: number | undefined; prevLen: number; len: number }): LogicalRange {
  if (!o.sameFirst) {
    const shift = o.oldFirstAt ?? Math.max(0, o.len - o.prevLen)
    const added = o.oldFirstAt === undefined ? 0 : o.len - o.prevLen - shift // 左边补历史的同时，右边也可能多了几根
    const follow = added > 0 && prev.to >= o.prevLen - 2 ? added : 0
    return { from: prev.from + shift + follow, to: prev.to + shift + follow }
  }
  const added = o.len - o.prevLen
  return added > 0 && prev.to >= o.prevLen - 2 ? { from: prev.from + added, to: prev.to + added } : prev
}
