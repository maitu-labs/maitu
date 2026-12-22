import { useCallback, useEffect, useRef, useSyncExternalStore } from 'react'
import { createQueryCache, type QueryState } from './queryCacheCore'
import { useVisibilityPoll } from './useVisibilityPoll'

export type { QueryState } from './queryCacheCore'

/**
 * v4 P1：全站共享的查询缓存。外壳与页面共用同一个 key 时只发一次请求、看到同一份数据：
 * 例如顶栏数据状态点与首页数据状态卡共用 QUERY_KEYS.dataHealth。
 * 首屏数据由 bootstrap 预置在请求层（api/bootstrap.ts），这里第一次取数通常不发网络请求。
 */
export const queryCache = createQueryCache()

/** 外壳共用的 key（页面包要与外壳共享同一份数据时用这些 key）。 */
export const QUERY_KEYS = {
  modules: 'modules',
  dataHealth: 'data-health',
  marketStatus: 'market-status',
  shellConfig: 'shell-config',
  notifyStatus: 'notify-status',
} as const

export type UseQueryOptions = {
  /** 数据在多长时间内算新鲜：挂载时不重复请求（默认 0：每次挂载都取一次，但同 key 在途请求合并）。 */
  staleMs?: number
  /** 定时刷新间隔（标签页隐藏时暂停，切回前台立即刷新）；不传不定时刷新。 */
  intervalMs?: number | null
  /** 切回前台时数据已过期就刷新（默认 true）。 */
  refetchOnVisible?: boolean
}

export type UseQueryResult<T> = {
  data: T | undefined
  error: unknown
  loading: boolean
  updatedAt: number
  /** 强制重新取（忽略 staleMs）。 */
  refetch: () => Promise<T | undefined>
}

const noopSubscribe = () => () => {}
const EMPTY_STATE: QueryState<never> = { data: undefined, error: undefined, updatedAt: 0, fetching: false, invalidations: 0 }

/** key 为 null 时不取数（例如未登录）。fetcher 总是调用最新闭包。 */
export function useQuery<T>(key: string | null, fetcher: () => Promise<T>, options: UseQueryOptions = {}): UseQueryResult<T> {
  const latest = useRef(fetcher)
  useEffect(() => { latest.current = fetcher })
  const staleMs = options.staleMs ?? 0
  const refetchOnVisible = options.refetchOnVisible ?? true

  const subscribe = useCallback((listener: () => void) => (key ? queryCache.subscribe(key, listener) : noopSubscribe()), [key])
  const getSnapshot = useCallback(() => (key ? queryCache.get<T>(key) : (EMPTY_STATE as QueryState<T>)), [key])
  const state = useSyncExternalStore(subscribe, getSnapshot, getSnapshot)

  const run = useCallback((force = false): Promise<T | undefined> => {
    if (!key) return Promise.resolve(undefined)
    return queryCache.fetch<T>(key, () => latest.current(), { staleMs, force }).catch(() => undefined)
  }, [key, staleMs])

  // 挂载、换 key、被 invalidate 时取数（新鲜的数据直接复用）。
  useEffect(() => { void run() }, [run, state.invalidations])

  useEffect(() => {
    if (!key || !refetchOnVisible || typeof document === 'undefined') return
    const onVisible = () => { if (document.visibilityState === 'visible') void run() }
    document.addEventListener('visibilitychange', onVisible)
    return () => document.removeEventListener('visibilitychange', onVisible)
  }, [key, refetchOnVisible, run])

  useVisibilityPoll(() => run(true), key ? options.intervalMs : null, { key: key ?? '' })

  const refetch = useCallback(() => run(true), [run])
  return {
    data: state.data,
    error: state.error,
    loading: state.data === undefined && (state.fetching || (state.updatedAt === 0 && state.error === undefined && key !== null)),
    updatedAt: state.updatedAt,
    refetch,
  }
}
