// 日 K 双击弹出的“当天分时”浮动卡片：日期与星期、当天开高低收与涨跌、分时线、均价线（指数不画）、昨收基准线、成交量。
// 固定在点击处附近，可拖动标题栏移开；Esc、点卡片外或关闭按钮关闭（焦点还给打开前的元素）；← / → 切到前一天、后一天。
// 停牌、非交易日、超出可回溯范围时直接写原因，不画空图。
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react'
import { createPortal } from 'react-dom'
import { ChevronLeft, ChevronRight, X } from 'lucide-react'
import type { MinuteDayResp } from '../api/types'
import type { KlinePriceLevel } from '../kline/kline'
import TimeShareChart, { type TsDay, type TsSession } from './TimeShareChart'
import { baseAssetOf, cardPosition, minuteDayHeader, minuteDayNotes, minuteDayVolume, neighborDate, usSessionSlots, utcDaySlots, weekdayLabel } from './dayMinuteModel'
import './dayMinute.css'

const CRYPTO_SESSION: TsSession = { slots: utcDaySlots, tz: 8 * 3600 }
const CARD = { w: 620, h: 430 }
/** ← / → 连续换日时的防抖（毫秒）。 */
const NAV_DEBOUNCE_MS = 180

type Props = {
  /** 卡片标题（名称与代码）。 */
  title: string
  /** 加密交易对（BTCUSDT），用于成交量单位；A 股、美股不传。 */
  symbol?: string
  date: string
  /** 打开时的点击位置（视口坐标）。 */
  at: { x: number; y: number }
  /** K 线的全部日期（升序），← / → 在其中切换。 */
  dates: readonly string[]
  digits: number
  /** 取某天的分时；retry 为 true 表示用户点了“重试”（美股跳过“刚落空不重试”的冷却）。 */
  load: (date: string, signal: AbortSignal, retry?: boolean) => Promise<MinuteDayResp>
  onDate: (date: string) => void
  onClose: () => void
  /** 持仓成本线、价格告警线（与日 K 同一组；后复权时不传）。 */
  levels?: KlinePriceLevel[]
  /** 日期前的说明（美股写“美东”：卡片里的日期是美东日期）。 */
  datePrefix?: string
  /** 取数时的提示（美股：“正在依次尝试几台行情主站…”）；不传写“正在取某天的分时…”。 */
  loadingText?: string
  /** 当天（A 股）：切到“分时”页看实时分时。 */
  onLive?: () => void
}

type State = { date: string; data?: MinuteDayResp; error?: string }

export function DayMinuteCard({ title, symbol = '', date, at, dates, digits, load, onDate, onClose, levels, onLive, datePrefix, loadingText }: Props) {
  const ref = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState(() => cardPosition(at, CARD, { w: window.innerWidth, h: window.innerHeight }))
  const [state, setState] = useState<State>({ date })
  const [retry, setRetry] = useState(0)
  // 用户点了“重试”：下一次取数带 retry（只这一次，换日后照常）。
  const retryNext = useRef(false)
  const retryNow = () => { retryNext.current = true; setRetry((n) => n + 1) }
  const loadRef = useRef(load)
  loadRef.current = load
  const closeRef = useRef(onClose)
  closeRef.current = onClose

  // 打开时把焦点给卡片，关闭时还给打开前的元素（通常是 K 线图）。
  useLayoutEffect(() => {
    const prev = document.activeElement as HTMLElement | null
    ref.current?.focus({ preventScroll: true })
    return () => { if (prev && document.contains(prev)) prev.focus({ preventScroll: true }) }
  }, [])

  // 按实际尺寸再夹一次位置（窄屏时卡片比默认小）。
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    setPos(cardPosition(at, { w: el.offsetWidth, h: el.offsetHeight }, { w: window.innerWidth, h: window.innerHeight }))
  }, [at])

  // 打开时立刻取；之后按住 ← / → 连续换日时防抖，只取停下来的那一天。
  const loadedOnce = useRef(false)
  useEffect(() => {
    const ctrl = new AbortController()
    setState({ date })
    const force = retryNext.current
    retryNext.current = false
    const run = () => loadRef.current(date, ctrl.signal, force).then(
      (data) => { if (!ctrl.signal.aborted) setState({ date, data }) },
      (e: Error) => { if (!ctrl.signal.aborted) setState({ date, error: e.message || '取不到' }) },
    )
    const timer = window.setTimeout(run, loadedOnce.current ? NAV_DEBOUNCE_MS : 0)
    loadedOnce.current = true
    return () => { window.clearTimeout(timer); ctrl.abort() }
  }, [date, retry])

  // Esc 关闭；点卡片外关闭（双击另一根 K 线时先关后开）。
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') { e.stopPropagation(); closeRef.current() } }
    const onDown = (e: PointerEvent) => { if (ref.current && !ref.current.contains(e.target as Node)) closeRef.current() }
    document.addEventListener('keydown', onKey, true)
    document.addEventListener('pointerdown', onDown, true)
    return () => {
      document.removeEventListener('keydown', onKey, true)
      document.removeEventListener('pointerdown', onDown, true)
    }
  }, [])

  const prev = neighborDate(dates, date, -1)
  const next = neighborDate(dates, date, 1)
  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'ArrowLeft' && prev) { e.preventDefault(); e.stopPropagation(); onDate(prev) }
    else if (e.key === 'ArrowRight' && next) { e.preventDefault(); e.stopPropagation(); onDate(next) }
  }

  // 拖动标题栏移动卡片（按钮上按下不拖）。
  const drag = useRef<{ dx: number; dy: number; id: number } | null>(null)
  const onDragStart = (e: ReactPointerEvent<HTMLDivElement>) => {
    if ((e.target as HTMLElement).closest('button') || e.button !== 0) return
    drag.current = { dx: e.clientX - pos.left, dy: e.clientY - pos.top, id: e.pointerId }
    e.currentTarget.setPointerCapture(e.pointerId)
  }
  const onDragMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const d = drag.current
    if (!d || d.id !== e.pointerId) return
    const el = ref.current
    const w = el?.offsetWidth ?? CARD.w, h = el?.offsetHeight ?? CARD.h
    setPos({
      left: Math.min(Math.max(0, e.clientX - d.dx), Math.max(0, window.innerWidth - w)),
      top: Math.min(Math.max(0, e.clientY - d.dy), Math.max(0, window.innerHeight - h)),
    })
  }
  const onDragEnd = () => { drag.current = null }

  const data = state.date === date ? state.data : undefined
  const error = state.date === date ? state.error : undefined
  const baseAsset = symbol ? baseAssetOf(symbol) : ''
  const titleId = `dmcard-title-${date}`
  let body: React.ReactNode
  if (error) {
    body = <div className="dmcard-msg" role="alert">分时暂时取不到：{error}<button type="button" onClick={retryNow}>重试</button></div>
  } else if (!data) {
    body = <div className="dmcard-msg" role="status">{loadingText ?? `正在取 ${date} 的分时…`}</div>
  } else if (!data.available) {
    body = (
      <div className="dmcard-msg" role="status" data-dmcard-reason>
        <span>{data.reason || '这一天没有分时数据'}</span>
        {data.live && onLive && <button type="button" onClick={() => { onLive(); onClose() }}>去“分时”页</button>}
        {data.retryable && <button type="button" onClick={retryNow}>重试</button>}
      </div>
    )
  } else {
    body = <DayChart data={data} digits={digits} baseAsset={baseAsset} levels={levels} />
  }
  const stats = data?.available ? minuteDayHeader(data, digits, baseAsset) : []
  // 挂到 body 上：不受图表区 overflow 或 transform 影响，始终按视口定位。
  return createPortal(
    <div ref={ref} className="dmcard" role="dialog" aria-modal="false" aria-labelledby={titleId} tabIndex={-1} onKeyDown={onKeyDown}
      style={{ left: pos.left, top: pos.top }} data-dmcard data-date={date}>
      <div className="dmcard-head" onPointerDown={onDragStart} onPointerMove={onDragMove} onPointerUp={onDragEnd} onPointerCancel={onDragEnd}>
        <div className="dmcard-title" id={titleId}>
          <b>{title}</b>
          <span className="mono">{datePrefix ? `${datePrefix} ` : ''}{date} {weekdayLabel(date)}</span>
          <span className="muted">当天分时</span>
        </div>
        <button type="button" className="dmcard-btn" aria-label="前一天" title="前一天（←）" disabled={!prev} onClick={() => prev && onDate(prev)}><ChevronLeft className="h-4 w-4" /></button>
        <button type="button" className="dmcard-btn" aria-label="后一天" title="后一天（→）" disabled={!next} onClick={() => next && onDate(next)}><ChevronRight className="h-4 w-4" /></button>
        <button type="button" className="dmcard-btn" aria-label="关闭" title="关闭（Esc）" onClick={onClose}><X className="h-4 w-4" /></button>
      </div>
      {stats.length > 0 && (
        <div className="dmcard-stats" data-dmcard-stats>
          {stats.map((c) => <span key={c.label}>{c.label} <b className={c.tone || undefined} data-stat={c.label}>{c.value}</b></span>)}
          {data && data.preClose > 0 && <span>昨收 <b data-stat="昨收">{data.preClose.toFixed(digits)}</b></span>}
        </div>
      )}
      <div className="dmcard-body">{body}</div>
      {data?.available && <div className="dmcard-notes">{minuteDayNotes(data).join(' · ')}</div>}
    </div>,
    document.body,
  )
}

function DayChart({ data, digits, baseAsset, levels }: { data: MinuteDayResp; digits: number; baseAsset: string; levels?: KlinePriceLevel[] }) {
  const days = useMemo<TsDay[]>(() => [{ date: data.date, preClose: data.preClose, points: data.points }], [data])
  const volume = useMemo(() => minuteDayVolume(data, baseAsset), [data, baseAsset])
  // 加密：UTC 日 1440 槽、北京时间显示；美股：这一天常规时段的分钟槽、美东时间显示（提前收盘日 210 槽）。
  const session = useMemo<TsSession | undefined>(() => (data.session === 'utc24' ? CRYPTO_SESSION
    : data.session === 'us' ? { slots: () => usSessionSlots(data), tz: data.tzOffset ?? 0 } : undefined), [data])
  return (
    <TimeShareChart days={days} basePreClose={data.preClose} digits={digits} levels={data.market === 'cn' ? levels : undefined}
      session={session} volume={volume} isIndex={data.kind === 'index' || (data.market === 'us' && !data.hasAvg)}
      avgNote={data.market === 'crypto' ? '均价为 VWAP' : undefined} />
  )
}
