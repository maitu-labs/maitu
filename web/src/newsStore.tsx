import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { api, type NewsCounts, type NewsItem } from './api'
import { streamHub } from './hooks/streamHub'
import { useVisibilityPoll } from './hooks/useVisibilityPoll'
import { defaultNewsNotify, readNewsNotify, RESTORE_WINDOW_MS, type NewsNotifyConfig } from './notifyRules'
import { readStorage, writeStorage } from './safeStorage'
import { BELL_SEEN_KEY, bootstrapItem, bootstrapSince } from './api/bootstrap'
import { NEWS_CATEGORY_KEY, storedNewsCategory } from './pages/news/newsPageModel'

/**
 * V11 全局资讯状态（方案第 9 节）：
 * - 未读计数来自服务端（GET /api/news/counts），顶栏铃铛、资讯页左栏、标题 KPI 共用；
 * - 单条 SSE news 订阅，分发给分级通知（NotificationCenter）与资讯页（新到提示）；
 * - 通知偏好（news.notify）与本次会话的通知记录（铃铛里的“最近通知”）。
 */

export type NewsListener = (item: NewsItem) => void

/** 铃铛里的一条通知记录：单条资讯，或“另有 N 条”合并项。 */
export type NotificationRecord = { key: string; at: number; item?: NewsItem; merged?: NewsItem[]; kind: 'pop' | 'merged' | 'away' | 'restore' }

type NewsState = {
  counts: NewsCounts | null
  refreshCounts: () => void
  /** 标为已读（按 id，同一事件整体已读）。 */
  markRead: (ids: string[]) => Promise<void>
  markUnread: (ids: string[]) => Promise<void>
  /** 全部标为已读（可限定分类或 mine），以当前时间为界。 */
  markAllRead: (category?: string) => Promise<void>
  /** 打开通知中心：铃铛数字归零（只推进“看过”的时间点，不改变已读状态）。 */
  markBellSeen: () => void
  /** 已读状态变化的版本号：资讯页据此重新拉取 read 标记。 */
  readVersion: number
  notify: NewsNotifyConfig
  notifyReady: boolean
  /** 已启用的资讯源（news.sources），资讯页“来源”筛选用。 */
  sources: string[]
  setNotify: (cfg: NewsNotifyConfig) => void
  history: NotificationRecord[]
  addHistory: (record: NotificationRecord) => void
  subscribe: (fn: NewsListener) => () => void
  /** v4 P18（复评 P2-1）：收起来的悬浮通知（自动收起、或为了不挡内容没弹出来）的条数，顶栏铃铛据此提示。 */
  folded: FoldedNotices
  setFolded: (next: FoldedNotices) => void
  /** 打开通知中心时调用：收起的通知算看过了（悬浮通知清掉，仍是未读）。foldedAck 每次加 1。 */
  ackFolded: () => void
  foldedAck: number
}

export type FoldedNotices = { count: number; urgent: number; headline: string }
const NO_FOLDED: FoldedNotices = { count: 0, urgent: 0, headline: '' }

const NewsContext = createContext<NewsState | null>(null)

// v4 P18（复评 P2-3）：最近一次读到的计数，路由预取据此猜资讯页默认打开哪个分类（有与我相关的资讯就是“与我相关”，与资讯页同一规则）。
let latestCounts: NewsCounts | null = null

/** 资讯页地址里没写分类时默认打开的分类。 */
export function newsDefaultCategory(): string {
  // v7 N2：记住了上次停留的分类就预取那个分类（与资讯页同一规则，见 newsPageModel.withRememberedCategory）。
  const remembered = storedNewsCategory(readStorage(NEWS_CATEGORY_KEY))
  if (remembered) return remembered
  return (latestCounts?.mine.total ?? 0) > 0 ? 'mine' : 'all'
}

export const NEWS_NOTIFY_CHANGED = 'mt-news-notify-changed'

type ShellNewsConfig = { news?: { sources?: string[] | null; notify?: unknown } | null }

/** 外壳的资讯配置：优先用 bootstrap 的配置子集，没有时读 /api/config。 */
async function loadShellNewsConfig(): Promise<ShellNewsConfig> {
  const subset = await bootstrapItem<ShellNewsConfig>('config')
  if (subset && typeof subset === 'object') return subset
  return (await api.appConfig()).config
}

export function NewsProvider({ children }: { children: ReactNode }) {
  const [counts, setCounts] = useState<NewsCounts | null>(null)
  useEffect(() => { latestCounts = counts }, [counts])
  const [readVersion, setReadVersion] = useState(0)
  const [notify, setNotifyState] = useState<NewsNotifyConfig>(defaultNewsNotify)
  const [notifyReady, setNotifyReady] = useState(false)
  const [sources, setSources] = useState<string[]>([])
  const [history, setHistory] = useState<NotificationRecord[]>([])
  const [folded, setFoldedState] = useState<FoldedNotices>(NO_FOLDED)
  const [foldedAck, setFoldedAck] = useState(0)
  const setFolded = useCallback((next: FoldedNotices) => {
    setFoldedState(cur => cur.count === next.count && cur.urgent === next.urgent && cur.headline === next.headline ? cur : next)
  }, [])
  const ackFolded = useCallback(() => setFoldedAck(v => v + 1), [])
  const listeners = useRef(new Set<NewsListener>())
  const countsTimer = useRef<number | null>(null)
  const countsSeq = useRef(0)
  // 铃铛数字 = 上次打开通知中心之后新到、仍未读、值得提醒的资讯；第一次用时按最近 2 小时算。
  // v4 P1：本地没有记录时沿用 bootstrap 请求用的 since，计数请求才能命中 bootstrap 预置的数据。
  const bellSeenAt = useRef(Number(readStorage(BELL_SEEN_KEY)) || bootstrapSince() || Date.now() - RESTORE_WINDOW_MS)

  const loadCounts = useCallback(() => {
    const seq = ++countsSeq.current
    return api.newsCounts(bellSeenAt.current).then(next => { if (seq === countsSeq.current) setCounts(next) }, () => { /* 计数失败时保留上一次的数字 */ })
  }, [])
  const markBellSeen = useCallback(() => {
    bellSeenAt.current = Date.now()
    writeStorage(BELL_SEEN_KEY, String(bellSeenAt.current))
    setCounts(current => current ? { ...current, notableSince: 0 } : current)
  }, [])
  // 新资讯一波一波到：2 秒内合并成一次计数请求。
  const refreshCounts = useCallback(() => {
    if (countsTimer.current !== null) return
    countsTimer.current = window.setTimeout(() => { countsTimer.current = null; void loadCounts() }, 2000)
  }, [loadCounts])
  useEffect(() => () => { if (countsTimer.current !== null) window.clearTimeout(countsTimer.current) }, [])
  // SSE 是主信号；兜底每 2 分钟刷新一次（后台标签页暂停）。
  useVisibilityPoll(() => loadCounts(), 120_000, { immediate: true })

  useEffect(() => {
    let alive = true
    // v4 P1：通知偏好与资讯源取自 bootstrap 的配置子集（不再为此拉整份 /api/config）；bootstrap 没给时才单独请求。
    loadShellNewsConfig().then(cfg => {
      if (!alive) return
      setNotifyState(readNewsNotify(cfg))
      setSources(cfg.news?.sources ?? [])
      setNotifyReady(true)
    }, () => { if (alive) setNotifyReady(true) })
    const onChanged = (event: Event) => {
      const detail = (event as CustomEvent<NewsNotifyConfig>).detail
      if (detail) setNotifyState(detail)
    }
    window.addEventListener(NEWS_NOTIFY_CHANGED, onChanged)
    return () => { alive = false; window.removeEventListener(NEWS_NOTIFY_CHANGED, onChanged) }
  }, [])

  useEffect(() => {
    const emit = (item: NewsItem) => { for (const fn of listeners.current) { try { fn(item) } catch { /* 单个订阅者出错不影响其他 */ } } }
    const unsubscribe = streamHub.subscribe({
      topics: 'news',
      handlers: {
        news: data => {
          const item = data as NewsItem
          if (!item || typeof item !== 'object' || typeof item.id !== 'string') return
          emit(item)
          refreshCounts()
        },
        // 一波超过 20 条时服务端只发摘要：按 firstSeen 补拉这一波（最多 100 条），再逐条分发。
        news_summary: data => {
          const minFirstSeen = Number((data as { minFirstSeen?: number })?.minFirstSeen) || 0
          refreshCounts()
          if (minFirstSeen <= 0) return
          api.news({ since: minFirstSeen, limit: 100 }).then(items => { for (const item of items) emit(item) }, () => { /* 补拉失败只影响通知，不影响列表 */ })
        },
      },
      // 首次连接不补拉：计数刚由挂载时的请求（或 bootstrap）取过；断线重连才补齐断线期间的变化。
      onReconnect: ({ first }) => { if (!first) void loadCounts() },
      onResume: ({ connected }) => { if (connected) void loadCounts() },
    })
    return unsubscribe
  }, [loadCounts, refreshCounts])

  const applyCounts = useCallback((next: NewsCounts) => { countsSeq.current += 1; setCounts(next); setReadVersion(v => v + 1) }, [])
  const markRead = useCallback(async (ids: string[]) => { if (ids.length) applyCounts(await api.markNewsRead({ ids }, bellSeenAt.current)) }, [applyCounts])
  const markUnread = useCallback(async (ids: string[]) => { if (ids.length) applyCounts(await api.markNewsRead({ ids, unread: true }, bellSeenAt.current)) }, [applyCounts])
  const markAllRead = useCallback(async (category?: string) => {
    applyCounts(await api.markNewsRead({ all: true, before: Date.now(), category: category && category !== 'all' ? category : undefined }, bellSeenAt.current))
  }, [applyCounts])
  const setNotify = useCallback((cfg: NewsNotifyConfig) => {
    setNotifyState(cfg)
    window.dispatchEvent(new CustomEvent(NEWS_NOTIFY_CHANGED, { detail: cfg }))
  }, [])
  const addHistory = useCallback((record: NotificationRecord) => {
    setHistory(list => [record, ...list.filter(entry => entry.key !== record.key)].slice(0, 30))
  }, [])
  const subscribe = useCallback((fn: NewsListener) => { listeners.current.add(fn); return () => { listeners.current.delete(fn) } }, [])

  const value = useMemo<NewsState>(() => ({ counts, refreshCounts, markRead, markUnread, markAllRead, markBellSeen, readVersion, notify, notifyReady, sources, setNotify, history, addHistory, subscribe, folded, setFolded, ackFolded, foldedAck }),
    [counts, refreshCounts, markRead, markUnread, markAllRead, markBellSeen, readVersion, notify, notifyReady, sources, setNotify, history, addHistory, subscribe, folded, setFolded, ackFolded, foldedAck])
  return <NewsContext.Provider value={value}>{children}</NewsContext.Provider>
}

export function useNews() { const value = useContext(NewsContext); if (!value) throw new Error('useNews must be used inside NewsProvider'); return value }

const sourceNames: Record<string, string> = { eastmoney_101: '东方财富', eastmoney_102: '东方财富', eastmoney_notice: '东方财富公告', sina_724: '新浪', wallstreetcn: '华尔街见闻', ths_724: '同花顺', jin10: '金十', okx_announce: 'OKX 公告', coindesk_rss: 'CoinDesk', cointelegraph_rss: 'Cointelegraph', cls_telegraph: '财联社', cninfo_notice: '巨潮公告', tdx_unusual: '通达信异动' }
export function sourceLabel(source: string) { return sourceNames[source] ?? source }
