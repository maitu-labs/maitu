import { useCallback, useEffect, useRef, useState, type MouseEvent } from 'react'
import { X } from 'lucide-react'
import type { NewsItem } from '../api'
import { bjClock } from '../fmt'
import { api } from '../api'
import { newsHeadline } from '../newsLogic'
import { useNews } from '../newsStore'
import { readStorageJSON, writeStorageJSON } from '../safeStorage'
import { hashHref } from './stateViewsModel'
import {
  RESTORE_WINDOW_MS, foldAfterOpen, revealOnPush, clusterKey, createLimiter, importanceLabel, inQuietHours, notifyAllows, notifyTarget,
  pickExpanded, planNotify, rememberSeen, sourceCount, toastSticky,
} from '../notifyRules'
import { NOTIFY_BAR_MS } from '../topBarModel'
import './notify.css'
import './shell.css'

/**
 * V11 分级通知 → v5 W2（方案 5.2）：紧急资讯统一从顶栏正下方偏右滑出，34px 高的单行条，3 秒后收进消息中心（铃铛红点）；
 * 不再出现在右上角盖住涨跌家数，也不再出现在右下角盖住逐笔成交。这一行占位在顶栏与页面之间，出现时页面下移一行，不遮挡任何内容。
 * - 同一时间只展开一条；悬停或聚焦时暂停计时，标签页在后台时不计时；
 * - 同一事件只弹一次，后续来源只更新“N 个来源”；同分类 60 秒 1 条、全局每分钟上限，超出合并成“另有 N 条”；
 * - 免打扰时段不弹；页面在后台时不弹，回到前台后汇总成一条；用户正在输入时只有紧急的收进消息中心，其余不弹；
 * - 点击：有关联证券去看盘页该股票，否则打开资讯页这一条，并标为已读；
 * - 打开页面时，只弹最近 2 小时内最该看的 1 条未读（与我相关优先）；其余记进消息中心，不再出“最近 2 小时还有 N 条未读”的汇总条。
 */

type Toast = {
  key: string
  /** item 单条；merged 限频合并；away 后台期间汇总。 */
  kind: 'item' | 'merged' | 'away'
  item?: NewsItem
  sources: Set<string>
  items: NewsItem[]
  sticky: boolean
  createdAt: number
}

const SEEN_KEY = 'mt-notify-seen'
const MAX_TOASTS = 4

function readSeen(): string[] {
  const value = readStorageJSON(SEEN_KEY)
  return Array.isArray(value) ? value.filter((v): v is string => typeof v === 'string') : []
}

function isEditing(): boolean {
  if (typeof document === 'undefined') return false
  const el = document.activeElement
  return el instanceof HTMLElement && (el.isContentEditable || el.matches('input:not([type=checkbox]):not([type=radio]):not([type=button]), textarea, select'))
}

function levelClass(importance: number) {
  return importance >= 3 ? 'notify-urgent' : importance === 2 ? 'notify-important' : 'notify-general'
}

function hm(ts: number) {
  return bjClock(ts, false)
}

export function NotificationCenter() {
  const { notify, notifyReady, subscribe, markRead, addHistory, setFolded, foldedAck } = useNews()
  const [toasts, setToasts] = useState<Toast[]>([])
  // 收起的通知（收进消息中心，铃铛上计数、紧急的有红点）：3 秒到点的紧急通知、从通知跳走后其余的紧急通知。
  // 之后再到新通知时只展开新的这一条，已收起的不再展开。
  const [hidden, setHidden] = useState<ReadonlySet<string>>(() => new Set())
  const hiddenRef = useRef<ReadonlySet<string>>(hidden)
  const limiter = useRef(createLimiter())
  const away = useRef<NewsItem[]>([])
  const notifyRef = useRef(notify)
  useEffect(() => { notifyRef.current = notify }, [notify])

  const remember = useCallback((key: string) => { writeStorageJSON(SEEN_KEY, rememberSeen(readSeen(), key)) }, [])

  const pushToast = useCallback((toast: Toast) => {
    // 用户正在输入（记笔记、搜索、设置）时不展开，免得打断正在写的内容：紧急的直接收进消息中心，
    // 其余的不弹（仍是未读，在消息中心和资讯页里）。
    const nextHidden = revealOnPush(hiddenRef.current, toast, isEditing())
    if (!nextHidden) return
    hiddenRef.current = nextHidden
    setHidden(nextHidden)
    setToasts(list => {
      const next = [...list.filter(entry => entry.key !== toast.key), toast]
      // 最多同时 4 条：先挤掉最早的非常驻通知。
      while (next.length > MAX_TOASTS) {
        const index = next.findIndex(entry => !entry.sticky)
        next.splice(index >= 0 ? index : 0, 1)
      }
      return next
    })
  }, [])

  const showItem = useCallback((item: NewsItem) => {
    const key = clusterKey(item)
    // 紧急通知展开期间没关掉就刷新页面，下次打开还会出现（收起时才记为“弹过”）；其余弹出即记为“弹过”（自动收起后进铃铛）。
    if (!toastSticky(item.importance)) remember(key)
    addHistory({ key, at: Date.now(), item, kind: 'pop' })
    pushToast({ key, kind: 'item', item, sources: new Set([...(item.sources ?? []), item.source]), items: [item], sticky: toastSticky(item.importance), createdAt: Date.now() })
  }, [addHistory, pushToast, remember])

  // “另有 N 条”累计到被关掉、或 1 分钟内没有新的合并为止。
  const merged = useRef<{ items: NewsItem[]; at: number }>({ items: [], at: 0 })
  const mergeItem = useCallback((item: NewsItem) => {
    remember(clusterKey(item))
    const now = Date.now()
    if (now - merged.current.at > 60_000) merged.current.items = []
    merged.current = { items: [...merged.current.items, item], at: now }
    const items = merged.current.items
    addHistory({ key: `merged-${items[0].id}`, at: now, merged: items, kind: 'merged' })
    pushToast({ key: 'merged', kind: 'merged', sources: new Set(), items, sticky: items.some(entry => entry.importance >= 3), createdAt: now })
  }, [addHistory, pushToast, remember])

  const deliver = useCallback((item: NewsItem, options: { fromAway?: boolean } = {}) => {
    const cfg = notifyRef.current
    if (!notifyAllows(cfg, item)) return
    const now = Date.now()
    if (inQuietHours(cfg, now)) return
    if (!options.fromAway && typeof document !== 'undefined' && document.visibilityState === 'hidden') {
      if (!away.current.some(entry => clusterKey(entry) === clusterKey(item))) away.current.push(item)
      return
    }
    const decision = planNotify(limiter.current, item, now, cfg.perMinute)
    if (decision.action === 'update') {
      setToasts(list => list.map(entry => entry.key === decision.key ? { ...entry, sources: new Set([...entry.sources, item.source, ...(item.sources ?? [])]), item: item.importance > (entry.item?.importance ?? 0) ? { ...entry.item, ...item } : entry.item, sticky: entry.sticky || toastSticky(item.importance) } : entry))
      return
    }
    if (decision.action === 'merge') mergeItem(item)
    else showItem(item)
  }, [mergeItem, showItem])

  // 实时资讯。
  useEffect(() => {
    if (!notifyReady) return
    return subscribe(item => deliver(item))
  }, [deliver, notifyReady, subscribe])

  // 回到前台：离开期间达到阈值的资讯汇总成一条（只有一条时直接弹它）。
  useEffect(() => {
    const onVisible = () => {
      if (document.visibilityState !== 'visible' || away.current.length === 0) return
      const items = away.current
      away.current = []
      if (items.length === 1) { deliver(items[0], { fromAway: true }); return }
      for (const item of items) { limiter.current.popped.add(clusterKey(item)); remember(clusterKey(item)) }
      addHistory({ key: `away-${Date.now()}`, at: Date.now(), merged: items, kind: 'away' })
      pushToast({ key: 'away', kind: 'away', sources: new Set(), items, sticky: items.some(entry => entry.importance >= 3), createdAt: Date.now() })
    }
    document.addEventListener('visibilitychange', onVisible)
    return () => document.removeEventListener('visibilitychange', onVisible)
  }, [addHistory, deliver, pushToast, remember])

  // 打开页面时恢复最近 2 小时内未读、达阈值、本浏览器没弹过的资讯（紧急优先）。
  const restored = useRef(false)
  useEffect(() => {
    if (!notifyReady || restored.current) return
    restored.current = true
    const controller = new AbortController()
    // 与我相关单独取一次：全部资讯每天上千条，一般级别的自选公告会被挤出前 50 条。
    Promise.all([
      api.news({ category: 'mine', unread: true, minImportance: 1, collapse: 'cluster', limit: 20 }, controller.signal),
      api.news({ category: 'all', unread: true, minImportance: 2, collapse: 'cluster', limit: 50 }, controller.signal),
    ]).then(([mine, important]) => {
      const byKey = new Map<string, NewsItem>()
      for (const item of [...mine, ...important]) if (!byKey.has(clusterKey(item))) byKey.set(clusterKey(item), item)
      const items = [...byKey.values()]
      const seen = new Set(readSeen())
      const since = Date.now() - RESTORE_WINDOW_MS
      const pending = items
        .filter(item => (item.firstSeen || item.ts) >= since && !seen.has(clusterKey(item)) && notifyAllows(notifyRef.current, item))
        // 与我相关优先，其次紧急、重要，再按时间。
        .sort((a, b) => Number(Boolean(b.mine)) - Number(Boolean(a.mine)) || b.importance - a.importance || b.ts - a.ts)
      // 打开页面时只单独弹最该看的 1 条；其余记进消息中心（资讯标签里的“打开时的未读汇总”），不再弹“最近 2 小时还有 N 条未读”的横幅。
      // 其余这些记为“弹过”：刷新后不再弹，仍是未读（消息中心角标与资讯页里有）。
      const [first, ...rest] = pending
      if (first) deliver(first)
      if (rest.length) {
        for (const item of rest) { limiter.current.popped.add(clusterKey(item)); remember(clusterKey(item)) }
        addHistory({ key: `restore-${Date.now()}`, at: Date.now(), merged: rest, kind: 'restore' })
      }
    }, () => { /* 恢复失败不影响实时通知 */ })
    return () => controller.abort()
  }, [addHistory, deliver, notifyReady, remember])

  const toastsRef = useRef<Toast[]>([])
  useEffect(() => { toastsRef.current = toasts }, [toasts])
  const dismiss = useCallback((key: string) => {
    if (key === 'merged') merged.current = { items: [], at: 0 }
    else if (key === 'away') {
      // 关掉汇总条：里面的资讯都算“弹过”（紧急的也不再常驻），仍是未读，在资讯页和铃铛里。
      for (const item of toastsRef.current.find(entry => entry.key === key)?.items ?? []) remember(clusterKey(item))
    } else remember(key)
    setToasts(list => list.filter(entry => entry.key !== key))
  }, [remember])
  const open = useCallback((toast: Toast, href?: string) => {
    dismiss(toast.key)
    // 其余紧急通知收进消息中心；非紧急的本来就会自动收起，直接收掉（仍在消息中心里）。
    const folded = foldAfterOpen(toastsRef.current, toast.key)
    hiddenRef.current = folded.hidden
    setHidden(folded.hidden)
    setToasts(folded.toasts)
    if (toast.item) void markRead([toast.item.id]).catch(() => { /* 标记失败不阻断跳转 */ })
    const target = href ?? (toast.item ? notifyTarget(toast.item) : '#/news?category=all&unread=1')
    if (location.hash !== target) location.hash = target
  }, [dismiss, markRead])

  // v5 W2：紧急通知展开 3 秒后收进消息中心（铃铛红点）。记为“弹过”：刷新后不再弹，仍是未读（消息中心、资讯页里有）。
  // 排在后面的照常逐条展开（每条 3 秒，同时最多排 4 条）。
  const fold = useCallback((key: string) => {
    const toast = toastsRef.current.find(entry => entry.key === key)
    if (toast?.kind === 'item') remember(key)
    else for (const item of toast?.items ?? []) remember(clusterKey(item))
    const next = new Set([...hiddenRef.current, key])
    hiddenRef.current = next
    setHidden(next)
  }, [remember])

  // v5 W2（方案 5.2）：只展开一条（优先最新一条带相关股票的单条资讯），其余排队或收进消息中心。
  const { expanded: shown } = pickExpanded(toasts.filter(toast => !hidden.has(toast.key)), 1,
    toast => (toast.item?.codes ?? []).some(code => /^\d{6}$/.test(code)))
  const current = shown[0]
  const folded = toasts.filter(toast => toast.key !== current?.key)
  const urgent = folded.filter(toast => toast.sticky && toast.items.some(item => item.importance >= 3)).length
  // 消息中心铃铛：收起的通知条数与紧急条数，紧急的给出最新一条的标题（铃铛的提示文字）。
  const urgentHeadline = (() => {
    const items = folded.flatMap(toast => toast.items).filter(item => item.importance >= 3).sort((a, b) => b.ts - a.ts)
    return items.length ? newsHeadline(items[0]).headline : ''
  })()
  useEffect(() => { setFolded({ count: folded.length, urgent, headline: urgentHeadline }) }, [folded.length, urgent, urgentHeadline, setFolded])

  // 打开消息中心的资讯标签 = 看过了：收起的通知清掉，仍是未读。
  const ackSeen = useRef(foldedAck)
  useEffect(() => {
    if (foldedAck === ackSeen.current) return
    ackSeen.current = foldedAck
    const gone = new Set([...hiddenRef.current])
    for (const toast of toastsRef.current) {
      if (!gone.has(toast.key)) continue
      if (toast.kind === 'item') remember(toast.key)
      else for (const item of toast.items) remember(clusterKey(item))
    }
    if (gone.has('merged')) merged.current = { items: [], at: 0 }
    hiddenRef.current = new Set()
    setHidden(hiddenRef.current)
    setToasts(list => list.filter(toast => !gone.has(toast.key)))
  }, [foldedAck, remember])

  if (!current) return null
  // 顶栏正下方偏右的一行：放在顶栏和页面之间占位（不是浮层），出现时页面整体下移一行，所以不会盖住市场带、逐笔成交等任何内容；
  // 吸顶在顶栏下面，页面往下滚时也看得到。3 秒后收进消息中心，悬停时暂停计时。
  return (
    <div className="notify-bar-row" aria-label="资讯通知" aria-live="polite" role="region" data-notify-placement="bar">
      <ToastBar key={current.key} toast={current} onDismiss={() => dismiss(current.key)} onFold={() => fold(current.key)} onOpen={href => open(current, href)} />
    </div>
  )
}

function ToastBar({ toast, onDismiss, onFold, onOpen }: { toast: Toast; onDismiss: () => void; onFold: () => void; onOpen: (href?: string) => void }) {
  const [paused, setPaused] = useState(false)
  // 标签页在后台时不计时（回来后接着算），免得紧急通知在没人看的时候就收起了。
  const [visible, setVisible] = useState(() => typeof document === 'undefined' || document.visibilityState !== 'hidden')
  useEffect(() => {
    const onVisibility = () => setVisible(document.visibilityState !== 'hidden')
    document.addEventListener('visibilitychange', onVisibility)
    return () => document.removeEventListener('visibilitychange', onVisibility)
  }, [])
  const remaining = useRef(NOTIFY_BAR_MS)
  const startedAt = useRef(0)
  useEffect(() => {
    if (paused || !visible) return
    startedAt.current = Date.now()
    // 紧急：到点收进消息中心（铃铛红点）；其余：到点收掉（仍在消息中心的资讯标签里）。
    const timer = window.setTimeout(toast.sticky ? onFold : onDismiss, remaining.current)
    return () => { window.clearTimeout(timer); remaining.current -= Date.now() - startedAt.current }
  }, [toast.sticky, paused, visible, onDismiss, onFold])

  const onBarClick = (event: MouseEvent<HTMLElement>) => {
    if ((event.target as HTMLElement).closest('a,button')) return
    onOpen()
  }
  const hover = { onMouseEnter: () => setPaused(true), onMouseLeave: () => setPaused(false), onFocus: () => setPaused(true), onBlur: () => setPaused(false) }
  const single = toast.kind === 'item' && toast.item
  const importance = single ? toast.item!.importance : toast.items.some(item => item.importance >= 3) ? 3 : 2
  const level = single ? importanceLabel(importance) : toast.kind === 'away' ? '离开期间' : '已合并'
  const target = single ? hashHref(notifyTarget(toast.item!)) : '#/news?category=all&unread=1'
  const title = single ? newsHeadline(toast.item!).headline
    : toast.kind === 'away' ? `离开期间有 ${toast.items.length} 条资讯达到通知级别 · 查看`
      : `另有 ${toast.items.length} 条${toast.items.some(item => item.importance >= 2) ? '重要' : ''}资讯 · 查看`
  const count = single ? sourceCount([...toast.sources]) : 0
  return (
    <article className={`notify-bar ${levelClass(importance)}`} data-ux-block="notification" data-importance={importance} onClick={onBarClick} {...hover}>
      <span className="notify-bar-level">{level}</span>
      <a className="notify-bar-title" href={target} title={title} onClick={event => { event.preventDefault(); onOpen(target) }}>{title}</a>
      {count > 1 && <span className="notify-bar-time">{count} 个来源</span>}
      <span className="notify-bar-time mono">{hm(single ? toast.item!.ts : toast.createdAt)}</span>
      <button type="button" className="notify-close" aria-label="关闭通知" onClick={onDismiss}><X className="h-3.5 w-3.5" aria-hidden /></button>
      <span className={`notify-bar-timer ${paused || !visible ? 'paused' : ''}`} aria-hidden />
    </article>
  )
}
