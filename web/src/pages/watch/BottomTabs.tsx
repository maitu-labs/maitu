// v5 W3 下方面板（方案 2.2 第 5 条、6.2）：11 个页签合成 8 个，内容一个不丢——
//   概况 ｜ K 线读盘 ｜ 财务估值（财务 + 估值）｜ 资金筹码（资金流 + 筹码）｜ 资讯事件（今日事件 + 资讯公告）｜ 研报互动 ｜ 笔记 ｜ 战绩。
// 标签栏放进 TerminalLayout 的 bottomBar，正文放进 bottom；每个页签第一行是结论，只在打开时请求；
// 没有数据时写一行原因加一个动作（MissingBlock），不用 0 或“—”占位。说明文字收进各页签的 ⓘ（help/watch.ts）。
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { api, type CalendarEvent, type NewsItem, type SecuritySeries, type StockFundamentals, type TdxCapitalFlow, type TrackRecord } from '../../api'
import { useAlertFeed } from '../../PriceAlerts'
import { alertPollMs, alertsForSecurity, createWatchAlerts, initialAlerts } from './watchAlerts'
import { useStreamStatus } from '../../hooks/streamHub'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { NotesBox } from '../../NotesBox'
import { bjClock, bjDateTime } from '../../fmt'
import QuoteResearchExt from './QuoteResearchExt'
import { useLatest } from '../../hooks/useLatest'
import { pageHref } from '../../navigationModel'
import { beijingTimeLabel, flowAmount, flowSignClass } from '../../tdxView'
import { safeExternalURL } from '../../newsLogic'
import { sourceLabel } from '../../newsStore'
import { sourceCount } from '../../notifyRules'
import { eventSourceLabel } from '../../eventCalendarView'
import { HelpTip } from '../../ui/HelpTip'
import { MissingBlock } from '../../ui/StateViews'
import { hashHref } from '../../ui/stateViewsModel'
import { NoBeijingDaily } from '../../ui/NoBeijingDaily'
import { isBeijingShare } from '../../dailySource'
import { Term } from '../../ui/Term'
import type { GlossaryKey } from '../../glossary'
import { liveText } from '../../ui/trackRecordModel'
import { entryCoverage } from '../../strategyLive'
import { ValuationTab, type ValuationModel, type ValTab, type ValWin } from './tabs/ValuationTab'
import { ReadbarTab } from './tabs/ReadbarTab'
import type { Fill } from './ChartPanel'
import { dailyBasis, dailySnapshot, engineCode } from './liveModel'
import { quoteKey, useQuoteSnap } from '../../hooks/quoteStore'
import { priceDigits, range52, rangePosition } from './watchModel'
import { activeBottom, bottomTabsFor, maxDrawdown, type BottomKey } from './watchTerminalModel'
import type { echarts } from '../../echarts'

export type { BottomKey } from './watchTerminalModel'

/** 页签的帮助键（help/watch.ts）。 */
export const tabHelpKey = (key: BottomKey): string => `watch-tab-${key}`

const pctText = (v: number | null | undefined, digits = 2) => (v == null || !Number.isFinite(v) ? '' : `${v > 0 ? '+' : v < 0 ? '−' : ''}${Math.abs(v * 100).toFixed(digits)}%`)
const tone = (v: number | null | undefined) => (v == null ? '' : v > 0 ? 'up' : v < 0 ? 'down' : '')
const shanghaiToday = () => new Date(Date.now() + 8 * 3600_000).toISOString().slice(0, 10)
const dataHref = hashHref(pageHref('data'))

// ---------------- 概况 ----------------

function retOver(close: number[], n: number): number | null {
  const len = close.length
  return len > n && close[len - 1 - n] > 0 ? close[len - 1] / close[len - 1 - n] - 1 : null
}

function FillList({ fills, unit }: { fills: Fill[]; unit: string }) {
  return <ul className="wlist">{fills.map((f, i) => <li key={i}><span className="t">{f.fillDate}</span>{f.accountName} <span className={f.side === 'buy' ? 'up' : 'down'}>{f.side === 'buy' ? '买入' : '卖出'}</span> {f.qty.toLocaleString('zh-CN')} {unit} @ {f.fillPrice.toFixed(3)}</li>)}</ul>
}

/** 保留跨户查询入口，只供查阅，不参与图上标记、成本或委托。 */
function AllFills({ kind, code }: { kind: string; code: string }) {
  const [open, setOpen] = useState(false)
  const [fills, setFills] = useState<Fill[] | null>(null)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    if (!open) return
    const controller = new AbortController()
    const { signal } = controller
    setFailed(false)
    setFills(null)
    api.securityFills(kind, code, signal).then((rows) => { if (!signal.aborted) setFills([...rows].reverse()) },
      () => { if (!signal.aborted) setFailed(true) })
    return () => controller.abort()
  }, [kind, code, open])
  return (
    <div className="wpad pt-0">
      <button type="button" className="btn btn-ghost" aria-expanded={open} onClick={() => setOpen(!open)}>全部账户成交（跨户）{open ? ' ▴' : ' ▾'}</button>
      {open && (failed ? <p className="muted">暂时读不到跨户成交</p> : !fills ? <p role="status">正在读取…</p>
        : !fills.length ? <p className="muted">暂无成交</p>
          : <>{fills.length === 200 && <p className="muted">仅含最早的 200 笔成交</p>}<FillList fills={fills} unit={kind === 'fund' ? '份' : '股'} /></>)}
    </div>
  )
}

function OverviewTab({ sec, data, fills, multiAccount }: { sec: { kind: string; code: string; name: string }; data: SecuritySeries | null; fills: Fill[]; multiAccount: boolean }) {
  const snap = useQuoteSnap(sec.kind === 'ofund' ? null : quoteKey(sec.kind, engineCode(sec.kind, sec.code)))
  if (!data || !data.dates.length) {
    if (sec.kind === 'stock' && isBeijingShare(sec.code)) return <MissingBlock className="m-3" reason={<NoBeijingDaily />} action={null} />
    return <MissingBlock className="m-3" reason={sec.kind === 'ofund' ? '本地还没有这只基金的净值' : '本地还没有这只证券的日线，正在向行情源补齐'} action={{ label: '去数据健康', href: dataHref }} />
  }
  // v7-W7（v5 盘中补测 P2-4）：涨跌幅、52 周最高最低、区间位置都用前复权收盘（按最后一天折算到今天的价位），同一块里不混口径。
  // 场外基金的累计净值不是乘法复权，照旧整条用累计净值。
  const basis = dailyBasis(data, 'qfq', snap ? dailySnapshot(snap) : null)
  const close = sec.kind === 'ofund' ? (data.adjusted.length === data.close.length ? data.adjusted : data.close) : basis.prices
  const last = close.length - 1
  const y1 = retOver(close, 250)
  const window = close.slice(-250)
  const r52 = basis.defer ? null : range52(close)
  const pos = r52 ? rangePosition(close[last], r52.lo, r52.hi) : null
  const d = sec.kind === 'ofund' ? 4 : priceDigits(sec.kind)
  // 场外基金沿用场外基金页的“区间最大回撤”（近 1 年，按累计净值）。
  const mdd = sec.kind === 'ofund' ? maxDrawdown(window) : null
  const rows: [string, string, string][] = [
    ['近 5 日', pctText(retOver(close, 5)), tone(retOver(close, 5))],
    ['近 20 日', pctText(retOver(close, 20)), tone(retOver(close, 20))],
    ['近 60 日', pctText(retOver(close, 60)), tone(retOver(close, 60))],
    ['近 1 年', pctText(y1), tone(y1)],
    ...(mdd !== null ? [['近 1 年最大回撤', pctText(mdd), 'down'] as [string, string, string]] : []),
    ['52 周最高收盘', r52 ? r52.hi.toFixed(d) : '', ''],
    ['52 周最低收盘', r52 ? r52.lo.toFixed(d) : '', ''],
    ['最近收盘', `${data.close[last].toFixed(d)}（${data.dates[last]}）`, ''],
    ['本地日线自', data.dates[0], ''],
  ]
  const pe = data.valuation?.['5y']?.pe
  const concl = [
    y1 !== null ? `近 1 年${y1 >= 0 ? '上涨' : '下跌'} ${pctText(Math.abs(y1)).replace('+', '')}` : `本地日线 ${close.length} 天，不足 1 年`,
    pos !== null ? `最近收盘处于 52 周收盘区间 ${Math.round(pos)}% 位置` : '',
    pe ? `市盈率 ${pe.last.toFixed(1)}，近 5 年 ${Math.round(pe.pct)}% 分位` : '',
  ].filter(Boolean).join('；')
  return (
    <div>
      <p className="wconcl"><b>{concl}</b>（{sec.kind === 'ofund' ? '累计净值口径' : '前复权口径'}）</p>
      <div className="wkv wpad">{rows.filter((r) => r[1]).map(([k, v, t]) => <div key={k}><span className="k">{k}</span><span className={`v ${t}`}>{v}</span></div>)}</div>
      {fills.length > 0 && (
        <div className="wpad pt-0">
          <div className="muted mb-1">当前账户成交{fills.length > 8 && ' · 最近 8 笔'}（已标在日 K 上）</div>
          <FillList fills={fills.slice(0, 8)} unit={sec.kind === 'fund' ? '份' : '股'} />
        </div>
      )}
      {multiAccount && (sec.kind === 'stock' || sec.kind === 'fund') && <AllFills key={`${sec.kind}:${sec.code}`} kind={sec.kind} code={sec.code} />}
    </div>
  )
}

// ---------------- 财务（财务估值的上半部分：近 4 期不滚动就能看到） ----------------

function FinanceSection({ code }: { code: string }) {
  const [data, setData] = useState<StockFundamentals | null>(null)
  const [error, setError] = useState('')
  const latest = useLatest()
  useEffect(() => {
    const task = latest.start()
    setData(null)
    setError('')
    api.stockFundamentals(code, task.signal).then((r) => { if (task.current()) setData(r) }, (e: Error) => { if (task.current()) setError(e.message) })
  }, [code, latest])
  if (error) return <MissingBlock className="m-3" reason={`财报读取失败：${error}`} action={null} />
  if (!data) return <div className="wpad muted" role="status">正在读取财报…</div>
  if (!data.reports.length) return <MissingBlock className="m-3" reason="本地还没有这只股票的财报" action={{ label: '去数据健康补齐', href: dataHref }} />
  const pct = (v: number | null) => (v == null ? '未披露' : `${v.toFixed(1)}%`)
  const r0 = data.reports[0]
  const concl = [
    r0.roe != null ? `ROE ${r0.roe.toFixed(1)}%` : '',
    r0.profitYoY != null ? `净利润同比 ${r0.profitYoY >= 0 ? '+' : ''}${r0.profitYoY.toFixed(1)}%` : '',
    r0.revenueYoY != null ? `营收同比 ${r0.revenueYoY >= 0 ? '+' : ''}${r0.revenueYoY.toFixed(1)}%` : '',
  ].filter(Boolean).join('，')
  return (
    <section aria-label="财务">
      <p className="wconcl"><b>最新一期（{r0.reportDate}，{r0.published} 披露）{concl || '主要指标未披露'}</b></p>
      <table className="table static">
        <thead><tr><th>报告期</th><th>披露日</th><th className="num">ROE</th><th className="num">净利润同比</th><th className="num">营收同比</th><th className="num"><Term k="dividendYieldTtm">股息率 TTM</Term></th><th className="num">资产负债率</th></tr></thead>
        <tbody>{data.reports.map((r) => (
          <tr key={r.reportDate}>
            <td className="mono">{r.reportDate}</td><td className="mono muted">{r.published}</td>
            <td className="num mono">{pct(r.roe)}</td>
            <td className={`num mono ${r.profitYoY == null ? '' : r.profitYoY >= 0 ? 'up' : 'down'}`}>{pct(r.profitYoY)}</td>
            <td className={`num mono ${r.revenueYoY == null ? '' : r.revenueYoY >= 0 ? 'up' : 'down'}`}>{pct(r.revenueYoY)}</td>
            <td className="num mono">{pct(r.divYieldTtm)}</td><td className="num mono">{pct(r.debtRatio)}</td>
          </tr>
        ))}</tbody>
      </table>
      {data.dividends.length > 0 && <div className="wpad muted">最近分红：{data.dividends.map((d) => `${d.exDate} 每股 ${d.cashPerShare.toFixed(3)} 元`).join('；')}</div>}
    </section>
  )
}

// ---------------- 今日事件（资讯事件的上半部分） ----------------

function useEvents(sec: { kind: string; code: string } | null, open: boolean) {
  const [events, setEvents] = useState<CalendarEvent[] | null>(null)
  const [alertState, setAlertState] = useState(initialAlerts)
  const kind = sec?.kind ?? '', code = sec?.code ?? ''
  const feed = useMemo(() => createWatchAlerts((limit, signal) => api.securityAlertLogs(kind, code, limit, signal), setAlertState), [kind, code])
  const supported = kind === 'stock' || kind === 'fund'
  useEffect(() => {
    setEvents(null)
    if (!supported) { setEvents([]); return }
    const controller = new AbortController()
    const { signal } = controller
    api.holdingEvents([code], signal).then((r) => { if (!signal.aborted) setEvents(r.items.filter((e) => !e.code || e.code === code)) }, () => { if (!signal.aborted) setEvents([]) })
    return () => controller.abort()
  }, [supported, code])
  // 推流或重连补回新告警时重取本股的最近记录。
  const { recent } = useAlertFeed()
  const connected = useStreamStatus() === 'connected'
  const enabled = open && supported
  useEffect(() => feed.open(enabled), [enabled, recent, feed])
  useVisibilityPoll(feed.refresh, alertPollMs(enabled, alertState.status, connected))
  const alerts = alertsForSecurity(alertState.logs ?? [], kind, code)
  return { events, alerts, alertState, retry: feed.retryFailed }
}

const eventDate = (e: CalendarEvent) => (e.date || e.start || '').slice(0, 10)

export function EventsSection({ events, alerts, alertState, retry }: ReturnType<typeof useEvents>) {
  const today = shanghaiToday()
  if (events === null) return <div className="wpad muted" role="status">正在读取公司事件…</div>
  const todays = events.filter((e) => eventDate(e) === today)
  const upcoming = events.filter((e) => eventDate(e) > today).slice(0, 6)
  const todayAlerts = alerts.filter((a) => new Date(a.triggeredAt + 8 * 3600_000).toISOString().slice(0, 10) === today)
  const eventCount = todays.length ? `今天有 ${todays.length} 个公司事件` : '今天没有公司事件'
  const concl = todayAlerts.length
    ? todayAlerts.length > 10 ? `${eventCount}，价格告警仅列最近 10 条` : `${eventCount}，触发 ${todayAlerts.length} 次价格告警`
    : alertState.status === 'ready' && !todays.length
      ? `今天没有公司事件或价格告警${upcoming.length ? `；接下来 ${upcoming.length} 个事件` : ''}`
      : eventCount
  return (
    <section aria-label="今日事件">
      <p className="wconcl">
        <b>{concl}</b>
        {alertState.status === 'loading' && <span role="status">{alertState.logs ? ' · 正在更新告警…' : ' · 正在读取告警…'}</span>}
        {alertState.status === 'failed' && <span role="status">
          {alertState.logs ? ' · 告警更新失败，显示上次结果' : ' · 告警读取失败'}
          <button type="button" className="btn btn-ghost ml-1" onClick={retry}>重试</button>
        </span>}
      </p>
      <ul className="wlist">
        {todays.map((e) => <li key={`t${e.id}`}><span className="tag tag-warn mr-1">今天</span>{e.title}{e.source ? <span className="muted"> · {eventSourceLabel(e)}</span> : null}</li>)}
        {todayAlerts.slice(0, 10).map((a) => <li key={`a${a.id}`}><span className="t">{bjClock(a.triggeredAt)}</span>价格告警：{a.message}</li>)}
        {upcoming.map((e) => <li key={`u${e.id}`}><span className="t">{eventDate(e)}</span>{e.title}</li>)}
      </ul>
    </section>
  )
}

// ---------------- 资讯公告（资讯事件的下半部分） ----------------

function NewsSection({ code, kind, news, focus }: { code: string; kind: string; news: NewsItem[]; focus: string }) {
  const focusRef = useRef<HTMLLIElement>(null)
  const isFocused = (item: NewsItem) => focus !== '' && (item.id === focus || (item.clusterId !== '' && item.clusterId === focus) || !!item.mergedIds?.includes(focus))
  const ordered = useMemo(() => {
    const i = news.findIndex(isFocused)
    return i <= 0 ? news : [news[i], ...news.slice(0, i), ...news.slice(i + 1)]
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [news, focus])
  useEffect(() => { if (focus && ordered.length) focusRef.current?.scrollIntoView({ block: 'nearest' }) }, [focus, ordered])
  const important = news.filter((n) => n.importance >= 2).length
  return (
    <section aria-label="资讯公告">
      <p className="wconcl"><b>{news.length ? `关联资讯 ${news.length} 条，其中重要 ${important} 条` : '近期没有关联资讯'}</b></p>
      <ul className="wlist">
        {ordered.slice(0, 30).map((item) => {
          const focused = isFocused(item)
          return (
            <li key={item.id} ref={focused ? focusRef : undefined} data-ux-block={focused ? 'focused-news' : undefined}
              className={`${focused ? 'bg-[var(--accent-soft)] font-semibold' : ''}`}>
              {focused && <span className="tag tag-warn mr-1">刚才的通知</span>}
              <span className="t">{bjDateTime(item.ts, { year: false, seconds: false })}</span>
              {item.importance >= 2 && <span className="tag tag-hot mr-1">重要</span>}
              {safeExternalURL(item.url ?? '') ? <a href={safeExternalURL(item.url ?? '')} target="_blank" rel="noopener noreferrer">{item.title}</a> : item.title}
              {sourceCount(item.sources, item.source) > 1 && <span className="muted ml-1.5 text-[11px]" title={[...new Set([...item.sources, item.source])].map(sourceLabel).join('、')}>{sourceCount(item.sources, item.source)} 个来源</span>}
            </li>
          )
        })}
      </ul>
      {kind === 'stock' && <><div className="wsub">公司公告（巨潮资讯）</div><QuoteResearchExt code={code} keys={['announcements']} /></>}
    </section>
  )
}

// ---------------- 资金流（资金筹码的上半部分） ----------------

// 主力净额有两套口径（今日两分、五日按单笔金额分档），在标签上用术语提示说明，避免误以为对不上。
const FLOW_TERMS: Record<string, GlossaryKey> = { 今日主力净额: 'mainNetToday', 五日主力净额: 'mainNetFiveDay' }

function FlowSection({ code }: { code: string }) {
  const [resp, setResp] = useState<TdxCapitalFlow | null>(null)
  const latest = useLatest()
  useEffect(() => {
    setResp(null)
    const task = latest.start()
    api.tdxCapitalFlow(code, task.signal).then(
      (r) => { if (task.current()) setResp(r) },
      (e: Error) => { if (task.current()) setResp({ available: false, reason: e.message, code, source: 'tdx-mac', asOf: 0, cached: false }) },
    )
  }, [code, latest])
  if (!resp) return <div className="wpad muted" role="status">正在读取资金流…</div>
  if (!resp.available || !resp.flow) return <MissingBlock className="m-3" reason={`资金流暂不可用：${resp.reason || '通达信没有返回这只股票的资金流'}`} action={null} />
  const f = resp.flow
  const rows = [
    ['今日主力流入', f.todayMainIn], ['今日主力流出', f.todayMainOut], ['今日主力净额', f.todayMainNetIn], ['今日散户净额', f.todayRetailNetIn],
    ['五日主力净额', f.fiveDayMainNetIn], ['五日超大单', f.fiveDaySuperNet], ['五日大单', f.fiveDayLargeNet], ['五日中单', f.fiveDayMediumNet], ['五日小单', f.fiveDaySmallNet],
  ] as const
  return (
    <section aria-label="资金流">
      <p className="wconcl"><b>今日主力{f.todayMainNetIn >= 0 ? '净流入' : '净流出'} {flowAmount(Math.abs(f.todayMainNetIn))}，五日主力{f.fiveDayMainNetIn >= 0 ? '净流入' : '净流出'} {flowAmount(Math.abs(f.fiveDayMainNetIn))}</b> · 通达信 {beijingTimeLabel(resp.asOf)}{resp.cached ? ' · 缓存' : ''}</p>
      <div className="wkv wpad">{rows.map(([k, v]) => <div key={k}><span className="k">{FLOW_TERMS[k] ? <Term k={FLOW_TERMS[k]}>{k}</Term> : k}</span><span className={`v ${flowSignClass(v)}`}>{flowAmount(v)}</span></div>)}</div>
    </section>
  )
}

// ---------------- 战绩 ----------------

const TRACK_KINDS: { kind: 'unusual' | 'alert' | 'news'; label: string }[] = [
  { kind: 'unusual', label: '盘中异动' }, { kind: 'alert', label: '价格告警' }, { kind: 'news', label: '重要资讯' },
]

function TrackTab({ code }: { code: string }) {
  const [rows, setRows] = useState<(TrackRecord | null)[] | null>(null)
  useEffect(() => {
    let alive = true
    setRows(null)
    Promise.all(TRACK_KINDS.map((k) => api.trackRecord(k.kind, code, 5).catch(() => null))).then((r) => { if (alive) setRows(r) })
    return () => { alive = false }
  }, [code])
  if (!rows) return <div className="wpad muted" role="status">正在读取这只股票上的信号记录…</div>
  const now = new Date()
  const total = rows.reduce((s, r) => s + (r?.live.count ?? 0), 0)
  const enough = rows.filter((r) => r?.sufficient)
  return (
    <div data-ux-block="track-record">
      <p className="wconcl"><b>{enough.length ? `${enough.length} 类信号已达到展示门槛`
        : rows.some(r => !r) ? '部分战绩暂时读不到' : total ? `已记录 ${total} 次信号，未达到展示门槛` : '这里还没有记录到信号'}</b></p>
      <ul className="wlist">
        {TRACK_KINDS.map((k, i) => {
          const r = rows[i]
          return (
            <li key={k.kind} className="flex flex-wrap items-baseline justify-between gap-2">
              <span className="font-semibold">{k.label}</span>
              <span className={r?.verdict === 'lags_baseline' ? 'text-[var(--warn)]' : 'text-[var(--ink-2)]'}>
                {!r ? '战绩暂时读不到' : liveText(r, now)}
                {!!r?.live.entryDays && <small className="block text-[var(--ink-2)]">{entryCoverage(r.live.entryDays)}</small>}
              </span>
            </li>
          )
        })}
      </ul>
    </div>
  )
}

// ---------------- 面板 ----------------

export type BottomPanelProps = {
  sec: { kind: string; code: string; name: string } | null
  data: SecuritySeries | null
  fills: Fill[]
  multiAccount: boolean
  news: NewsItem[]
  focusNews: string
  valuation: ValuationModel | null
  valTab: ValTab
  setValTab: (t: ValTab) => void
  valWin: ValWin
  setValWin: (w: ValWin) => void
  follow: boolean
  setFollow: (on: boolean) => void
  onValuationChart: (chart: echarts.ECharts) => () => void
  tab: BottomKey
  setTab: (t: BottomKey) => void
}

/** 下方面板：返回标签栏（放进 TerminalLayout 的 bottomBar）与正文（bottom）。没有打开证券时两者都为 null。 */
export function useBottomPanel(props: BottomPanelProps): { bar: ReactNode; body: ReactNode; active: BottomKey } {
  const { sec, tab } = props
  const kind = sec?.kind ?? 'stock'
  const tabs = bottomTabsFor(kind)
  const active = activeBottom(kind, tab)
  const { events, alerts, alertState, retry } = useEvents(sec, active === 'newsev')
  if (!sec) return { bar: null, body: null, active }
  const today = shanghaiToday()
  const eventCount = (events ?? []).filter((e) => eventDate(e) === today).length
  const counts: Partial<Record<BottomKey, number>> = { newsev: eventCount + props.news.length || undefined }
  const valuation = <ValuationTab model={props.valuation} setValTab={props.setValTab} valWin={props.valWin} setValWin={props.setValWin} follow={props.follow} setFollow={props.setFollow} onChartReady={props.onValuationChart} kind={sec.kind} />
  let body: ReactNode
  switch (active) {
    case 'readbar': body = <ReadbarTab kind={sec.kind} code={sec.code} />; break
    case 'finval': body = sec.kind === 'stock' ? <><FinanceSection code={sec.code} />{valuation}</> : valuation; break
    case 'flowchips': body = <><FlowSection code={sec.code} /><div className="wsub">筹码</div><QuoteResearchExt code={sec.code} keys={['cyq']} /></>; break
    // 指数没有公司事件，资讯接口也只收个股和基金：一行原因 + 去资讯页，不画两个空列表。
    case 'newsev': body = sec.kind === 'index' ? <MissingBlock className="m-3" reason="指数没有公司事件和关联资讯，看市场资讯去资讯页" action={{ label: '去资讯页', href: hashHref(pageHref('news')) }} />
      : <><EventsSection events={events} alerts={alerts} alertState={alertState} retry={retry} /><NewsSection code={sec.code} kind={sec.kind} news={props.news} focus={props.focusNews} /></>; break
    case 'research': body = <QuoteResearchExt code={sec.code} keys={['reports', 'qa', 'lhb']} />; break
    case 'notes': body = <div className="wpad"><NotesBox target={`${sec.kind}:${sec.code}`} label={`${sec.name || sec.code} ${sec.code}`} /></div>; break
    case 'track': body = <TrackTab code={sec.code} />; break
    default: body = <OverviewTab sec={sec} data={props.data} fills={props.fills} multiAccount={props.multiAccount} />
  }
  const label = tabs.find((t) => t.key === active)?.label ?? ''
  const bar = (
    <div className="wbottom-bar" data-ux-block="detail-tabs">
      <div className="wbottom-tabs" role="tablist" aria-label="个股详情页签">
        {tabs.map((t) => (
          <button key={t.key} type="button" role="tab" aria-selected={t.key === active} onClick={() => props.setTab(t.key)}>
            {t.label}{counts[t.key] ? <span className="cnt">{counts[t.key]}</span> : null}
          </button>
        ))}
      </div>
      {/* 当前页签的 ⓘ——这个数据怎么帮你买卖（help/watch.ts 的 watch-tab-<页签>） */}
      <HelpTip helpKey={tabHelpKey(active)} label={`“${label}”页签`} className="wbottom-help" />
    </div>
  )
  return { bar, body: <div className="wbottom-body" role="tabpanel" aria-label={label}>{body}</div>, active }
}
