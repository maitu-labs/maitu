// v5 W4：美股页中间的图表（分时 1 分 / 5 分五日 / 日 K），从原看盘页美股视图（pages/watch/USWatchView）迁来，取数与口径不变：
// 分钟 K 按北京时间显示、悬停附美东时间，盘中每 30 秒补拉、最后一根随实时报价更新；日 K 日期是美东当地日期、按拆股前复权。
// D 包的修复保留：1 分钟线整段（最多 390 根）显示，不按默认的最近 250 根截掉开盘后的部分。
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { api, type USDaily, type USIntraday, type USQuote } from '../../api'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { canReplaceDaily, rollDay, type SeenDay } from '../../kline/dailyReload'
import { alertAxisDigits } from '../../kline/alertLevels'
import LwcKline from '../../kline/LwcKline'
import type { KlineData } from '../../kline/kline'
import { withTechnicalIndicators, type useTechnicalSettings } from '../../kline/TechnicalControls'
import { bjEtLabel, keepQueuedMinutes, MAX_US_RETRIES, minutePollDue, mergeQuoteIntoBars, mergeQuoteIntoDaily, usDigits, usIntradayPollMs, type USBar } from '../watch/usWatchModel'
import type { USLoad } from './usInitial'
import { useUSDayMinute } from './USDayMinute'

const NO_DATES: readonly string[] = []

export type USPeriod = '1m' | '5m' | '1d'
export const US_PERIODS: { id: USPeriod; label: string }[] = [{ id: '1m', label: '分时（1 分）' }, { id: '5m', label: '5 分（五日）' }, { id: '1d', label: '日 K' }]
export const parseUSPeriod = (v: string | null): USPeriod => (v === '5m' || v === '1d' ? v : '1m')

type ChartProps = { onReady: () => void; priceLevels?: KlineData['priceLevels']; load: USLoad; code: string; quote: USQuote | null; technical: ReturnType<typeof useTechnicalSettings>[0]; palette: 'cn' | 'us' }

const Message = ({ children }: { children: ReactNode }) => <div className="us-chart"><div className="us-chart-msg" role="status">{children}</div></div>

export function USChart({ period, trading, ...props }: ChartProps & { period: USPeriod; trading: boolean }) {
  return period === '1d' ? <USDailyChart {...props} /> : <USIntradayChart key={props.code + period} {...props} period={period} trading={trading} />
}

function USIntradayChart({ load: initial, code, period, quote, trading, technical, palette, priceLevels, onReady }: ChartProps & { period: '1m' | '5m'; trading: boolean }) {
  const [res, setRes] = useState<USIntraday | null>(null)
  const [error, setError] = useState('')
  const controller = useRef<AbortController | null>(null)
  const [queueCount, setQueueCount] = useState(0)
  const [retrying, setRetrying] = useState(false)
  const completed = useRef(Infinity)
  const load = useCallback((first: boolean, delay = 0) => {
    const signal = controller.current?.signal
    if (!signal || signal.aborted) return
    // 回到前台时尊重排队时间。手动重试跳过等待，也不能和正在取的请求重叠。
    if (!first && !minutePollDue(completed.current, delay, performance.now())) return
    completed.current = Infinity
    if (first) { setRes(null); setError('') }
    setRetrying(!first)
    const request = first ? initial.intraday(period) : api.usIntraday(code, period, signal)
    return request.then((r) => {
      if (signal.aborted) return
      completed.current = performance.now()
      setRetrying(false)
      if (r.retryAfterSec) setQueueCount(n => n + 1)
      setRes(prev => keepQueuedMinutes(prev, r))
      setError('')
    }, (e: Error) => {
      if (signal.aborted) return
      completed.current = performance.now()
      setRetrying(false)
      setError(e.message)
      setRes(prev => prev?.retryAfterSec ? { ...prev, retryAfterSec: undefined } : prev)
    })
  }, [code, period, initial])
  useEffect(() => {
    const ctrl = new AbortController()
    controller.current = ctrl
    void load(true)
    return () => ctrl.abort()
  }, [load])
  const interval = usIntradayPollMs(trading, res, queueCount)
  useVisibilityPoll(() => load(false, interval ?? 0), res || error ? interval : null)
  const periodMs = period === '1m' ? 60_000 : 300_000
  const bars = useMemo<USBar[]>(() => {
    if (!res || res.code !== code || res.period !== period) return []
    if (quote?.symbol !== code || quote.session !== 'regular' || quote.date < res.date) return res.bars
    if (quote.date > res.date) return []
    return mergeQuoteIntoBars(res.bars, quote, periodMs)
  }, [res, code, period, quote, periodMs])
  const data = useMemo<KlineData | null>(() => {
    if (!bars.length) return null
    const last = bars[bars.length - 1].c
    return withTechnicalIndicators({
      priceLevels,
      dates: bars.map((b) => bjEtLabel(b.t)), times: bars.map((b) => Math.floor(b.t / 1000)), tz: 28_800,
      open: bars.map((b) => b.o), high: bars.map((b) => b.h), low: bars.map((b) => b.l), close: bars.map((b) => b.c), volume: bars.map((b) => b.v),
      title: period === '1m' ? `1 分钟 K 线（美东 ${res?.date ?? ''}）` : '5 分钟 K 线（最近 5 个交易日）', liveNote: period === '1m' && trading ? '盘中更新' : undefined, digits: alertAxisDigits(usDigits(last), priceLevels), currency: '美元',
      // 1 分钟线只有当天一个常规时段（最多 390 根），整段显示，不按默认的最近 250 根截掉开盘后的部分。
      initialBars: period === '1m' ? bars.length : undefined,
    }, technical, undefined, palette)
  }, [bars, technical, palette, priceLevels, period, res?.date, trading])
  useEffect(() => { if ((res && (!res.retryAfterSec || queueCount > MAX_US_RETRIES)) || error) onReady() }, [res, error, onReady, queueCount])
  const retry = <button type="button" className="us-link-btn" onClick={() => void load(false)}>重试分时</button>
  if (error && !data) return <Message>{retrying ? '正在重试' : <>分钟 K 暂时取不到：{error}{!interval && retry}</>}</Message>
  if (!res) return <Message>正在取美股分钟 K…</Message>
  const waiting = !!res.retryAfterSec && (
    retrying ? '正在重试'
      : queueCount > MAX_US_RETRIES || !interval ? <>{interval ? '分时排队中' : '已暂停刷新'} {retry}</>
        : `分时正在排队，${interval / 1000} 秒后自动重试`
  )
  if (waiting && !data) return <Message>{waiting}</Message>
  if (!data) return <Message>这个时段还没有分钟 K。美股常规时段北京时间夏令时 21:30、冬令时 22:30 开盘。</Message>
  return <div className="us-chart">{waiting && <div className="text-xs" role="status">{waiting}</div>}<LwcKline data={data} height={0} seriesKey={`us:${code}:${period}`} palette={palette} fill /></div>
}

function USDailyChart({ load, code, quote, technical, palette, priceLevels, onReady }: ChartProps) {
  const [res, setRes] = useState<USDaily | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    let alive = true
    setRes(null)
    setError('')
    load.daily().then((r) => { if (alive) setRes(r) }, (e: Error) => { if (alive) setError(e.message) })
    return () => { alive = false }
  }, [load])
  // 报价换到新的一天：重取日线，页面开着过夜时才不会缺中间那根。第一次拿到报价日期不算。
  const quoteDay = quote?.date ?? ''
  const seenDay = useRef<SeenDay>({ key: '', day: '' })
  useEffect(() => {
    const { seen, rolled } = rollDay(seenDay.current, code, quoteDay)
    seenDay.current = seen
    if (!rolled) return
    let alive = true
    api.usDaily(code).then((r) => { if (alive) setRes((cur) => (cur?.code === code && !canReplaceDaily(cur, r, cur.dates[0] ?? '') ? cur : r)) }, () => {})
    return () => { alive = false }
  }, [code, quoteDay])
  const rows = useMemo(() => (res && res.code === code ? mergeQuoteIntoDaily(res, quote) : null), [res, code, quote])
  const data = useMemo<KlineData | null>(() => {
    if (!rows || !rows.dates.length) return null
    const last = rows.close[rows.close.length - 1]
    return withTechnicalIndicators({
      priceLevels,
      dates: rows.dates, open: rows.open, high: rows.high, low: rows.low, close: rows.close, volume: rows.volume,
      title: '日 K（按拆股前复权）', digits: alertAxisDigits(usDigits(last), priceLevels), currency: '美元',
    }, technical, undefined, palette)
  }, [rows, technical, palette, priceLevels])
  // 日 K 双击某一天：弹出那一天（美东）的分时卡片（useUSDayMinute，见 USDayMinute.tsx）。
  const day = useUSDayMinute(code, '', rows?.dates ?? NO_DATES, data?.digits ?? 2)
  useEffect(() => { if (res || error) onReady() }, [res, error, onReady])
  if (error) return <Message>日线暂时取不到：{error}</Message>
  if (!res) return <Message>正在取美股日线…</Message>
  if (!data) return <Message>还没有 {code} 的日线。{res.note ?? ''}</Message>
  return (
    <div className="us-chart">
      {/* 接口给的数据异常说明（补数失败、当天拆股对齐）：白名单第 1 条，就地一行 */}
      {res.note && <div className="us-chart-note" role="note">{res.note}</div>}
      <LwcKline data={data} height={0} seriesKey={`us:${code}:1d`} palette={palette} fill onBarActivate={day.open} />
      {day.card}
    </div>
  )
}
