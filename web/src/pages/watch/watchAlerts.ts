import type { PriceAlertLog } from '../../api'

export function loadWatchAlerts(open: boolean, load: (limit: number, signal: AbortSignal) => Promise<PriceAlertLog[]>, publish: (logs: PriceAlertLog[]) => void) {
  publish([])
  if (!open) return
  const controller = new AbortController()
  const { signal } = controller
  load(50, signal).then((logs) => { if (!signal.aborted) publish(logs) }, () => {})
  return () => controller.abort()
}

export function alertsForSecurity(logs: PriceAlertLog[], kind: string, code: string) {
  return logs.filter((it) => it.kind === kind && it.code === code).slice(0, 10)
}
