import { useCallback, useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type MouseEvent } from 'react'
import { X } from 'lucide-react'
import type { NewsItem } from '../api'
import { bjClock } from '../fmt'
import { api } from '../api'
import { newsHeadline } from '../newsLogic'
import { sourceLabel, useNews } from '../newsStore'
import { useSystemNotifier } from '../hooks/useSystemNotifier'
import { useNewsPrefs } from '../hooks/useNewsPrefs'
import { useVisibilityPoll } from '../hooks/useVisibilityPoll'
import { TOAST_CRITICAL_SELECTORS, TOAST_LIFT_SELECTORS, TOAST_SOFT_SELECTORS, coversAny, effectiveToastMax, overflowToFold, placeFullStack, type Box, type Placement } from './toastPlacement'
import { mergedNoticeContent, systemNoticeContent } from '../systemNotify'
import { readStorageJSON, writeStorageJSON } from '../safeStorage'
import { hashHref } from './stateViewsModel'
import {
  foldAfterOpen, planRestore, revealOnPush, clusterKey, createLimiter, importanceLabel, inQuietHours, notifyAllows, notifyTarget,
  loneItem, planNotify, rememberSeen, skipQueue, sourceCount, toastSticky,
} from '../notifyRules'
import { NOTIFY_BAR_MS } from '../topBarModel'
import { BAR_NOTICE_MS, onBarNotice, type BarNotice } from './barNotice'
import './notify.css'
import './shell.css'

/**
 * V11 分级通知 → v5 W2（方案 5.2）：资讯通知是 34px 高的单行条，3 秒后收进消息中心（铃铛红点）。
 * v7 N1（主人 2026-12-21）：这一行是悬浮层（固定定位，不占文档流），出现、消失时页面任何元素都不移动；
 * 位置在视口底部居中（Fable 评审：顶栏下方会压住看盘标签栏和今日页修复提示，右上、右下会盖涨跌家数、逐笔和快捷下单），可随时关掉，悬停时不收起。
 * - 同一时间只展开一条；悬停或聚焦时暂停计时，标签页在后台时不计时；
 * - 同一事件只弹一次，后续来源只更新“N 个来源”；同分类 60 秒 1 条、全局每分钟上限，超出合并成“另有 N 条”；
 * - 免打扰时段不弹；页面在后台时不弹，回到前台后汇总成一条；用户正在输入时只有紧急的收进消息中心，其余不弹；
 * - v7 N1：打开“系统通知”后，同一套分类分级与免打扰过滤通过的资讯，另由主标签页用浏览器系统通知弹出（默认只在没有本站标签页在前台时），
 *   打开页面时恢复的旧资讯不弹系统通知；多标签页去重见 systemNotify.ts；
 * - 点击：有关联证券去看盘页该股票，否则打开资讯页这一条，并标为已读；
 * - 打开页面时，只弹最近 2 小时内最该看的 1 条未读（与我相关优先，弹出即记为弹过）；其余记进消息中心，不再出“最近 2 小时还有 N 条未读”的汇总条；
 *   本浏览器第一次打开（没有任何弹过记录）时不弹旧资讯，只记进消息中心。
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
/** 记录里最多留几条（显示中的最多 5 条，另留几条收起的给铃铛计数）。 */
const MAX_TOASTS = 8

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

  // ---- v7 N1：浏览器系统通知（v7 N2 起与告警共用 useSystemNotifier：同一个开关、同一个主标签页、同一套多标签页去重） ----
  const sys = useSystemNotifier()
  // 系统通知单独一套去重与限频（不和站内一行通知共用，否则回到前台时那条会被当成“已弹过”而不显示）。
  const sysLimiter = useRef(createLimiter())
  const sysMerged = useRef<{ count: number; at: number }>({ count: 0, at: 0 })
  const systemNotify = useCallback(async (item: NewsItem) => {
    if (!(await sys.allowed())) return
    const now = Date.now()
    const decision = planNotify(sysLimiter.current, item, now, notifyRef.current.perMinute)
    if (decision.action === 'update') return
    if (decision.action === 'merge') {
      sysMerged.current = { count: (now - sysMerged.current.at > 60_000 ? 0 : sysMerged.current.count) + 1, at: now }
      // 合并里只有这 1 条时按单条弹（不写“另有 1 条”）；之后再合并的才弹汇总（同一个 tag，替换前一条）。
      if (sysMerged.current.count > 1) {
        sys.show(mergedNoticeContent(sysMerged.current.count), 'merged', () => { location.hash = '#/news?category=all&unread=1' })
        return
      }
    }
    sys.show(systemNoticeContent(item, sourceLabel(item.source)), decision.key, () => {
      // 点了系统通知就算看过：回到前台时不再在站内汇总里重复弹这一条。
      const key = clusterKey(item)
      away.current = away.current.filter(entry => clusterKey(entry) !== key)
      limiter.current.popped.add(key)
      remember(key)
      void markRead([item.id]).catch(() => { /* 标记失败不阻断跳转 */ })
      // v7 N2（Fable 评审 6）：和站内一行同一个去处——有关联证券去看盘页该股票，否则打开资讯页这一条。
      const target = notifyTarget(item)
      if (location.hash !== target) location.hash = target
    })
  }, [markRead, remember, sys])

  const toastsRef = useRef<Toast[]>([])
  useEffect(() => { toastsRef.current = toasts }, [toasts])
  // v7 N3：同时显示几条、放在哪（本机设置，网页弹出与系统通知分组里）。
  const [prefs] = useNewsPrefs()
  const prefsRef = useRef(prefs)
  useEffect(() => { prefsRef.current = prefs }, [prefs])

  const pushToast = useCallback((toast: Toast) => {
    // 右上最多 3 条（Fable 评审 #158 建议 4），其余按设置。
    const max = effectiveToastMax(prefsRef.current.toastPosition, prefsRef.current.toastMax)
    // 一波快讯：显示位已满、且已有 2 条在排队时，一般级的单条直接收进消息中心，不再排队（skipQueue）。
    if (toast.kind === 'item' && toast.item) {
      const visible = toastsRef.current.filter(entry => !hiddenRef.current.has(entry.key) && entry.key !== toast.key).length
      if (skipQueue(Math.max(0, visible - max), toast.item.importance)) return
    }
    // 用户正在输入（记笔记、搜索、设置）时不展开，免得打断正在写的内容：紧急的直接收进消息中心，
    // 其余的不弹（仍是未读，在消息中心和资讯页里）。
    const nextHidden = revealOnPush(hiddenRef.current, toast, isEditing())
    if (!nextHidden) return
    // v7 N3：同时最多显示 max 条（主人：“可以同时弹好几个”），新的一条进来后超出的，最旧的先收进消息中心（记为弹过）。
    if (!nextHidden.has(toast.key)) {
      const showing = toastsRef.current.filter(entry => !nextHidden.has(entry.key) && entry.key !== toast.key)
      for (const old of overflowToFold([...showing, toast], max)) {
        nextHidden.add(old.key)
        if (old.kind === 'item') remember(old.key)
        else for (const item of old.items) remember(clusterKey(item))
      }
    }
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
  }, [remember])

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

  const deliver = useCallback((item: NewsItem, options: { fromAway?: boolean; restore?: boolean } = {}) => {
    const cfg = notifyRef.current
    if (!notifyAllows(cfg, item)) return
    const now = Date.now()
    if (inQuietHours(cfg, now)) return
    // 系统通知与站内一行通知用同一套过滤（上面两行）；打开页面时恢复的旧资讯、回到前台的汇总不弹系统通知。
    if (!options.restore && !options.fromAway) void systemNotify(item)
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
  }, [mergeItem, showItem, systemNotify])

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
      // 本浏览器第一次打开（没有任何“弹过”记录）时不弹旧资讯，只记进消息中心（planRestore）。
      const seen = readStorageJSON(SEEN_KEY) === null ? null : new Set(readSeen())
      const { pop: first, rest } = planRestore([...byKey.values()], seen, Date.now(), item => notifyAllows(notifyRef.current, item))
      // 打开页面时只单独弹最该看的 1 条；其余记进消息中心（资讯标签里的“打开时的未读汇总”），不再弹“最近 2 小时还有 N 条未读”的横幅。
      // 其余这些记为“弹过”：刷新后不再弹，仍是未读（消息中心角标与资讯页里有）。
      // 弹出的这一条也立即记为“弹过”（紧急的不再等 3 秒收起时才记）：刷新、或页面在后台时打开，都不会再弹一遍。
      if (seen === null) writeStorageJSON(SEEN_KEY, readSeen()) // 记下“这个浏览器打开过”，下次按正常规则恢复
      if (first) { remember(clusterKey(first)); deliver(first, { restore: true }) }
      if (rest.length) {
        for (const item of rest) { limiter.current.popped.add(clusterKey(item)); remember(clusterKey(item)) }
        addHistory({ key: `restore-${Date.now()}`, at: Date.now(), merged: rest, kind: 'restore' })
      }
    }, () => { /* 恢复失败不影响实时通知 */ })
    return () => controller.abort()
  }, [addHistory, deliver, notifyReady, remember])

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
    const one = toast.item ?? loneItem(toast.items)
    if (one) void markRead([one.id]).catch(() => { /* 标记失败不阻断跳转 */ })
    const target = href ?? (one ? notifyTarget(one) : '#/news?category=all&unread=1')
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

  // v7 N3：同时显示最多 toastMax 条（v5 W2 起只展开一条，主人 12-21 要求可以同时弹好几个），按到达先后排；
  // 每条各自计时、各自关闭，悬停只暂停那一条。其余（3 秒到点的紧急、超出条数被挤下来的）收在消息中心。
  const maxShown = effectiveToastMax(prefs.toastPosition, prefs.toastMax)
  const shown = toasts.filter(toast => !hidden.has(toast.key)).slice(-maxShown)
  const shownKeys = new Set(shown.map(toast => toast.key))
  const folded = toasts.filter(toast => !shownKeys.has(toast.key))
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

  // v7 N3：位置（底部居中、右下、右上、左下）。三个角一直在所选的角：先让开全部受保护区域，让不开在同一角纵向挪，再不行只让关键区域（toastPlacement.ts）。
  // 在布局阶段量好再画，不会先闪到默认位置；换页、改窗口大小时重算。
  const rowRef = useRef<HTMLDivElement>(null)
  const [placement, setPlacement] = useState<Placement>({ position: prefs.toastPosition, inset: 0, lift: 0, covers: 'none' })
  // 非资讯的一条提示（“没推送到…”，见 barNotice.ts）：和资讯同一摞、同一位置，不进资讯的去重、限频、条数和铃铛计数；
  // 同时最多一条，放在最靠边，停留期间资讯在它里侧进出，它不跟着动。资讯也满条时这一摞会比预留的高出一条。
  const [notice, setNotice] = useState<(BarNotice & { id: number }) | null>(null)
  useEffect(() => onBarNotice(next => setNotice(current => ({ ...next, id: (current?.id ?? 0) + 1 }))), [])
  const closeNotice = useCallback(() => setNotice(null), [])
  const shownSig = [...shown.map(toast => toast.key), ...(notice ? [`notice-${notice.id}`] : [])].join('|')
  const place = useCallback((onlyIfCovered = false) => {
    const row = rowRef.current
    if (!row || (onlyIfCovered && row.matches(':hover'))) return // 鼠标在上面时不挪
    const viewport = { width: window.innerWidth, height: window.innerHeight }
    const boxes = (selectors: readonly string[]) => {
      const out: Box[] = []
      for (const el of document.querySelectorAll(selectors.join(','))) {
        if (row.contains(el)) continue
        const r = el.getBoundingClientRect()
        if (r.width > 0 && r.height > 0 && r.bottom > 0 && r.top < viewport.height && r.right > 0 && r.left < viewport.width) out.push({ left: r.left, top: r.top, right: r.right, bottom: r.bottom })
      }
      return out
    }
    // 三个角不再退回底部居中：先让开全部受保护区域，让不开只让关键区域（现价、五档、逐笔、下单），仍不行就留在原角。
    const next = placeFullStack(prefs.toastPosition, viewport, prefs.toastMax, boxes(TOAST_CRITICAL_SELECTORS), boxes(TOAST_SOFT_SELECTORS), boxes(TOAST_LIFT_SELECTORS))
    const critical = onlyIfCovered ? boxes(TOAST_CRITICAL_SELECTORS) : []
    setPlacement(cur => (onlyIfCovered && !coversAny(cur, viewport, prefs.toastMax, critical)) || cur.position === next.position && cur.inset === next.inset && cur.lift === next.lift && cur.covers === next.covers ? cur : next)
  }, [prefs.toastPosition, prefs.toastMax])
  useLayoutEffect(() => { if (shownSig) place() }, [place, shownSig])
  useEffect(() => {
    if (!shownSig) return
    const later = () => window.setTimeout(() => place(), 400) // 换页后等新页面画出来再量
    const onResize = () => place()
    window.addEventListener('resize', onResize)
    window.addEventListener('hashchange', later)
    return () => { window.removeEventListener('resize', onResize); window.removeEventListener('hashchange', later) }
  }, [place, shownSig])
  // 刚打开页面时内容还在往下推：显示期间每半秒看一次，关键数字被推到这一摞下面了才挪。
  useVisibilityPoll(async () => place(true), shownSig ? 500 : null)

  if (shown.length === 0 && !notice) return null
  // v7 N1：悬浮层（position: fixed，不占文档流）：出现、消失时页面任何元素都不移动；页面往下滚时也看得到。
  // 每条 3 秒后收起（紧急的收进消息中心），悬停那一条时暂停它的计时，右侧 × 随时关掉。
  // 新的一条在最靠边的位置（底部的在最下面，右上的在最上面），旧的往里挤。
  return (
    <div ref={rowRef} className="notify-bar-row" aria-label="资讯通知" aria-live="polite" role="region" data-notify-placement="float"
      data-position={placement.position} data-wanted-position={prefs.toastPosition} data-covers={placement.covers} data-lifted={placement.position === 'bottom-center' && placement.lift > 0 ? '' : undefined}
      style={{ '--notify-inset': `${Math.round(placement.inset)}px`, '--notify-lift': `${Math.round(placement.lift)}px` } as CSSProperties}>
      {shown.map(toast => <ToastBar key={toast.key} toast={toast} onDismiss={() => dismiss(toast.key)} onFold={() => fold(toast.key)} onOpen={href => open(toast, href)} />)}
      {notice && <NoticeBar key={notice.id} notice={notice} onDone={closeNotice} />}
    </div>
  )
}

/** 一条悬浮条的倒计时：悬停、聚焦或标签页在后台时暂停，回来接着算；到点调用 onEnd。 */
function useBarTimer(ms: number, onEnd: () => void) {
  const [paused, setPaused] = useState(false)
  // 标签页在后台时不计时（回来后接着算），免得紧急通知在没人看的时候就收起了。
  const [visible, setVisible] = useState(() => typeof document === 'undefined' || document.visibilityState !== 'hidden')
  useEffect(() => {
    const onVisibility = () => setVisible(document.visibilityState !== 'hidden')
    document.addEventListener('visibilitychange', onVisibility)
    return () => document.removeEventListener('visibilitychange', onVisibility)
  }, [])
  const remaining = useRef(ms)
  const startedAt = useRef(0)
  useEffect(() => {
    if (paused || !visible) return
    startedAt.current = Date.now()
    const timer = window.setTimeout(onEnd, remaining.current)
    return () => { window.clearTimeout(timer); remaining.current -= Date.now() - startedAt.current }
  }, [paused, visible, onEnd])
  const hover = { onMouseEnter: () => setPaused(true), onMouseLeave: () => setPaused(false), onFocus: () => setPaused(true), onBlur: () => setPaused(false) }
  return { stopped: paused || !visible, hover }
}

/** 非资讯的一条提示：文字 + 去处 + 关闭。读屏立即念出来（role=alert）。 */
function NoticeBar({ notice, onDone }: { notice: BarNotice; onDone: () => void }) {
  const { stopped, hover } = useBarTimer(BAR_NOTICE_MS, onDone)
  return (
    <div className="notify-bar notify-urgent" role="alert" data-ux-block="bar-notice" {...hover}>
      <span className="notify-bar-text" title={notice.text}>{notice.text}</span>
      <a className="notify-bar-action" href={hashHref(notice.href)} onClick={onDone}>{notice.action}</a>
      <button type="button" className="notify-close" aria-label="关闭提示" onClick={onDone}><X className="h-3.5 w-3.5" aria-hidden /></button>
      <span className={`notify-bar-timer ${stopped ? 'paused' : ''}`} style={{ animationDuration: `${BAR_NOTICE_MS}ms` }} aria-hidden />
    </div>
  )
}

function ToastBar({ toast, onDismiss, onFold, onOpen }: { toast: Toast; onDismiss: () => void; onFold: () => void; onOpen: (href?: string) => void }) {
  // 紧急：到点收进消息中心（铃铛红点）；其余：到点收掉（仍在消息中心的资讯标签里）。
  const { stopped, hover } = useBarTimer(NOTIFY_BAR_MS, toast.sticky ? onFold : onDismiss)

  const onBarClick = (event: MouseEvent<HTMLElement>) => {
    if ((event.target as HTMLElement).closest('a,button')) return
    onOpen()
  }
  // 单条资讯；合并条或汇总里只有 1 条时也按这一条显示（不写“另有 1 条资讯”）。
  const single = (toast.kind === 'item' ? toast.item : undefined) ?? loneItem(toast.items)
  const importance = single ? single.importance : toast.items.some(item => item.importance >= 3) ? 3 : 2
  const level = single ? importanceLabel(importance) : toast.kind === 'away' ? '离开期间' : '已合并'
  const target = single ? hashHref(notifyTarget(single)) : '#/news?category=all&unread=1'
  const title = single ? newsHeadline(single).headline
    : toast.kind === 'away' ? `离开期间有 ${toast.items.length} 条资讯达到通知级别 · 查看`
      : `另有 ${toast.items.length} 条${toast.items.some(item => item.importance >= 2) ? '重要' : ''}资讯 · 查看`
  const count = single ? sourceCount(toast.kind === 'item' ? [...toast.sources] : single.sources, single.source) : 0
  return (
    <article className={`notify-bar ${levelClass(importance)}`} data-ux-block="notification" data-importance={importance} onClick={onBarClick} {...hover}>
      <span className="notify-bar-level">{level}</span>
      <a className="notify-bar-title" href={target} title={title} onClick={event => { event.preventDefault(); onOpen(target) }}>{title}</a>
      {count > 1 && <span className="notify-bar-time">{count} 个来源</span>}
      <span className="notify-bar-time mono">{hm(single ? single.ts : toast.createdAt)}</span>
      <button type="button" className="notify-close" aria-label="关闭通知" onClick={onDismiss}><X className="h-3.5 w-3.5" aria-hidden /></button>
      <span className={`notify-bar-timer ${stopped ? 'paused' : ''}`} aria-hidden />
    </article>
  )
}
