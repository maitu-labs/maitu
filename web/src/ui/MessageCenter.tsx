import { useEffect, useId, useRef, useState } from 'react'
import { Bell } from 'lucide-react'
import { pageHref } from '../navigationModel'
import { useNews } from '../newsStore'
import { AlertsTab, useAlertFeed } from '../PriceAlerts'
import { messageBadge, messageCenterTab, type MessageTab } from '../topBarModel'
import { ErrorBoundary } from './ErrorBoundary'
import { NewsTab } from './NewsBell'
import { streamHub, useStreamStatus } from '../hooks/streamHub'
import { keepsMessageCenterOpen } from './messageCenterModel'
import { hasMarketTopic, streamDotView } from './streamDotModel'
import { HoverTip } from './Term'
import { useMarketStatus } from './MarketStatus'
import './shell.css'

/**
 * v5 W2（方案 5.2）消息中心 🔔：两个标签——“资讯”（原通知中心）和“告警”（盯盘告警的触发记录 + 规则列表 + 新建）。
 * 角标只有一个数字：资讯（上次打开之后新到、仍未读的重要及与我相关资讯，服务端口径）加告警（上次看过之后新到的触发与暂停）。
 * 收起来的紧急资讯（3 秒后收进这里，或为了不挡内容没弹出来）在铃铛上有红点，打开资讯标签就算看过了。
 * 只读 newsStore 的现有导出（useNews），不改它的签名。
 */
export function MessageCenter() {
  const { counts, markAllRead, markBellSeen, folded, ackFolded } = useNews()
  const alerts = useAlertFeed()
  const [open, setOpen] = useState(false)
  const [tab, setTab] = useState<MessageTab>('news')
  const panelRef = useRef<HTMLElement>(null)
  const buttonRef = useRef<HTMLButtonElement>(null)
  const newsUnread = counts?.notableSince ?? 0
  const notable = counts?.all.unreadNotable ?? 0
  const badge = messageBadge(newsUnread, alerts.unread)
  // v7 N3：推送连接状态点（铃铛右下角）。状态变化时重绘；市场状态的时钟每秒走一次，顺带让“最近一次收到”“断开多久”
  // 和“交易时段订了行情却 30 秒没收到”（半断，Fable 评审 #158 建议 2）随时间更新。
  const streamStatus = useStreamStatus()
  const { status: market } = useMarketStatus()
  const dot = streamDotView(streamHub.stats(), Date.now(), { trading: market?.phase === 'open', marketTopics: hasMarketTopic(streamHub.debug().topics) })
  const tipId = useId()

  // 看过资讯标签：铃铛的资讯数归零（只推进“看过”的时间点，不改变已读状态），收起的紧急通知清掉。
  useEffect(() => {
    if (!open || tab !== 'news') return
    markBellSeen()
    ackFolded()
  }, [open, tab, markBellSeen, ackFolded])

  useEffect(() => {
    if (!open) return
    // 告警标签里打开的编辑窗口（原生 dialog）是模态的：在里面点击、按 Esc 都不收起消息中心。
    const modalOpen = () => document.querySelector('dialog[open]') !== null
    const onKey = (event: KeyboardEvent) => { if (event.key === 'Escape' && !modalOpen()) setOpen(false) }
    const onPointer = (event: PointerEvent) => {
      const target = event.target as Node | null
      if (!target || panelRef.current?.contains(target) || buttonRef.current?.contains(target)) return
      if (target instanceof Element && keepsMessageCenterOpen(target)) return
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

  const toggle = () => {
    if (!open) setTab(messageCenterTab(newsUnread, alerts.unread, folded.urgent))
    setOpen((value) => !value)
  }
  const label = [
    folded.urgent > 0 ? `有 ${folded.urgent} 条紧急资讯收在这里：${folded.headline}` : folded.count > 0 ? `有 ${folded.count} 条资讯通知收在这里` : '',
    newsUnread > 0 ? `${newsUnread} 条新的重要或与我相关资讯` : '没有新的重要资讯',
    alerts.unread > 0 ? `${alerts.unread} 条新的盯盘告警` : '',
  ].filter(Boolean).join('；')
  return <>
    {/* 悬停说明用站内 HoverTip（Fable 评审 #158 建议 5）：不等原生 title 的延迟，键盘聚焦也能看到。 */}
    <HoverTip focusable={false} tipId={tipId} className="inline-flex" tip={<span className="block whitespace-pre-line text-left" data-stream-tip="">{`消息中心（资讯与盯盘告警）：${label}\n${dot.lines.join('\n')}`}</span>}>
    <button ref={buttonRef} type="button" className="topbar-btn relative w-8 justify-center px-0" aria-expanded={open} aria-haspopup="dialog"
      aria-label={`消息中心：${label}；推送连接${dot.label}`} aria-describedby={open ? undefined : tipId} data-ux-block="news-bell" onClick={toggle}>
      <Bell className="h-4 w-4" aria-hidden />
      {badge && <span className="topbar-badge mono">{badge}</span>}
      {folded.urgent > 0 && <span className="notify-bell-urgent" data-notify-docked={folded.urgent} aria-hidden />}
      <span className={`stream-dot stream-dot-${dot.tone}`} data-stream-status={streamStatus} data-stream-tone={dot.tone} aria-hidden />
    </button>
    </HoverTip>
    {open && (
      <aside ref={panelRef} aria-label="消息中心" className="msg-center" data-ux-block="message-center">
        <header className="msg-center-head">
          <div className="msg-center-tabs" role="tablist" aria-label="消息类别">
            <button type="button" role="tab" aria-selected={tab === 'news'} onClick={() => setTab('news')}>
              资讯{tab !== 'news' && newsUnread > 0 && <span className="msg-center-count mono">{newsUnread > 99 ? '99+' : newsUnread}</span>}
            </button>
            <button type="button" role="tab" aria-selected={tab === 'alerts'} onClick={() => setTab('alerts')}>
              告警{tab !== 'alerts' && alerts.unread > 0 && <span className="msg-center-count mono">{alerts.unread > 99 ? '99+' : alerts.unread}</span>}
            </button>
          </div>
          {tab === 'news' && (
            <button type="button" className="btn btn-ghost h-6 px-2 text-[11px]" disabled={notable === 0}
              title={counts ? `重要或与我相关 ${notable} 条未读（24 小时）` : undefined} onClick={() => { void markAllRead() }}>全部已读</button>
          )}
        </header>
        <div className="msg-center-body" role="tabpanel" aria-label={tab === 'news' ? '资讯' : '告警'}>
          {tab === 'news'
            ? <NewsTab onPicked={() => setOpen(false)} />
            : <ErrorBoundary resetKey="alerts-tab"><AlertsTab /></ErrorBoundary>}
        </div>
        <footer className="msg-center-foot">
          <a className="no-underline" href={pageHref('settings', { tab: 'notify', item: 'news.notify.thresholds' })}>通知设置</a>
          {tab === 'news' && <a className="no-underline" href={pageHref('news')}>打开资讯页 →</a>}
        </footer>
      </aside>
    )}
  </>
}
