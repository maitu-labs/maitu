import { useSyncExternalStore } from 'react'
import { createStreamHub, type StreamSource, type StreamStatus } from './streamHubCore'

export type { StreamStatus, StreamSubscription, StreamHandler, StreamStats } from './streamHubCore'
export { STREAM_PRIORITY } from './streamHubCore'

// P9-B1：全站唯一的 SSE 总线。任意页面并发 /api/stream 恒 ≤ 1 条。
export const streamHub = createStreamHub({
  createEventSource: typeof EventSource === 'undefined' ? null : (url: string) => new EventSource(url) as unknown as StreamSource,
  setTimeout: (fn, ms) => window.setTimeout(fn, ms),
  clearTimeout: (id) => window.clearTimeout(id as number),
  isHidden: () => typeof document !== 'undefined' && document.visibilityState === 'hidden',
  // v4 P1：订阅变化时在连接内改订阅，不断开重连（看盘页冷加载从 3 条 /api/stream 降为 1 条）。
  // 直接用 fetch：经 api 层的写请求会清掉 bootstrap 预置数据，而改订阅与数据无关。
  updateTopics: typeof fetch === 'undefined' ? undefined : async (id: string, topics: string[]) => {
    const res = await fetch('/api/stream/topics', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ id, topics }),
    })
    // 读完响应体：不读的话 HTTP/1.1 下这条连接一直被占着，请求也一直算“进行中”（页面永远到不了网络空闲）。
    await res.text().catch(() => '')
    return res.ok
  },
})

if (typeof document !== 'undefined') {
  document.addEventListener('visibilitychange', () => streamHub.handleVisibility())
}

/** 当前推流连接状态（connected / connecting / reconnecting / offline / idle）。 */
export function useStreamStatus(): StreamStatus {
  return useSyncExternalStore(streamHub.subscribeStatus, streamHub.getStatus, () => 'idle')
}

export const STREAM_STATUS_TEXT: Record<StreamStatus, string> = {
  idle: '未订阅',
  connecting: '连接中',
  connected: '实时推流',
  reconnecting: '重连中',
  offline: '降级轮询',
}

const noDropped: string[] = []
/** v7-W7：因为超出单连接名额（80 只证券）没有订上的主题；没有时是同一个空数组。 */
export function useStreamDropped(): string[] {
  return useSyncExternalStore(streamHub.subscribeBudget, streamHub.getDropped, () => noDropped)
}
