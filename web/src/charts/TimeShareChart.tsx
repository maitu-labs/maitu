// V10 分时图（方案 8.1 / 12.4）：价格线、均价线（黄）、昨收虚线、左轴价格、右轴相对昨收涨跌幅、下方成交量。
// 用 Lightweight Charts：先把全天 240 个分钟槽铺成空白点，分时线从左往右长；快照到达只用 series.update() 改变化的分钟，
// 换标的或换交易日才整体 setData。价格区间按昨收对称（左右两轴刻度一一对应）。
import { useEffect, useMemo, useRef, useState } from 'react'
import {
  ColorType, CrosshairMode, HistogramSeries, LineSeries, LineStyle, createChart,
  type IChartApi, type IPriceLine, type ISeriesApi, type MouseEventParams, type UTCTimestamp,
} from 'lightweight-charts'
import { useTheme } from '../theme'
import { Info } from 'lucide-react'
import { HoverTip } from '../ui/Term'
import { sessionSlots, symmetricSpan, type MinutePoint } from '../pages/watch/liveModel'
import { minuteChartDays } from './dayMinuteModel'
import { axisLabels } from '../kline/hoverOverlay'
import { infoBoxSide, timeShareRows, volText } from '../kline/hoverBar'
import { HoverInfoBox } from '../kline/HoverInfoBox'
import { levelEdges } from '../kline/levelEdges'
import type { KlinePriceLevel } from '../kline/kline'
import { extent, priceAxisTexts, volumeAxisTexts, widestNumber, widestStepped } from '../kline/hoverLayout'
import { reserveAxisWidth } from '../kline/axisWidth'
import { StableLegend, Widest } from '../kline/StableLegend'
import { frameCommitter } from '../kline/hoverCommit'
import { MinuteRange } from './MinuteRange'

export type TsDay = { date: string; preClose: number; points: MinutePoint[] }

type Props = {
  allowRange?: { synthetic?: boolean }
  /** 一天（分时）或多天（五日）；按日期升序。 */
  days: TsDay[]
  isIndex?: boolean
  /** 涨跌幅与昨收虚线的基准（分时为昨收；五日为第一天的昨收）。 */
  basePreClose: number
  digits: number
  /** 图例里对均价的说明（五日的均价按分钟收盘价估算）。 */
  avgNote?: string
  /** 成交量单位说明；默认按股换成手。 */
  className?: string
  /** v7-W7：水平价位线（持仓成本、价格告警）。超出价格区间时在主图边缘画箭头标签，不撑开区间。 */
  levels?: KlinePriceLevel[]
  /**
   * v7-W7：某个分钟槽（结束时刻，Unix 秒）的显示时刻；返回 null 用默认的结束时刻。
   * 用于“正在走的那一分钟写快照时刻”“开盘前写 09:25 撮合”（见 pages/watch/liveModel 的 liveSlotLabel）。
   */
  slotLabel?: (slotEnd: number) => string | null
  /**
   * 交易时段：每天的分钟槽（Unix 秒，UTC）与显示时区偏移（秒）。不传为 A 股 240 个分钟槽、北京时间；
   * 加密日 K 双击弹出的当天走势传 UTC 日 1440 个分钟槽（见 charts/dayMinuteModel）。
   */
  session?: TsSession
  /** 成交量的显示口径：柱高与读数 = vol × scale，单位 unit，图例写 label。不传为“量 … 手”（vol 为股）。 */
  volume?: TsVolume
}

export type TsSession = { slots: (date: string) => number[]; tz: number }
export type TsVolume = { scale: number; unit: string; label: string }

const CN_SESSION: TsSession = { slots: sessionSlots, tz: 8 * 3600 }
const CN_VOLUME: TsVolume = { scale: 0.01, unit: '手', label: '量' }
const css = (name: string) => getComputedStyle(document.documentElement).getPropertyValue(name).trim()
const pctText = (v: number) => `${v > 0 ? '+' : v < 0 ? '−' : ''}${Math.abs(v).toFixed(2)}%`

type Slot = { time: UTCTimestamp; p?: MinutePoint; prev: number }
type Legend = { label: string; price?: number; avg?: number; vol?: number; pct?: number }
type Hover = { side: 'left' | 'right'; leftW: number; rightW: number; compact: boolean }

/**
 * 图例每一项在这份数据里最长的写法（占位用）；还没有成交时只有时刻和“等待成交”。
 * 悬停到没有成交的分钟时写“等待成交”，比价格宽一点，但同时少了涨跌幅、均价和量，整行仍比占位短。
 */
function widestTexts(days: TsDay[], base: number, digits: number, scale: number, session: TsSession, slotLabel?: Props['slotLabel']) {
  const day = days.length > 1 ? '00-00 ' : ''
  const pts = days.flatMap((d) => d.points).filter((p) => p.price > 0)
  const prices = pts.map((p) => p.price), avgs = pts.map((p) => p.avg).filter((x) => x > 0)
  const e = extent(prices), last = days.at(-1)
  return {
    // slotLabel 只改最后一天的个别分钟（正在走的那一分钟带秒，开盘前写“09:25 撮合”），有才占位。
    labels: [`${day}00:00`, ...last ? session.slots(last.date).flatMap((t) => { const s = slotLabel?.(t); return s ? [`${day}${s}`] : [] }) : []],
    price: e ? widestNumber(prices, digits) : null,
    pct: e && base > 0 ? [e.min, e.max].map((x) => pctText((x / base - 1) * 100)) : null,
    avg: avgs.length ? widestNumber(avgs, digits) : null,
    vol: pts.length ? widestStepped(pts.map((p) => p.vol * scale), volText, [Number.MIN_VALUE, 100]) : null,
  }
}

/** 把若干天的分时展开成全部分钟槽（没有数据的槽为空白点）；prev 是上一分钟价格（量柱红绿用）。 */
function buildSlots(days: TsDay[], session: TsSession): Slot[] {
  const out: Slot[] = []
  for (const day of days) {
    const byI = new Map(day.points.map((p) => [p.i, p]))
    let prev = day.preClose
    for (const [i, t] of session.slots(day.date).entries()) {
      const p = byI.get(i)
      out.push({ time: (t + session.tz) as UTCTimestamp, p: p && p.price > 0 ? p : undefined, prev })
      if (p && p.price > 0) prev = p.price
    }
  }
  return out
}

const sig = (s: Slot) => (s.p ? `${s.p.price}|${s.p.avg}|${s.p.vol}|${s.prev}` : '')

export default function TimeShareChart({ allowRange, days: rawDays, isIndex = false, basePreClose, digits, avgNote, className = '', levels, slotLabel, session = CN_SESSION, volume = CN_VOLUME }: Props) {
  const days = useMemo(() => minuteChartDays(rawDays, isIndex), [rawDays, isIndex])
  const priceLabel = isIndex ? '点位' : '价格'
  const [measure, setMeasure] = useState<{ chart: IChartApi; host: HTMLElement } | null>(null)
  const tzRef = useRef(session.tz)
  tzRef.current = session.tz
  const box = useRef<HTMLDivElement>(null)
  const { theme } = useTheme()
  const chartRef = useRef<IChartApi | null>(null)
  const priceRef = useRef<ISeriesApi<'Line'> | null>(null)
  const avgRef = useRef<ISeriesApi<'Line'> | null>(null)
  const pctRef = useRef<ISeriesApi<'Line'> | null>(null)
  const volRef = useRef<ISeriesApi<'Histogram'> | null>(null)
  const baseLineRef = useRef<IPriceLine | null>(null)
  const renderedRef = useRef<{ key: string; sigs: string[] }>({ key: '', sigs: [] })
  const slotsRef = useRef<Slot[]>([])
  const spanRef = useRef(0.01)
  const baseRef = useRef(basePreClose)
  const hoverRef = useRef<number | null>(null)
  const multiDayRef = useRef(days.length > 1)
  multiDayRef.current = days.length > 1
  const slotLabelRef = useRef(slotLabel)
  slotLabelRef.current = slotLabel
  const [legend, setLegend] = useState<Legend | null>(null)
  // v7 K1：悬停（或触屏长按）时的信息框位置；null 表示没在悬停。均价另在左轴标出。
  const [hover, setHover] = useState<Hover | null>(null)
  const legendAt = (idx: number | null): Legend | null => {
    const slots = slotsRef.current
    let i = idx ?? -1
    if (i < 0) for (let k = slots.length - 1; k >= 0; k--) if (slots[k].p) { i = k; break }
    const s = slots[i]
    if (!s) return null
    const custom = slotLabelRef.current?.((s.time as number) - tzRef.current)
    const label = custom ? (days.length > 1 ? `${new Date((s.time as number) * 1000).toISOString().slice(5, 10)} ${custom}` : custom)
      : new Date((s.time as number) * 1000).toISOString().slice(days.length > 1 ? 5 : 11, 16).replace('T', ' ')
    if (!s.p) return { label }
    const base = baseRef.current
    return { label, price: s.p.price, avg: s.p.avg > 0 ? s.p.avg : undefined, vol: s.p.vol, pct: base > 0 ? (s.p.price / base - 1) * 100 : undefined }
  }
  const legendRef = useRef(legendAt)
  legendRef.current = legendAt

  // 1. 图表实例：主题变化时重建
  useEffect(() => {
    const el = box.current
    if (!el) return
    const ink = css('--ink-3'), grid = css('--chart-grid') || css('--line')
    const chart = createChart(el, {
      autoSize: true,
      layout: { background: { type: ColorType.Solid, color: 'transparent' }, textColor: ink, fontSize: 11, attributionLogo: false,
        panes: { separatorColor: grid, separatorHoverColor: grid } },
      grid: { vertLines: { color: grid, style: LineStyle.Dashed }, horzLines: { color: grid, style: LineStyle.Dashed } },
      // 十字线吸附在最近的线上（可能是均价线）；横线自带的轴标签关掉，改由悬停标签在左轴标分钟价与均价、右轴标涨跌幅。
      crosshair: { mode: CrosshairMode.Magnet, horzLine: { labelVisible: false } },
      leftPriceScale: { visible: true, borderColor: grid, scaleMargins: { top: 0.06, bottom: 0.04 } },
      rightPriceScale: { visible: true, borderColor: grid, scaleMargins: { top: 0.06, bottom: 0.04 } },
      timeScale: { borderColor: grid, timeVisible: true, secondsVisible: false, lockVisibleTimeRangeOnResize: true,
        // 图表库默认每个分钟槽至少 0.5 像素：五日 1200 个槽要 600 像素，手机上放不下，会只剩最近两天。放开后窄屏整段压缩显示。
        minBarSpacing: 0.05 },
      handleScroll: false,
      handleScale: false,
      // 十字线时间标签：分时只写“09:31”，五日写“12-18 09:31”（库默认的“21 12月 '26 09:31”太长，会盖住旁边的刻度）。
      // v7-W7：开盘前的竞价点、正在走的那一分钟按 slotLabel 写（不出现还没到的“09:31”“10:04”）。
      localization: { locale: 'zh-CN', timeFormatter: (t: unknown) => {
        if (typeof t !== 'number') return String(t)
        const custom = slotLabelRef.current?.(t - tzRef.current)
        const iso = new Date(t * 1000).toISOString()
        if (custom) return multiDayRef.current ? `${iso.slice(5, 10)} ${custom}` : custom
        return iso.slice(multiDayRef.current ? 5 : 11, 16).replace('T', ' ')
      } },
    })
    const range = (sign: 'price' | 'pct') => () => {
      const base = baseRef.current
      const span = spanRef.current
      if (!(base > 0)) return null
      return sign === 'price'
        ? { priceRange: { minValue: base * (1 - span), maxValue: base * (1 + span) } }
        : { priceRange: { minValue: -span * 100, maxValue: span * 100 } }
    }
    const priceFormat = { type: 'price' as const, precision: digits, minMove: 10 ** -digits }
    const price = chart.addSeries(LineSeries, { color: css('--accent'), lineWidth: 2, priceScaleId: 'left', priceFormat,
      priceLineVisible: false, lastValueVisible: true, autoscaleInfoProvider: range('price') }, 0)
    const avg = chart.addSeries(LineSeries, { color: css('--avg-line'), lineWidth: 1, priceScaleId: 'left', priceFormat,
      priceLineVisible: false, lastValueVisible: false, crosshairMarkerVisible: false, autoscaleInfoProvider: range('price') }, 0)
    const pct = chart.addSeries(LineSeries, { color: 'rgba(0,0,0,0)', lineWidth: 1, priceScaleId: 'right', lastValueVisible: false, priceLineVisible: false,
      crosshairMarkerVisible: false, autoscaleInfoProvider: range('pct'),
      priceFormat: { type: 'custom', minMove: 0.01, formatter: (v: number) => pctText(v) } }, 0)
    const vol = chart.addSeries(HistogramSeries, { priceFormat: { type: 'volume' }, priceLineVisible: false, lastValueVisible: false }, 1)
    // v7 K1：悬停时左轴标这一分钟的价格（蓝底）与均价（黄底），右轴标涨跌幅；靠得近时由库的标签对齐错开。
    const leftLabels = axisLabels(2)
    price.attachPrimitive(leftLabels)
    const rightLabels = axisLabels(1)
    pct.attachPrimitive(rightLabels)
    const accent = css('--accent'), avgColor = css('--avg-line')
    chart.panes()[0]?.setStretchFactor(3)
    chart.panes()[1]?.setStretchFactor(1)
    // 成交量副图顶部留边：最大量刻度不和价格最低刻度挤在分隔线两侧。
    chart.priceScale('right', 1).applyOptions({ scaleMargins: { top: 0.18, bottom: 0.02 } })
    chartRef.current = chart
    priceRef.current = price
    avgRef.current = avg
    pctRef.current = pct
    volRef.current = vol
    baseLineRef.current = null
    renderedRef.current = { key: '', sigs: [] }
    // 图例与浮窗一起、和画布上的十字线同一帧更新（见 hoverCommit）。
    const hoverCommit = frameCommitter<Hover | null>((next) => {
      setLegend(legendRef.current(hoverRef.current))
      setHover((prev) => (next && prev && prev.side === next.side && prev.leftW === next.leftW && prev.rightW === next.rightW && prev.compact === next.compact ? prev : next))
    })
    const onMove = (p: MouseEventParams) => {
      if (p.time === undefined) {
        hoverRef.current = null
        hoverCommit.push(null)
        leftLabels.set(null)
        rightLabels.set(null)
        return
      }
      const i = slotsRef.current.findIndex((s) => s.time === p.time)
      hoverRef.current = i >= 0 ? i : null
      const pt = i >= 0 ? slotsRef.current[i].p : undefined
      hoverCommit.push(pt && p.point ? { side: infoBoxSide(p.point.x, el.clientWidth), leftW: chart.priceScale('left').width() + 6, rightW: chart.priceScale('right').width() + 6, compact: el.clientHeight < 300 } : null)
      leftLabels.set(pt ? [{ price: pt.price, text: pt.price.toFixed(digits), color: accent }, ...(pt.avg > 0 ? [{ price: pt.avg, text: pt.avg.toFixed(digits), color: avgColor }] : [])] : null)
      const base = baseRef.current
      rightLabels.set(pt && base > 0 ? [{ price: (pt.price / base - 1) * 100, text: pctText((pt.price / base - 1) * 100), color: accent }] : null)
    }
    chart.subscribeCrosshairMove(onMove)
    setMeasure(null)
    return () => {
      hoverCommit.cancel()
      chart.unsubscribeCrosshairMove(onMove)
      chart.remove()
      chartRef.current = null
      priceRef.current = avgRef.current = pctRef.current = null
      volRef.current = null
    }
  }, [theme, digits])

  // 2. 数据：结构变化（换标的 / 换日期 / 换基准）整体 setData，否则只 update 变化的分钟
  useEffect(() => {
    const price = priceRef.current, avg = avgRef.current, pct = pctRef.current, vol = volRef.current
    if (!price || !avg || !pct || !vol) return
    const slots = buildSlots(days, session)
    slotsRef.current = slots
    baseRef.current = basePreClose
    spanRef.current = symmetricSpan(days.flatMap((d) => d.points), basePreClose)
    // 两侧价格轴按这份数据能出现的最宽标签定宽：左轴价格与均价，右轴涨跌幅和下面的成交量刻度；悬停标签出现时不再变宽。
    const chart = chartRef.current
    if (chart && basePreClose > 0) {
      const span = spanRef.current
      reserveAxisWidth(chart, 'left', priceAxisTexts({ min: basePreClose * (1 - span), max: basePreClose * (1 + span) }, digits, 0.1))
      const pctTexts = priceAxisTexts({ min: -span * 100, max: span * 100 }, 2, 0.1).flatMap((t) => [`+${t.replace('-', '')}%`, `−${t.replace('-', '')}%`])
      reserveAxisWidth(chart, 'right', [...pctTexts, ...volumeAxisTexts((extent(slots.map((s) => s.p?.vol))?.max ?? 0) * volume.scale, 0)])
    }
    const up = css('--cn-up'), down = css('--cn-down'), flat = css('--ink-3')
    const point = (s: Slot) => s.p
      ? {
          price: { time: s.time, value: s.p.price },
          avg: s.p.avg > 0 ? { time: s.time, value: s.p.avg } : { time: s.time },
          pct: basePreClose > 0 ? { time: s.time, value: (s.p.price / basePreClose - 1) * 100 } : { time: s.time },
          vol: { time: s.time, value: s.p.vol * volume.scale, color: s.p.price > s.prev ? up : s.p.price < s.prev ? down : flat },
        }
      : { price: { time: s.time }, avg: { time: s.time }, pct: { time: s.time }, vol: { time: s.time } }
    const key = `${days.map((d) => d.date).join(',')}|${basePreClose}|${theme}`
    const sigs = slots.map(sig)
    const prev = renderedRef.current
    const changed: number[] = []
    if (prev.key === key && prev.sigs.length === sigs.length) {
      for (let i = 0; i < sigs.length; i++) if (sigs[i] !== prev.sigs[i]) changed.push(i)
    }
    const full = prev.key !== key || prev.sigs.length !== sigs.length || changed.length > 30
    try {
      if (full) {
        const pts = slots.map(point)
        price.setData(pts.map((x) => x.price))
        avg.setData(pts.map((x) => x.avg))
        pct.setData(pts.map((x) => x.pct))
        vol.setData(pts.map((x) => x.vol))
      } else {
        for (const i of changed) {
          const x = point(slots[i])
          price.update(x.price, true)
          avg.update(x.avg, true)
          pct.update(x.pct, true)
          vol.update(x.vol, true)
        }
      }
    } catch {
      const pts = slots.map(point)
      price.setData(pts.map((x) => x.price))
      avg.setData(pts.map((x) => x.avg))
      pct.setData(pts.map((x) => x.pct))
      vol.setData(pts.map((x) => x.vol))
    }
    // 横轴固定为全部分钟槽（盘中实测发现：fixRightEdge 与 fitContent 都只按有值的点算右边界，
    // 开盘半小时的分时会被挤到最右侧一小段；改为显式把可见范围设成第一个到最后一个分钟槽）
    chartRef.current?.timeScale().setVisibleLogicalRange({ from: 0, to: Math.max(1, slots.length - 1) })
    // 图表库在标签变窄时不会自己收窄价格轴，要等下一次整体重排；不在这里排好，第一次悬停时轴宽会缩一下、整张图右移。
    chartRef.current?.applyOptions({})
    renderedRef.current = { key, sigs }
    if (baseLineRef.current) price.removePriceLine(baseLineRef.current)
    baseLineRef.current = basePreClose > 0
      ? price.createPriceLine({ price: basePreClose, color: css('--ink-3'), lineWidth: 1, lineStyle: LineStyle.Dashed, axisLabelVisible: true, title: days.length > 1 ? '基准' : '昨收' })
      : null
    setLegend(legendRef.current(hoverRef.current))
  }, [days, basePreClose, theme, digits, session, volume])

  // v7-W7：快照时刻变了（正在走的那一分钟的显示时刻跟着变）时刷新图例。
  // 画布上的十字线时间标签要图表自己重算才会变：快照先到、分钟数据晚到一两秒时，不催一下它会停在上一个时刻，和图例、浮窗对不上。
  useEffect(() => {
    setLegend(legendRef.current(hoverRef.current))
    priceRef.current?.applyOptions({})
  }, [slotLabel])

  // 3. v7-W7：持仓成本线、价格告警线（与数据更新分开；图表重建后重画）。超出价格区间的在主图边缘画箭头标签。
  const levelsKey = JSON.stringify(levels ?? [])
  useEffect(() => {
    const series = priceRef.current
    const list = JSON.parse(levelsKey) as KlinePriceLevel[]
    if (!series || !list.length) return
    const color: Record<KlinePriceLevel['tone'], string> = { entry: css('--ink-3'), stop: css('--warn'), target: css('--accent'), cost: css('--ink-2'), alert: css('--warn') }
    const lines = list.map((l) => series.createPriceLine({ price: l.price, color: color[l.tone], lineWidth: 1, lineStyle: l.tone === 'alert' ? LineStyle.LargeDashed : LineStyle.Dashed, axisLabelVisible: true, title: l.title }))
    const edges = levelEdges(css('--panel'))
    series.attachPrimitive(edges)
    edges.set(list.filter((l) => l.edgeText).map((l) => ({ price: l.price, text: l.edgeText!, color: color[l.tone] })))
    return () => {
      if (priceRef.current !== series) return // 图表已重建（换主题），线随旧图表一起没了
      for (const line of lines) series.removePriceLine(line)
      series.detachPrimitive(edges)
    }
  }, [levelsKey, theme, digits])

  const base = basePreClose
  const baseName = days.length > 1 ? '基准' : '昨收'
  const widest = useMemo(() => widestTexts(days, basePreClose, digits, volume.scale, session, slotLabel), [days, basePreClose, digits, volume.scale, session, slotLabel])
  const boxOn = !measure && !!hover && legend?.price !== undefined
  const icon = <Info className="h-3 w-3" role="img" aria-label="坐标轴说明" />
  return (
    <div className={`wchart ${className}`.trim()}>
      {measure ? <MinuteRange {...measure} days={days} digits={digits} volume={volume} synthetic={allowRange?.synthetic} slotLabel={slotLabel} close={() => setMeasure(null)} />
        : <StableLegend rowClassName="wchart-legend" sizer={<>
        <b><Widest options={widest.labels} /></b>
        <span><i />{priceLabel} <b>{widest.price ?? '等待成交'}</b></span>
        {widest.pct && <span><Widest options={widest.pct} /></span>}
        {widest.avg !== null && <span><i />均价 <b>{widest.avg}</b></span>}
        {base > 0 && <span><i />{baseName} <b>{base.toFixed(digits)}</b></span>}
        {widest.vol !== null && <span>{volume.label} <b>{widest.vol}</b> {volume.unit}</span>}
        {avgNote && <span className="note">{avgNote}</span>}
        <span><Info className="h-3 w-3" /></span>
      </>}>
        {legend?.label && <b data-legend-date="">{legend.label}</b>}
        <span><i style={{ background: 'var(--accent)' }} />{priceLabel} <b className={legend?.price && base ? (legend.price > base ? 'up' : legend.price < base ? 'down' : '') : ''}>{legend?.price !== undefined ? legend.price.toFixed(digits) : '等待成交'}</b></span>
        {legend?.pct !== undefined && <span className={legend.pct > 0 ? 'up' : legend.pct < 0 ? 'down' : ''}>{pctText(legend.pct)}</span>}
        {legend?.avg !== undefined && <span><i style={{ background: 'var(--avg-line)' }} />均价 <b>{legend.avg.toFixed(digits)}</b></span>}
        {base > 0 && <span><i style={{ background: 'var(--ink-3)' }} />{baseName} <b>{base.toFixed(digits)}</b></span>}
        {legend?.vol !== undefined && <span>{volume.label} <b>{volText(legend.vol * volume.scale)}</b> {volume.unit}</span>}
        {/* v5 W11（方案 4.5）：右轴口径收进 ⓘ（L1，悬停或键盘聚焦显示）；估算类提示（快照合成、均价估算）属于常驻白名单，仍写在图例里。 */}
        {avgNote && <span className="note">{avgNote}</span>}
        <HoverTip tip={`右轴是相对${days.length > 1 ? '第一天昨收' : '昨收'}的涨跌幅，左轴是${priceLabel}，虚线是${baseName}。${isIndex ? '指数不画均价线。' : ''}${allowRange ? ' 点此量区间，按 Esc 退出。' : ''}`} focusable={!allowRange} className="no-underline text-[var(--ink-3)]">
          {allowRange ? <button type="button" className="w-range-start" aria-label="量区间" onClick={() => {
            const chart = chartRef.current, host = box.current
            if (!chart || !host) return
            chart.clearCrosshairPosition()
            hoverRef.current = null
            setHover(null)
            setLegend(legendRef.current(null))
            setMeasure({ chart, host })
          }}>{icon}</button> : icon}
        </HoverTip>
      </StableLegend>}
      <div className="wchart-box">
        <div ref={box} className="canvas" role="img" aria-label={isIndex ? `指数分时图，点位、昨收虚线${volume.label === '成交额' ? '与成交额' : ''}，悬停查看明细` : '分时图：价格线、均价线、昨收虚线与成交量，悬停查看明细'} />
        {boxOn && hover && legend?.price !== undefined && (
          <HoverInfoBox side={hover.side} compact={hover.compact} leftInset={hover.leftW} rightInset={hover.rightW} title={legend.label} up={css('--cn-up')} down={css('--cn-down')}
            rows={timeShareRows({ price: legend.price, avg: legend.avg, vol: legend.vol, base }, digits, volume === CN_VOLUME ? undefined : volume, priceLabel)}
            note={`涨跌相对${days.length > 1 ? '第一天昨收' : '昨收'}`} />
        )}
      </div>
    </div>
  )
}
