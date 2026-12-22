import { useCallback, useEffect, useState, useSyncExternalStore } from 'react'
import { api } from '../api'
import { createQuoteStore, quoteKey, type QuoteSnap } from './quoteStoreCore'
import { useLiveStream } from './useLiveStream'
import { useVisibilityPoll } from './useVisibilityPoll'

export { quoteKey, type QuoteSnap } from './quoteStoreCore'

/** V10：全站共享的行情快照存储（按代码订阅，一只证券更新只重绘用到它的组件）。 */
export const quoteStore = createQuoteStore()

const noop = () => () => {}

/** 读一只证券的最新快照（key 为 quoteKey(kind, 引擎代码)）；快照变化时只重绘调用方。 */
export function useQuoteSnap(key: string | null): QuoteSnap | undefined {
  const subscribe = useCallback((fn: () => void) => (key ? quoteStore.subscribe(key, fn) : noop()), [key])
  const get = useCallback(() => (key ? quoteStore.get(key) : undefined), [key])
  return useSyncExternalStore(subscribe, get, get)
}

type QuoteEvents = { quote: unknown; stock_quote: unknown }
export type FeedItem = { kind: string; code: string }

/**
 * 订阅一组证券的快照推送（quote:{kind}:{code}，指数代码带市场前缀）并写进 quoteStore。
 * 推流断开时按 fallbackMs 用 REST /quote 兜底（只兜底前 fallbackLimit 只个股或场内基金；指数没有单只报价接口）。
 */
export function useQuoteFeed(items: FeedItem[], options: { fallbackMs?: number; fallbackLimit?: number; onReconnect?: (info: { first: boolean }) => void; priority?: number } = {}) {
  const topic = items.map((it) => `quote:${it.kind}:${it.code}`).join(',')
  const limit = options.fallbackLimit ?? 1
  useLiveStream<QuoteEvents>(topic || null, {
    quote: (data) => { quoteStore.apply(data, Date.now(), true) }, // 增量推送：只有 full:true 的才是全量
    stock_quote: (data) => { quoteStore.apply(data, Date.now()) },
  }, async () => {
    const targets = items.filter((it) => it.kind === 'stock' || it.kind === 'fund').slice(0, limit)
    await Promise.all(targets.map((it) => api.securityQuote(it.kind, it.code).then((q) => { quoteStore.apply(q, Date.now()) }, () => {})))
    return {}
  }, { fallbackMs: options.fallbackMs, onReconnect: options.onReconnect, priority: options.priority })
}

/**
 * 低频批量取价：没有推送名额的证券每 intervalMs 取一次（GET /api/quotes），写进同一个 quoteStore；后台标签页暂停。
 * 每轮只取 due 挑出来的（刚取过的不重复取）；列表变化时立即补一次。
 */
export function useQuotePoll(items: readonly FeedItem[], options: { intervalMs: number; batch: number; due: (items: readonly FeedItem[], arrivedAt: (it: FeedItem) => number | undefined, now: number) => FeedItem[] }) {
  const key = items.map((it) => quoteKey(it.kind, it.code)).join(',')
  useVisibilityPoll(async () => {
    const due = options.due(items, (it) => quoteStore.get(quoteKey(it.kind, it.code))?.arrivedAt, Date.now())
    for (let i = 0; i < due.length; i += options.batch) {
      const rows = await api.quotesBatch(due.slice(i, i + options.batch).map((it) => quoteKey(it.kind, it.code))).catch(() => [])
      for (const q of rows) quoteStore.apply(q, Date.now())
    }
  }, items.length ? options.intervalMs : null, { immediate: true, key })
}

/** 每 intervalMs 毫秒刷新一次的“现在”（用于“N 秒前”）。用 setTimeout 链而不是 setInterval；后台标签页不刷新。 */
export function useNow(intervalMs = 500): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    let timer = 0
    const tick = () => {
      if (document.visibilityState !== 'hidden') setNow(Date.now())
      timer = window.setTimeout(tick, intervalMs)
    }
    timer = window.setTimeout(tick, intervalMs)
    return () => window.clearTimeout(timer)
  }, [intervalMs])
  return now
}

