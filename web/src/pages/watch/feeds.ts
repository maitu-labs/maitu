// V10：焦点证券的实时明细订阅（分时、逐笔、当前这根 K）。都走同一条 SSE（StreamHub 合并主题），
// 推流断开时 3 秒 REST 兜底（方案 8.2），重连后用 REST 补齐断线期间的数据。
import { useCallback, useEffect, useRef, useState } from 'react'
import { api } from '../../api'
import { STREAM_PRIORITY } from '../../hooks/streamHubCore'
import { useLiveStream } from '../../hooks/useLiveStream'
import { mergeMinute, minuteSnapshot, type BarEvent, type MinuteEvent, type MinuteState, type TickEvent } from './liveModel'
import { emptyTicks, tickSession, type TickFeed } from './tickSession'
export type { TickFeed } from './tickSession'

export const FOCUS_FALLBACK_MS = 3000

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e))

/** 当日分时：REST 全量打底，minute 主题增量合并。 */
export function useMinuteFeed(kind: string, ecode: string, enabled: boolean): { state: MinuteState | null; error: string; loading: boolean } {
  const [state, setState] = useState<MinuteState | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const req = useRef(0)
  const during = useRef<MinuteState | null | undefined>(undefined)
  const key = enabled && ecode ? `${kind}:${ecode}` : ''
  const load = useCallback(() => {
    if (!key) return
    const id = ++req.current
    during.current = null
    return api.securityMinute(kind, ecode).then(
      (r) => {
        if (id !== req.current) return
        setError('')
        const updates = during.current ?? null
        setState((s) => minuteSnapshot(s, { ...r, full: true }, updates))
      },
      (e) => { if (id === req.current) setError(errText(e)) },
    ).finally(() => { if (id === req.current) { during.current = undefined; setLoading(false) } })
  }, [key, kind, ecode])
  useEffect(() => {
    req.current++
    setState(null)
    setError('')
    if (!key) return
    setLoading(true)
    void load()
  }, [key, load])
  useLiveStream<{ minute: MinuteEvent }>(key ? `minute:${key}` : null, {
    minute: (ev) => {
      if (`${ev.kind}:${ev.code}` !== key) return
      setError('')
      setLoading(false)
      if (during.current !== undefined) during.current = mergeMinute(during.current, ev)
      setState((s) => mergeMinute(s, ev))
    },
  }, async () => { await load(); return {} }, { fallbackMs: FOCUS_FALLBACK_MS, priority: STREAM_PRIORITY.focus, onReconnect: ({ first }) => { if (!first) void load() } })
  return { state, error, loading }
}

export function useTickFeed(kind: string, ecode: string, enabled: boolean): TickFeed {
  const [feed, setFeed] = useState<TickFeed>(() => emptyTicks(false))
  const session = useRef<ReturnType<typeof tickSession> | null>(null)
  const key = enabled && ecode ? `${kind}:${ecode}` : ''
  useEffect(() => {
    setFeed(emptyTicks(!!key))
    if (!key) return
    const controller = new AbortController()
    const next = tickSession(since => api.securityTicks(kind, ecode, since, 200, controller.signal), setFeed)
    session.current = next
    void next.load()
    return () => { next.stop(); controller.abort(); session.current = null }
  }, [key, kind, ecode])
  useLiveStream<{ tick: TickEvent }>(key ? `tick:${key}` : null, {
    tick: ev => { if (`${ev.kind}:${ev.code}` === key) session.current?.push(ev) },
  }, async () => { await session.current?.load(); return {} }, {
    fallbackMs: FOCUS_FALLBACK_MS,
    priority: STREAM_PRIORITY.focus,
    onReconnect: ({ first }) => { if (!first) void session.current?.load() },
  })
  return feed
}

/** 当前这根 K（bar:{kind}:{code}:{period}）：每条事件交给 onEvent（按到达顺序，不经 React 批处理合并）。 */
export function useBarFeed(kind: string, ecode: string, period: string, enabled: boolean, onEvent: (ev: BarEvent) => void, fallback?: () => Promise<void>, onReconnect?: () => void) {
  const key = enabled && ecode ? `${kind}:${ecode}` : ''
  const cb = useRef({ onEvent, fallback, onReconnect })
  cb.current = { onEvent, fallback, onReconnect }
  useLiveStream<{ bar: BarEvent }>(key ? `bar:${key}:${period}` : null, {
    bar: (ev) => {
      if (`${ev.kind}:${ev.code}` !== key || ev.period !== period) return
      cb.current.onEvent(ev)
    },
  }, async () => { await cb.current.fallback?.(); return {} }, {
    fallbackMs: FOCUS_FALLBACK_MS,
    priority: STREAM_PRIORITY.focus,
    onResume: () => cb.current.onReconnect?.(),
    onReconnect: ({ first }) => { if (!first) cb.current.onReconnect?.() },
  })
}
