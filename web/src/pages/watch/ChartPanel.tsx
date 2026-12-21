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
import { newsMarkerDate } from '../../newsLogic'
import { useToast } from '../../ui/Feedback'
import { useBarFeed, useMinuteFeed } from './feeds'
import {
  aggregateDaily, applyBarEvent, closeOnlyFlags, daysFromMinuteBars, mergeBars, prevCloseColumn, withLiveDaily,
  type BarEvent, type DailyRow, type LiveBar,
} from './liveModel'
import { PERIODS, isDailyPeriod, isMinutePeriod, priceDigits, type WatchPeriod } from './watchModel'
import { readStorage, writeStorage } from '../../safeStorage'
import { riskLevels, type PriceLevel } from './planModel'
import { useReadbar } from './RiskMapCard'
import type { StockSituations } from '../../api/types'
import { stockSituationMarkers } from '../today/situationsModel'

export type AdjustMode = 'qfq' | 'hfq' | 'none'
export type Fill = { side: 'buy' | 'sell'; fillDate: string; fillPrice: number; qty: number; accountName: string }

type Sec = { kind: string; code: string; ecode: string; name: string }

const Message = ({ children }: { children: React.ReactNode }) => <div className="wchart"><div className="wchart-box"><div className="wchart-msg">{children}</div></div></div>

// ---------------- 分时 ----------------

function TimeSharePanel({ sec, preCloseHint }: { sec: Sec; preCloseHint: number }) {
  const { state, error, loading } = useMinuteFeed(sec.kind, sec.ecode, true)
  const snap = useQuoteSnap(quoteKey(sec.kind, sec.ecode))
  const date = state?.date || snap?.date || ''
  const pre = state?.preClose || snap?.preClose || preCloseHint
  const days = useMemo<TsDay[]>(() => (date ? [{ date, preClose: pre, points: state?.points ?? [] }] : []), [date, pre, state])
  if (!days.length) {
    if (loading) return <Message>正在取当日分时…</Message>
    return <Message>{error ? `分时暂时取不到：${error}。推送恢复后自动补上。` : '还没有当日分时数据（开盘后第一笔成交出现）。'}</Message>
  }
  return <TimeShareChart days={days} basePreClose={pre} digits={priceDigits(sec.kind)} avgNote={state?.synthetic ? '分时由快照合成，校准后更新' : undefined} />
}

// ---------------- 五日 ----------------

function FiveDayPanel({ sec, daily }: { sec: Sec; daily: SecuritySeries | null }) {
  const [bars, setBars] = useState<{ label: string; c: number; v: number }[] | null>(null)
  const [error, setError] = useState('')
  const { state } = useMinuteFeed(sec.kind, sec.ecode, true)
  useEffect(() => {
    let alive = true
    setBars(null)
    setError('')
    // 五日约 1200 根 1 分钟 K：分 3 页取（每页 ≤400）
    Promise.all([0, 400, 800].map((off) => api.securityIntraday(sec.kind, sec.code, '1m', off, 400).catch(() => null))).then((pages) => {
      if (!alive) return
      const all = pages.flatMap((p) => p?.bars ?? [])
      if (!all.length) setError('1 分钟 K 线暂时取不到')
      const seen = new Set<number>()
      setBars(all.filter((b) => (seen.has(b.t) ? false : (seen.add(b.t), true))).sort((a, b) => a.t - b.t))
    })
    return () => { alive = false }
  }, [sec.kind, sec.code])
  const days = useMemo(() => {
    if (!bars) return []
    const closeBefore = (date: string) => {
      if (!daily) return 0
      const i = daily.dates.findIndex((d) => d >= date)
      return i > 0 ? daily.close[i - 1] : 0
    }
    const out: TsDay[] = daysFromMinuteBars(bars, closeBefore, 5)
    // 今天用实时分时替换（更及时，且带真实均价）
    if (state && state.points.length) {
      const idx = out.findIndex((d) => d.date === state.date)
      const today: TsDay = { date: state.date, preClose: state.preClose || out[idx - 1]?.points.at(-1)?.price || 0, points: state.points }
      if (idx >= 0) out[idx] = today
      else if (!out.length || state.date > out[out.length - 1].date) { out.push(today); if (out.length > 5) out.shift() }
    }
    return out
  }, [bars, daily, state])
  if (!bars) return <Message>正在取五日分时…</Message>
  if (!days.length) return <Message>{error || '没有最近 5 个交易日的分钟数据'}</Message>
  return <TimeShareChart days={days} basePreClose={days[0].preClose} digits={priceDigits(sec.kind)} avgNote="前几日均价按分钟收盘价估算" />
}

// ---------------- 分钟 K ----------------

const MINUTE_LABEL: Record<string, string> = { '1m': '1 分钟', '5m': '5 分钟', '15m': '15 分钟', '30m': '30 分钟', '60m': '60 分钟' }

function MinuteKlinePanel({ sec, period, technical }: { sec: Sec; period: '1m' | '5m' | '15m' | '30m' | '60m'; technical: ReturnType<typeof useTechnicalSettings>[0] }) {
  const toast = useToast()
  const chartTheme = useChartTheme()
  const [bars, setBars] = useState<LiveBar[]>([])
  const [state, setState] = useState<'loading' | 'ready' | 'error'>('loading')
  const [error, setError] = useState('')
  const [loadingMore, setLoadingMore] = useState(false)
  const req = useRef(0)
  const paging = useRef({ next: 0, hasMore: false, busy: false, retryAt: 0 })
  const pending = useRef<BarEvent[]>([])
  useEffect(() => {
    const id = ++req.current
    setBars([])
    setState('loading')
    setError('')
    pending.current = []
    paging.current = { next: 0, hasMore: false, busy: false, retryAt: 0 }
    api.securityIntraday(sec.kind, sec.code, period, 0, 320).then((r) => {
      if (id !== req.current) return
      paging.current.next = r.nextOffset
      paging.current.hasMore = r.hasMore
      let out: LiveBar[] = r.bars
      for (const ev of pending.current) out = applyBarEvent(out, ev).bars // 历史回来之前到达的推送
      pending.current = []
      setBars(out)
      setState('ready')
    }, (e: Error) => {
      if (id !== req.current) return
      setError(e.message)
      setState('error')
    })
  }, [sec.kind, sec.code, period])
  const ready = state === 'ready'
  const onEvent = useCallback((ev: BarEvent) => {
    if (!ready) { pending.current.push(ev); return }
    setBars((prev) => applyBarEvent(prev, ev).bars)
  }, [ready])
  const refreshTail = useCallback(async () => {
    const id = req.current
    const r = await api.securityIntraday(sec.kind, sec.code, period, 0, 5).catch(() => null)
    if (r && id === req.current) setBars((prev) => mergeBars(prev, r.bars))
  }, [sec.kind, sec.code, period])
  useBarFeed(sec.kind, sec.ecode, period, true, onEvent, refreshTail, refreshTail)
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
      title: `${MINUTE_LABEL[period]} K 线`, liveNote: '当前这根实时', digits: priceDigits(sec.kind), currency: sec.kind === 'index' ? undefined : '元',
    }, technical)
  }, [bars, technical, period, sec.kind, chartTheme])
  if (state === 'loading') return <Message>正在取 {MINUTE_LABEL[period]} K 线…</Message>
  if (state === 'error') return <Message>{MINUTE_LABEL[period]} K 线暂时取不到：{error}</Message>
  if (!data) return <Message>还没有 {MINUTE_LABEL[period]} K 线</Message>
  return <div className="wchart"><LwcKline data={data} height={0} seriesKey={`${sec.kind}:${sec.code}:${period}`} onReachLeft={loadOlder} loadingMore={loadingMore} fill /></div>
}

// ---------------- 日 / 周 / 月 K ----------------

const RISK_LINES_KEY = 'mt-watch-risk-lines'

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
  /** 风险地图价位线（只在日 K、非后复权时画）。 */
  levels?: PriceLevel[]
}

function adjustedPrices(data: SecuritySeries, mode: AdjustMode): number[] {
  if (data.kind === 'ofund') return mode === 'none' ? data.close : data.adjusted
  if (mode === 'none') return data.close
  if (mode === 'hfq') return data.adjusted
  const n = data.adjusted.length
  const k = n > 0 && data.adjusted[n - 1] > 0 ? data.close[n - 1] / data.adjusted[n - 1] : 1
  return data.adjusted.map((x) => x * k)
}

function DailyKlinePanel({ sec, period, data, mode, technical, fills, news, situations, tradeFocus, benchmark, onReachLeft, loadingMore, onVisibleRange, onCrosshairDate, realtime, levels }: DailyProps) {
  const chartTheme = useChartTheme()
  const snap = useQuoteSnap(realtime ? quoteKey(sec.kind, sec.ecode) : null)
  const [barLive, setBarLive] = useState<LiveBar | null>(null)
  useEffect(() => { setBarLive(null) }, [sec.kind, sec.ecode])
  // 当前这根日 K：优先用引擎合成的日 K（含真实成交量），没有时用快照的开高低收
  useBarFeed(sec.kind, sec.ecode, '1d', realtime, useCallback((ev: BarEvent) => setBarLive(ev.bar), []))
  const live = useMemo(() => {
    if (!snap || !(snap.price > 0) || !snap.date) return null
    const lastDate = data.dates[data.dates.length - 1] ?? ''
    if (!(snap.date > lastDate || (snap.date === lastDate && snap.trading))) return null
    if (barLive && barLive.label === snap.date) return { date: snap.date, o: barLive.o, h: barLive.h, l: barLive.l, c: snap.price, v: Math.max(barLive.v, snap.volume), a: snap.amount, pc: snap.preClose }
    return { date: snap.date, o: snap.open, h: snap.high, l: snap.low, c: snap.price, v: snap.volume, a: snap.amount, pc: snap.preClose }
  }, [snap, barLive, data.dates])
  const kline = useMemo<KlineData | null>(() => {
    void chartTheme
    if (!data.dates.length) return null
    const prices = adjustedPrices(data, mode)
    const hasK = !!data.high
    const scale = (xs: (number | null)[] | undefined) => (hasK && xs ? xs.map((x, i) => (x === null ? null : (x * prices[i]) / data.close[i])) : null)
    const o = scale(data.open), h = scale(data.high), l = scale(data.low)
    // 前收按复权因子折算（不复权口径下除权除息日不会算出不存在的跌幅）；场外基金的累计净值不是乘法复权，不给，退回上一根收盘。
    const pcs = data.kind === 'ofund' ? null : prevCloseColumn(prices, data.adjusted)
    let rows: DailyRow[] = data.dates.map((date, i) => ({ date, o: o?.[i] ?? null, h: h?.[i] ?? null, l: l?.[i] ?? null, c: prices[i], v: hasK ? data.volume?.[i] ?? null : null, a: data.amount?.[i] ?? null, ...(pcs ? { pc: pcs[i] } : {}) }))
    const n = data.close.length
    const ratio = mode === 'hfq' && n > 0 && data.close[n - 1] > 0 ? prices[n - 1] / data.close[n - 1] : 1
    if (live && data.kind !== 'ofund') rows = withLiveDaily(rows, live, ratio)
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
      title: data.kind === 'index' ? `${label}（指数）` : `${label}（${modeText}）`, liveNote: live && data.kind !== 'index' ? '当前这根实时' : undefined, digits: priceDigits(data.kind),
      priceLevels: period === '1d' && mode !== 'hfq' && levels?.length ? levels : undefined,
    }
    return data.kind === 'ofund' ? { ...base, lines: [] } : withTechnicalIndicators(base, technical, period === '1d' ? benchmark : undefined)
  }, [data, mode, live, period, fills, news, situations, tradeFocus, technical, benchmark, chartTheme, levels])
  if (!kline) return <Message>本地还没有这只证券的日线（首次打开会自动向行情源补齐）。</Message>
  return (
    <div className="wchart">
      <LwcKline data={kline} height={0} fill seriesKey={`${data.kind}:${data.code}:${period}:${mode}:${tradeFocus ? `${tradeFocus.from}:${tradeFocus.to}` : ''}`}
        onReachLeft={period === '1d' ? onReachLeft : undefined} loadingMore={loadingMore}
        onVisibleRange={period === '1d' ? onVisibleRange : undefined} onCrosshairDate={period === '1d' ? onCrosshairDate : undefined} />
    </div>
  )
}

// ---------------- 周期栏 + 图表 ----------------

export function ChartPanel(props: {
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
}) {
  const { sec, period, periods, data } = props
  const [technical, setTechnical] = useTechnicalSettings()
  const [riskLines, setRiskLines] = useState(() => readStorage(RISK_LINES_KEY) === '1')
  const riskEligible = period === '1d' && (sec.kind === 'stock' || sec.kind === 'fund') && props.mode !== 'hfq'
  const readbar = useReadbar(sec.kind, sec.code, riskLines && riskEligible)
  const levels = useMemo(() => (riskLines && riskEligible ? riskLevels(readbar.data?.risk) : []), [riskLines, riskEligible, readbar.data])
  const toggleRiskLines = () => setRiskLines((on) => { writeStorage(RISK_LINES_KEY, on ? '0' : '1'); return !on })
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
  const preCloseHint = data && data.close.length > 1 ? data.close[data.close.length - 1] : 0
  const showAdjust = isDailyPeriod(period) && data && data.kind !== 'index'
  let body: React.ReactNode
  if (period === 'ts') body = <TimeSharePanel sec={sec} preCloseHint={preCloseHint} />
  else if (period === '5d') body = <FiveDayPanel sec={sec} daily={data} />
  else if (isMinutePeriod(period)) body = <MinuteKlinePanel sec={sec} period={period} technical={technical} />
  else if (!data) body = <Message>{props.dataError ? `日线加载失败：${props.dataError}` : '正在加载日线…'}</Message>
  else body = <DailyKlinePanel sec={sec} period={period} data={data} mode={props.mode} technical={technical} fills={props.fills} news={props.news} situations={props.situations}
    tradeFocus={props.tradeFocus} benchmark={compareFrom && benchmark?.from === compareFrom ? benchmark.closes : undefined}
    onReachLeft={props.onReachLeft} loadingMore={props.loadingMore} onVisibleRange={props.onVisibleRange} onCrosshairDate={props.onCrosshairDate} realtime={props.realtime} levels={levels} />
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
      </div>
      {props.tradeFocus && period === '1d' && (
        <div className="qnote">策略交易区间 <span className="mono">{props.tradeFocus.from} 至 {props.tradeFocus.to}</span>（{props.tradeFocus.open ? '回测期末仍持有' : '首次买入至清仓'}）</div>
      )}
      {body}
    </>
  )
}
