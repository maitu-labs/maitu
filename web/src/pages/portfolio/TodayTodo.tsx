import { useCallback, useEffect, useMemo, useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { api, ApiError, type CalendarEvent, type NewsItem, type SimView } from '../../api'
import { useToast } from '../../ui/Feedback'
import { HelpTip } from '../../ui/HelpTip'
import { SecName } from '../../ui/SecName'
import { pageHref } from '../../navigationModel'
import { safeExternalURL } from '../../newsLogic'
import { eventTypeLabel, syncSummary } from '../../eventCalendarView'
import { holdingEventsView } from '../../simHoldings'
import { NOTHING_TODO, holdingFeed, proposalTitle, todayTodo, type SourcedProposal } from './portfolioModel'
import { ProposalDrawer } from './RebalanceDrawer'

const qtyText = (x: number) => x.toLocaleString('zh-CN', { maximumFractionDigits: 2 })
const FEED_LIMIT = 5

type Events = { items: CalendarEvent[]; syncedAt: string; syncAvailable: boolean }

/**
 * v6 W5（方案 6.5，评审 #122 第 1 条）：右栏“今日待办”。
 * - 第一段是待办，只算待审批提案和待成交委托；两样都没有时第一行写“今天没有要处理的事”。
 * - 第二段“持仓动态”（原“持仓事件”和“持仓关键新闻 / 公告”两整块合成）：今天及以后的事件 + 最近 3 个交易日的公告新闻，最多 5 条；
 *   筛完为空时不渲染这一段，只留“全部 → 资讯页”。
 * 新闻是不可信文本：纯文本渲染，外链只放行 http/https。
 */
export default function TodayTodo({ view, matchDate, onChanged, onError }: { view: SimView; matchDate?: string; onChanged: () => void; onError: (message: string) => void }) {
  const accountId = view.account.id
  const [proposals, setProposals] = useState<SourcedProposal[]>([])
  const [strategyNames, setStrategyNames] = useState<Record<number, string>>({})
  const [events, setEvents] = useState<Events | null>(null)
  const [news, setNews] = useState<NewsItem[]>([])
  const [syncing, setSyncing] = useState(false)
  const [notice, setNotice] = useState('')
  const [preview, setPreview] = useState<SourcedProposal | null>(null)
  const [busy, setBusy] = useState(false)
  const [drawerError, setDrawerError] = useState('')
  const toast = useToast()

  const positions = view.state.positions
  const held = useMemo(() => [...new Set((positions ?? []).map((p) => p.code))].sort(), [positions])
  // 事件也看待成交的买单（快买进来的股票同样要盯），新闻只看已持有的。
  const eventCodes = useMemo(() => [...new Set([...held, ...(view.orders ?? []).filter((o) => o.status === 'pending' && o.side === 'buy').map((o) => o.code)])].sort().join(','), [held, view.orders])
  // v6.1 P2-4：场内基金（ETF 等）的资讯单独取、只留标题里带它名称或代码的，免得挂在 ETF 上的大盘新闻把股票的资讯挤出前 20 条。
  const funds = useMemo(() => [...new Set((positions ?? []).filter((p) => p.kind === 'fund').map((p) => p.code))].sort(), [positions])
  const newsCodes = useMemo(() => held.filter((c) => /^\d{6}$/.test(c) && !funds.includes(c)).slice(0, 50).join(','), [held, funds])
  const fundNewsCodes = useMemo(() => funds.filter((c) => /^\d{6}$/.test(c)).slice(0, 20).join(','), [funds])

  useEffect(() => {
    let active = true
    api.simProposals(accountId).then((data) => { if (active) setProposals(data) }, () => { if (active) setProposals([]) })
    return () => { active = false }
  }, [accountId, view.orders])

  const todo = todayTodo(proposals, view.orders)
  const needNames = todo.proposals.some((p) => !p.strategyName && !(p.strategyId in strategyNames))
  useEffect(() => {
    if (!needNames) return
    let active = true
    api.customStrategies().then((data) => {
      if (active) setStrategyNames(Object.fromEntries((data.items ?? []).map((s) => [s.id, s.name])))
    }, () => {})
    return () => { active = false }
  }, [needNames])

  const loadEvents = useCallback(() => {
    if (!eventCodes) { setEvents({ items: [], syncedAt: '', syncAvailable: false }); return }
    api.holdingEvents(eventCodes.split(',')).then(
      (r) => setEvents({ items: r.items ?? [], syncedAt: r.syncedAt ?? '', syncAvailable: Boolean(r.syncAvailable) }),
      () => setEvents({ items: [], syncedAt: '', syncAvailable: false }),
    )
  }, [eventCodes])
  useEffect(() => { loadEvents() }, [loadEvents])

  useEffect(() => {
    if (!newsCodes && !fundNewsCodes) { setNews([]); return }
    const ctrl = new AbortController()
    const fetchFor = (codes: string, limit: number) => (codes ? api.news({ codes: codes.split(','), minImportance: 1, limit, collapse: 'cluster' }, ctrl.signal) : Promise.resolve([] as NewsItem[]))
    Promise.all([fetchFor(newsCodes, 20), fetchFor(fundNewsCodes, 30)]).then(([stocks, fundNews]) => {
      const seen = new Set(stocks.map((n) => n.id))
      setNews([...stocks, ...fundNews.filter((n) => !seen.has(n.id))])
    }, () => { if (!ctrl.signal.aborted) setNews([]) })
    return () => ctrl.abort()
  }, [newsCodes, fundNewsCodes])

  const sync = async () => {
    setSyncing(true); setNotice('')
    try { setNotice(syncSummary(await api.syncCorporateEvents('watchlist'))); loadEvents() }
    catch (e) { setNotice(e instanceof ApiError ? e.message : String(e)) }
    finally { setSyncing(false) }
  }

  const feed = useMemo(() => {
    // 只取今天及以后的事件（holdingFeed 里再按日期筛一次）；新闻只放最近 3 个交易日的。
    const rows = holdingEventsView(events?.items ?? [], new Date(), 50).upcoming
    return holdingFeed(
      rows.map((e) => ({ id: e.id, date: String(e.date), code: String(e.code), name: e.name, kind: e.kind, tag: eventTypeLabel(e), title: e.title, past: e.past })),
      news.map((n) => ({ id: n.id, ts: n.ts, title: n.title, codes: n.codes, importance: n.importance, url: n.url, names: n.names })),
      held, view.names, FEED_LIMIT, new Date(), 3, funds,
    )
  }, [events, news, held, view.names, funds])

  const cancel = async (id: number) => {
    try { await api.cancelSimOrder(accountId, id); onChanged() }
    catch (e) { onError(e instanceof ApiError ? e.message : String(e)) }
  }
  const resolve = async (approve: boolean) => {
    if (!preview) return
    setBusy(true); setDrawerError('')
    try {
      if (approve) {
        const result = await api.approveSimProposal(accountId, preview.id)
        toast.success(`已提交 ${result.ids.length} 笔模拟委托`)
      } else {
        await api.dismissSimProposal(accountId, preview.id)
        toast.info('已忽略调仓提案')
      }
      setPreview(null)
      onChanged()
    } catch (e) {
      setDrawerError(e instanceof Error ? e.message : String(e))
      // 批准失败多半是提案已作废（策略或账户设置变了、过了期）：刷新一次，作废的提案立刻离开待办，抽屉里仍显示原因。
      onChanged()
    } finally {
      setBusy(false)
    }
  }

  const neverSynced = !!events?.syncAvailable && !events.syncedAt && !!eventCodes
  return (
    <section className="panel" aria-label="今日待办" data-ux-block="today-todo">
      <div className="panel-head">
        <strong>今日待办</strong>
        <HelpTip helpKey="today-todo" label="今日待办" />
        <span style={{ flex: 1 }} />
        {events?.syncAvailable && eventCodes && <button type="button" className="btn btn-ghost px-2" disabled={syncing} onClick={() => void sync()} title="联网同步自选与持仓的公司事件" aria-label="同步自选与持仓事件">
          <RefreshCw className={`h-3.5 w-3.5 ${syncing ? 'animate-spin motion-reduce:animate-none' : ''}`} />
        </button>}
      </div>
      {notice && <p className="muted m-0 px-3 pb-1 text-xs" role="status">{notice}</p>}
      {todo.empty ? (
        <p className="ph-todo-none m-0" data-todo-none="">{NOTHING_TODO}</p>
      ) : <>
        {todo.proposals.length > 0 && <>
          <div className="ph-todo-h">待审批提案 {todo.proposals.length}</div>
          <ul className="ph-todo-list">
            {todo.proposals.slice(0, 3).map((p) => (
              <li key={p.id}>
                <span className="mono shrink-0 text-[var(--ink-3)]">{p.signalDate.slice(5)}</span>
                <span className="min-w-0 flex-1 truncate">{proposalTitle(p, strategyNames)} · {p.plan.orders.length} 笔</span>
                <button type="button" className="btn btn-ghost h-6 px-2 text-xs" onClick={() => { setDrawerError(''); setPreview(p) }}>预览</button>
              </li>
            ))}
          </ul>
        </>}
        {todo.pendingOrders.length > 0 && <>
          <div className="ph-todo-h">待成交委托 {todo.pendingOrders.length}</div>
          <ul className="ph-todo-list">
            {todo.pendingOrders.slice(0, 3).map((o) => (
              <li key={o.id}>
                <span className={`shrink-0 ${o.side === 'buy' ? 'up' : 'down'}`}>{o.side === 'buy' ? '买入' : '卖出'}</span>
                <SecName className="min-w-0" code={o.code} name={view.names[o.code]} kind={o.kind} />
                <span className="mono muted ml-auto shrink-0">{qtyText(o.qty)} 股</span>
                <button type="button" className="btn btn-ghost h-6 px-2 text-xs" onClick={() => void cancel(o.id)}>撤单</button>
              </li>
            ))}
            {todo.pendingOrders.length > 3 && <li><a href={pageHref('sim', 'tab=review')}>还有 {todo.pendingOrders.length - 3} 笔，看交易记录 →</a></li>}
          </ul>
        </>}
      </>}
      {feed.length > 0 ? <>
          <div className="ph-todo-h ph-todo-feed flex items-baseline">持仓动态<a className="ml-auto font-normal" href={pageHref('news')}>全部 → 资讯页</a></div>
          <ul className="ph-todo-list" data-ux-block="holding-events">
            {feed.map((item) => {
              const url = safeExternalURL(item.url ?? '')
              return (
                <li key={item.id}>
                  <span className="mono shrink-0 whitespace-nowrap tabular-nums text-[var(--ink-3)]">{item.date}</span>
                  <span className={`tag tag-${item.tone} shrink-0`}>{item.tag}</span>
                  <span className="min-w-0 flex-1">
                    <SecName className="mr-1" code={item.code} name={item.name} kind={item.kind} href={`#/watch/${item.kind || 'stock'}/${item.code}`} />
                    <span className="line-clamp-2 break-all text-[var(--ink-2)]" title={item.title}>{url ? <a href={url} target="_blank" rel="noopener noreferrer">{item.title}</a> : item.title}</span>
                  </span>
                </li>
              )
            })}
          </ul>
        </> : (
        <div className="ph-todo-h ph-todo-feed flex items-baseline font-normal">
          {neverSynced && <span className="muted">持仓公司事件还没同步过</span>}
          <a className="ml-auto" href={pageHref('news')}>全部 → 资讯页</a>
        </div>
      )}
      {preview && <ProposalDrawer
        title={`调仓提案 · ${proposalTitle(preview, strategyNames)}`}
        source={<>来自{proposalTitle(preview, strategyNames)} · 信号日 {preview.signalDate} · {preview.plan.orders.length} 笔</>}
        proposal={preview} names={view.names} matchDate={matchDate}
        busy={busy} error={drawerError} onApprove={() => void resolve(true)} onDismiss={() => void resolve(false)} onClose={() => setPreview(null)} />}
    </section>
  )
}
