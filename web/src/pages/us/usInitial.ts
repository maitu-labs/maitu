import { US_INDICES } from '../../usIndices.ts'
import type { QueryCache } from '../../hooks/queryCacheCore'
import type { USSecurityStatus } from '../../api'
import { api } from '../../api/endpoints.ts'
import { PREFETCH_TTL_MS } from '../../api/prefetch.ts'

export const PERIOD_KEY = 'mt-us-watch-period'

export function usInstalled(cache: QueryCache, key: string) {
  return cache.fetch(key, () => api.usStatus(), { staleMs: 60_000 }).then(s => s.installed, () => false)
}

export function usPreviewPrice(code: string, price: string, type?: string) {
  return type === 'index' || US_INDICES.some(item => item.code === code) ? price : '$' + price
}

// 图表可能还没挂载。保留在途请求和短期结果（含错误）给第一次展示，之后切回按原逻辑重新取。
function firstChart<T>(request: Promise<T>) {
  let expires = Infinity
  const settled = () => { if (expires !== 0) expires = Date.now() + PREFETCH_TTL_MS }
  void request.then(settled, settled)
  return () => {
    if (Date.now() >= expires) return
    expires = 0
    return request
  }
}

// 报价和两张图并行取数，同一代码的所有请求共用取消信号。
export function startUSLoad(code: string, period: string | null, signal: AbortSignal, prefetchCharts: boolean | Promise<boolean> = true) {
  const minutes = period === '5m' ? '5m' : '1m'
  const status = api.securityUS(code, signal)
  // 证券状态先到时同样能确认插件是否运行。两者只取先到的结果，避免图表挂载后再补发一份。
  const enabled = typeof prefetchCharts === 'boolean' ? prefetchCharts
    : Promise.race([prefetchCharts, status.then(s => s.state === 'ready', () => false)])
  function prefetch<T>(request: () => Promise<T>) {
    if (typeof enabled === 'boolean') return enabled ? firstChart(request()) : undefined
    let taken = false
    let take: ReturnType<typeof firstChart<T>> | undefined
    void enabled.then(ok => {
      if (ok && !taken && !signal.aborted) take = firstChart(request())
    })
    return () => { taken = true; return take?.() }
  }
  const intraday = prefetch(() => api.usIntraday(code, minutes, signal))
  const daily = prefetch(() => api.usDaily(code, signal))
  return {
    code, status,
    intraday: (p: '1m' | '5m') => (p === minutes ? intraday?.() : undefined) ?? api.usIntraday(code, p, signal),
    daily: () => daily?.() ?? api.usDaily(code, signal),
  }
}

export type USLoad = ReturnType<typeof startUSLoad>

export type USLoadFailure = { code: string; error: unknown; retry: () => void }

// 重试重新取状态和图表，不能中断同一代码的在途图表。换股或离开时由调用方清理。
export function openUSSymbol(code: string, options: {
  period: () => string | null
  prefetchCharts: boolean | Promise<boolean>
  onLoad: (load: USLoad) => void
  onStatus: (status: USSecurityStatus) => void
  onFailure: (failure: USLoadFailure | null) => void
}) {
  const ctrl = new AbortController()
  const request = () => {
    if (ctrl.signal.aborted) return
    options.onFailure(null)
    const next = startUSLoad(code, options.period(), ctrl.signal, options.prefetchCharts)
    options.onLoad(next)
    next.status.then((s) => {
      if (ctrl.signal.aborted) return
      options.onStatus(s)
      if (s.state === 'plugin_missing' || s.state === 'plugin_disabled') ctrl.abort()
    }, (error: unknown) => {
      if (!ctrl.signal.aborted) options.onFailure({ code, error, retry: request })
    })
  }
  request()
  return () => ctrl.abort()
}

export function quoteWaitText(elapsedMs: number) {
  return elapsedMs >= 3000 ? `正在向行情源取，已等 ${Math.floor(elapsedMs / 1000)} 秒` : ''
}
