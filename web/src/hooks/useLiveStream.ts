import { useEffect, useRef } from 'react'
import { normalizeTopics } from './streamHubCore'
import { streamHub } from './streamHub'

type Handlers<T> = { [K in keyof T]?: (data: T[K], topic: string) => void }
type Fallback<T> = () => Promise<Partial<T>>
type Options = {
  onResume?: () => void
  /** 每次推流连接（重新）建立后回调，用于增量补拉断线期间遗漏的数据。 */
  onReconnect?: (info: { first: boolean }) => void
  /** 未连接时兜底间隔（毫秒），默认 12 秒；看盘页焦点证券用 3 秒（方案 8.2）。 */
  fallbackMs?: number
  /** v7-W7：推流名额不够时的优先级（大的先留，见 STREAM_PRIORITY）；默认 0。 */
  priority?: number
}

const FALLBACK_MS = 12_000

/**
 * 订阅一个或多个推流主题（可逗号分隔）。所有调用共享 StreamHub 的唯一 SSE 连接；
 * 未连接且标签页在前台时每 12s（可用 options.fallbackMs 调整）调用 fallback 兜底，切回前台时立即兜底一次。
 */
export function useLiveStream<T extends object>(topic: string | null, handlers: Handlers<T>, fallback: Fallback<T>, options?: Options) {
  const current = useRef({ handlers, fallback, options })
  current.current = { handlers, fallback, options }
  const topicKey = normalizeTopics(topic ?? '').join(',')
  // 调用方的顺序（名额不够时留前面的；看盘页列表按显示顺序）。
  const topicOrder = (topic ?? '').split(',').map((t) => t.trim()).filter(Boolean).join(',')
  const eventsKey = Object.keys(handlers).sort().join(',')
  const fallbackMs = Math.max(1000, options?.fallbackMs ?? FALLBACK_MS)
  const priority = options?.priority ?? 0

  useEffect(() => {
    if (!topicKey) return
    let stopped = false
    let timer: number | undefined
    let running = false
    const dispatch = (event: keyof T, value: unknown, source: string) => {
      const handler = current.current.handlers[event] as ((data: unknown, topic: string) => void) | undefined
      handler?.(value, source)
    }
    // v7-W7：连着但这组主题因为超出单连接名额没订上，也按兜底取数（和断线一样）。
    const live = () => streamHub.getStatus() === 'connected' && !streamHub.isDropped(topicKey)
    const runFallback = async () => {
      if (running || stopped || live() || document.visibilityState === 'hidden') return
      running = true
      try {
        const updates = await current.current.fallback()
        if (stopped || live()) return
        for (const event of Object.keys(updates) as (keyof T)[]) {
          const value = updates[event]
          if (value !== undefined) dispatch(event, value, '')
        }
      } catch {
        // 连接恢复前继续低频重试。
      } finally {
        running = false
      }
    }
    const schedule = () => {
      if (stopped || timer !== undefined || live()) return
      timer = window.setTimeout(async () => {
        timer = undefined
        await runFallback()
        schedule()
      }, fallbackMs)
    }
    const routed: Record<string, (data: unknown, source: string) => void> = {}
    for (const event of eventsKey.split(',').filter(Boolean)) {
      routed[event] = (data, source) => { if (!stopped) dispatch(event as keyof T, data, source) }
    }
    const unsubscribeStatus = streamHub.subscribeStatus(() => schedule())
    const unsubscribeBudget = streamHub.subscribeBudget(() => schedule())
    const unsubscribe = streamHub.subscribe({
      topics: topicOrder,
      priority,
      handlers: routed,
      onReconnect: (info) => current.current.options?.onReconnect?.(info),
      onResume: ({ connected }) => { if (!connected) void runFallback(); current.current.options?.onResume?.() },
    })
    schedule()
    return () => {
      stopped = true
      window.clearTimeout(timer)
      unsubscribe()
      unsubscribeStatus()
      unsubscribeBudget()
    }
  }, [topicKey, topicOrder, eventsKey, fallbackMs, priority])
}
