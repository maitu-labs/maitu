// V10：焦点证券的实时明细订阅（分时、逐笔、当前这根 K）。都走同一条 SSE（StreamHub 合并主题），
// 推流断开时 3 秒 REST 兜底（方案 8.2），重连后用 REST 补齐断线期间的数据。
import { useCallback, useEffect, useRef, useState } from 'react'
import { api } from '../../api'
import { STREAM_PRIORITY } from '../../hooks/streamHubCore'
import { useLiveStream } from '../../hooks/useLiveStream'
import { mergeMinute, mergeTicks, type BarEvent, type MinuteEvent, type MinuteState, type Tick, type TickEvent } from './liveModel'

export const FOCUS_FALLBACK_MS = 3000

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e))

/** 当日分时：REST 全量打底，minute 主题增量合并。 */
export function useMinuteFeed(kind: string, ecode: string, enabled: boolean): { state: MinuteState | null; error: string; loading: boolean } {
  const [state, setState] = useState<MinuteState | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const req = useRef(0)
  const key = enabled && ecode ? `${kind}:${ecode}` : ''
  const load = useCallback(() => {
    if (!key) return
    const id = ++req.current
    return api.securityMinute(kind, ecode).then(
      (r) => {
        if (id !== req.current) return
        setError('')
        setState((s) => mergeMinute(s, { ...r, full: true }))
      },
      (e) => { if (id === req.current) setError(errText(e)) },
    ).finally(() => { if (id === req.current) setLoading(false) })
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
      setState((s) => mergeMinute(s, ev))
    },
  }, async () => { await load(); return {} }, { fallbackMs: FOCUS_FALLBACK_MS, priority: STREAM_PRIORITY.focus, onReconnect: ({ first }) => { if (!first) void load() } })
  return { state, error, loading }
}

export type TickFeed = { ticks: Tick[]; available: boolean; reason: string; gap: boolean; loading: boolean }

/**
 * 逐笔：REST 打底（最近 200 笔），tick 主题增量追加。REST 的 focus=false 表示还不是焦点证券、id 只在本次响应内有效：
 * 收到第一批推送时重新按焦点口径拉一次，丢掉旧的 id。
 */
export function useTickFeed(kind: string, ecode: string, enabled: boolean): TickFeed {
  const [feed, setFeed] = useState<TickFeed>({ ticks: [], available: true, reason: '', gap: false, loading: false })
  const req = useRef(0)
  const focusIds = useRef(false)
  const lastId = useRef(0)
  const key = enabled && ecode ? `${kind}:${ecode}` : ''
  const load = useCallback((since: number) => {
    if (!key) return Promise.resolve()
    const id = ++req.current
    return api.securityTicks(kind, ecode, since, 200).then(
      (r) => {
        if (id !== req.current) return
        if (!r.available) {
          setFeed({ ticks: [], available: false, reason: r.reason || '暂无逐笔成交', gap: false, loading: false })
          return
        }
        const fresh = r.ticks.map((t) => ({ ...t }))
        const replace = since === 0 || !r.focus || !focusIds.current
        focusIds.current = !!r.focus
        setFeed((f) => {
          const ticks = replace ? mergeTicks([], fresh) : mergeTicks(f.ticks, fresh)
          lastId.current = ticks[ticks.length - 1]?.id ?? 0
          return { ticks, available: true, reason: '', gap: f.gap && !replace, loading: false }
        })
      },
      (e) => {
        if (id !== req.current) return
        setFeed((f) => ({ ...f, loading: false, reason: f.ticks.length ? f.reason : errText(e) }))
      },
    )
  }, [key, kind, ecode])
  useEffect(() => {
    req.current++
    focusIds.current = false
    lastId.current = 0
    setFeed({ ticks: [], available: true, reason: '', gap: false, loading: !!key })
    if (key) void load(0)
  }, [key, load])
  useLiveStream<{ tick: TickEvent }>(key ? `tick:${key}` : null, {
    tick: (ev) => {
      if (`${ev.kind}:${ev.code}` !== key) return
      if (!focusIds.current) { void load(0); return }
      setFeed((f) => {
        const ticks = mergeTicks(f.ticks, ev.ticks)
        lastId.current = ticks[ticks.length - 1]?.id ?? 0
        return { ...f, ticks, available: true, gap: f.gap || !!ev.gap, loading: false }
      })
    },
  }, async () => { await load(focusIds.current ? lastId.current : 0); return {} }, {
    fallbackMs: FOCUS_FALLBACK_MS,
    priority: STREAM_PRIORITY.focus,
    onReconnect: ({ first }) => { if (!first) void load(focusIds.current ? lastId.current : 0) },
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
    onReconnect: ({ first }) => { if (!first) cb.current.onReconnect?.() },
  })
}
