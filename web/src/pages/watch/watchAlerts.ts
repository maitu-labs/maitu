import type { PriceAlertLog } from '../../api'

export type WatchAlerts = { logs: PriceAlertLog[] | null; status: 'loading' | 'ready' | 'failed' }
export const initialAlerts: WatchAlerts = { logs: null, status: 'loading' }

// 每只证券独立取数，日志多取一条判断是否截断。关闭或切股时取消旧请求。
// 新告警使旧请求失效；取数失败时保留旧值，允许切股、手动或断线轮询重取。
export function createWatchAlerts(load: (limit: number, signal: AbortSignal) => Promise<PriceAlertLog[]>, publish: (state: WatchAlerts) => void) {
  let state = initialAlerts
  let controller: AbortController | undefined
  const update = (next: WatchAlerts) => { state = next; publish(next) }
  const cancel = () => controller?.abort()
  const refresh = async () => {
    cancel()
    controller = new AbortController()
    const { signal } = controller
    update({ ...state, status: 'loading' })
    try {
      const logs = await load(11, signal)
      if (!signal.aborted) update({ logs, status: 'ready' })
    } catch {
      if (!signal.aborted) update({ ...state, status: 'failed' })
    }
  }
  return {
    refresh,
    retryFailed: () => { if (state.status === 'failed') void refresh() },
    open(enabled: boolean) {
      if (!enabled) { cancel(); update(initialAlerts); return }
      void refresh()
      return cancel
    },
  }
}

export function alertPollMs(enabled: boolean, status: WatchAlerts['status'], connected: boolean) {
  return enabled && status !== 'loading' && (status === 'failed' || !connected) ? 30_000 : null
}

export function alertsForSecurity(logs: PriceAlertLog[], kind: string, code: string) {
  return logs.filter((it) => it.kind === kind && it.code === code).slice(0, 11)
}
