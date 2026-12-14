import { useEffect, useRef, useState } from 'react'
import { Bell } from 'lucide-react'
import { api, type NewsItem } from '../api'
import { bjClock } from '../fmt'
import { pageHref } from '../navigationModel'
import { newsHeadline } from '../newsLogic'
import { useNews, type NotificationRecord } from '../newsStore'
import { categoryLabel, importanceLabel, notifyTarget, securityNewsHref } from '../notifyRules'
import { SecName } from './SecName'
import { hashHref } from './stateViewsModel'

/**
 * V11 顶栏资讯铃铛：数字是最近 24 小时的未读事件数（服务端口径，与资讯页一致）。
 * 点开是“通知中心”：本次会话弹出过的通知；还没有弹过时列出最新的未读重要资讯。点任意一条都会标为已读并收起。
 */
export function NewsBell() {
  const { counts, history, markRead, markAllRead, markBellSeen, folded, ackFolded } = useNews()
  const [open, setOpen] = useState(false)
  const [fallback, setFallback] = useState<NewsItem[] | null>(null)
  const panelRef = useRef<HTMLElement>(null)
  const buttonRef = useRef<HTMLButtonElement>(null)
  // 铃铛只数上次打开通知中心之后新到、仍未读的重要及与我相关资讯；全部未读每天上千条，在资讯页看。
  const unread = counts?.notableSince ?? 0
  const notable = counts?.all.unreadNotable ?? 0
  useEffect(() => { if (open) markBellSeen() }, [open, markBellSeen])
  // v4 P18（复评 P2-1）：紧急通知自动收起、或为了不挡内容没浮出来时，铃铛上有红点；打开通知中心就算看过了。
  useEffect(() => { if (open) ackFolded() }, [open, ackFolded])

  useEffect(() => {
    if (!open) return
    const onKey = (event: KeyboardEvent) => { if (event.key === 'Escape') setOpen(false) }
    const onPointer = (event: PointerEvent) => {
      const target = event.target as Node | null
      if (!target || panelRef.current?.contains(target) || buttonRef.current?.contains(target)) return
      setOpen(false)
    }
    // 跳到看盘页或资讯页后收起，不盖住落地页（V0 评审 S4）。
    const onHash = () => setOpen(false)
    window.addEventListener('keydown', onKey)
    window.addEventListener('hashchange', onHash)
    document.addEventListener('pointerdown', onPointer)
    return () => {
      window.removeEventListener('keydown', onKey)
      window.removeEventListener('hashchange', onHash)
      document.removeEventListener('pointerdown', onPointer)
    }
  }, [open])

  useEffect(() => {
    if (!open || history.length > 0) return
    const controller = new AbortController()
    api.news({ category: 'all', unread: true, minImportance: 2, collapse: 'cluster', limit: 6 }, controller.signal).then(setFallback, () => setFallback([]))
    return () => controller.abort()
  }, [open, history.length])

  const base = unread > 0 ? `资讯：${unread} 条新的重要或与我相关资讯` : '资讯：没有新的重要资讯'
  const label = folded.urgent > 0 ? `有 ${folded.urgent} 条紧急通知收在这里：${folded.headline}。${base}`
    : folded.count > 0 ? `有 ${folded.count} 条通知收在这里。${base}` : base
  const pick = (item?: NewsItem) => { if (item) void markRead([item.id]).catch(() => { /* 标记失败不阻断跳转 */ }) }
  return <>
    <button ref={buttonRef} type="button" className="topbar-btn relative w-8 justify-center px-0" aria-expanded={open} aria-label={label} title={label}
      data-ux-block="news-bell" onClick={() => setOpen(value => !value)}>
      <Bell className="h-4 w-4" aria-hidden />
      {unread > 0 && <span className="topbar-badge mono">{unread > 99 ? '99+' : unread}</span>}
      {folded.urgent > 0 && <span className="notify-bell-urgent" data-notify-docked={folded.urgent} aria-hidden />}
    </button>
    {open && (
      <aside ref={panelRef} aria-label="通知中心" data-ux-block="news-panel" className="topbar-pop right-3 top-12 flex max-h-[min(560px,calc(100dvh-5rem))] w-[min(400px,calc(100vw-1.5rem))] flex-col p-0" style={{ position: 'fixed' }}>
        <header className="flex shrink-0 items-center justify-between gap-2 border-b border-[var(--line)] px-3 py-2">
          <div className="min-w-0">
            <strong className="text-[13px]">通知中心</strong>
            <span className="muted ml-2 text-[11px]">{counts ? `重要或与我相关 ${counts.all.unreadNotable} 条未读（24 小时）` : '正在读取未读数…'}</span>
          </div>
          <button type="button" className="btn btn-ghost h-6 px-2 text-[11px]" disabled={notable === 0} onClick={() => { void markAllRead() }}>全部已读</button>
        </header>
        <div className="min-h-0 flex-1 overflow-y-auto">
          {history.length > 0
            ? <ul className="m-0 list-none p-0">{history.map(record => <HistoryRow key={record.key} record={record} onPick={pick} />)}</ul>
            : <div className="p-3 text-xs">
                <p className="muted m-0 mb-2">本次打开后还没有弹出通知。以下是最新的未读重要资讯：</p>
                {fallback === null ? <p className="muted m-0">加载中…</p>
                  : fallback.length === 0 ? <p className="muted m-0">最近 24 小时没有未读的重要资讯。</p>
                    : <ul className="m-0 list-none p-0">{fallback.map(item => <HistoryRow key={item.id} record={{ key: item.id, at: item.ts, item, kind: 'pop' }} onPick={pick} />)}</ul>}
              </div>}
        </div>
        <footer className="flex shrink-0 items-center justify-between gap-2 border-t border-[var(--line)] px-3 py-2 text-[11px]">
          <a className="no-underline" href={pageHref('settings')}>通知设置</a>
          <a className="no-underline" href={pageHref('news')}>打开资讯页 →</a>
        </footer>
      </aside>
    )}
  </>
}

function HistoryRow({ record, onPick }: { record: NotificationRecord; onPick: (item?: NewsItem) => void }) {
  const time = bjClock(record.at, false)
  if (!record.item) {
    const items = record.merged ?? []
    return (
      <li className="border-b border-[var(--line)] px-3 py-2 text-xs last:border-b-0">
        <div className="muted mb-0.5 flex gap-2 text-[11px]"><span className="mono">{time}</span><span>{record.kind === 'away' ? '离开期间汇总' : record.kind === 'restore' ? '打开时的未读汇总' : '已合并'}</span></div>
        <a className="no-underline" href="#/news?category=all&unread=1">另有 {items.length} 条资讯达到通知级别 · 查看</a>
      </li>
    )
  }
  const item = record.item
  const target = hashHref(notifyTarget(item))
  const codes = item.codes.filter(code => /^\d{6}$/.test(code)).slice(0, 3)
  return (
    <li className="border-b border-[var(--line)] px-3 py-2 text-xs last:border-b-0">
      <div className="flex items-start gap-2">
        <time className="mono shrink-0 text-[var(--ink-3)]">{time}</time>
        <a className="line-clamp-2 min-w-0 flex-1 text-[var(--ink)] no-underline hover:underline" href={target} onClick={() => onPick(item)}>{newsHeadline(item).headline}</a>
      </div>
      <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 pl-10 text-[11px] text-[var(--ink-3)]" onClick={event => { if ((event.target as HTMLElement).closest('a')) onPick(item) }}>
        <span className={`tag ${item.importance >= 3 ? 'tag-bad' : item.importance === 2 ? 'tag-warn' : 'tag-muted'}`}>{importanceLabel(item.importance)}</span>
        <span>{item.mine ? '与我相关' : categoryLabel(item.category)}</span>
        {codes.map(code => <SecName key={code} code={code} name={item.names?.[code]} href={securityNewsHref(code, item.id)} />)}
      </div>
    </li>
  )
}
