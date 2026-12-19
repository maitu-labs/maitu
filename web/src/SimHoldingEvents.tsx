import { useCallback, useEffect, useMemo, useState } from 'react'
import { CalendarDays, RefreshCw } from 'lucide-react'
import { api, ApiError, type CalendarEvent } from './api'
import { bjDateTime } from './fmt'
import { eventTypeLabel, syncSummary } from './eventCalendarView'
import { holdingEventsView } from './simHoldings'
import { pageHref } from './navigationModel'
import { SecName } from './ui/SecName'
import { EmptyState, ErrorState, LoadingState } from './ui/StateViews'
import { HelpTip } from './ui/HelpTip'

type Loaded = { items: CalendarEvent[]; syncedAt: string; syncAvailable: boolean }

/**
 * V15：只看持仓相关的事件（财报、除权除息、解禁、增减持、回购、调研），未来的在前。
 * 没有持仓、从没同步过、时间窗内确实没有事件三种空状态分开说，不留白。
 */
export default function SimHoldingEvents({ codes, names }: { codes: string[]; names: Record<string, string> }) {
  const key = useMemo(() => [...new Set(codes)].sort().join(','), [codes])
  const [data, setData] = useState<Loaded | null>(null)
  const [error, setError] = useState('')
  const [syncing, setSyncing] = useState(false)
  const [notice, setNotice] = useState('')

  const load = useCallback(() => {
    if (!key) { setData({ items: [], syncedAt: '', syncAvailable: false }); return }
    setError('')
    api.holdingEvents(key.split(',')).then(
      (r) => setData({ items: r.items ?? [], syncedAt: r.syncedAt ?? '', syncAvailable: Boolean(r.syncAvailable) }),
      (e: Error) => setError(e.message),
    )
  }, [key])
  useEffect(() => { load() }, [load])

  const sync = async () => {
    setSyncing(true); setNotice(''); setError('')
    try { setNotice(syncSummary(await api.syncCorporateEvents('watchlist'))); load() }
    catch (e) { setError(e instanceof ApiError ? e.message : String(e)) }
    finally { setSyncing(false) }
  }

  const view = useMemo(() => holdingEventsView(data?.items ?? [], new Date()), [data])
  const syncButton = data?.syncAvailable ? { label: syncing ? '同步中…' : '同步自选与持仓事件', onClick: () => void sync(), disabled: syncing } : undefined
  return (
    <section className="panel" aria-label="持仓事件" data-ux-block="holding-events">
      <div className="panel-head">
        <CalendarDays className="h-4 w-4 text-[var(--accent)]" />
        <strong>持仓事件</strong>
        <HelpTip helpKey="holding-events" label="持仓事件" />
        {view.rows.length > 0 && <span className="muted text-xs">{view.upcoming.length ? `未来 ${view.upcoming.length} 件` : '最近发生'}</span>}
        <span style={{ flex: 1 }} />
        {data?.syncAvailable && key && <button type="button" className="btn btn-ghost px-2" disabled={syncing} onClick={() => void sync()} title="联网同步自选与持仓的公司事件" aria-label="同步自选与持仓事件">
          <RefreshCw className={`h-3.5 w-3.5 ${syncing ? 'animate-spin motion-reduce:animate-none' : ''}`} />
        </button>}
        <a className="btn btn-ghost nowrap no-underline" href={pageHref('news', { tab: 'calendar' })}>全部事件</a>
      </div>
      {notice && <p className="muted m-0 px-3 pt-2 text-xs" role="status">{notice}</p>}
      {error ? <ErrorState error={error} onRetry={load} /> : !data ? <LoadingState rows={2} label="正在读取持仓事件…" /> : !key ? (
        <EmptyState className="py-4" title="空仓，没有需要盯的公司事件" hint="买入后，这里会列出持仓的财报、分红、解禁和增减持。" action={{ label: '看全部事件', href: '#/news?tab=calendar' }} />
      ) : view.rows.length === 0 ? (
        data.syncedAt
          ? <EmptyState className="py-4" title={`持仓 ${key.split(',').length} 只近期没有公司事件`} hint={`已查最近 30 天到未来 90 天；事件库更新于 ${bjDateTime(data.syncedAt, { seconds: false })}。`} action={syncButton ?? null} />
          : <EmptyState className="py-4" title="还没有同步过公司事件" hint="同步后会列出持仓的业绩预告、解禁、增减持、回购与机构调研（分红按本地数据显示）。" action={syncButton ?? null} />
      ) : (
        <ul className="m-0 list-none divide-y divide-[var(--line)] p-0">
          {view.rows.map((item, index) => (
            <li key={`${item.id}-${index}`} className={`flex items-baseline gap-2 px-3 py-1.5 text-xs ${item.past ? 'opacity-70' : ''}`}>
              <span className="mono w-11 shrink-0 tabular-nums text-[var(--ink-2)]">{item.date?.slice(5)}</span>
              <span className={`tag ${item.past ? 'tag-muted' : 'tag-cold'} shrink-0`}>{eventTypeLabel(item)}</span>
              {item.code && <SecName className="shrink-0" code={item.code} name={item.name || names[item.code]} kind={item.kind} href={`#/watch/${item.kind || 'stock'}/${item.code}`} />}
              <span className="min-w-0 flex-1 line-clamp-2 break-all text-[var(--ink-2)]" title={item.title}>{item.title}</span>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
