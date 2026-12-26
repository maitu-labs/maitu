// V10 中部图表：周期栏（分时 / 五日 / 1–60 分 / 日 周 月 K）+ 指标 + 图表。
// 分时与当前这根 K 随每个快照原地更新（TimeShareChart / LwcKline 的 series.update），换标的、换周期才整体重设。
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { api, type NewsItem, type SecuritySeries } from '../../api'
import { useChartTheme } from '../../hooks/useChartTheme'
import { useQuoteSnap, quoteKey } from '../../hooks/quoteStore'
import LwcKline from '../../kline/LwcKline'
import { TechnicalControls, useTechnicalSettings, withTechnicalIndicators } from '../../kline/TechnicalControls'
import type { KlineData, KlineMarker, KlineTradeFocus } from '../../kline/kline'
import TimeShareChart, { type TsDay } from '../../charts/TimeShareChart'
import { DayMinuteCard } from '../../charts/DayMinuteCard'
import { INDEX_AMOUNT_VOLUME } from '../../charts/dayMinuteModel'
import { newsMarkerDate } from '../../newsLogic'
import { useToast } from '../../ui/Feedback'
import { NoBeijingDaily } from '../../ui/NoBeijingDaily'
import { isBeijingShare } from '../../dailySource'
import { beijingDate } from '../../tdxView'
import { mergeTail, recoverTail } from '../../kline/recoverTail'
import { useBarFeed, useMinuteFeed } from './feeds'
import { MinuteCompare } from './MinuteCompare'
import type { SecRef } from './watchModel'
import {
  aggregateDaily, applyBarEvent, closeOnlyFlags, dailyBasis, dailyCaption, dailySnapshot, minuteBuffer, daysFromMinuteBars, liveSlotLabel, mergeBars, prevCloseColumn, withLiveDaily, withLiveToday, withoutDay,
  type BarEvent, type DailyRow, type LiveBar, type FiveDay,
} from './liveModel'
import { PERIODS, isDailyPeriod, isMinutePeriod, noTrade, noTradeNote, priceDigits, type WatchPeriod } from './watchModel'
import { readStorage, writeStorage } from '../../safeStorage'
import { riskLevels, type PriceLevel } from './planModel'
import { useReadbar } from './RiskMapCard'
import type { StockSituations } from '../../api/types'
import { stockSituationMarkers } from '../today/situationsModel'
import { alertLevels, costLevel } from './decisionModel'
import type { PriceAlert } from '../../api/types'

export type AdjustMode = 'qfq' | 'hfq' | 'none'
export type Fill = { side: 'buy' | 'sell'; fillDate: string; fillPrice: number; qty: number; accountName: string }

type Sec = { kind: string; code: string; ecode: string; name: string }

const Message = ({ children }: { children: React.ReactNode }) => <div className="wchart"><div className="wchart-box"><div className="wchart-msg">{children}</div></div></div>

// ---------------- 分时 ----------------

/** v7-W7：分时上正在走的那一分钟写快照时刻、开盘前的竞价点写“09:25 撮合”（分钟点按结束时刻标注的口径不变）。 */
function useSlotLabel(sec: Sec, date: string) {
  const snapTime = useQuoteSnap(quoteKey(sec.kind, sec.ecode))?.time
  return useCallback((slotEnd: number) => liveSlotLabel(slotEnd, date, snapTime), [date, snapTime])
}

/** 快照那一天一笔都没成交（含停牌）时返回那天的日期，否则为空：行情源给的那天的分时点和 K 线都是前收占位，不画。 */
function useIdleDay(sec: Sec): string {
  const snap = useQuoteSnap(quoteKey(sec.kind, sec.ecode))
  return snap && noTrade(snap) ? snap.date : ''
}

function useRangeDate(date: string, close?: () => void) {
  const previous = useRef(date)
  useEffect(() => {
    if (previous.current && date && previous.current !== date) close?.()
    if (date) previous.current = date
  }, [date, close])
}

function TimeSharePanel({ sec, levels, sources, closeRange }: { sec: Sec; levels: PriceLevel[]; sources: SecRef[]; closeRange?: () => void }) {
  const { state, error, loading } = useMinuteFeed(sec.kind, sec.ecode, true)
  const snap = useQuoteSnap(quoteKey(sec.kind, sec.ecode))
  const date = state?.date || snap?.date || ''
  const pre = state?.preClose || (snap?.date === date ? snap.preClose : 0)
  const days = useMemo<TsDay[]>(() => (date ? [{ date, preClose: pre, points: state?.points ?? [] }] : []), [date, pre, state])
  const slotLabel = useSlotLabel(sec, date)
  useRangeDate(date, closeRange)
  if (snap && noTrade(snap)) return <Message>{noTradeNote(snap, beijingDate(Date.now())).chart}</Message>
  if (!days.length) {
    if (loading) return <Message>正在取当日分时…</Message>
    return <Message>{error ? `分时暂时取不到：${error}。推送恢复后自动补上。` : '还没有当日分时数据（开盘后第一笔成交出现）。'}</Message>
  }
  return <TimeShareChart key={date} range={closeRange && {
    close: closeRange,
    synthetic: state?.synthetic,
    compare: range => <MinuteCompare sec={sec} sources={sources} day={days[0]} range={range} snapTime={snap?.time ?? ''} synthetic={!!state?.synthetic} />,
  }} days={days} basePreClose={pre} digits={priceDigits(sec.kind)} avgNote={state?.synthetic ? '分时由快照合成，校准后更新' : undefined} levels={levels} slotLabel={slotLabel}
    isIndex={sec.kind === 'index'} volume={sec.kind === 'index' ? INDEX_AMOUNT_VOLUME : undefined} />
}

// ---------------- 五日 ----------------

function FiveDayPanel({ sec, daily, levels, closeRange }: { sec: Sec; daily: SecuritySeries | null; levels: PriceLevel[]; closeRange?: () => void }) {
  const [pages, setPages] = useState<(LiveBar[] | null)[] | null>(null)
  const [retry, setRetry] = useState(0)
  const { state } = useMinuteFeed(sec.kind, sec.ecode, true)
  const slotLabel = useSlotLabel(sec, state?.date ?? '')
  const idleDay = useIdleDay(sec)
  const lastPages = useRef<(LiveBar[] | null)[] | null>(null)
  const [previous, setPrevious] = useState<FiveDay | null>(null)
  const latest = useRef<FiveDay | null>(null)
  useEffect(() => {
    const last = latest.current
    if (state && last && state.date > last.date) { lastPages.current = null; setPrevious(last) }
    if (state?.points.length) latest.current = state
  }, [state])
  useEffect(() => {
    let alive = true
    const cached = lastPages.current
    const offsets = [0, 400, 800]
    Promise.all(offsets.map(async (off, i) => {
      if (cached?.[i]) return cached[i]
      try { return (await api.securityIntraday(sec.kind, sec.code, '1m', off, 400)).bars }
      catch { return null }
    })).then(next => {
      if (!alive) return
      lastPages.current = next
      setPages(next)
    })
    return () => { alive = false }
  }, [sec.kind, sec.code, previous, retry])
  const missing = pages?.flatMap((p, i) => p ? [] : [i + 1]) ?? []
  const bars = useMemo(() => pages?.reduce<LiveBar[]>((recent, page) => mergeBars(page ?? [], recent), []) ?? null, [pages])
  const days = useMemo(() => {
    if (!bars) return []
    const closeBefore = (date: string) => {
      if (!daily) return 0
      const i = daily.dates.findIndex((d) => d >= date)
      return i > 0 ? daily.close[i - 1] : 0
    }
    // 今天用实时分时替换（更及时，且带真实均价）；指数的量沿用 1 分钟 K（实时点的量是成交额），见 withLiveToday。
    const real = withoutDay(bars, idleDay)
    const history = daysFromMinuteBars(real, closeBefore, 5)
    const index = sec.kind === 'index'
    const saved = withLiveToday(history, previous, index)
    return withLiveToday(saved, idleDay ? null : state, index)
  }, [bars, daily, state, previous, sec.kind, idleDay])
  useRangeDate(days.at(-1)?.date ?? '', closeRange)
  if (!bars) return <Message>正在取五日分时…</Message>
  if (missing.length) return <Message>五日分时第 {missing.join('、')} 页缺失 <button className="btn" onClick={() => setRetry(n => n + 1)}>重试缺失页</button></Message>
  if (!days.length) return <Message>没有最近 5 个交易日的分钟数据</Message>
  return <TimeShareChart key={days.at(-1)?.date} range={closeRange && { close: closeRange, synthetic: state?.synthetic }} days={days} basePreClose={days[0].preClose} digits={priceDigits(sec.kind)} avgNote="前几日均价按分钟收盘价估算" levels={levels} slotLabel={slotLabel} />
}

// ---------------- 分钟 K ----------------

const MINUTE_LABEL: Record<string, string> = { '1m': '1 分钟', '5m': '5 分钟', '15m': '15 分钟', '30m': '30 分钟', '60m': '60 分钟' }

function MinuteKlinePanel({ sec, period, technical, levels }: { sec: Sec; period: '1m' | '5m' | '15m' | '30m' | '60m'; technical: ReturnType<typeof useTechnicalSettings>[0]; levels: PriceLevel[] }) {
  const toast = useToast()
  const chartTheme = useChartTheme()
  const [allBars, setBars] = useState<LiveBar[]>([])
  const idleDay = useIdleDay(sec)
  const bars = useMemo(() => withoutDay(allBars, idleDay), [allBars, idleDay])
  const [state, setState] = useState<'loading' | 'ready' | 'error'>('loading')
  const [error, setError] = useState('')
  const [loadingMore, setLoadingMore] = useState(false)
  const req = useRef(0)
  const paging = useRef({ next: 0, hasMore: false, busy: false, retryAt: 0 })
  const pending = useRef(minuteBuffer())
  const [retry, setRetry] = useState(0)
  const current = useRef(allBars)
  useEffect(() => { current.current = allBars }, [allBars])
  const recovering = useRef(false)
  useEffect(() => {
    const id = ++req.current
    setBars([])
    setState('loading')
    setError('')
    pending.current = minuteBuffer()
    paging.current = { next: 0, hasMore: false, busy: false, retryAt: 0 }
    api.securityIntraday(sec.kind, sec.code, period, 0, 320).then((r) => {
      if (id !== req.current) return
      paging.current.next = r.nextOffset
      paging.current.hasMore = r.hasMore
      setBars(pending.current.finish(r.bars))
      setState('ready')
    }, (e: Error) => {
      if (id !== req.current) return
      setError(e.message)
      pending.current.fail()
      setState('error')
    })
    return () => { req.current = id + 1 }
  }, [sec.kind, sec.code, period, retry])
  const onEvent = useCallback((ev: BarEvent) => {
    if (state === 'loading') pending.current.push(ev)
    if (state === 'ready') setBars((prev) => applyBarEvent(prev, ev).bars)
  }, [state])
  const refreshTail = useCallback(async () => {
    if (state !== 'ready' || recovering.current) return
    const id = req.current
    const before = current.current
    recovering.current = true
    try {
      const result = await recoverTail(before.at(-1)?.t ?? 0, async offset => {
        const r = await api.securityIntraday(sec.kind, sec.code, period, offset, offset ? 320 : 20)
        return { bars: r.bars, next: r.nextOffset, more: id === req.current && r.hasMore }
      })
      if (id !== req.current) return
      setBars(prev => mergeTail(prev, before, result.bars))
      if (result.gap) toast.error('分钟 K 线未补到断线前，部分时段缺失')
    } catch {
      if (id === req.current) toast.error('分钟 K 线补取失败，部分时段可能缺失')
    } finally { recovering.current = false }
  }, [sec.kind, sec.code, period, state, toast])
  const reconnect = () => state === 'error' ? setRetry(n => n + 1) : void refreshTail()
  useBarFeed(sec.kind, sec.ecode, period, true, onEvent, refreshTail, reconnect)
  const loadOlder = useCallback(() => {
    const p = paging.current
    if (!p.hasMore || p.busy || Date.now() < p.retryAt) return
    p.busy = true
    setLoadingMore(true)
    const id = req.current
    api.securityIntraday(sec.kind, sec.code, period, p.next, 320).then((r) => {
      if (id !== req.current) return
      p.next = r.nextOffset
      p.hasMore = r.hasMore && r.bars.length > 0
      setBars((prev) => {
        const seen = new Set(prev.map((b) => b.t))
        const older = r.bars.filter((b) => !seen.has(b.t))
        if (!older.length) p.hasMore = false
        return older.length ? [...older, ...prev] : prev
      })
    }, (e: Error) => {
      p.retryAt = Date.now() + 3000
      toast.error(`加载更早分钟线失败：${e.message}（继续向左拖动可重试）`)
    }).finally(() => {
      p.busy = false
      if (id === req.current) setLoadingMore(false)
    })
  }, [sec.kind, sec.code, period, toast])
  const data = useMemo<KlineData | null>(() => {
    void chartTheme
    if (!bars.length) return null
    return withTechnicalIndicators({
      dates: bars.map((b) => b.label), times: bars.map((b) => b.t), tz: 28_800,
      close: bars.map((b) => b.c), open: bars.map((b) => b.o), high: bars.map((b) => b.h), low: bars.map((b) => b.l), volume: bars.map((b) => b.v),
      title: `${MINUTE_LABEL[period]} K 线`, liveNote: idleDay ? undefined : '当前这根实时', digits: priceDigits(sec.kind), currency: sec.kind === 'index' ? undefined : '元',
      priceLevels: levels.length ? levels : undefined,
    }, technical)
  }, [bars, idleDay, technical, period, sec.kind, chartTheme, levels])
  if (state === 'loading') return <Message>正在取 {MINUTE_LABEL[period]} K 线…</Message>
  if (state === 'error') return <Message>{MINUTE_LABEL[period]} K 线暂时取不到：{error} <button className="btn" onClick={() => setRetry(n => n + 1)}>重试</button></Message>
  if (!data) return <Message>还没有 {MINUTE_LABEL[period]} K 线</Message>
  return <div className="wchart"><LwcKline data={data} height={0} seriesKey={`${sec.kind}:${sec.code}:${period}`} onReachLeft={loadOlder} loadingMore={loadingMore} fill /></div>
}

// ---------------- 日 / 周 / 月 K ----------------

const RISK_LINES_KEY = 'mt-watch-risk-lines'
const COST_LINE_KEY = 'mt-watch-cost-line'
const ALERT_LINE_KEY = 'mt-watch-alert-line'

type DailyProps = {
  sec: Sec
  period: '1d' | '1w' | '1M'
  data: SecuritySeries
  mode: AdjustMode
  technical: ReturnType<typeof useTechnicalSettings>[0]
  fills: Fill[]
  news: NewsItem[]
  situations?: StockSituations | null
  tradeFocus?: KlineTradeFocus
  benchmark?: Record<string, number>
  onReachLeft?: () => void
  loadingMore?: boolean
  onVisibleRange?: (range: { from: string; to: string } | null) => void
  onCrosshairDate?: (date: string | null) => void
  realtime: boolean
  /** 价位线：风险地图（只在日 K）、v7-W7 持仓成本与价格告警；后复权时不画（与真实价位不在同一刻度）。 */
  levels?: PriceLevel[]
  /** 日 K 双击某一根（或聚焦后按 Enter）：打开这一天的分时卡片。 */
  onOpenDay?: (date: string, at: { x: number; y: number }) => void
}

function DailyKlinePanel({ sec, period, data, mode, technical, fills, news, situations, tradeFocus, benchmark, onReachLeft, loadingMore, onVisibleRange, onCrosshairDate, realtime, levels, onOpenDay }: DailyProps) {
  const chartTheme = useChartTheme()
  const snap = useQuoteSnap(realtime ? quoteKey(sec.kind, sec.ecode) : null)
  const [barLive, setBarLive] = useState<LiveBar | null>(null)
  useEffect(() => { setBarLive(null) }, [sec.kind, sec.ecode])
  // 当前这根日 K：优先用引擎合成的日 K（含真实成交量），没有时用快照的开高低收
  useBarFeed(sec.kind, sec.ecode, '1d', realtime, useCallback((ev: BarEvent) => setBarLive(ev.bar), []))
  const live = useMemo(() => {
    if (!snap || !(snap.price > 0) || !snap.date || noTrade(snap)) return null
    const lastDate = data.dates[data.dates.length - 1] ?? ''
    if (!(snap.date > lastDate || (snap.date === lastDate && snap.trading))) return null
    if (barLive && barLive.label === snap.date) return { ...dailySnapshot(snap), o: barLive.o, h: barLive.h, l: barLive.l, c: snap.price, v: Math.max(barLive.v, snap.volume), a: snap.amount }
    return { ...dailySnapshot(snap), o: snap.open, h: snap.high, l: snap.low, c: snap.price, v: snap.volume, a: snap.amount }
  }, [snap, barLive, data.dates])
  const kline = useMemo<KlineData | null>(() => {
    void chartTheme
    if (!data.dates.length) return null
    const { prices, ratio, defer } = dailyBasis(data, mode, live)
    const hasK = !!data.high
    const scale = (xs: (number | null)[] | undefined) => (hasK && xs ? xs.map((x, i) => (x === null ? null : (x * prices[i]) / data.close[i])) : null)
    const o = scale(data.open), h = scale(data.high), l = scale(data.low)
    // 前收按复权因子折算（不复权口径下除权除息日不会算出不存在的跌幅）；场外基金的累计净值不是乘法复权，不给，退回上一根收盘。
    const pcs = data.kind === 'ofund' ? null : prevCloseColumn(prices, data.adjusted)
    let rows: DailyRow[] = data.dates.map((date, i) => ({ date, o: o?.[i] ?? null, h: h?.[i] ?? null, l: l?.[i] ?? null, c: prices[i], v: hasK ? data.volume?.[i] ?? null : null, a: data.amount?.[i] ?? null, ...(pcs ? { pc: pcs[i] } : {}) }))
    if (!defer && live && data.kind !== 'ofund') rows = withLiveDaily(rows, live, ratio)
    if (period !== '1d') rows = aggregateDaily(rows, period === '1w' ? 'week' : 'month')
    const ohlc = hasK // 指数等只有收盘价的画折线，当日实时只更新最后一个点
    const markers: KlineMarker[] = []
    if (period === '1d') {
      for (const f of fills) markers.push({ date: f.fillDate, side: f.side, text: f.side === 'buy' ? `买 ${f.qty}` : `卖 ${f.qty}`, price: f.fillPrice,
        detail: `${f.fillDate} [${f.accountName}] ${f.side === 'buy' ? '买入' : '卖出'} ${f.qty} 股 @ ${f.fillPrice.toFixed(3)}` })
      if (tradeFocus) {
        markers.push({ date: tradeFocus.from, side: 'buy', text: '策略买入' })
        if (!tradeFocus.open) markers.push({ date: tradeFocus.to, side: 'sell', text: '策略清仓' })
      }
      const dates = rows.map((r) => r.date)
      const byDate = new Map<string, NewsItem[]>()
      for (const item of news) {
        if (item.importance < 2) continue
        const date = newsMarkerDate(item.ts, dates)
        if (!date) continue
        const list = byDate.get(date) ?? []
        if (list.length < 5) { list.push(item); byDate.set(date, list) }
      }
      for (const [date, list] of byDate) markers.push({ date, side: 'sell', text: `新闻 ${list.length}`, detail: list.map((it) => it.title).join('；') })
      // T2：涨停 / 跌停 / 炸板与异动原因（专题数据插件）。看盘页的 LWC K 线只画标记文字，原因看报价头下的“异动原因”一行；
      // detail 只在 ECharts K 线的提示框里出现（转义渲染）。
      const dateSet = new Set(dates)
      for (const m of stockSituationMarkers(situations)) if (dateSet.has(m.date)) markers.push(m)
    }
    const modeText = data.kind === 'ofund' ? (mode === 'none' ? '单位净值' : '累计净值') : mode === 'qfq' ? '前复权' : mode === 'hfq' ? '后复权' : '不复权'
    const label = period === '1d' ? '日 K' : period === '1w' ? '周 K' : '月 K'
    const base = {
      dates: rows.map((r) => r.date), close: rows.map((r) => r.c),
      open: ohlc ? rows.map((r) => r.o ?? r.c) : null, high: ohlc ? rows.map((r) => r.h ?? r.c) : null, low: ohlc ? rows.map((r) => r.l ?? r.c) : null,
      volume: ohlc ? rows.map((r) => r.v) : null, amount: data.kind !== 'index' && rows.some((r) => r.a != null) ? rows.map((r) => r.a ?? null) : null,
      prevClose: pcs ? rows.map((r) => r.pc ?? null) : null,
      currency: data.kind === 'index' ? undefined : '元', closeOnly: ohlc ? closeOnlyFlags(rows) : undefined, markers, tradeFocus: period === '1d' ? tradeFocus : undefined,
      ...dailyCaption(data.kind === 'index' ? `${label}（指数）` : `${label}（${modeText}）`, defer, !!live && data.kind !== 'index'), digits: priceDigits(data.kind),
      priceLevels: mode !== 'hfq' && levels?.length ? levels : undefined,
    }
    return data.kind === 'ofund' ? { ...base, lines: [] } : withTechnicalIndicators(base, technical, period === '1d' ? benchmark : undefined)
  }, [data, mode, live, period, fills, news, situations, tradeFocus, technical, benchmark, chartTheme, levels])
  if (!kline && isBeijingShare(sec.code)) return <Message><NoBeijingDaily /></Message>
  if (!kline) return <Message>本地还没有这只证券的日线（首次打开会自动向行情源补齐）。</Message>
  return (
    <div className="wchart">
      <LwcKline data={kline} height={0} fill seriesKey={`${data.kind}:${data.code}:${period}:${mode}:${tradeFocus ? `${tradeFocus.from}:${tradeFocus.to}` : ''}`}
        onReachLeft={period === '1d' ? onReachLeft : undefined} loadingMore={loadingMore}
        onVisibleRange={period === '1d' ? onVisibleRange : undefined} onCrosshairDate={period === '1d' ? onCrosshairDate : undefined}
        onBarActivate={period === '1d' && data.kind !== 'ofund' ? onOpenDay : undefined} />
    </div>
  )
}

// ---------------- 周期栏 + 图表 ----------------

export function ChartPanel(props: {
  compareSources: SecRef[]
  overlay?: React.ReactNode
  sec: Sec
  realtime: boolean
  period: WatchPeriod
  periods: WatchPeriod[]
  onPeriod: (p: WatchPeriod) => void
  data: SecuritySeries | null
  mode: AdjustMode
  onMode: (m: AdjustMode) => void
  fills: Fill[]
  news: NewsItem[]
  situations?: StockSituations | null
  tradeFocus?: KlineTradeFocus
  onReachLeft?: () => void
  loadingMore?: boolean
  onVisibleRange?: (range: { from: string; to: string } | null) => void
  onCrosshairDate?: (date: string | null) => void
  dataError: string
  /** v7-W7：当前账户里这只证券的每股成本（没有持仓为 null）与价格告警列表（没读到为 null）。 */
  cost?: { avg: number } | null
  alerts?: PriceAlert[] | null
}) {
  const { sec, period, periods, data } = props
  const [technical, setTechnical] = useTechnicalSettings()
  const [riskLines, setRiskLines] = useState(() => readStorage(RISK_LINES_KEY) === '1')
  const riskEligible = period === '1d' && (sec.kind === 'stock' || sec.kind === 'fund') && props.mode !== 'hfq'
  const readbar = useReadbar(sec.kind, sec.code, riskLines && riskEligible)
  const levels = useMemo(() => (riskLines && riskEligible ? riskLevels(readbar.data?.risk) : []), [riskLines, riskEligible, readbar.data])
  const toggleRiskLines = () => setRiskLines((on) => { writeStorage(RISK_LINES_KEY, on ? '0' : '1'); return !on })
  // v7-W7（方案 5.2）：持仓成本线、价格告警线默认都画，工具栏里各一个开关（只在有持仓 / 有告警时出现），状态记在本地。
  const [costOn, setCostOn] = useState(() => readStorage(COST_LINE_KEY) !== '0')
  const [alertOn, setAlertOn] = useState(() => readStorage(ALERT_LINE_KEY) !== '0')
  const toggleCost = () => setCostOn((on) => { writeStorage(COST_LINE_KEY, on ? '0' : '1'); return !on })
  const toggleAlert = () => setAlertOn((on) => { writeStorage(ALERT_LINE_KEY, on ? '0' : '1'); return !on })
  const livePrice = useQuoteSnap(props.realtime ? quoteKey(sec.kind, sec.ecode) : null)?.price ?? 0
  const refPrice = livePrice > 0 ? livePrice : data?.close.at(-1) ?? 0
  const digits = priceDigits(sec.kind)
  const tradable = sec.kind === 'stock' || sec.kind === 'fund'
  const avg = tradable ? props.cost?.avg ?? 0 : 0
  const costLv = useMemo(() => (avg > 0 ? costLevel(avg, refPrice, digits) : null), [avg, refPrice, digits])
  const alertLv = useMemo(() => (tradable ? alertLevels(props.alerts, sec.kind, sec.code, digits) : []), [tradable, props.alerts, sec.kind, sec.code, digits])
  // 后复权的价格与真实价位不在同一刻度，和风险线一样不画。
  const decisionEligible = !(isDailyPeriod(period) && props.mode === 'hfq')
  // 按内容稳定下来：现价每跳一次 costLv 是新对象，但标签只到 0.1%，内容没变时不让分钟 K 与分时重算。
  const decisionKey = JSON.stringify(decisionEligible ? [...(costOn && costLv ? [costLv] : []), ...(alertOn ? alertLv : [])] : [])
  const decision = useMemo(() => JSON.parse(decisionKey) as PriceLevel[], [decisionKey])
  const dailyLevels = useMemo(() => [...levels, ...decision], [levels, decision])
  const [benchmark, setBenchmark] = useState<{ from: string; closes: Record<string, number> } | null>(null)
  const compareFrom = technical.relative && period === '1d' && data && data.kind !== 'ofund' && !(data.kind === 'index' && data.code === '000300') ? data.dates[0] : undefined
  useEffect(() => {
    if (!compareFrom) return
    let alive = true
    api.indicesHistory(['000300'], compareFrom).then(({ series }) => {
      if (alive && series['000300']) setBenchmark({ from: compareFrom, closes: series['000300'] })
    }, () => {})
    return () => { alive = false }
  }, [compareFrom])
  const showAdjust = isDailyPeriod(period) && data && data.kind !== 'index'
  // 日 K 双击某一根：弹出这一天的分时卡片；当天直接切到“分时”页（实时分时）。换标的、换周期时关掉。
  const [dayCard, setDayCard] = useState<{ date: string; at: { x: number; y: number } } | null>(null)
  const [rangeOn, setRangeOn] = useState(false)
  const closeRange = useCallback(() => setRangeOn(false), [])
  useEffect(() => { setDayCard(null); setRangeOn(false) }, [sec.kind, sec.code, period])
  const { onPeriod } = props
  const hasTs = periods.includes('ts')
  const openDay = useCallback((date: string, at: { x: number; y: number }) => {
    if (date >= cnToday() && hasTs) { onPeriod('ts'); return }
    setDayCard({ date, at })
  }, [hasTs, onPeriod])
  const loadDay = useCallback((date: string, signal: AbortSignal) => api.securityMinuteDay(sec.kind, sec.ecode, date, signal), [sec.kind, sec.ecode])
  let body: React.ReactNode
  if (period === 'ts') body = <TimeSharePanel key={sec.ecode} sec={sec} levels={decision} sources={props.compareSources} closeRange={rangeOn ? closeRange : undefined} />
  else if (period === '5d') body = <FiveDayPanel key={sec.ecode} sec={sec} daily={data} levels={decision} closeRange={rangeOn ? closeRange : undefined} />
  else if (isMinutePeriod(period)) body = <MinuteKlinePanel key={`${sec.ecode}:${period}`} sec={sec} period={period} technical={technical} levels={decision} />
  else if (!data) body = <Message>{props.dataError ? `日线加载失败：${props.dataError}` : '正在加载日线…'}</Message>
  else body = <DailyKlinePanel sec={sec} period={period} data={data} mode={props.mode} technical={technical} fills={props.fills} news={props.news} situations={props.situations}
    tradeFocus={props.tradeFocus} benchmark={compareFrom && benchmark?.from === compareFrom ? benchmark.closes : undefined}
    onReachLeft={props.onReachLeft} loadingMore={props.loadingMore} onVisibleRange={props.onVisibleRange} onCrosshairDate={props.onCrosshairDate} realtime={props.realtime} levels={dailyLevels}
    onOpenDay={openDay} />
  return (
    <>
      <div className="wtools" data-ux-block="chart-tools">
        <div className="seg" role="tablist" aria-label="图表周期" title="F5 在分时与 K 线之间切换；[ ] 往短 / 往长切周期；↑↓ 或 PageUp / PageDown 切换自选；直接敲代码或拼音打开搜索">
          {PERIODS.filter((p) => periods.includes(p.id)).map((p) => (
            <button key={p.id} type="button" role="tab" aria-selected={p.id === period} className={p.id === period ? 'on' : ''} onClick={() => props.onPeriod(p.id)}>{p.label}</button>
          ))}
        </div>
        {period !== 'ts' && period !== '5d' && data?.kind !== 'ofund' && <TechnicalControls settings={technical} onChange={setTechnical} relative={period === '1d' && !(data?.kind === 'index' && data?.code === '000300')} />}
        {showAdjust && (
          <select aria-label="复权方式" value={props.mode} onChange={(e) => props.onMode(e.target.value as AdjustMode)}>
            {(data.kind === 'ofund' ? [['qfq', '累计净值'], ['none', '单位净值']] : [['qfq', '前复权'], ['hfq', '后复权'], ['none', '不复权']]).map(([id, label]) => (
              <option key={id} value={id}>{label}</option>
            ))}
          </select>
        )}
        {period === '1d' && (sec.kind === 'stock' || sec.kind === 'fund') && (
          <button type="button" className={`wtool-btn ${riskLines && riskEligible ? 'on' : ''}`} aria-pressed={riskLines} disabled={props.mode === 'hfq'}
            title={props.mode === 'hfq' ? '后复权价与真实价位不在同一刻度，切到前复权或不复权后再画风险线' : '在日 K 上画风险地图的入场、止损与两个目标价位'} onClick={toggleRiskLines}>风险线</button>
        )}
        {(period === 'ts' || period === '5d') && (
          <button type="button" className={`wtool-btn ${rangeOn ? 'on' : ''}`} aria-pressed={rangeOn}
            title="点图选起点和终点，左右键微调，Esc 退出" onClick={() => setRangeOn(on => !on)}>量区间</button>
        )}
        {costLv && (
          <button type="button" className={`wtool-btn ${costOn && decisionEligible ? 'on' : ''}`} aria-pressed={costOn} disabled={!decisionEligible} data-line-toggle="cost"
            title={decisionEligible ? `模拟盘账户里的持仓成本（成本合计 ÷ 数量，含买入费用）：${costLv.title}` : '后复权价与真实价位不在同一刻度，切到前复权或不复权后再画成本线'} onClick={toggleCost}>成本线</button>
        )}
        {alertLv.length > 0 && (
          <button type="button" className={`wtool-btn ${alertOn && decisionEligible ? 'on' : ''}`} aria-pressed={alertOn} disabled={!decisionEligible} data-line-toggle="alert"
            title={decisionEligible ? `启用中的价格告警：${alertLv.map((l) => l.title).join('、')}` : '后复权价与真实价位不在同一刻度，切到前复权或不复权后再画告警线'} onClick={toggleAlert}>告警线</button>
        )}
      </div>
      {props.tradeFocus && period === '1d' && (
        <div className="qnote">策略交易区间 <span className="mono">{props.tradeFocus.from} 至 {props.tradeFocus.to}</span>（{props.tradeFocus.open ? '回测期末仍持有' : '首次买入至清仓'}）</div>
      )}
      {props.overlay}
      {body}
      {dayCard && data && period === '1d' && (
        <DayMinuteCard key={`${sec.kind}:${sec.code}`} title={`${sec.name || sec.code} ${sec.code}`} date={dayCard.date} at={dayCard.at} dates={data.dates}
          digits={digits} load={loadDay} levels={decision} onDate={(date) => setDayCard((c) => (c ? { ...c, date } : c))} onClose={() => setDayCard(null)}
          onLive={hasTs ? () => onPeriod('ts') : undefined} />
      )}
    </>
  )
}

/** 北京时间的今天（YYYY-MM-DD）：日 K 上双击今天这根时直接切到实时分时。 */
function cnToday(): string {
  return new Date(Date.now() + 8 * 3600_000).toISOString().slice(0, 10)
}
