import { fmtNumber } from '../fmt'
import { escapeHtml, markPointNameTooltip } from '../ui/escapeHtml'
import { axisMarks, dateLabel, hoverBarAt, hoverRows } from './hoverBar'
// ECharts 渲染器：K 线 + 成交量双网格，或收盘价折线，支持模拟盘买卖点叠加与向左拖动无限加载。
import { useCallback, useMemo, useRef } from 'react'
import EChart, { type EChartsOption } from '../EChart'
import { cssVar } from '../cssVar'
import { echarts } from '../echarts'
import { useTheme } from '../theme'
import { marketPalette } from '../marketPalette'
import { initialVisibleFrom, klineTooltipPrice, klineTooltipVol, klineVisibleRange, rafThrottle, tradeFocusBounds, type KlineData, type KlineProps } from './kline'

const replaceSeries = ['series', 'legend']

export default function EChartsKline({ data, height, seriesKey, onReachLeft, loadingMore, palette = 'cn', onVisibleRange, onCrosshairDate }: KlineProps) {
  const { theme } = useTheme()
  const onReachLeftRef = useRef(onReachLeft)
  onReachLeftRef.current = onReachLeft
  const dataRef = useRef(data)
  dataRef.current = data
  const onVisibleRangeRef = useRef(onVisibleRange)
  onVisibleRangeRef.current = onVisibleRange
  const onCrosshairDateRef = useRef(onCrosshairDate)
  onCrosshairDateRef.current = onCrosshairDate

  const zoomRef = useRef<{ startValue: number; endValue: number } | null>(null)
  const prevKeyRef = useRef<string | undefined>(undefined)
  const prevFirstRef = useRef<string>('')
  const prevLenRef = useRef<number>(0)

  const curKey = seriesKey ?? data.title
  if (prevKeyRef.current !== curKey) {
    prevKeyRef.current = curKey
    zoomRef.current = null
    prevFirstRef.current = ''
    prevLenRef.current = 0
  }

  const handleReady = useCallback((chart: echarts.ECharts) => {
    // 日线及以上才对外报告可见区间与十字光标日期（分时/分钟线带 times，不联动）。
    const emitRange = () => {
      const d = dataRef.current
      if (!d || d.times || d.dates.length === 0) return
      const range = klineVisibleRange(chart.getOption(), d.dates)
      if (range) onVisibleRangeRef.current?.(range)
    }
    const rangeThrottle = rafThrottle<undefined>(emitRange)
    const crosshairThrottle = rafThrottle<string | null>((date) => onCrosshairDateRef.current?.(date))
    const onZoom = () => {
      const opt = chart.getOption() as { dataZoom?: { start?: number; end?: number; startValue?: number; endValue?: number }[] } | undefined
      const dz = opt?.dataZoom?.[0]
      if (!dz) return
      if (typeof dz.startValue === 'number' && typeof dz.endValue === 'number') {
        zoomRef.current = { startValue: dz.startValue, endValue: dz.endValue }
      }
      if ((typeof dz.start === 'number' && dz.start <= 5) || (typeof dz.startValue === 'number' && dz.startValue <= 30)) {
        onReachLeftRef.current?.()
      }
      if (onVisibleRangeRef.current) rangeThrottle.push(undefined)
    }
    const onAxisPointer = (raw: unknown) => {
      const event = raw as { axesInfo?: { axisDim: string; value: number }[] }
      const d = dataRef.current
      if (!d || d.times) return
      const info = event.axesInfo?.find((a) => a.axisDim === 'x')
      const idx = info?.value
      crosshairThrottle.push(typeof idx === 'number' && idx >= 0 && idx < d.dates.length ? d.dates[idx] : null)
    }
    const onOut = () => crosshairThrottle.push(null)
    // v7 K1：悬停某一根时画这根的最高、最低价虚线（从这根到图右侧，线尾标“高 / 低”价），离开图表时清掉。
    // 只在悬停的那根或数据变化时 setOption（数据更新会整体重设 series、冲掉虚线），避免 setOption → updateAxisPointer 的循环。
    let hoverIdx = -1
    let hoverData: KlineData | null = null
    const markHover = (idx: number) => {
      const d = dataRef.current
      if (idx === hoverIdx && d === hoverData) return
      hoverIdx = idx
      hoverData = d
      const bar = idx >= 0 ? hoverBarAt(d, idx) : null
      const end = (chart.getOption() as { dataZoom?: { endValue?: number }[] } | undefined)?.dataZoom?.[0]?.endValue ?? d.dates.length - 1
      const color = cssVar('--accent')
      const lines = bar ? axisMarks(bar, d.digits ?? 3).map((m) => [
        { coord: [idx, m.price], label: { formatter: `${m.tag} ${m.price.toFixed(d.digits ?? 3)}`, position: m.key === 'low' ? 'insideEndBottom' : 'insideEndTop' } },
        { coord: [Math.max(idx, end), m.price] },
      ]) : []
      chart.setOption({ series: [{ id: 'price', markLine: { silent: true, symbol: 'none', animation: false, data: lines,
        lineStyle: { color, type: 'dashed', width: 1 }, label: { position: 'insideEndTop', color, fontSize: 11 } } }] })
    }
    const onHoverPointer = (raw: unknown) => {
      const event = raw as { axesInfo?: { axisDim: string; value: number }[] }
      const v = event.axesInfo?.find((a) => a.axisDim === 'x')?.value
      markHover(typeof v === 'number' && v >= 0 && v < dataRef.current.dates.length ? v : -1)
    }
    const onHoverOut = () => markHover(-1)
    chart.on('updateAxisPointer', onHoverPointer)
    chart.getZr().on('globalout', onHoverOut)
    chart.on('datazoom', onZoom)
    // RL0b：未传联动回调时不注册十字光标监听；首次区间报告推迟到下一帧——
    // init 时 EChart 尚未 setOption，getOption() 返回 undefined，立即读取会整页崩溃。
    const wantCrosshair = !!onCrosshairDateRef.current
    if (wantCrosshair) {
      chart.on('updateAxisPointer', onAxisPointer)
      chart.getZr().on('globalout', onOut)
    }
    const initialFrame = onVisibleRangeRef.current ? requestAnimationFrame(emitRange) : 0
    return () => {
      rangeThrottle.cancel()
      crosshairThrottle.cancel()
      if (initialFrame) cancelAnimationFrame(initialFrame)
      chart.off('datazoom', onZoom)
      chart.off('updateAxisPointer', onHoverPointer)
      chart.getZr().off('globalout', onHoverOut)
      if (wantCrosshair) {
        chart.off('updateAxisPointer', onAxisPointer)
        chart.getZr().off('globalout', onOut)
      }
    }
  }, [])

  const option = useMemo<EChartsOption>(() => {
    const n = data.dates.length
    const first = data.dates[0] ?? ''
    const focus = tradeFocusBounds(data)
    let zoom: { startValue: number; endValue: number }
    if (zoomRef.current && prevFirstRef.current && first !== prevFirstRef.current) {
      const idx = data.dates.indexOf(prevFirstRef.current)
      const shift = idx >= 0 ? idx : Math.max(0, n - prevLenRef.current)
      zoom = {
        startValue: Math.min(n - 1, zoomRef.current.startValue + shift),
        endValue: Math.min(n - 1, zoomRef.current.endValue + shift),
      }
      zoomRef.current = zoom
    } else if (zoomRef.current) {
      const shift = zoomRef.current.endValue >= prevLenRef.current - 2 ? Math.max(0, n - prevLenRef.current) : 0
      zoom = {
        startValue: Math.min(n - 1, Math.max(0, zoomRef.current.startValue + shift)),
        endValue: Math.min(n - 1, Math.max(0, zoomRef.current.endValue + shift)),
      }
      zoomRef.current = zoom
    } else {
      zoom = focus ? { startValue: Math.max(0, focus.first - 14), endValue: Math.min(n - 1, focus.last + 14) }
        : { startValue: initialVisibleFrom(n, data.initialBars), endValue: Math.max(0, n - 1) }
      zoomRef.current = zoom
    }
    prevFirstRef.current = first
    prevLenRef.current = n

    const ink = cssVar('--ink-2'), inkMain = cssVar('--ink'), line = cssVar('--chart-grid') || cssVar('--line')
    const tooltipBase = {
      trigger: 'axis' as const,
      backgroundColor: cssVar('--tooltip-bg') || cssVar('--panel'),
      borderColor: cssVar('--tooltip-border') || cssVar('--line-strong'),
      borderWidth: 1,
      textStyle: { color: inkMain, fontSize: 12 },
    }
    // RM3：tooltip 价格按标的精度；指标副图（MACD/RSI/KDJ）固定 3 位小数；VOL 成交量走 fmtVol 口径。
    const digits = data.digits ?? 3
    const priceTip = (value: unknown) => klineTooltipPrice(value, digits)
    const indicatorTip = (value: unknown) => klineTooltipPrice(value, 3)
    const volTip = (value: unknown) => klineTooltipVol(value, data.volUnit)
    const { up, down } = marketPalette(palette)
    // v7 K1：提示框按同花顺的顺序给这根的开高低收、涨跌、涨跌幅（相对前一根收盘）、振幅、量额，再列均线与指标值。
    // ECharts 把返回的字符串当 HTML 渲染：拼进去的文本一律转义。
    type TipParam = { dataIndex?: number; seriesId?: string; seriesName?: string; marker?: string; value?: unknown; color?: unknown }
    const tipFormatter = (raw: unknown) => {
      const params = (Array.isArray(raw) ? raw : [raw]) as TipParam[]
      const idx = params[0]?.dataIndex
      const bar = typeof idx === 'number' ? hoverBarAt(data, idx) : null
      if (!bar) return ''
      const tone = (t?: string) => (t === 'up' ? up : t === 'down' ? down : '')
      const rows = hoverRows(bar, digits, { volUnit: data.volUnit, currency: data.currency }).map((r) =>
        `<div style="display:flex;justify-content:space-between;gap:16px"><span style="opacity:.7">${escapeHtml(r.label)}</span><span style="font-family:var(--font-mono)${tone(r.tone) ? `;color:${escapeHtml(tone(r.tone))}` : ''}">${escapeHtml(r.value)}</span></div>`)
      const extra = params.filter((p) => p.seriesId !== 'price' && !String(p.seriesId).startsWith('bars:VOL') && !String(p.seriesId).startsWith('boll-'))
        .map((p) => {
          const pane = String(p.seriesId).startsWith('1:') || String(p.seriesId).startsWith('bars:')
          return `<div>${typeof p.marker === 'string' ? p.marker : ''}${escapeHtml(p.seriesName)} <span style="font-family:var(--font-mono)">${escapeHtml(pane ? indicatorTip(p.value) : priceTip(p.value))}</span></div>`
        })
      const note = data.currency ? `<div style="opacity:.6;font-size:11px">价格单位：${escapeHtml(data.currency)}</div>` : ''
      return `<div style="font-weight:600;margin-bottom:2px">${escapeHtml(dateLabel(bar.date))}</div>${rows.join('')}${extra.length ? `<div style="margin-top:3px">${extra.join('')}</div>` : ''}${note}`
    }
    const asLine = (l: (typeof data.lines)[number], pane = 0) => ({
      id: `${pane}:${l.name}`, name: l.name, type: 'line', data: l.data, showSymbol: false, xAxisIndex: pane, yAxisIndex: pane,
      lineStyle: { width: 1.1, color: l.color }, itemStyle: { color: l.color },
    })
    const lines = data.lines.map((l) => asLine(l))
    const band = data.band
    const bandSeries = band ? [
      { id: 'boll-base', type: 'line', stack: 'boll-band', stackStrategy: 'all', data: band.lower, showSymbol: false, silent: true,
        tooltip: { show: false }, lineStyle: { opacity: 0 } },
      { id: 'boll-fill', type: 'line', stack: 'boll-band', stackStrategy: 'all', showSymbol: false, silent: true,
        data: band.upper.map((v, i) => v === null ? null : v - band.lower[i]!), tooltip: { show: false },
        lineStyle: { opacity: 0 }, areaStyle: { color: band.color, opacity: 0.11 }, z: 0 },
    ] : []
    const dateIdx = new Map(data.dates.map((d, i) => [d, i]))
    const markData = (data.markers ?? [])
      .map((m) => {
        const idx = dateIdx.get(m.date)
        if (idx === undefined) return null
        const y = m.side === 'buy' ? (data.low?.[idx] ?? data.close[idx]) : (data.high?.[idx] ?? data.close[idx])
        return {
          coord: [m.date, y],
          symbol: m.side === 'buy' ? 'triangle' : 'path://M0,0 L10,0 L5,10 Z',
          symbolSize: 11,
          symbolOffset: [0, m.side === 'buy' ? 12 : -12],
          itemStyle: { color: m.side === 'buy' ? cssVar('--signal-buy') : cssVar('--cn-down') },
          label: { show: true, formatter: m.text, color: m.side === 'buy' ? cssVar('--signal-buy') : cssVar('--cn-down'), fontSize: 10, position: m.side === 'buy' ? 'bottom' : 'top' },
          name: m.detail || `${m.date} ${m.text}`,
        }
      })
      .filter((x): x is NonNullable<typeof x> => x !== null)

    const markPoint = { data: markData, tooltip: { formatter: markPointNameTooltip } }
    const markArea = { silent: true, itemStyle: { color: cssVar('--accent'), opacity: 0.15 }, label: { show: false },
      data: focus ? [[{ xAxis: data.dates[focus.first] }, { xAxis: data.dates[focus.last] }]] : [] }

    const { open, high, low, pane } = data
    const candle = !!(open && high && low)
    const main = candle ? {
      id: 'price', name: data.title, type: 'candlestick', data: data.dates.map((_, i) => {
        const o = open[i], h = high[i], l = low[i]
        return o === null || h === null || l === null ? ['-', '-', '-', '-'] : [o, data.close[i], l, h]
      }), itemStyle: { color: up, color0: down, borderColor: up, borderColor0: down }, markPoint, markArea,
    } : {
      id: 'price', name: data.title, type: 'line', data: data.close, showSymbol: false,
      lineStyle: { width: 1.6, color: cssVar('--accent') }, itemStyle: { color: cssVar('--accent') }, markPoint, markArea,
    }
    const paneSeries = pane?.lines.map((l, i) => ({
      ...asLine(l, 1),
      tooltip: { valueFormatter: indicatorTip },
      markLine: i === 0 && pane.levels ? { symbol: 'none', silent: true, data: pane.levels.map((level) => ({ yAxis: level })),
        lineStyle: { color: cssVar('--ink-3'), type: 'dashed' }, label: { color: ink, position: 'insideEndTop' } } : undefined,
    })) ?? []
    const bars = pane?.bars
    const paneBars = bars ? [{ id: `bars:${pane.name}`, name: bars.name, type: 'bar', xAxisIndex: 1, yAxisIndex: 1,
      tooltip: { valueFormatter: pane.name === 'VOL' ? volTip : indicatorTip },
      data: bars.values.map((value, i) => value === null ? null : { value, itemStyle: { color: bars.colors[i] } }) }] : []
    const xAxis = { type: 'category', data: data.dates, boundaryGap: candle || !!pane, axisLine: { lineStyle: { color: line } }, axisLabel: { color: ink, fontSize: 11 } }
    const yAxis = { type: 'value', scale: true, splitLine: { lineStyle: { color: line, type: 'dashed' } }, axisLabel: { color: ink, fontSize: 11 } }
    const xAxisIndex = pane ? [0, 1] : [0]
    return {
      animation: false,
      grid: pane ? [{ left: 64, right: 28, top: 46, height: '58%' }, { left: 64, right: 28, top: '72%', bottom: 48 }] : { left: 64, right: 28, top: 36, bottom: 54 },
      tooltip: { ...tooltipBase, axisPointer: { type: 'cross' }, valueFormatter: priceTip, formatter: tipFormatter },
      legend: { top: 0, left: 0, type: 'scroll', textStyle: { color: ink, fontSize: 12 }, itemWidth: 14, itemHeight: 2,
        data: [data.title, ...lines.map((l) => l.name), ...paneSeries.map((l) => l.name), ...paneBars.map((l) => l.name)] },
      axisPointer: { link: [{ xAxisIndex: 'all' }] },
      xAxis: pane ? [{ ...xAxis, axisLabel: { show: false }, axisTick: { show: false } }, { ...xAxis, gridIndex: 1 }] : [xAxis],
      yAxis: pane ? [yAxis, { ...yAxis, gridIndex: 1, scale: pane.name !== 'VOL', min: pane.name === 'RSI' ? 0 : null,
        max: pane.name === 'RSI' ? 100 : null, splitLine: { show: false }, axisLabel: { color: ink, fontSize: 11,
          formatter: (v: number) => pane.name === 'VOL' && v >= 1e4 ? `${fmtNumber(v / 1e4,0)}万` : `${v}` } }] : [yAxis],
      dataZoom: [
        { type: 'inside', xAxisIndex, ...zoom },
        { type: 'slider', xAxisIndex, height: 18, bottom: 8, borderColor: cssVar('--line'), textStyle: { color: ink }, ...zoom },
      ],
      series: [...bandSeries, main, ...lines, ...paneBars, ...paneSeries],
    }
  // Theme changes refresh CSS variables used while building this chart option.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [data, theme, palette])

  return (
    <div className="relative">
      {loadingMore && (
        <div className="pointer-events-none absolute top-2 left-3 z-10 inline-flex items-center gap-1.5 rounded-full border border-[var(--line-strong)] bg-[var(--panel)]/90 px-2.5 py-1 text-[11px] text-[var(--ink-2)] shadow-sm backdrop-blur-sm">
          <span className="h-2 w-2 animate-ping rounded-full bg-[var(--accent)]" />
          正在加载更早历史…
        </div>
      )}
      <EChart key={`${curKey}:${!!data.pane}:${!!data.open}`} option={option} height={height} onReady={handleReady} replaceMerge={replaceSeries} />
    </div>
  )
}
