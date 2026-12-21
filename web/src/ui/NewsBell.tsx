import { useEffect, useState } from 'react'
import { api, type NewsItem } from '../api'
import { bjClock } from '../fmt'
import { newsHeadline } from '../newsLogic'
import { useNews, type NotificationRecord } from '../newsStore'
import { categoryLabel, importanceLabel, loneItem, notifyTarget, securityNewsHref } from '../notifyRules'
import { SecName } from './SecName'
import { hashHref } from './stateViewsModel'

/**
 * 消息中心的“资讯”标签（v5 W2 起由 MessageCenter 承载，原来的顶栏资讯铃铛面板）：
 * 本次会话弹出过的通知；还没有弹过时列出最新的未读重要资讯。点任意一条都会标为已读，并收起消息中心（onPicked）。
 */
export function NewsTab({ onPicked }: { onPicked: () => void }) {
  const { history, markRead } = useNews()
  const [fallback, setFallback] = useState<NewsItem[] | null>(null)

  useEffect(() => {
    if (history.length > 0) return
    const controller = new AbortController()
    api.news({ category: 'all', unread: true, minImportance: 2, collapse: 'cluster', limit: 6 }, controller.signal).then(setFallback, () => setFallback([]))
    return () => controller.abort()
  }, [history.length])

  const pick = (item?: NewsItem) => {
    if (item) void markRead([item.id]).catch(() => { /* 标记失败不阻断跳转 */ })
    onPicked()
  }
  return history.length > 0
    ? <ul className="m-0 list-none p-0" data-ux-block="news-panel">{history.map(record => <HistoryRow key={record.key} record={record} onPick={pick} />)}</ul>
    : <div className="p-3 text-xs" data-ux-block="news-panel">
        <p className="muted m-0 mb-2">本次打开后还没有弹出通知。以下是最新的未读重要资讯：</p>
        {fallback === null ? <p className="muted m-0">加载中…</p>
          : fallback.length === 0 ? <p className="muted m-0">最近 24 小时没有未读的重要资讯。</p>
            : <ul className="m-0 list-none p-0">{fallback.map(item => <HistoryRow key={item.id} record={{ key: item.id, at: item.ts, item, kind: 'pop' }} onPick={pick} />)}</ul>}
      </div>
}

function HistoryRow({ record, onPick }: { record: NotificationRecord; onPick: (item?: NewsItem) => void }) {
  const time = bjClock(record.at, false)
  // 合并或汇总里只有 1 条：直接显示这一条（不写“另有 1 条资讯”）。
  const lone = record.item ? undefined : loneItem(record.merged)
  if (lone) return <HistoryRow record={{ ...record, item: lone }} onPick={onPick} />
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
