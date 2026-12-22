// v4 P1：全站共享的轻量查询缓存（不引入新依赖）。纯逻辑、不依赖 DOM，便于 node --test（queryCache.test.mjs）。
// - 按 key 缓存最近一次结果（data / error / updatedAt）；
// - 同 key 的在途请求合并：并发调用 fetch 只发一次；
// - staleMs 内的数据直接复用，force 强制重新取；
// - invalidate 标记过期并通知订阅者（useQuery 收到后重新取）；set 直接写入（保存接口返回了最新值时用）。
// 取数函数不接收调用方的 AbortSignal：同 key 的多个调用方共享一次请求，某一个卸载不能取消其他人的请求。

export type QueryState<T> = {
  data: T | undefined
  error: unknown
  /** 最近一次成功的时间（毫秒）；0 表示从未成功或已失效。 */
  updatedAt: number
  fetching: boolean
  /** 失效次数：每次 invalidate 加 1，useQuery 据此重新取。 */
  invalidations: number
}

export type FetchOptions = {
  staleMs?: number
  force?: boolean
  /** force 时，若同 key 有 coalesceMs 毫秒内刚发出的在途请求，就合并到它上面，不再另发（多个调用方在同一时刻定时重取时只发一次）。 */
  coalesceMs?: number
}

export type QueryCache = {
  get<T>(key: string): QueryState<T>
  fetch<T>(key: string, fetcher: () => Promise<T>, options?: FetchOptions): Promise<T>
  set<T>(key: string, data: T): void
  invalidate(match: string | ((key: string) => boolean)): void
  subscribe(key: string, listener: () => void): () => void
  clear(): void
}

type Entry = {
  state: QueryState<unknown>
  promise: Promise<unknown> | null
  /** 在途请求发出的时刻（coalesceMs 用）。 */
  startedAt: number
  seq: number
  listeners: Set<() => void>
}

const EMPTY: QueryState<never> = Object.freeze({ data: undefined, error: undefined, updatedAt: 0, fetching: false, invalidations: 0 })

export function createQueryCache(env: { now(): number } = { now: () => Date.now() }): QueryCache {
  const entries = new Map<string, Entry>()

  const entry = (key: string): Entry => {
    let e = entries.get(key)
    if (!e) {
      e = { state: EMPTY, promise: null, startedAt: 0, seq: 0, listeners: new Set() }
      entries.set(key, e)
    }
    return e
  }
  // 每次变化换一个新的 state 对象（useSyncExternalStore 按引用比较）。
  const update = (e: Entry, patch: Partial<QueryState<unknown>>) => {
    e.state = { ...e.state, ...patch }
    for (const listener of [...e.listeners]) {
      try { listener() } catch { /* 单个订阅者出错不影响其他订阅者 */ }
    }
  }

  const cache: QueryCache = {
    get<T>(key: string) {
      return (entries.get(key)?.state ?? EMPTY) as QueryState<T>
    },
    fetch<T>(key: string, fetcher: () => Promise<T>, options: FetchOptions = {}) {
      const e = entry(key)
      if (!options.force) {
        if (e.promise) return e.promise as Promise<T>
        const staleMs = options.staleMs ?? 0
        if (e.state.updatedAt > 0 && e.state.data !== undefined && env.now() - e.state.updatedAt < staleMs) return Promise.resolve(e.state.data as T)
      } else if (e.promise && options.coalesceMs && env.now() - e.startedAt < options.coalesceMs) {
        return e.promise as Promise<T>
      }
      const seq = ++e.seq
      let promise: Promise<T>
      try {
        promise = Promise.resolve(fetcher())
      } catch (err) {
        promise = Promise.reject(err)
      }
      const tracked = promise.then(
        (data) => {
          if (seq === e.seq) {
            e.promise = null
            update(e, { data, error: undefined, updatedAt: env.now(), fetching: false })
          }
          return data
        },
        (err: unknown) => {
          if (seq === e.seq) {
            e.promise = null
            update(e, { error: err, fetching: false })
          }
          throw err
        },
      )
      e.promise = tracked
      e.startedAt = env.now()
      if (!e.state.fetching) update(e, { fetching: true })
      return tracked
    },
    set<T>(key: string, data: T) {
      const e = entry(key)
      e.seq += 1 // 在途请求的结果比这次写入旧，丢弃
      e.promise = null
      update(e, { data, error: undefined, updatedAt: env.now(), fetching: false })
    },
    invalidate(match) {
      const test = typeof match === 'string' ? (key: string) => key === match : match
      for (const [key, e] of entries) {
        if (!test(key)) continue
        e.seq += 1
        e.promise = null
        update(e, { updatedAt: 0, fetching: false, invalidations: e.state.invalidations + 1 })
      }
    },
    subscribe(key, listener) {
      const e = entry(key)
      e.listeners.add(listener)
      return () => { e.listeners.delete(listener) }
    },
    clear() {
      for (const e of entries.values()) {
        e.seq += 1
        e.promise = null
        update(e, { ...EMPTY, invalidations: e.state.invalidations + 1 })
      }
    },
  }
  return cache
}
