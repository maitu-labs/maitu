import { api } from '../../api/endpoints.ts'
import { PREFETCH_TTL_MS } from '../../api/prefetch.ts'

export const PERIOD_KEY = 'mt-us-watch-period'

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

// 不等待报价或另一张图。共用页面的取消信号，切换代码、重试或离开页面时一起停止。
export function startUSLoad(code: string, period: string | null, signal: AbortSignal, prefetchCharts = true) {
  const minutes = period === '5m' ? '5m' : '1m'
  const status = api.securityUS(code, signal)
  const intraday = prefetchCharts ? firstChart(api.usIntraday(code, minutes, signal)) : undefined
  const daily = prefetchCharts ? firstChart(api.usDaily(code, signal)) : undefined
  return {
    code, status,
    intraday: (p: '1m' | '5m') => (p === minutes ? intraday?.() : undefined) ?? api.usIntraday(code, p, signal),
    daily: () => daily?.() ?? api.usDaily(code, signal),
  }
}

export type USLoad = ReturnType<typeof startUSLoad>

export function quoteWaitText(elapsedMs: number) {
  return elapsedMs >= 3000 ? `正在向行情源取，已等 ${Math.floor(elapsedMs / 1000)} 秒` : ''
}
