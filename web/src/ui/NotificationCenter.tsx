import { useCallback, useEffect, useLayoutEffect, useRef, useState, type MouseEvent } from 'react'
import { X } from 'lucide-react'
import type { NewsItem } from '../api'
import { api } from '../api'
import { newsHeadline } from '../newsLogic'
import { useNews } from '../newsStore'
import { useVisibilityPoll } from '../hooks/useVisibilityPoll'
import { resolveHash } from '../navigationModel'
import { readStorageJSON, writeStorageJSON } from '../safeStorage'
import { hashHref } from './stateViewsModel'
import {
  RESTORE_WINDOW_MS, foldAfterOpen, revealOnPush, TOAST_AUTO_HIDE_MS, categoryLabel, clusterKey, createLimiter, importanceLabel, inQuietHours, notifyAllows, notifyTarget,
  pickExpanded, planNotify, rememberSeen, securityNewsHref, sourceCount, toastSticky,
  NOTIFY_AVOID_SELECTORS, NOTIFY_AVOID_WIDE_SELECTORS, NOTIFY_TOP_SCROLL_PX, NOTIFY_WIDE_PX, URGENT_FOLD_MS, noticePlacement, notifyStackBox, shouldDockNotices, type Box,
} from '../notifyRules'
import { SecName } from './SecName'
import './notify.css'

/**
 * V11 分级悬浮通知（方案 9.2）：右下角弹出，不遮挡顶部市场带。
 * - 紧急展开 30 秒后收进“还有 N 条通知”（v4 P18，复评 P2-1；悬停时暂停计时），收起后顶栏铃铛有红点；
 *   重要（以及与我相关降级后达到阈值的一般）8 秒后自动收起，悬停时暂停计时；
 * - 右下角会盖住“不能挡”的区域（首页首屏四块、设置页开关、云图图例、资讯详情的关联证券）时不浮出来，改由顶栏铃铛提示；
 * - 窄屏只占一行；
 * - 同一事件只弹一次，后续来源只更新“N 个来源”；同分类 60 秒 1 条、全局每分钟上限，超出合并成“另有 N 条”；
 * - 免打扰时段不弹；页面在后台时不弹，回到前台后汇总成一条；
 * - 点击：有关联证券去看盘页该股票，否则打开资讯页这一条，并标为已读；
 * - 打开页面时，恢复最近 2 小时内还没读、达到阈值、在本浏览器没弹过的资讯（与我相关优先）；
 *   紧急通知在展开期间没关掉就刷新，下次打开还会出现；关掉、点开或 30 秒后收起后不再出现（仍是未读）。
 */

type Toast = {
  key: string
  /** item 单条；merged 限频合并；away 后台期间汇总；restore 打开页面时其余未读的汇总。 */
  kind: 'item' | 'merged' | 'away' | 'restore'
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
  return new Date(ts).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })
}

export function NotificationCenter() {
  const { notify, notifyReady, subscribe, markRead, addHistory, setFolded, foldedAck } = useNews()
  const [toasts, setToasts] = useState<Toast[]>([])
  // 收起的通知：从通知跳到看盘页或资讯页后，其余通知收成右下角一个小条，不挡落地页。
  // 之后再到新通知时只展开新的这一条，已收起的仍留在小条里（盘中复测发现：原来会把收起的紧急通知全部重新展开）。
  const [hidden, setHidden] = useState<ReadonlySet<string>>(() => new Set())
  const hiddenRef = useRef<ReadonlySet<string>>(hidden)
  // 点“还有 N 条 · 展开”后全部展开；之后再来新通知时恢复只展开一张。
  const [expandAll, setExpandAll] = useState(false)
  const limiter = useRef(createLimiter())
  const away = useRef<NewsItem[]>([])
  const notifyRef = useRef(notify)
  useEffect(() => { notifyRef.current = notify }, [notify])

  const remember = useCallback((key: string) => { writeStorageJSON(SEEN_KEY, rememberSeen(readSeen(), key)) }, [])

  const pushToast = useCallback((toast: Toast) => {
    // 用户正在输入（记笔记、搜索、设置）时不展开，免得盖住正在写的内容：紧急的进“还有 N 条”小条，
    // 其余的不弹（仍是未读，在铃铛和资讯页里）。
    const nextHidden = revealOnPush(hiddenRef.current, toast, isEditing())
    if (!nextHidden) return
    hiddenRef.current = nextHidden
    setHidden(nextHidden)
    setExpandAll(false)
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
      // 打开页面时只单独弹最该看的 1 条，其余汇总成一条，避免一打开首页右侧就压满通知。
      const [first, ...rest] = pending
      if (first) deliver(first)
      if (rest.length) {
        for (const item of rest) limiter.current.popped.add(clusterKey(item))
        addHistory({ key: `restore-${Date.now()}`, at: Date.now(), merged: rest, kind: 'restore' })
        pushToast({ key: 'restore', kind: 'restore', sources: new Set(), items: rest, sticky: rest.some(item => toastSticky(item.importance)), createdAt: Date.now() })
      }
    }, () => { /* 恢复失败不影响实时通知 */ })
    return () => controller.abort()
  }, [addHistory, deliver, notifyReady, pushToast])

  const toastsRef = useRef<Toast[]>([])
  useEffect(() => { toastsRef.current = toasts }, [toasts])
  const dismiss = useCallback((key: string) => {
    if (key === 'merged') merged.current = { items: [], at: 0 }
    else if (key === 'restore' || key === 'away') {
      // 关掉汇总条：里面的资讯都算“弹过”（紧急的也不再常驻），仍是未读，在资讯页和铃铛里。
      for (const item of toastsRef.current.find(entry => entry.key === key)?.items ?? []) remember(clusterKey(item))
    } else remember(key)
    setToasts(list => list.filter(entry => entry.key !== key))
  }, [remember])
  const open = useCallback((toast: Toast, href?: string) => {
    dismiss(toast.key)
    // 其余常驻通知收进小条；非常驻的本来就会自动收起，直接收掉（仍在铃铛里）。
    const folded = foldAfterOpen(toastsRef.current, toast.key)
    hiddenRef.current = folded.hidden
    setHidden(folded.hidden)
    setToasts(folded.toasts)
    if (toast.item) void markRead([toast.item.id]).catch(() => { /* 标记失败不阻断跳转 */ })
    const target = href ?? (toast.item ? notifyTarget(toast.item) : '#/news?category=all&unread=1')
    if (location.hash !== target) location.hash = target
  }, [dismiss, markRead])

  // v4 P18（复评 P2-1）：紧急通知展开 30 秒后自动收进小条。记为“弹过”：刷新后不再弹，仍是未读（铃铛、资讯页里有）。
  const fold = useCallback((key: string) => {
    const toast = toastsRef.current.find(entry => entry.key === key)
    if (toast?.kind === 'item') remember(key)
    else for (const item of toast?.items ?? []) remember(clusterKey(item))
    // 收起时“还有 N 条”里原来没展开的也一起留在小条里，不接着展开下一张（否则每条紧急都要再挡 30 秒）；之后新到的照常展开。
    const next = new Set([...hiddenRef.current, ...toastsRef.current.map(entry => entry.key), key])
    hiddenRef.current = next
    setHidden(next)
    setExpandAll(false)
  }, [remember])

  // 会盖住“不能挡”的区域时不浮出来（dock），由顶栏铃铛提示。每次通知变化、窗口大小变化、滚动、换页时，以及有通知时每秒看一次
  // （页面数据是异步画出来的）。浮着的时候按实际占的区域算；没浮出来时按上次的高度估算。
  const stackRef = useRef<HTMLElement>(null)
  const lastHeight = useRef(0)
  const [docked, setDocked] = useState(false)
  // 首页宽屏一律在右上角出一行（noticePlacement）：要知道当前页面与视口宽度。
  const [page, setPage] = useState(() => (typeof location === 'undefined' ? '' : resolveHash(location.hash).page))
  const [viewportWidth, setViewportWidth] = useState(() => (typeof window === 'undefined' ? 0 : window.innerWidth))
  // 首页一行提示钉在页面顶部：滚下去后看不到，改为收进铃铛（只记“滚没滚过门槛”，滚动时不反复重画）。
  const [scrolled, setScrolled] = useState(false)
  useEffect(() => {
    const onHash = () => setPage(resolveHash(location.hash).page)
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])
  // count：当前通知条数（布局阶段 toastsRef 还没更新，由调用方传入）。
  const checkDock = useCallback((count: number) => {
    if (typeof window === 'undefined' || count === 0) { setDocked(false); return }
    const viewport = { width: window.innerWidth, height: window.innerHeight }
    setViewportWidth(viewport.width)
    setScrolled(window.scrollY > NOTIFY_TOP_SCROLL_PX)
    // 只量右下角的那一组（右上角的紧凑提示不参与判断，否则会在两处之间来回跳）。
    const el = stackRef.current
    let stack: Box
    if (el && el.childElementCount > 0) {
      const rects = Array.from(el.children).map(child => child.getBoundingClientRect())
      stack = { left: Math.min(...rects.map(r => r.left)), top: Math.min(...rects.map(r => r.top)), right: Math.max(...rects.map(r => r.right)), bottom: Math.max(...rects.map(r => r.bottom)) }
      lastHeight.current = stack.bottom - stack.top
    } else {
      stack = notifyStackBox(viewport, Math.max(lastHeight.current, 40))
    }
    const selectors = viewport.width >= NOTIFY_WIDE_PX ? [...NOTIFY_AVOID_SELECTORS, ...NOTIFY_AVOID_WIDE_SELECTORS] : NOTIFY_AVOID_SELECTORS
    const avoid = Array.from(document.querySelectorAll(selectors.join(','))).map(node => node.getBoundingClientRect())
    setDocked(shouldDockNotices(stack, avoid, viewport))
  }, [])
  // 布局阶段（画到屏幕之前）就判断：会挡住时新通知一帧都不会浮出来。
  useLayoutEffect(() => { checkDock(toasts.length) }, [toasts, hidden, expandAll, checkDock])
  useEffect(() => {
    if (toasts.length === 0) return
    let frame = 0
    const schedule = () => { if (!frame) frame = window.requestAnimationFrame(() => { frame = 0; checkDock(toastsRef.current.length) }) }
    window.addEventListener('resize', schedule)
    window.addEventListener('scroll', schedule, { capture: true, passive: true })
    window.addEventListener('hashchange', schedule)
    return () => {
      window.removeEventListener('resize', schedule)
      window.removeEventListener('scroll', schedule, { capture: true })
      window.removeEventListener('hashchange', schedule)
      if (frame) window.cancelAnimationFrame(frame)
    }
  }, [toasts.length, checkDock])
  // 页面数据是异步画出来的（例如首页第三行），有通知时每秒再看一次。
  useVisibilityPoll(() => checkDock(toastsRef.current.length), toasts.length > 0 ? 1000 : null)

  const { expanded: shown, overflow } = pickExpanded(toasts.filter(toast => !hidden.has(toast.key)), expandAll ? MAX_TOASTS : 1,
    toast => (toast.item?.codes ?? []).some(code => /^\d{6}$/.test(code)))
  const placement = noticePlacement(docked, page, viewportWidth, scrolled ? NOTIFY_TOP_SCROLL_PX + 1 : 0)
  const folded = placement === 'bell' ? toasts : [...toasts.filter(toast => hidden.has(toast.key)), ...overflow]
  const urgent = folded.filter(toast => toast.sticky && toast.items.some(item => item.importance >= 3)).length
  // 顶栏铃铛：收起（或没浮出来）的通知条数与紧急条数，紧急的给出最新一条的标题（铃铛的提示文字）。
  const urgentHeadline = (() => {
    const items = folded.flatMap(toast => toast.items).filter(item => item.importance >= 3).sort((a, b) => b.ts - a.ts)
    return items.length ? newsHeadline(items[0]).headline : ''
  })()
  useEffect(() => { setFolded({ count: folded.length, urgent, headline: urgentHeadline }) }, [folded.length, urgent, urgentHeadline, setFolded])

  // 打开通知中心 = 看过了：收起的（没浮出来时是全部）悬浮通知清掉，仍是未读。
  const ackSeen = useRef(foldedAck)
  useEffect(() => {
    if (foldedAck === ackSeen.current) return
    ackSeen.current = foldedAck
    const gone = new Set(placement === 'bell' ? toastsRef.current.map(toast => toast.key) : [...hiddenRef.current])
    for (const toast of toastsRef.current) {
      if (!gone.has(toast.key)) continue
      if (toast.kind === 'item') remember(toast.key)
      else for (const item of toast.items) remember(clusterKey(item))
    }
    if (gone.has('merged')) merged.current = { items: [], at: 0 }
    hiddenRef.current = new Set([...hiddenRef.current].filter(key => !gone.has(key)))
    setHidden(hiddenRef.current)
    setToasts(list => list.filter(toast => !gone.has(toast.key)))
  }, [foldedAck, placement, remember])

  if (toasts.length === 0 || placement === 'bell') return null
  if (placement === 'top') {
    // 首页宽屏：右上角顶栏下方一行（级别 + 标题），宽度只压住市场带最右一格的标题栏一角；点一下直达，30 秒后收进铃铛。
    // 钉在页面顶部（notify.css 里 absolute），往下滚时随内容离开。
    // 收起的不在这里出小条（铃铛上有红点和条数）。
    if (shown.length === 0) return null
    return (
      <section className="notify-stack notify-top" aria-label="资讯通知" aria-live="polite" data-notify-placement="top">
        {shown.slice(0, 1).map(toast => <ToastCard key={toast.key} toast={toast} onDismiss={() => dismiss(toast.key)} onFold={() => fold(toast.key)} onOpen={href => open(toast, href)} />)}
      </section>
    )
  }
  return (
    <section ref={stackRef} className="notify-stack" aria-label="资讯通知" aria-live="polite">
      {folded.length > 0 && (
        <button type="button" className={`notify-pill ${urgent ? 'notify-urgent' : 'notify-important'}`} data-ux-block="notification-collapsed" onClick={() => { hiddenRef.current = new Set(); setHidden(hiddenRef.current); setExpandAll(true) }}>
          还有 {folded.length} 条通知{urgent ? `（${urgent} 条紧急）` : ''} · 展开
        </button>
      )}
      {shown.map(toast => <ToastCard key={toast.key} toast={toast} onDismiss={() => dismiss(toast.key)} onFold={() => fold(toast.key)} onOpen={href => open(toast, href)} />)}
    </section>
  )
}

function ToastCard({ toast, onDismiss, onFold, onOpen }: { toast: Toast; onDismiss: () => void; onFold: () => void; onOpen: (href?: string) => void }) {
  const [paused, setPaused] = useState(false)
  // 标签页在后台时不计时（回来后接着算），免得紧急通知在没人看的时候就收起了。
  const [visible, setVisible] = useState(() => typeof document === 'undefined' || document.visibilityState !== 'hidden')
  useEffect(() => {
    const onVisibility = () => setVisible(document.visibilityState !== 'hidden')
    document.addEventListener('visibilitychange', onVisibility)
    return () => document.removeEventListener('visibilitychange', onVisibility)
  }, [])
  const remaining = useRef(toast.sticky ? URGENT_FOLD_MS : TOAST_AUTO_HIDE_MS)
  const startedAt = useRef(0)
  useEffect(() => {
    if (paused || !visible) return
    startedAt.current = Date.now()
    // 非紧急：到点收掉（仍在铃铛里）；紧急：到点收进“还有 N 条通知”。
    const timer = window.setTimeout(toast.sticky ? onFold : onDismiss, remaining.current)
    return () => { window.clearTimeout(timer); remaining.current -= Date.now() - startedAt.current }
  }, [toast.sticky, paused, visible, onDismiss, onFold])

  // 点卡片空白处等同点标题；按钮与链接各自处理。
  const onCardClick = (event: MouseEvent<HTMLElement>) => {
    if ((event.target as HTMLElement).closest('a,button')) return
    onOpen()
  }
  const hover = { onMouseEnter: () => setPaused(true), onMouseLeave: () => setPaused(false), onFocus: () => setPaused(true), onBlur: () => setPaused(false) }

  if (toast.kind !== 'item' || !toast.item) {
    const urgent = toast.items.filter(item => item.importance >= 3).length
    const important = toast.items.some(item => item.importance >= 2)
    const level = urgent ? '重要或紧急' : important ? '重要' : ''
    const label = toast.kind === 'away' ? `离开期间有 ${toast.items.length} 条资讯达到通知级别`
      : toast.kind === 'restore' ? `最近 2 小时还有 ${toast.items.length} 条未读的${level || '值得关注的'}资讯`
        : `另有 ${toast.items.length} 条${level}资讯`
    return (
      <article className={`notify-card ${urgent ? 'notify-urgent' : 'notify-important'}`} data-ux-block="notification" onClick={onCardClick} {...hover}>
        <div className="notify-meta"><span>{toast.kind === 'away' ? '离开期间' : toast.kind === 'restore' ? '未读汇总' : '已合并'}</span><span className="mono">{hm(toast.createdAt)}</span></div>
        <a className="notify-title" href="#/news?category=all&unread=1" onClick={event => { event.preventDefault(); onOpen('#/news?category=all&unread=1') }}>{label} · 查看</a>
        <ul className="notify-list">{toast.items.slice(-3).reverse().map(item => <li key={item.id} className="truncate">{importanceLabel(item.importance)} · {newsHeadline(item).headline}</li>)}</ul>
        <button type="button" className="notify-close" aria-label="关闭通知" onClick={onDismiss}><X className="h-3.5 w-3.5" aria-hidden /></button>
        <span className={`notify-timer ${toast.sticky ? 'notify-timer-urgent' : ''} ${paused || !visible ? 'paused' : ''}`} aria-hidden />
      </article>
    )
  }
  const item = toast.item
  const target = hashHref(notifyTarget(item))
  const codes = item.codes.filter(code => /^\d{6}$/.test(code)).slice(0, 3)
  const count = sourceCount([...toast.sources])
  return (
    <article className={`notify-card ${levelClass(item.importance)}`} data-ux-block="notification" data-importance={item.importance} onClick={onCardClick} {...hover}>
      <div className="notify-meta">
        <span className={`tag ${item.importance >= 3 ? 'tag-bad' : item.importance === 2 ? 'tag-warn' : ''}`}>{importanceLabel(item.importance)}</span>
        <span>{item.mine ? '与我相关' : categoryLabel(item.category)}</span>
        <span className="mono">{hm(item.ts)}</span>
        {count > 1 && <span>{count} 个来源</span>}
      </div>
      <a className="notify-title" href={target} onClick={event => { event.preventDefault(); onOpen(target) }}><span className="notify-inline-tag">{importanceLabel(item.importance)} · </span>{newsHeadline(item).headline}</a>
      {codes.length > 0 && (
        <div className="notify-secs" onClickCapture={event => {
          const anchor = (event.target as HTMLElement).closest('a')
          if (!anchor) return
          event.preventDefault()
          onOpen(anchor.getAttribute('href') ?? target)
        }}>
          {codes.map(code => <SecName key={code} code={code} name={item.names?.[code]} href={securityNewsHref(code, item.id)} />)}
        </div>
      )}
      <button type="button" className="notify-close" aria-label="关闭通知" onClick={onDismiss}><X className="h-3.5 w-3.5" aria-hidden /></button>
      <span className={`notify-timer ${toast.sticky ? 'notify-timer-urgent' : ''} ${paused || !visible ? 'paused' : ''}`} aria-hidden />
    </article>
  )
}
