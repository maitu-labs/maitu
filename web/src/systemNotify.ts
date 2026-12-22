// v7 N1：浏览器系统通知（Notification API）。纯逻辑在前、浏览器胶水在后；可被 node --test 直接导入。
// 过滤规则与站内一行通知完全相同（notifyAllows + 免打扰），由 NotificationCenter 在 deliver 里调用。
//
// 多标签页去重（规则）：
//  1. 只有“主”标签页弹系统通知：用 Web Locks（navigator.locks）排他锁选主，主标签页关掉或崩溃时锁自动交给下一个标签页，
//     不需要定时心跳（后台标签页的定时器会被浏览器节流）；
//  2. 默认只在所有本站标签页都不在前台时弹：前台的标签页持有一把共享锁“mt-news-visible”，主标签页弹之前查询一次，
//     有人持有就不弹（用户正看着站内一行通知）；勾选“前台也弹”时不看这一条；
//  3. 每条通知带 tag（同一事件同一个 tag），万一两个标签页都弹了，浏览器也只保留一条；
//  4. 浏览器没有 Web Locks 时退回 localStorage 认领：同一事件 10 分钟内只有第一个认领的标签页弹。
import { clusterKey, importanceLabel } from './notifyRules.ts'
import { newsHeadline } from './newsLogic.ts'
import { readStorageJSON, writeStorageJSON } from './safeStorage.ts'

export type SystemNotifyState = 'granted' | 'denied' | 'default' | 'unsupported' | 'insecure'

/** 当前浏览器的系统通知状态：没有 Notification API → unsupported；非安全上下文（不是 HTTPS 或 localhost）→ insecure。 */
export function systemNotifyState(env: { hasNotification: boolean; secure: boolean; permission?: string }): SystemNotifyState {
  if (!env.secure) return 'insecure'
  if (!env.hasNotification) return 'unsupported'
  return env.permission === 'granted' || env.permission === 'denied' ? env.permission : 'default'
}

/** 设置项能不能打开（置灰时说明原因放进 ⓘ）。 */
export function systemNotifyAvailable(state: SystemNotifyState): boolean {
  return state !== 'unsupported' && state !== 'insecure'
}

/** 怎么在浏览器里重新允许通知（被拒绝后再也弹不出请求框，只能手动改站点权限）。 */
export const DENIED_HELP = '浏览器已拒绝本站的通知：点地址栏左侧的锁形图标（或“网站设置”），把“通知”改为“允许”，再回来打开这个开关。'

/** 权限是 granted 但网页不能直接发系统通知（安卓 Chrome 只能经 Service Worker 弹）：第一次弹失败时关掉开关并这样提示。 */
export const SHOW_FAILED_HELP = '这个浏览器不支持网页直接发系统通知（例如安卓 Chrome），已关掉“系统通知”；资讯仍会在页面里弹出。'

/** 设置项 ⓘ 里的状态说明（按状态给原因与下一步）。 */
export function systemNotifyHint(state: SystemNotifyState): string {
  switch (state) {
    case 'insecure': return '系统通知只能在 HTTPS 或 localhost 打开的页面上用；当前地址不是安全连接，所以不可用。'
    case 'unsupported': return '这个浏览器不支持网页系统通知。'
    case 'denied': return DENIED_HELP
    case 'granted': return '已允许本站通知。'
    default: return '打开时浏览器会询问是否允许本站发通知，选“允许”。'
  }
}

/** 打开开关后请求权限的结果 → 开关最终状态与提示（granted 才真正打开）。 */
export function permissionOutcome(result: string): { on: boolean; message: string; kind: 'success' | 'warn' | 'error' } {
  if (result === 'granted') return { on: true, message: '已打开系统通知', kind: 'success' }
  if (result === 'denied') return { on: false, message: DENIED_HELP, kind: 'error' }
  return { on: false, message: '没有允许通知，系统通知保持关闭；再次打开开关时浏览器会重新询问。', kind: 'warn' }
}

/**
 * 这一条要不要弹系统通知（只看开关、权限与标签页状态；分类分级与免打扰由调用方先判过）。
 * restore：打开页面时恢复的旧资讯不弹系统通知（后台打开的标签页不会突然弹出两小时前的消息）。
 */
export function shouldSystemNotify(ctx: { enabled: boolean; state: SystemNotifyState; leader: boolean; anyVisible: boolean; foreground: boolean; restore?: boolean }): boolean {
  if (!ctx.enabled || ctx.state !== 'granted' || !ctx.leader || ctx.restore) return false
  return ctx.foreground || !ctx.anyVisible
}

export type NoticeClaims = Record<string, { tab: string; at: number }>
export const CLAIM_TTL_MS = 10 * 60_000

/** 没有 Web Locks 时的去重：同一事件 ttl 内只有第一个认领的标签页弹（同一标签页重复认领仍算自己的）。顺带清掉过期记录。 */
export function claimNotice(claims: NoticeClaims, key: string, tab: string, now: number, ttl = CLAIM_TTL_MS): { claims: NoticeClaims; ok: boolean } {
  const next: NoticeClaims = {}
  for (const [k, v] of Object.entries(claims)) if (v && typeof v.at === 'number' && now - v.at < ttl) next[k] = v
  const held = next[key]
  if (held && held.tab !== tab) return { claims: next, ok: false }
  next[key] = { tab, at: now }
  return { claims: next, ok: true }
}

export type NoticeItem = { id: string; clusterId?: string; title: string; content?: string; importance: number; source: string; ts?: number }

/** 一条资讯的系统通知内容：标题“级别 · 资讯标题”，正文是摘要（有的话）和来源，tag 按事件去重（v7 终审 P2-17）。 */
export function systemNoticeContent(item: NoticeItem, sourceText: string): { title: string; body: string; tag: string } {
  const text = newsHeadline(item)
  const clip = (s: string, n: number) => (s.length > n ? `${s.slice(0, n - 1)}…` : s)
  const from = `来源：${sourceText}`
  return { title: `${importanceLabel(item.importance)} · ${clip(text.headline || sourceText, 80)}`, body: [clip(text.body, 179 - from.length), from].filter(Boolean).join('\n'), tag: `mt-news-${clusterKey(item)}` }
}

/** 限频合并后的汇总通知（只在设了每分钟上限时出现）：同一个 tag，后来的替换前一条。 */
export function mergedNoticeContent(count: number): { title: string; body: string; tag: string } {
  return { title: '资讯 · 已合并', body: `另有 ${count} 条资讯达到通知级别，点击查看`, tag: 'mt-news-merged' }
}

/** 点击系统通知后打开的地址：资讯页的这一条详情。 */
export function systemNoticeTarget(id: string): string {
  return `#/news/${encodeURIComponent(id)}`
}

// ---- 浏览器胶水（只在页面里调用） ----

type LockManagerLike = {
  request: (name: string, options: { mode?: 'exclusive' | 'shared'; signal?: AbortSignal }, cb: () => Promise<unknown>) => Promise<unknown>
  query: () => Promise<{ held?: { name?: string }[] }>
}

function locks(): LockManagerLike | null {
  const nav = typeof navigator === 'undefined' ? null : navigator as unknown as { locks?: LockManagerLike }
  return nav?.locks && typeof nav.locks.request === 'function' ? nav.locks : null
}

export function currentSystemNotifyState(): SystemNotifyState {
  const g = globalThis as unknown as { Notification?: { permission?: string }; isSecureContext?: boolean }
  return systemNotifyState({ hasNotification: typeof g.Notification === 'function', secure: g.isSecureContext !== false, permission: g.Notification?.permission })
}

export const LEADER_LOCK = 'mt-news-notify-leader'
export const VISIBLE_LOCK = 'mt-news-visible'

/** 竞选主标签页：拿到排他锁就一直持有到页面关闭（或 stop）。没有 Web Locks 时每个标签页都算主，改由 claimNotice 去重。 */
export function startLeaderElection(onLeader: (leader: boolean) => void): () => void {
  const manager = locks()
  if (!manager) { onLeader(true); return () => onLeader(false) }
  const controller = new AbortController()
  let release: () => void = () => {}
  manager.request(LEADER_LOCK, { mode: 'exclusive', signal: controller.signal }, () => {
    onLeader(true)
    return new Promise<void>(resolve => { release = resolve })
  }).catch(() => { /* 停止竞选（AbortError）或浏览器拒绝 */ })
  return () => { controller.abort(); release(); onLeader(false) }
}

/** 页面在前台时持有共享锁 VISIBLE_LOCK，进后台时释放；页面关闭或崩溃时浏览器自动释放，不会残留。 */
export function trackVisibleLock(): () => void {
  const manager = locks()
  if (!manager || typeof document === 'undefined') return () => {}
  let release: (() => void) | null = null
  let pending = false
  let stopped = false
  const sync = () => {
    const visible = !stopped && document.visibilityState === 'visible'
    if (visible && !release && !pending) {
      pending = true
      manager.request(VISIBLE_LOCK, { mode: 'shared' }, () => {
        pending = false
        // 授予前已经切到后台（或已停止）：立刻放掉，不留一把“前台”锁。
        if (stopped || document.visibilityState !== 'visible') return Promise.resolve()
        return new Promise<void>(resolve => { release = resolve })
      }).catch(() => { pending = false })
    } else if (!visible && release) {
      release()
      release = null
    }
  }
  sync()
  document.addEventListener('visibilitychange', sync)
  return () => { stopped = true; document.removeEventListener('visibilitychange', sync); release?.(); release = null }
}

/** 有没有本站标签页在前台（本页可见直接算；没有 Web Locks 时只看本页）。 */
export async function anyTabVisible(): Promise<boolean> {
  if (typeof document !== 'undefined' && document.visibilityState === 'visible') return true
  const manager = locks()
  if (!manager) return false
  try {
    const state = await manager.query()
    return (state.held ?? []).some(lock => lock.name === VISIBLE_LOCK)
  } catch {
    return false
  }
}

export function hasWebLocks(): boolean {
  return locks() !== null
}

/** 弹一条系统通知；点击时聚焦窗口并跳到 href。失败（例如安卓 Chrome 只允许经 Service Worker 弹）时返回 false。 */
export function showSystemNotice(content: { title: string; body: string; tag: string }, onClick: () => void): boolean {
  const Ctor = (globalThis as unknown as { Notification?: new (title: string, options: NotificationOptions) => Notification }).Notification
  if (typeof Ctor !== 'function') return false
  try {
    const notice = new Ctor(content.title, { body: content.body, tag: content.tag, lang: 'zh-CN' })
    notice.onclick = () => {
      try { window.focus() } catch { /* 忽略 */ }
      notice.close()
      onClick()
    }
    return true
  } catch {
    return false
  }
}

// ---- v7 N2：资讯与告警共用的系统通知闸门（同一个开关、同一套多标签页去重） ----
// 选主标签页与“前台”锁是整个标签页共用的：资讯（NotificationCenter）和告警（AlertCenter）各自申请同名排他锁会互相卡住，
// 所以做成模块级单例，按引用计数启停；任何一处打开了系统通知就参与竞选。

const gate = { refs: 0, leader: false, stop: null as null | (() => void) }

/** 开始参与系统通知（选主 + 前台锁）；返回的函数撤销这一次。多处调用只竞选一次。 */
export function acquireSystemNotifyGate(): () => void {
  gate.refs += 1
  if (gate.refs === 1) {
    const stopLeader = startLeaderElection(next => { gate.leader = next })
    const stopVisible = trackVisibleLock()
    gate.stop = () => { stopLeader(); stopVisible() }
  }
  let released = false
  return () => {
    if (released) return
    released = true
    gate.refs -= 1
    if (gate.refs === 0) { gate.stop?.(); gate.stop = null; gate.leader = false }
  }
}

export function isSystemNotifyLeader(): boolean {
  return gate.leader
}

/** 现在要不要弹系统通知（开关、权限、主标签页、有没有本站标签页在前台）。restore：打开页面时恢复的旧内容不弹。 */
export async function systemNotifyAllowed(prefs: { systemNotify: boolean; systemForeground: boolean }, restore = false): Promise<boolean> {
  const state = currentSystemNotifyState()
  if (!prefs.systemNotify || state !== 'granted' || !gate.leader || restore) return false
  const anyVisible = await anyTabVisible()
  return shouldSystemNotify({ enabled: prefs.systemNotify, state, leader: gate.leader, anyVisible, foreground: prefs.systemForeground })
}

/** 告警触发的系统通知内容：标题“告警 · 名称 代码”，正文为触发说明，tag 按触发记录去重（多标签页、重连补拉都只留一条）。 */
export function alertNoticeContent(entry: { id: number; code: string; name?: string; message: string }): { title: string; body: string; tag: string } {
  const who = [entry.name && entry.name !== entry.code ? entry.name : '', entry.code].filter(Boolean).join(' ')
  const body = entry.message.length > 180 ? `${entry.message.slice(0, 179)}…` : entry.message
  return { title: `告警 · ${who}`, body, tag: `mt-alert-${entry.id}` }
}

/** 没有 Web Locks 时系统通知的跨标签页认领记录。 */
export const CLAIM_KEY = 'mt-sysnotify-claims'
const TAB_ID = `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`

/** 这一条能不能由本标签页弹：有 Web Locks 时只有主标签页会走到这里，直接可以；没有时按 localStorage 认领（claimNotice）。 */
export function claimSystemNotice(key: string, now = Date.now()): boolean {
  if (hasWebLocks()) return true
  const claim = claimNotice((readStorageJSON(CLAIM_KEY) ?? {}) as NoticeClaims, key, TAB_ID, now)
  writeStorageJSON(CLAIM_KEY, claim.claims)
  return claim.ok
}
