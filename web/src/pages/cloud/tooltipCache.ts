import type { CloudKline } from '../../api/types'

/** 有效期从请求完成算起。在途不超时淘汰，失败不缓存。 */
export function tooltipCache<T>(ttl: (value: T) => number, now = Date.now) {
  const entries = new Map<string, { promise: Promise<T>; until: number }>()
  return {
    clear: () => entries.clear(),
    get(code: string, day: string, load: () => Promise<T>) {
      const key = code + '|' + day
      const old = entries.get(key)
      if (old && old.until > now()) return old.promise
      const entry = { promise: load(), until: Infinity }
      entries.set(key, entry)
      entry.promise.then(value => { entry.until = now() + ttl(value) }, () => {
        if (entries.get(key) === entry) entries.delete(key)
      })
      if (entries.size > 120) entries.delete(entries.keys().next().value as string)
      return entry.promise
    },
  }
}

export function dailyTTL(k: CloudKline) {
  return k.needsRefresh || k.dates.length < 2 ? 10_000 : 60_000
}

export const dailyJobs = new Set(['sync', 'sync-fast', 'backfill', 'breadth', 'breadth-backfill', 'gapfill', 'ext-backfill', 'ohlc-backfill', 'ohlc-fill', 'init-stocks', 'init-watchlist'])
