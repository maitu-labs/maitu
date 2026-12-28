import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { CircleHelp, RefreshCw } from 'lucide-react'
import { api, type CalendarEvent, type EventChecks, type EventSyncReport } from '../../api'
import { calendarChecks } from './calendarChecks'
import { SYNC_SCOPES, eventDateText, eventSourceLabel, eventTypeLabel, eventTypeOptions, filterEvents, syncSummary } from '../../eventCalendarView'
import { CALENDAR_RANGES, bjToday, calendarEvents, calendarMeta, eventDay, groupByWeek, type CalendarRange } from './calendarFilter'
import { SecName } from '../../ui/SecName'
import { eventQuoteHref, RECENT_DAYS, recentPastEvents } from '../../eventCalendarRecent'
import { Panel } from '../../ui/Panel'
import { HelpTip } from '../../ui/HelpTip'
import { HoverTip } from '../../ui/Term'
import { ErrorState } from '../../ui/StateViews'
import './news.css'

/**
 * 事件日历（v5 W7，方案 6.5）：资讯页的“日历”标签；v5 W11 起旧地址 #/portfolio/calendar 跳到 #/news?tab=calendar。
 * 默认“自选 + 持仓 · 今天以后”：接口不带 codes 时只返回自选、组合与模拟盘持仓的公司事件；
 * 预测市场事件和今天以前的事件由 pages/news/calendarFilter.ts 过滤掉，按自然周分组，本周和下周默认展开。
 * 范围可切到“全市场”（scope=market：今天起的全市场公司事件，接口最多返回 500 条，只读本地已同步的事件）。
 */
export default function EventCalendar() {
  const [items, setItems] = useState<CalendarEvent[]>([])
  const [checks, setChecks] = useState<EventChecks>({})
  const [loaded, setLoaded] = useState(false)
  const [syncAvailable, setSyncAvailable] = useState(false)
  const [loadError, setLoadError] = useState('')
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState(false)
  const [syncing, setSyncing] = useState(false)
  const [reminders, setReminders] = useState<boolean>()
  const reminderTip = useId()
  const [saving, setSaving] = useState(false)
  useEffect(() => {
    if (!syncAvailable) return
    let active = true
    void api.calendarReminders().then(result => { if (active) setReminders(result.enabled) }, (e: Error) => { if (active) setError(e.message) })
    return () => { active = false }
  }, [syncAvailable])
  const toggleReminders = async () => {
    setSaving(true); setError('')
    try { setReminders((await api.setCalendarReminders(!reminders)).enabled) }
    catch (e) { setError(e instanceof Error ? e.message : String(e)) }
    finally { setSaving(false) }
  }
  const [scope, setScope] = useState<'watchlist' | 'market'>('watchlist')
  const [filter, setFilter] = useState('all')
  const [includePast, setIncludePast] = useState(false)
  const [range, setRange] = useState<CalendarRange>('mine')
  const [truncated, setTruncated] = useState(false)
  const generation = useRef(0)
  const [report, setReport] = useState<EventSyncReport | null>(null)
  const [today] = useState(() => bjToday(Date.now()))
  const load = useCallback(() => {
    const gen = ++generation.current
    const request = range === 'market' ? api.eventCalendarMarket() : api.eventCalendar()
    return request.then((result) => {
      if (gen !== generation.current) return
      setChecks('checks' in result ? result.checks : {})
      setItems(result.items ?? []); setSyncAvailable(Boolean(result.syncAvailable)); setTruncated('truncated' in result && Boolean(result.truncated)); setLoadError(''); setLoaded(true)
    }, (e: Error) => { if (gen === generation.current) { setLoadError(e.message); setLoaded(true) } })
  }, [range])
  useEffect(() => { void load() }, [load])
  const importCSV = async (file?: File) => {
    if (!file) return
    setBusy(true); setError(''); setNotice('')
    try { const result = await api.importCorporateEvents(await file.text()); await load(); setNotice(`已导入 ${result.imported} 条 CSV 事件`) }
    catch (e) { setError(e instanceof Error ? e.message : String(e)) }
    finally { setBusy(false) }
  }
  const sync = async () => {
    setSyncing(true); setError(''); setNotice('')
    try { const result = await api.syncCorporateEvents(scope); setReport(result); setNotice(syncSummary(result)); await load() }
    catch (e) { setError(e instanceof Error ? e.message : String(e)) }
    finally { setSyncing(false) }
  }
  const switchRange = (next: CalendarRange) => {
    if (next === range) return
    setRange(next); setItems([]); setLoaded(false); setLoadError(''); setFilter('all'); setIncludePast(false)
    setScope(next === 'market' ? 'market' : 'watchlist')
  }
  // 先按默认范围过滤（不含预测市场、默认今天以后），类型下拉和条数都按过滤后的列表算。全市场接口本来就从今天起。
  const past = includePast && range === 'mine'
  const base = useMemo(() => calendarEvents(items, { today, includePast: past }), [items, today, past])
  const options = useMemo(() => eventTypeOptions(base), [base])
  const visible = useMemo(() => filterEvents(base, filter), [base, filter])
  const weeks = useMemo(() => groupByWeek(visible, today), [visible, today])
  // v7-W3：“自选 + 持仓 · 今天以后”为 0 条时，接着显示同一批证券近 14 天已发生的事件（还是 0 条就保持原来的一句话）。
  const recent = useMemo(() => (range === 'mine' && !includePast && base.length === 0 ? recentPastEvents(items, today) : []), [range, includePast, base.length, items, today])
  const eventRows = (rows: CalendarEvent[]) => rows.map((item, index) => <tr key={`${item.id}-${index}`} className={eventDay(item) === today ? 'news-cal-today' : undefined}><td className="mono whitespace-nowrap">{eventDateText(item, eventDay(item)) || '—'}</td><td className="whitespace-nowrap">{item.code ? <SecName code={item.code} name={item.name} kind={item.kind} href={eventQuoteHref(item) || undefined} /> : <span className="muted">—</span>}</td><td className="whitespace-nowrap">{eventTypeLabel(item)}</td><td className="min-w-36">{item.title}</td><td className="muted">{eventSourceLabel(item)}</td></tr>)
  const tableHead = <thead><tr><th>日期</th><th>标的</th><th>类型</th><th>事件</th><th>来源</th></tr></thead>
  const failedKinds = (report?.kinds ?? []).filter((k) => k.error)

  const tools = <div className="news-cal-tools">
    <div className="seg" role="group" aria-label="范围" data-calendar-range={range}>
      {CALENDAR_RANGES.map((r) => <button key={r.value} type="button" className={range === r.value ? 'on' : ''} aria-pressed={range === r.value} onClick={() => switchRange(r.value)}>{r.label}</button>)}
    </div>
    {range === 'mine' && <div className="seg" role="group" aria-label="时间范围">
      <button type="button" className={includePast ? '' : 'on'} aria-pressed={!includePast} onClick={() => setIncludePast(false)}>今天以后</button>
      <button type="button" className={includePast ? 'on' : ''} aria-pressed={includePast} onClick={() => setIncludePast(true)}>含近 30 天</button>
    </div>}
    <div className="news-cal-actions">
      {syncAvailable && <>
        <label className="sr-only" htmlFor="event-sync-scope">同步范围</label>
        <select id="event-sync-scope" className="input h-8" value={scope} disabled={syncing} onChange={(e) => setScope(e.target.value === 'market' ? 'market' : 'watchlist')}>
          {SYNC_SCOPES.map((s) => <option key={s.value} value={s.value}>{s.label}</option>)}
        </select>
        <button type="button" className="btn btn-primary" disabled={syncing} onClick={() => void sync()}><RefreshCw size={14} className={syncing ? 'animate-spin' : undefined} />{syncing ? '同步中…' : '同步最新事件'}</button>
        <span className="inline-flex items-center">
          <label className="inline-flex items-center gap-1 text-xs">
            <input type="checkbox" role="switch" aria-describedby={reminderTip} checked={reminders ?? false} disabled={saving || reminders === undefined} onChange={() => void toggleReminders()} />提前提醒
          </label>
          <HoverTip focusable={false} tipId={reminderTip} className="inline-flex" tip="自选和持仓的解禁、财报预约，提前 3 个交易日提醒。收盘后同步时合并发送到消息中心和已开启的推送渠道。">
            <button type="button" aria-label="提前提醒说明" aria-describedby={reminderTip} className="grid h-7 w-7 place-items-center text-[var(--ink-2)]" onClick={e => e.currentTarget.focus()}>
              <CircleHelp size={15} aria-hidden />
            </button>
          </HoverTip>
        </span>
      </>}
      <span className="inline-flex items-center gap-1">
        <label className="btn"><input className="sr-only" type="file" accept=".csv,text/csv" disabled={busy} onChange={(e) => void importCSV(e.target.files?.[0])} />导入事件 CSV</label>
        <HelpTip helpKey="calendar-import" label="导入事件 CSV" />
      </span>
    </div>
  </div>

  const checkRows = range === 'mine' && loaded && !loadError ? calendarChecks(items, checks, today) : []
  const body = <>
    {tools}
    {checkRows.length > 0 && <div className="panel grid gap-2 px-4 py-3 text-sm" aria-label="各市场事件检查">
      {checkRows.map(row => <div key={row.market} className="flex items-baseline gap-2" data-event-check={row.market}>
        <strong className="w-7 shrink-0">{row.label}</strong><span>{row.text}</span>
      </div>)}
    </div>}
    {error && <ErrorState error={error} />}
    {notice && <p className="muted text-xs" role="status">{notice}</p>}
    {failedKinds.length > 0 && <p className="muted text-xs">失败子源：{failedKinds.map((k) => `${k.label}（${k.error}）`).join('；')}。其余子源结果已保存。</p>}
    <Panel title={range === 'market' ? '全市场事件' : '自选与持仓事件'} meta={loaded && (range === 'market' || visible.length > 0) ? calendarMeta({ count: visible.length, includePast: past, truncated }) : undefined}
      data-ux-block="calendar-events" helpKey="calendar-events" loading={!loaded} loadingLabel="正在读取事件…" error={items.length === 0 ? loadError : ''} onRetry={() => void load()}
      actions={base.length > 0 && <><label className="sr-only" htmlFor="event-type-filter">事件类型</label><select id="event-type-filter" className="input h-7" value={filter} onChange={(e) => setFilter(e.target.value)}>{options.map((o) => <option key={o.value} value={o.value}>{o.label}</option>)}</select></>}
      empty={visible.length === 0 && recent.length === 0 && (base.length === 0
        ? range === 'market'
          ? { title: '全市场今天以后没有已同步的事件', action: syncAvailable ? { label: '同步全市场事件', onClick: () => void sync() } : { label: '看自选与持仓', onClick: () => switchRange('mine') } }
          : (includePast
          ? { title: '暂未收录自选和持仓的近期事件', action: syncAvailable ? { label: '同步最新事件', onClick: () => void sync() } : { label: '去 A 股看盘加自选', href: '#/watch' } }
          : { title: '暂未收录自选和持仓的后续事件', action: { label: '看近 30 天', onClick: () => setIncludePast(true) } })
        : { title: '当前类型下没有事件', action: { label: '看全部类型', onClick: () => setFilter('all') } })}>
      {recent.length > 0 ? <div className="grid gap-2" data-calendar-recent="">
        <p className="m-0 text-sm">暂未收录后续事件 · <strong>近 {RECENT_DAYS} 天已发生</strong><span className="muted mono text-[11px]"> {recent.length} 条</span></p>
        <div className="table-scroll"><table className="table">{tableHead}<tbody>{eventRows(recent)}</tbody></table></div>
      </div> : <div className="news-cal-weeks">
        {weeks.map((week) => <details key={week.key || 'unknown'} className="news-cal-week" open={week.open} data-week={week.key}>
          <summary><span>{week.label}</span><span className="muted mono text-[11px]">{week.items.length} 条</span></summary>
          <div className="table-scroll"><table className="table">{tableHead}<tbody>{eventRows(week.items)}</tbody></table></div>
        </details>)}
      </div>}
    </Panel>
  </>

  return <div className="news-calendar">{body}</div>
}
