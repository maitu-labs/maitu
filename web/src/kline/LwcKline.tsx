import { fmtNumber } from '../fmt'
// TradingView Lightweight Charts 渲染器（Apache-2.0）。V10：图上的 TradingView 标志会遮挡左下角的 K 线与成交量，
// 改为关掉标志、在图表下方用一行小字给出 NOTICE 署名与链接（库的类型说明：二者满足其一即可）。
// 实时场景：当前这根变化时只 series.update() 最后一根，换根时 update 新的一根，其余情况才 setData。
import { useEffect, useMemo, useRef, useState } from 'react'
import {
  CandlestickSeries, ColorType, CrosshairMode, HistogramSeries, LineSeries, LineStyle, createChart, createSeriesMarkers,
  type IChartApi, type ISeriesApi, type ISeriesMarkersPluginApi, type LogicalRange, type MouseEventParams, type SeriesMarker, type Time,
} from 'lightweight-charts'
import { cssVar } from '../EChart'
import { useTheme } from '../theme'
import { marketPalette } from '../marketPalette'
import { initialVisibleFrom, klineUpdateMode, rafThrottle, tradeFocusBounds, type KlineData, type KlineProps, type KlineShape, type Num } from './kline'
import { ChartAttribution } from '../charts/ChartAttribution'
import { priceOverlays } from './priceOverlays'
import { hoverOverlay, type HoverOverlay } from './hoverOverlay'
import { axisMarks, dateLabel, hoverBarAt, hoverRows, infoBoxSide } from './hoverBar'
import { HoverInfoBox } from './HoverInfoBox'
import { barIndexByKey, extent, priceAxisTexts, volumeAxisTexts, widestNumber, widestStepped } from './hoverLayout'
import { reserveAxisWidth } from './axisWidth'
import { StableLegend, Widest } from './StableLegend'
import { frameCommitter } from './hoverCommit'
import { declutterMarkers } from './markers'
import { levelEdges } from './levelEdges'

type LegendItem = { name: string; color: string; text: string }
/** 图例一行的文字。sizer 用同一个结构，各项换成整份数据里最长的写法。 */
type Legend = {
  date: string; liveNote: boolean; lines: LegendItem[]; pane: LegendItem[]
  ohl: { o: string; h: string; l: string } | null; closeOnly: boolean; c: string; v: string | null
}

const CLOSE_ONLY_TEXT = '开高低缺失（只有收盘价）'
const PANE_DIGITS = 2

function legendAt(d: KlineData, i: number): Legend {
  const closeOnly = !!d.closeOnly?.[i]
  const o = closeOnly ? undefined : d.open?.[i] ?? undefined, v = d.volume?.[i] ?? undefined
  return {
    date: d.dates[i], liveNote: i === d.dates.length - 1, closeOnly,
    lines: d.lines.map((x) => ({ name: x.name, color: x.color, text: fmt(x.data[i], d.digits) })),
    pane: [
      ...d.pane?.lines.map((x) => ({ name: x.name, color: x.color, text: fmt(x.data[i], PANE_DIGITS) })) ?? [],
      ...d.pane?.name === 'MACD' && d.pane.bars ? [{ name: d.pane.bars.name, color: d.pane.bars.colors[i], text: fmt(d.pane.bars.values[i], PANE_DIGITS) }] : [],
    ],
    ohl: o === undefined ? null : { o: fmt(o, d.digits), h: fmt(d.high?.[i], d.digits), l: fmt(d.low?.[i], d.digits) },
    c: fmt(d.close[i], d.digits),
    v: d.pane?.name === 'VOL' && v !== undefined ? fmtVol(v, d.volUnit) : null,
  }
}

/** 每一项都取整份数据里最长的写法：图例占位按它算，悬停到任何一根都不会多折一行。 */
function widestLegend(d: KlineData): Legend {
  const digits = d.digits ?? 3
  const v = d.pane?.name === 'VOL' ? widestStepped(d.volume, (x) => fmtVol(x, d.volUnit), d.volUnit ? [Number.MIN_VALUE, 1e4] : [1e8]) : ''
  return {
    date: d.dates.reduce((a, b) => (b.length > a.length ? b : a), ''), liveNote: true, closeOnly: !!d.closeOnly?.some(Boolean),
    lines: d.lines.map((x) => ({ name: x.name, color: x.color, text: widestNumber(x.data, digits) })),
    pane: [
      ...d.pane?.lines.map((x) => ({ name: x.name, color: x.color, text: widestNumber(x.data, PANE_DIGITS) })) ?? [],
      ...d.pane?.name === 'MACD' && d.pane.bars ? [{ name: d.pane.bars.name, color: '', text: widestNumber(d.pane.bars.values, PANE_DIGITS) }] : [],
    ],
    ohl: d.open ? { o: widestNumber(d.open, digits), h: widestNumber(d.high, digits), l: widestNumber(d.low, digits) } : null,
    c: widestNumber(d.close, digits),
    v: v || null,
  }
}

/** 悬停或缩放时价格轴上可能出现的最宽标签：主图的价格（含均线、布林、价位线），副图的成交量或指标值。 */
function axisTexts(d: KlineData): string[] {
  const digits = d.digits ?? 3
  const pane = d.pane
  return [
    ...priceAxisTexts(extent(d.close, d.open, d.high, d.low, ...d.lines.map((x) => x.data)), digits),
    ...priceAxisTexts(extent(d.priceLevels?.map((x) => x.price)), digits, 0),
    ...pane?.name === 'VOL' ? volumeAxisTexts(extent(pane.bars?.values)?.max ?? 0)
      : pane ? priceAxisTexts(extent(pane.bars?.values, pane.levels, ...pane.lines.map((x) => x.data)), PANE_DIGITS) : [],
  ]
}

type Hover = { key: string; side: 'left' | 'right'; axisW: number; compact: boolean }

const timeAt = (d: KlineData, i: number) => (d.times ? d.times[i] + (d.tz ?? 28_800) : d.dates[i]) as Time
const timeKey = (t: Time) => typeof t === 'object'
  ? `${t.year}-${String(t.month).padStart(2, '0')}-${String(t.day).padStart(2, '0')}` : String(t)

const fmt = (x: number | undefined | null, digits = 3) => (x === undefined || x === null ? '—' : x.toFixed(digits))
const fmtVol = (x: number | undefined, unit?: string) => (x === undefined ? '—'
  : unit ? `${x >= 1e4 ? fmtNumber(x,0) : x.toPrecision(4)} ${unit}`
  : x >= 1e8 ? `${fmtNumber(x / 1e8,2)} 亿股` : `${fmtNumber(x / 1e4,0)} 万股`)

export default function LwcKline({ data, height, seriesKey, onReachLeft, loadingMore, palette = 'cn', onVisibleRange, onCrosshairDate, fill = false, hoverInfo = true, onBarActivate }: KlineProps) {
  const box = useRef<HTMLDivElement>(null)
  // v7 K1：鼠标（或触屏长按）停在哪一根（key）、信息框放哪边、价格轴多宽；null 表示没在悬停，图例显示最新一根。
  // 浮窗与图例都在渲染时由这一个 key 和当前 data 算出来，不各存一份，数据更新后也不会对不上。
  const [hover, setHover] = useState<Hover | null>(null)
  const hoverRef = useRef<HoverOverlay | null>(null)
  const paintHoverRef = useRef<() => void>(() => {})
  const applyMarkersRef = useRef<(force?: boolean) => void>(() => {})
  const { theme } = useTheme()

  const chartRef = useRef<IChartApi | null>(null)
  const mainRef = useRef<ISeriesApi<'Candlestick'> | ISeriesApi<'Line'> | null>(null)
  const lineRefs = useRef(new Map<string, ISeriesApi<'Line'>>())
  const volRef = useRef<ISeriesApi<'Histogram'> | null>(null)
  const markersRef = useRef<ISeriesMarkersPluginApi<Time> | null>(null)
  const dataRef = useRef<KlineData>(data)
  const indexRef = useRef<Map<string, number>>(new Map())
  const onReachLeftRef = useRef(onReachLeft)
  const suppressReachRef = useRef(false)
  const initializedRangeRef = useRef(false)
  const prevFirstKeyRef = useRef('')
  const prevLenRef = useRef(0)
  const lastLegendTime = useRef<string | null>(null)
  const reachFrameRef = useRef(0)
  const shapeRef = useRef<KlineShape | null>(null)

  onReachLeftRef.current = onReachLeft
  const onVisibleRangeRef = useRef(onVisibleRange)
  onVisibleRangeRef.current = onVisibleRange
  const onCrosshairDateRef = useRef(onCrosshairDate)
  onCrosshairDateRef.current = onCrosshairDate
  const onBarActivateRef = useRef(onBarActivate)
  onBarActivateRef.current = onBarActivate

  const hasCandle = !!(data.open && data.high && data.low)
  const hasPane = !!data.pane
  const hasTimes = !!data.times
  const digits = data.digits ?? 3
  const chartKey = `${seriesKey ?? data.title}|${theme}|${palette}|${hasCandle ? 1 : 0}|${hasPane ? 1 : 0}|${hasTimes ? 1 : 0}`

  // 1. 图表实例仅在标的/周期/主题/结构变化时重建；加载更早数据时不销毁图表
  useEffect(() => {
    const el = box.current
    if (!el) return
    const ink = cssVar('--ink-2'), line = cssVar('--chart-grid') || cssVar('--line')
    const chart: IChartApi = createChart(el, {
      autoSize: true,
      layout: {
        background: { type: ColorType.Solid, color: 'transparent' },
        textColor: ink,
        fontSize: 12,
        panes: { separatorColor: line, separatorHoverColor: line },
        attributionLogo: false,
      },
      grid: { vertLines: { color: line }, horzLines: { color: line } },
      // 主图上十字线横线的价格标签由悬停标签代给（和高低价标签一起错开）；副图上照常显示。
      crosshair: { mode: CrosshairMode.Normal, horzLine: { labelVisible: false } },
      rightPriceScale: { borderColor: line, scaleMargins: { top: 0.1, bottom: 0.08 } },
      timeScale: { borderColor: line, rightOffset: 5, timeVisible: hasTimes, secondsVisible: false },
      localization: { locale: 'zh-CN', dateFormat: 'yyyy-MM-dd' },
    })

    const priceFormat = { type: 'price' as const, precision: digits, minMove: 10 ** -digits }
    const { up, down } = marketPalette(palette)
    const mainSeries = hasCandle
      ? chart.addSeries(CandlestickSeries, {
          upColor: up, downColor: down, borderUpColor: up, borderDownColor: down, wickUpColor: up, wickDownColor: down,
          priceLineVisible: false, priceFormat,
        }, 0)
      : chart.addSeries(LineSeries, { color: cssVar('--accent'), lineWidth: 2, priceLineVisible: false, priceFormat }, 0)

    mainSeries.attachPrimitive(priceOverlays(chart, (price) => mainSeries.priceToCoordinate(price), () => dataRef.current, timeAt, cssVar('--accent')))
    // v7 K1：悬停这一根的高低价上价格轴（蓝底标签，和红绿的最新价标签区分）并画虚线到轴。
    const overlay = hoverOverlay({ color: cssVar('--accent'), text: '#ffffff', cursorColor: cssVar('--ink-3'), cursorText: cssVar('--panel'), format: (price) => mainSeries.priceFormatter().format(price) })
    mainSeries.attachPrimitive(overlay)
    hoverRef.current = overlay
    let cursorPrice: number | null = null
    let crossLabelOn = false
    const paintHover = () => {
      const d = dataRef.current
      const key = lastLegendTime.current
      const i = key === null ? undefined : indexRef.current.get(key)
      const bar = i === undefined ? null : hoverBarAt(d, i)
      const x = i === undefined ? null : chart.timeScale().timeToCoordinate(timeAt(d, i))
      // 光标在主图上但不在某根 K 线上（右侧留白）时只标光标价。
      overlay.set(bar && x !== null ? { x, marks: axisMarks(bar, d.digits ?? 3), cursor: cursorPrice } : cursorPrice !== null ? { x: -1, marks: [], cursor: cursorPrice } : null)
    }
    paintHoverRef.current = paintHover
    // 事件标记：同日合并，按当前每根 K 线的像素宽稀疏文字（缩放后重算，结果没变时不重设）。
    let markerSig = ''
    const applyMarkers = (force = false) => {
      const d = dataRef.current
      if (d.times) return
      const range = chart.timeScale().getVisibleLogicalRange()
      const spacing = range && range.to > range.from ? chart.timeScale().width() / (range.to - range.from) : 6
      const list = declutterMarkers(d.markers ?? [], d.dates, spacing)
      const sig = list.map((m) => `${m.date}${m.side}${m.text}`).join('|')
      if (!force && sig === markerSig) return
      markerSig = sig
      const ms: SeriesMarker<Time>[] = list.map((m) => ({
        time: m.date as Time,
        position: m.side === 'buy' ? 'belowBar' : 'aboveBar',
        color: m.side === 'buy' ? cssVar('--signal-buy') : cssVar('--cn-down'),
        shape: m.side === 'buy' ? 'arrowUp' : 'arrowDown',
        text: m.text,
        size: 1.2,
      }))
      if (markersRef.current) markersRef.current.setMarkers(ms)
      else if (ms.length > 0) markersRef.current = createSeriesMarkers(mainSeries, ms)
    }
    applyMarkersRef.current = applyMarkers

    if (hasPane) {
      const technicalPane = chart.addPane(true)
      chart.panes()[0].setStretchFactor(1)
      technicalPane.setStretchFactor(0.30)
      // 副图顶部留边：成交量 / 指标的最大刻度不和主图最低价刻度挤在分隔线两侧。
      chart.priceScale('right', 1).applyOptions({ scaleMargins: { top: 0.18, bottom: 0.02 } })
    }

    chartRef.current = chart
    mainRef.current = mainSeries
    lineRefs.current = new Map()
    volRef.current = null
    markersRef.current = null
    initializedRangeRef.current = false
    prevFirstKeyRef.current = ''
    prevLenRef.current = 0
    lastLegendTime.current = null
    shapeRef.current = null
    setHover(null)

    const hoverCommit = frameCommitter<Hover | null>((next) => setHover((prev) => (next && prev && prev.key === next.key && prev.side === next.side
      && prev.axisW === next.axisW && prev.compact === next.compact ? prev : next)))
    const crosshairThrottle = rafThrottle<string | null>((date) => onCrosshairDateRef.current?.(date))
    // 日线及以上才对外报告可见区间（分时/分钟线带 times，不联动）。
    const rangeThrottle = rafThrottle<LogicalRange | null>((range) => {
      applyMarkers()
      const d = dataRef.current
      if (!range || d.times || d.dates.length === 0) return
      const n = d.dates.length
      const first = Math.max(0, Math.ceil(range.from))
      const last = Math.min(n - 1, Math.floor(range.to))
      onVisibleRangeRef.current?.(first > last ? null : { from: d.dates[first], to: d.dates[last] })
    })
    const onMove = (p: MouseEventParams) => {
      const d = dataRef.current
      if (!d.dates.length) return
      lastLegendTime.current = p.time === undefined ? null : timeKey(p.time)
      if (!d.times) crosshairThrottle.push(p.time === undefined ? null : timeKey(p.time))
      hoverCommit.push(lastLegendTime.current === null || !p.point ? null
        : { key: lastLegendTime.current, side: infoBoxSide(p.point.x, el.clientWidth), axisW: chart.priceScale('right').width() + 8, compact: el.clientHeight < 300 })
      const onMain = (p.paneIndex ?? 0) === 0
      cursorPrice = onMain && p.point ? mainSeries.coordinateToPrice(p.point.y) : null
      if (!onMain !== crossLabelOn) {
        crossLabelOn = !onMain
        chart.applyOptions({ crosshair: { horzLine: { labelVisible: crossLabelOn } } })
      }
      paintHover()
    }
    const onRangeChange = (range: LogicalRange | null) => {
      rangeThrottle.push(range)
      if (lastLegendTime.current !== null) paintHover()
      if (suppressReachRef.current || !range) return
      if (range.from < 40) {
        onReachLeftRef.current?.()
      }
    }
    // 日线双击某根 K 线：回调这一天（日 K 双击弹出当天分时）。只读事件，不动十字线与悬停逻辑。
    const onDblClick = (p: MouseEventParams) => {
      const d = dataRef.current
      const cb = onBarActivateRef.current
      if (!cb || d.times || p.time === undefined || !p.point) return
      const date = timeKey(p.time)
      if (!indexRef.current.has(date)) return
      const r = el.getBoundingClientRect()
      cb(date, { x: r.left + p.point.x, y: r.top + p.point.y })
    }
    chart.subscribeCrosshairMove(onMove)
    chart.timeScale().subscribeVisibleLogicalRangeChange(onRangeChange)
    chart.subscribeDblClick(onDblClick)

    return () => {
      hoverCommit.cancel()
      crosshairThrottle.cancel()
      rangeThrottle.cancel()
      chart.unsubscribeCrosshairMove(onMove)
      chart.unsubscribeDblClick(onDblClick)
      chart.timeScale().unsubscribeVisibleLogicalRangeChange(onRangeChange)
      cancelAnimationFrame(reachFrameRef.current)
      chart.remove()
      chartRef.current = null
      mainRef.current = null
      hoverRef.current = null
      paintHoverRef.current = () => {}
      applyMarkersRef.current = () => {}
      lineRefs.current.clear()
      volRef.current = null
      markersRef.current = null
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [chartKey])

  // 2. 数据更新原地写入，向左追加更早历史时精准平移逻辑视口，保持画面零跳动
  useEffect(() => {
    const chart = chartRef.current
    const mainSeries = mainRef.current
    if (!chart || !mainSeries || data.dates.length === 0) return

    const { times, open, high, low, pane } = data
    const t = (i: number) => timeAt(data, i)
    const n = data.dates.length
    const shape: KlineShape = {
      n, first: timeKey(t(0)), last: timeKey(t(n - 1)), beforeLast: n > 1 ? timeKey(t(n - 2)) : '',
      extra: [digits, data.lines.map((l) => l.name).join(','), pane?.name ?? '', pane?.lines.map((l) => l.name).join(',') ?? '',
        (pane?.levels ?? []).join(','), (data.markers ?? []).map((m) => `${m.date}${m.side}${m.text}`).join(',')].join('|'),
    }
    reserveAxisWidth(chart, 'right', axisTexts(data))
    const mode = klineUpdateMode(shapeRef.current, shape)
    if (mode !== 'full') {
      try {
        dataRef.current = data
        const i = n - 1
        const o = open?.[i], h = high?.[i], l = low?.[i]
        if (open && high && low) {
          ;(mainSeries as ISeriesApi<'Candlestick'>).update(o == null || h == null || l == null ? { time: t(i) } : { time: t(i), open: o, high: h, low: l, close: data.close[i] })
        } else {
          ;(mainSeries as ISeriesApi<'Line'>).update({ time: t(i), value: data.close[i] })
        }
        const updateLine = (panel: number, name: string, values: Num[]) => {
          const v = values[i]
          lineRefs.current.get(`${panel}:${name}`)?.update(v === null || v === undefined ? { time: t(i) } : { time: t(i), value: v })
        }
        data.lines.forEach((x) => updateLine(0, x.name, x.data))
        pane?.lines.forEach((x) => updateLine(1, x.name, x.data))
        pane?.levels?.forEach((level) => lineRefs.current.get(`1:${level}`)?.update({ time: t(i), value: level }))
        if (pane?.bars && volRef.current) {
          const v = pane.bars.values[i]
          volRef.current.update(v === null ? { time: t(i) } : { time: t(i), value: v, color: pane.bars.colors[i] })
        }
        if (mode === 'append') indexRef.current.set(shape.last, i)
        shapeRef.current = shape
        prevLenRef.current = n
        paintHoverRef.current()
        return
      } catch {
        // 原地更新失败（时间倒退等）：退回整体重设
      }
    }
    const newFirstKey = timeKey(t(0))
    const prevFirstKey = prevFirstKeyRef.current
    const prevLen = prevLenRef.current
    const prevRange = initializedRangeRef.current ? chart.timeScale().getVisibleLogicalRange() : null

    suppressReachRef.current = true
    try {
      mainSeries.applyOptions({ priceFormat: { type: 'price', precision: digits, minMove: 10 ** -digits } })
      dataRef.current = data
      if (open && high && low) {
        ;(mainSeries as ISeriesApi<'Candlestick'>).setData(
          data.dates.map((_, i) => {
            const o = open[i], h = high[i], l = low[i]
            return o === null || h === null || l === null ? { time: t(i) } : { time: t(i), open: o, high: h, low: l, close: data.close[i] }
          }),
        )
      } else {
        ;(mainSeries as ISeriesApi<'Line'>).setData(data.dates.map((_, i) => ({ time: t(i), value: data.close[i] })))
      }

      if (!times) applyMarkersRef.current(true)

      const expected = new Set<string>()
      const renderLine = (panel: number, name: string, color: string, values: Num[], guide = false) => {
        const id = `${panel}:${name}`
        expected.add(id)
        let series = lineRefs.current.get(id)
        if (!series) {
          series = chart.addSeries(LineSeries, { color, lineWidth: 1, lineStyle: guide ? LineStyle.Dashed : LineStyle.Solid,
            priceLineVisible: false, lastValueVisible: false, crosshairMarkerVisible: false }, panel)
          lineRefs.current.set(id, series)
        }
        series.setData(values.map((value, i) => value === null ? { time: t(i) } : { time: t(i), value }))
      }
      data.lines.forEach((l) => renderLine(0, l.name, l.color, l.data))
      pane?.lines.forEach((l) => renderLine(1, l.name, l.color, l.data))
      pane?.levels?.forEach((level) => renderLine(1, String(level), cssVar('--ink-3'), data.dates.map(() => level), true))
      for (const [id, series] of lineRefs.current) {
        if (expected.has(id)) continue
        chart.removeSeries(series)
        lineRefs.current.delete(id)
      }
      if (pane?.bars) {
        const bar = pane.bars
        volRef.current ??= chart.addSeries(HistogramSeries, { priceLineVisible: false, lastValueVisible: false }, 1)
        volRef.current.applyOptions({ priceFormat: { type: pane.name === 'VOL' ? 'volume' : 'price', precision: 2, minMove: 0.01 } })
        volRef.current.setData(bar.values.map((value, i) => value === null ? { time: t(i) } : { time: t(i), value, color: bar.colors[i] }))
      } else if (volRef.current) {
        chart.removeSeries(volRef.current)
        volRef.current = null
      }

      const idxMap = new Map<string, number>()
      for (let i = 0; i < n; i++) idxMap.set(timeKey(t(i)), i)
      indexRef.current = idxMap

      if (!initializedRangeRef.current) {
        const focus = tradeFocusBounds(data)
        chart.timeScale().setVisibleLogicalRange(focus
          ? { from: Math.max(0, focus.first - 14), to: Math.min(n + 5, focus.last + 14) }
          : { from: initialVisibleFrom(n, data.initialBars), to: n + 5 })
        initializedRangeRef.current = true
      } else if (prevRange && prevFirstKey && newFirstKey !== prevFirstKey) {
        // 左侧追加更早历史：平移逻辑视口保持画面不动
        const shiftedIdx = idxMap.get(prevFirstKey)
        const shift = shiftedIdx !== undefined ? shiftedIdx : Math.max(0, n - prevLen)
        if (shift > 0) {
          chart.timeScale().setVisibleLogicalRange({ from: prevRange.from + shift, to: prevRange.to + shift })
        }
      } else if (prevRange && n > prevLen && prevFirstKey === newFirstKey) {
        // 右侧追加实时新 K 线：若用户正停留在最右侧则自动跟随，若在回看历史则保持不动
        const added = n - prevLen
        const atRightEdge = prevRange.to >= prevLen - 2
        if (atRightEdge) {
          chart.timeScale().setVisibleLogicalRange({ from: prevRange.from + added, to: prevRange.to + added })
        } else {
          chart.timeScale().setVisibleLogicalRange(prevRange)
        }
      } else if (prevRange) {
        chart.timeScale().setVisibleLogicalRange(prevRange)
      }

      prevFirstKeyRef.current = newFirstKey
      prevLenRef.current = n
      shapeRef.current = shape
      paintHoverRef.current()
    } finally {
      // 延迟一帧释放，避免 setVisibleLogicalRange 触发的回调误判为用户拖动
      cancelAnimationFrame(reachFrameRef.current)
      reachFrameRef.current = requestAnimationFrame(() => {
        suppressReachRef.current = false
      })
    }
  }, [data, chartKey, digits])

  // 3. 水平价位线（风险地图；v7-W7 加持仓成本与价格告警）：与数据更新分开，开关或价位变化时只重画这几条线。
  // 价格线不参与价格轴自动缩放（成本离现价很远时不会把 K 线压扁）；超出范围的成本、告警线由 levelEdges 在主图边缘画箭头标签。
  const levelsKey = JSON.stringify(data.priceLevels ?? [])
  useEffect(() => {
    const series = mainRef.current
    const levels = JSON.parse(levelsKey) as NonNullable<KlineData['priceLevels']>
    if (!series || levels.length === 0) return
    const color = { entry: cssVar('--ink-3'), stop: cssVar('--warn'), target: cssVar('--accent'), cost: cssVar('--ink-2'), alert: cssVar('--warn') }
    const lines = levels.map((l) => series.createPriceLine({ price: l.price, color: color[l.tone], lineWidth: 1, lineStyle: l.tone === 'alert' ? LineStyle.LargeDashed : LineStyle.Dashed, axisLabelVisible: true, title: l.title }))
    const edges = levelEdges(cssVar('--panel'))
    series.attachPrimitive(edges)
    edges.set(levels.filter((l) => l.edgeText).map((l) => ({ price: l.price, text: l.edgeText!, color: color[l.tone] })))
    return () => {
      // 图表已经销毁或重建（换股票、换主题）时价位线随图表一起没了；对已销毁的序列 removePriceLine 会在下一帧抛 “Object is disposed”。
      if (mainRef.current !== series) return
      for (const line of lines) series.removePriceLine(line)
      series.detachPrimitive(edges)
    }
  }, [chartKey, levelsKey])

  const barH = 30
  // v7 K1：悬停时信息框给出这一根的开高低收、涨跌、振幅与量额，图例里的开高低收、量隐去，只留日期与指标值；图例高度由 sizer 占位决定，不受影响。
  const n = data.dates.length
  const hoverIdx = barIndexByKey(data, hover?.key ?? null)
  const bar = hoverIdx >= 0 ? hoverBarAt(data, hoverIdx) : null
  const legend = n > 0 ? legendAt(data, hoverIdx >= 0 ? hoverIdx : n - 1) : null
  const widest = useMemo(() => (data.dates.length > 0 ? widestLegend(data) : null), [data])
  const boxOn = hoverInfo && !!hover && !!bar
  const { up: upColor, down: downColor } = marketPalette(palette)
  // 日线可以按 Enter 打开十字线所在那天（没有十字线时为最新一天）的分时，与双击同一个回调。
  const activatable = !!onBarActivate && !hasTimes
  const onActivateKey = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== 'Enter' || e.repeat) return
    const d = dataRef.current
    const date = lastLegendTime.current ?? d.dates.at(-1)
    if (!date || !indexRef.current.has(date)) return
    e.preventDefault()
    const r = e.currentTarget.getBoundingClientRect()
    onBarActivateRef.current?.(date, { x: r.left + r.width / 2, y: r.top + r.height / 3 })
  }
  return (
    <div className="flex flex-col" style={fill ? { flex: '1 1 auto', minHeight: 0 } : { height }}>
      {/* 独立顶部 OHLCV 信息条，避免遮挡 K 线顶部价格刻度 */}
      {legend && widest && (
        <StableLegend className="border-b border-[var(--line)] bg-[var(--bg-subtle)]/60" rowClassName="flex min-h-[29px] flex-wrap items-center gap-x-3 gap-y-1 px-3 py-1 text-xs mono"
          sizer={<LegendRow data={data} legend={widest} sizer />}>
          <LegendRow data={data} legend={legend} hideOhlc={boxOn} />
        </StableLegend>
      )}
      <div className={`relative flex-1${activatable ? ' focus-visible:outline focus-visible:outline-2 focus-visible:outline-[var(--accent)]' : ''}`} style={{ minHeight: fill ? 160 : Math.max(200, height - barH) }}
        tabIndex={activatable ? 0 : undefined} aria-label={activatable ? 'K 线图：双击某一根，或按 Enter 打开十字线所在那天（没有十字线时为最新一天）的分时' : undefined}
        onKeyDown={activatable ? onActivateKey : undefined}>
        {loadingMore && (
          <div className="pointer-events-none absolute top-2 left-3 z-10 inline-flex items-center gap-1.5 rounded-full border border-[var(--line-strong)] bg-[var(--panel)]/90 px-2.5 py-1 text-[11px] text-[var(--ink-2)] shadow-sm backdrop-blur-sm">
            <span className="h-2 w-2 animate-ping rounded-full bg-[var(--accent)]" />
            正在加载更早历史…
          </div>
        )}
        <div ref={box} className="absolute inset-0 px-2 pb-1" />
        {boxOn && bar && hover && (
          <HoverInfoBox side={hover.side} compact={hover.compact} rightInset={hover.axisW} title={dateLabel(bar.date)} up={upColor} down={downColor}
            rows={hoverRows(bar, digits, { volUnit: data.volUnit, currency: data.currency, live: !!data.liveNote && hoverIdx === n - 1 })}
            note={data.currency && data.currency !== '元' ? `价格单位：${data.currency}` : undefined} />
        )}
      </div>
      <ChartAttribution />
    </div>
  )
}

/** 图例的内容。sizer 为占位的那一份：可能二选一的位置两种都摆上。悬停历史 K 线时“当前这根实时”只隐去、不收走，后面的数值不左右跳。 */
function LegendRow({ data, legend, hideOhlc = false, sizer = false }: { data: KlineData; legend: Legend; hideOhlc?: boolean; sizer?: boolean }) {
  const missing = <span className="muted" title={sizer ? undefined : '本地日线这一天只有收盘价，没有开高低与成交量；数据健康页可一键补齐'}>{CLOSE_ONLY_TEXT}</span>
  const ohl = legend.ohl && (
    <span className="text-[var(--ink-2)]">
      开 <strong className="text-[var(--ink)]">{legend.ohl.o}</strong>{' '}
      高 <strong className="up">{legend.ohl.h}</strong>{' '}
      低 <strong className="down">{legend.ohl.l}</strong>
    </span>
  )
  return (
    <>
      <span className="font-medium text-[var(--ink)]" data-legend-date={sizer ? undefined : ''}>{legend.date}</span>
      <span className="muted">{data.title}{data.liveNote && <span className={legend.liveNote ? undefined : 'invisible'} aria-hidden={!legend.liveNote || undefined}>{` · ${data.liveNote}`}</span>}</span>
      {legend.lines.map((x) => <span key={x.name} style={{ color: x.color }}>{x.name} {x.text}</span>)}
      {legend.pane.map((x) => <span key={x.name} style={{ color: x.color }}>{x.name} {x.text}</span>)}
      <span className={`contents${hideOhlc ? ' [&>*]:invisible' : ''}`} aria-hidden={hideOhlc || undefined}>
        {sizer && legend.closeOnly && ohl ? <Widest options={[missing, ohl]} /> : <>{legend.closeOnly && missing}{ohl}</>}
        <span className="text-[var(--ink-2)]">
          收 <strong className="text-[var(--ink)]">{legend.c}</strong>
        </span>
        {legend.v !== null && <span className="muted">量 {legend.v}</span>}
      </span>
    </>
  )
}
