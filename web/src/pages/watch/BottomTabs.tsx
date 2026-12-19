// V10 中部底部页签：概况 / K 线读盘 / 财务 / 估值 / 今日事件 / 资讯公告 / 资金流 / 筹码 / 研报与互动 / 我的笔记 / 信号战绩。
// 每个页签第一行是结论；只在打开时请求；没有数据时写“缺什么 · 怎么补”，不用 0 或“—”占位。
import { useEffect, useMemo, useRef, useState } from 'react'
import { api, type CalendarEvent, type NewsItem, type PriceAlertLog, type SecuritySeries, type StockFundamentals, type TdxCapitalFlow, type TrackRecord } from '../../api'
import { NotesBox } from '../../NotesBox'
import { bjClock, bjDateTime } from '../../fmt'
import QuoteResearchExt from '../../QuoteResearchExt'
import { useLatest } from '../../hooks/useLatest'
import { beijingTimeLabel, flowAmount, flowSignClass } from '../../tdxView'
import { safeExternalURL } from '../../newsLogic'
import { eventSourceLabel } from '../../eventCalendarView'
import { HelpTip } from '../../ui/HelpTip'
import { Term } from '../../ui/Term'
import type { GlossaryKey } from '../../glossary'
import { liveText } from '../../ui/trackRecordModel'
import { ValuationTab, type ValuationModel, type ValTab, type ValWin } from './tabs/ValuationTab'
import { ReadbarTab } from './tabs/ReadbarTab'
import type { Fill } from './ChartPanel'
import { priceDigits } from './watchModel'
import type { echarts } from '../../echarts'

export type BottomKey = 'overview' | 'readbar' | 'finance' | 'valuation' | 'events' | 'news' | 'flow' | 'chips' | 'research' | 'notes' | 'track'

/** 页签的帮助键（help/watch.ts）。 */
export const tabHelpKey = (key: BottomKey): string => `watch-tab-${key}`

const TABS: { key: BottomKey; label: string; stockOnly?: boolean; fundOrStock?: boolean }[] = [
  { key: 'overview', label: '概况' }, { key: 'readbar', label: 'K 线读盘', fundOrStock: true }, { key: 'finance', label: '财务', stockOnly: true }, { key: 'valuation', label: '估值' },
  { key: 'events', label: '今日事件' }, { key: 'news', label: '资讯公告' }, { key: 'flow', label: '资金流', stockOnly: true },
  { key: 'chips', label: '筹码', stockOnly: true }, { key: 'research', label: '研报与互动', stockOnly: true }, { key: 'notes', label: '我的笔记' },
  { key: 'track', label: '信号战绩' },
]

const pctText = (v: number | null | undefined, digits = 2) => (v == null || !Number.isFinite(v) ? '' : `${v > 0 ? '+' : v < 0 ? '−' : ''}${Math.abs(v * 100).toFixed(digits)}%`)
const tone = (v: number | null | undefined) => (v == null ? '' : v > 0 ? 'up' : v < 0 ? 'down' : '')
const shanghaiToday = () => new Date(Date.now() + 8 * 3600_000).toISOString().slice(0, 10)

// ---------------- 概况 ----------------

function retOver(close: number[], n: number): number | null {
  const len = close.length
  return len > n && close[len - 1 - n] > 0 ? close[len - 1] / close[len - 1 - n] - 1 : null
}

function OverviewTab({ sec, data, fills, valuation }: { sec: { kind: string; code: string; name: string }; data: SecuritySeries | null; fills: Fill[]; valuation: ValuationModel | null }) {
  if (!data || !data.dates.length) return <div className="wpad muted">本地还没有这只证券的日线；打开后会自动向行情源补齐，稍候再看。</div>
  const close = data.adjusted.length === data.close.length ? data.adjusted : data.close
  const last = close.length - 1
  const y1 = retOver(close, 250)
  const window = close.slice(-250)
  const hi = Math.max(...window), lo = Math.min(...window)
  const pos = hi > lo ? ((close[last] - lo) / (hi - lo)) * 100 : null
  const d = priceDigits(sec.kind)
  const rows: [string, string, string][] = [
    ['近 5 日', pctText(retOver(close, 5)), tone(retOver(close, 5))],
    ['近 20 日', pctText(retOver(close, 20)), tone(retOver(close, 20))],
    ['近 60 日', pctText(retOver(close, 60)), tone(retOver(close, 60))],
    ['近 1 年', pctText(y1), tone(y1)],
    ['52 周最高', data.close.length ? Math.max(...data.close.slice(-250)).toFixed(d) : '', ''],
    ['52 周最低', data.close.length ? Math.min(...data.close.slice(-250)).toFixed(d) : '', ''],
    ['最近收盘', `${data.close[last].toFixed(d)}（${data.dates[last]}）`, ''],
    ['本地日线自', data.dates[0], ''],
  ]
  const pe = valuation?.pe
  const concl = [
    y1 !== null ? `近 1 年${y1 >= 0 ? '上涨' : '下跌'} ${pctText(Math.abs(y1)).replace('+', '')}` : `本地日线 ${close.length} 天，不足 1 年`,
    pos !== null ? `现价处于 52 周区间 ${Math.round(pos)}% 位置` : '',
    pe ? `市盈率 ${pe.last.toFixed(1)}，近 5 年 ${Math.round(pe.pct)}% 分位` : '',
  ].filter(Boolean).join('；')
  return (
    <div>
      <p className="wconcl"><b>{concl}</b>（复权口径）</p>
      <div className="wkv wpad">{rows.filter((r) => r[1]).map(([k, v, t]) => <div key={k}><span className="k">{k}</span><span className={`v ${t}`}>{v}</span></div>)}</div>
      {fills.length > 0 && (
        <div className="wpad pt-0">
          <div className="muted mb-1">模拟盘成交（已标在日 K 上）</div>
          <ul className="wlist">{fills.slice(0, 8).map((f, i) => <li key={i}><span className="t">{f.fillDate}</span>{f.accountName} <span className={f.side === 'buy' ? 'up' : 'down'}>{f.side === 'buy' ? '买入' : '卖出'}</span> {f.qty.toLocaleString('zh-CN')} 股 @ {f.fillPrice.toFixed(3)}</li>)}</ul>
        </div>
      )}
    </div>
  )
}

// ---------------- 财务 ----------------

function FinanceTab({ code }: { code: string }) {
  const [data, setData] = useState<StockFundamentals | null>(null)
  const [error, setError] = useState('')
  const latest = useLatest()
  useEffect(() => {
    const task = latest.start()
    setData(null)
    setError('')
    api.stockFundamentals(code, task.signal).then((r) => { if (task.current()) setData(r) }, (e: Error) => { if (task.current()) setError(e.message) })
  }, [code, latest])
  if (error) return <div className="wpad muted">财报读取失败：{error}</div>
  if (!data) return <div className="wpad muted">正在读取财报…</div>
  if (!data.reports.length) return <div className="wpad muted">本地还没有这只股票的财报。财报随“东财财报同步”入库（初始化与每周自动同步）；也可以在“系统 · 数据健康”里一键补齐。</div>
  const pct = (v: number | null) => (v == null ? '未披露' : `${v.toFixed(1)}%`)
  const r0 = data.reports[0]
  const concl = [
    r0.roe != null ? `ROE ${r0.roe.toFixed(1)}%` : '',
    r0.profitYoY != null ? `净利润同比 ${r0.profitYoY >= 0 ? '+' : ''}${r0.profitYoY.toFixed(1)}%` : '',
    r0.revenueYoY != null ? `营收同比 ${r0.revenueYoY >= 0 ? '+' : ''}${r0.revenueYoY.toFixed(1)}%` : '',
  ].filter(Boolean).join('，')
  return (
    <div>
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
    </div>
  )
}

// ---------------- 今日事件 ----------------

function useEvents(sec: { kind: string; code: string }) {
  const [events, setEvents] = useState<CalendarEvent[] | null>(null)
  const [alerts, setAlerts] = useState<PriceAlertLog[]>([])
  useEffect(() => {
    let alive = true
    setEvents(null)
    setAlerts([])
    if (sec.kind !== 'stock' && sec.kind !== 'fund') { setEvents([]); return }
    api.holdingEvents([sec.code]).then((r) => { if (alive) setEvents(r.items.filter((e) => !e.code || e.code === sec.code)) }, () => { if (alive) setEvents([]) })
    api.priceAlertLogs(50).then((items) => { if (alive) setAlerts(items.filter((it) => it.kind === sec.kind && it.code === sec.code).slice(0, 10)) }, () => {})
    return () => { alive = false }
  }, [sec.kind, sec.code])
  return { events, alerts }
}

const eventDate = (e: CalendarEvent) => (e.date || e.start || '').slice(0, 10)

function EventsTab({ events, alerts }: { events: CalendarEvent[] | null; alerts: PriceAlertLog[] }) {
  const today = shanghaiToday()
  if (events === null) return <div className="wpad muted">正在读取公司事件…</div>
  const todays = events.filter((e) => eventDate(e) === today)
  const upcoming = events.filter((e) => eventDate(e) > today).slice(0, 6)
  const todayAlerts = alerts.filter((a) => new Date(a.triggeredAt + 8 * 3600_000).toISOString().slice(0, 10) === today)
  const concl = todays.length || todayAlerts.length
    ? `今天有 ${todays.length} 个公司事件${todayAlerts.length ? `、触发 ${todayAlerts.length} 次价格告警` : ''}`
    : `今天没有公司事件或价格告警${upcoming.length ? `；接下来 ${upcoming.length} 个事件见下` : ''}`
  return (
    <div>
      <p className="wconcl"><b>{concl}</b></p>
      <ul className="wlist">
        {todays.map((e) => <li key={`t${e.id}`}><span className="tag tag-warn mr-1">今天</span>{e.title}{e.source ? <span className="muted"> · {eventSourceLabel(e)}</span> : null}</li>)}
        {todayAlerts.map((a) => <li key={`a${a.id}`}><span className="t">{bjClock(a.triggeredAt)}</span>价格告警：{a.message}</li>)}
        {upcoming.map((e) => <li key={`u${e.id}`}><span className="t">{eventDate(e)}</span>{e.title}</li>)}
      </ul>
    </div>
  )
}

// ---------------- 资讯公告 ----------------

function NewsTab({ code, kind, news, focus }: { code: string; kind: string; news: NewsItem[]; focus: string }) {
  const focusRef = useRef<HTMLLIElement>(null)
  const isFocused = (item: NewsItem) => focus !== '' && (item.id === focus || (item.clusterId !== '' && item.clusterId === focus))
  const ordered = useMemo(() => {
    const i = news.findIndex(isFocused)
    return i <= 0 ? news : [news[i], ...news.slice(0, i), ...news.slice(i + 1)]
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [news, focus])
  useEffect(() => { if (focus && ordered.length) focusRef.current?.scrollIntoView({ block: 'nearest' }) }, [focus, ordered])
  const important = news.filter((n) => n.importance >= 2).length
  return (
    <div>
      <p className="wconcl"><b>{news.length ? `关联资讯 ${news.length} 条，其中重要 ${important} 条` : '近期没有关联资讯'}</b>（资讯为第三方内容，按纯文本显示）</p>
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
            </li>
          )
        })}
      </ul>
      {kind === 'stock' && <><div className="wpad pb-0 muted">公司公告（巨潮资讯）</div><QuoteResearchExt code={code} keys={['announcements']} /></>}
    </div>
  )
}

// ---------------- 资金流 ----------------

// 主力净额有两套口径（今日两分、五日按单笔金额分档），在标签上用术语提示说明，避免误以为对不上。
const FLOW_TERMS: Record<string, GlossaryKey> = { 今日主力净额: 'mainNetToday', 五日主力净额: 'mainNetFiveDay' }

function FlowTab({ code }: { code: string }) {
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
  if (!resp) return <div className="wpad muted">正在读取资金流…</div>
  if (!resp.available || !resp.flow) return <div className="wpad muted">资金流暂不可用：{resp.reason || '通达信没有返回这只股票的资金流'}</div>
  const f = resp.flow
  const rows = [
    ['今日主力流入', f.todayMainIn], ['今日主力流出', f.todayMainOut], ['今日主力净额', f.todayMainNetIn], ['今日散户净额', f.todayRetailNetIn],
    ['五日主力净额', f.fiveDayMainNetIn], ['五日超大单', f.fiveDaySuperNet], ['五日大单', f.fiveDayLargeNet], ['五日中单', f.fiveDayMediumNet], ['五日小单', f.fiveDaySmallNet],
  ] as const
  return (
    <div>
      <p className="wconcl"><b>今日主力{f.todayMainNetIn >= 0 ? '净流入' : '净流出'} {flowAmount(Math.abs(f.todayMainNetIn))}，五日主力{f.fiveDayMainNetIn >= 0 ? '净流入' : '净流出'} {flowAmount(Math.abs(f.fiveDayMainNetIn))}</b></p>
      <div className="wkv wpad">{rows.map(([k, v]) => <div key={k}><span className="k">{FLOW_TERMS[k] ? <Term k={FLOW_TERMS[k]}>{k}</Term> : k}</span><span className={`v ${flowSignClass(v)}`}>{flowAmount(v)}</span></div>)}</div>
      <div className="wpad pt-0 muted">来源 通达信 · {beijingTimeLabel(resp.asOf)}（北京时间）{resp.cached ? ' · 缓存' : ''}</div>
    </div>
  )
}

// ---------------- 信号战绩 ----------------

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
  if (!rows) return <div className="wpad muted">正在读取这只股票上的信号战绩…</div>
  const now = new Date()
  const total = rows.reduce((s, r) => s + (r?.live.count ?? 0), 0)
  const enough = rows.filter((r) => r?.sufficient)
  return (
    <div data-ux-block="track-record">
      <p className="wconcl"><b>{total === 0 ? '这只股票上还没有记录到信号' : enough.length ? `${enough.length} 类信号样本已够，可参考下表` : `已记录 ${total} 次信号，样本都还不够，暂不下结论`}</b>（每次信号发出时留档，5 个交易日后统计涨跌与超额）</p>
      <ul className="wlist">
        {TRACK_KINDS.map((k, i) => {
          const r = rows[i]
          return (
            <li key={k.kind} className="flex flex-wrap items-baseline justify-between gap-2">
              <span className="font-semibold">{k.label}</span>
              <span className={r?.verdict === 'lags_baseline' ? 'text-[var(--warn)]' : 'text-[var(--ink-2)]'}>
                {!r ? '战绩暂时读不到' : liveText(r, now)}
              </span>
            </li>
          )
        })}
      </ul>
      <div className="wpad muted">样本少于 {rows.find((r) => r)?.minSamples ?? 30} 次的信号只写累计次数，不给命中率；回测战绩见“策略与战绩”。</div>
    </div>
  )
}

// ---------------- 页签 ----------------

export function BottomTabs(props: {
  sec: { kind: string; code: string; name: string }
  data: SecuritySeries | null
  fills: Fill[]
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
}) {
  const { sec, tab } = props
  const isStock = sec.kind === 'stock'
  const tabs = TABS.filter((t) => (!t.stockOnly || isStock) && (!t.fundOrStock || isStock || sec.kind === 'fund'))
  const active = tabs.some((t) => t.key === tab) ? tab : 'overview'
  const { events, alerts } = useEvents(sec)
  const today = shanghaiToday()
  const eventCount = (events ?? []).filter((e) => eventDate(e) === today).length
  const counts: Partial<Record<BottomKey, number>> = { events: eventCount || undefined, news: props.news.length || undefined }
  let body: React.ReactNode
  switch (active) {
    case 'readbar': body = <ReadbarTab kind={sec.kind} code={sec.code} />; break
    case 'finance': body = <FinanceTab code={sec.code} />; break
    case 'valuation': body = <ValuationTab model={props.valuation} setValTab={props.setValTab} valWin={props.valWin} setValWin={props.setValWin} follow={props.follow} setFollow={props.setFollow} onChartReady={props.onValuationChart} />; break
    case 'events': body = <EventsTab events={events} alerts={alerts} />; break
    case 'news': body = <NewsTab code={sec.code} kind={sec.kind} news={props.news} focus={props.focusNews} />; break
    case 'flow': body = <FlowTab code={sec.code} />; break
    case 'chips': body = <QuoteResearchExt code={sec.code} keys={['cyq']} />; break
    case 'research': body = <QuoteResearchExt code={sec.code} keys={['reports', 'qa', 'lhb']} />; break
    case 'notes': body = <div className="wpad"><NotesBox target={`${sec.kind}:${sec.code}`} label={`${sec.name || sec.code} ${sec.code}`} /></div>; break
    case 'track': body = <TrackTab code={sec.code} />; break
    default: body = <OverviewTab sec={sec} data={props.data} fills={props.fills} valuation={props.valuation} />
  }
  return (
    <section className="panel wbottom" aria-label="个股详情" data-ux-block="detail-tabs">
      <div className="wbottom-bar">
        <div className="wbottom-tabs" role="tablist" aria-label="个股详情页签">
          {tabs.map((t) => (
            <button key={t.key} type="button" role="tab" aria-selected={t.key === active} onClick={() => props.setTab(t.key)}>
              {t.label}{counts[t.key] ? <span className="cnt">{counts[t.key]}</span> : null}
            </button>
          ))}
        </div>
        {/* v4 P9：当前页签的 ⓘ——这个数据怎么帮你买卖（help/watch.ts 的 watch-tab-<页签>） */}
        <HelpTip helpKey={tabHelpKey(active)} label={`“${tabs.find((t) => t.key === active)?.label ?? ''}”页签`} className="wbottom-help" />
      </div>
      <div className="wbottom-body" role="tabpanel">{body}</div>
    </section>
  )
}
