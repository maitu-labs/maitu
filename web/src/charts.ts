import type { EChartsOption } from './EChart'
import { cssVar } from './cssVar'
import { markPointDateNameTooltip } from './ui/escapeHtml'
import type { Point, SignalEvent } from './api'
import type { Theme } from './theme'

type Marker = { date: string; close: number | null; type: string; observe?: boolean }

/** 价格折线 + 底部/顶部信号标记（▲ 买、▼ 卖，观察级为空心）。 */
export function priceWithSignals(dates: string[], closes: (number | null)[], events: Marker[], name = '沪深300'): EChartsOption {
  const ink = cssVar('--ink-2')
  const inkMain = cssVar('--ink')
  const line = cssVar('--chart-grid') || cssVar('--line')
  const buy = cssVar('--signal-buy')
  const sell = cssVar('--t-hot-2')
  const marks = events
    .filter((e) => (e.type === 'BUY_DIP' || e.type === 'SELL_PEAK') && e.close !== null)
    .map((e) => {
      const isBuy = e.type === 'BUY_DIP'
      const color = isBuy ? buy : sell
      return {
        coord: [e.date, e.close],
        symbol: isBuy ? 'triangle' : 'path://M0,0 L10,0 L5,10 Z',
        symbolSize: 11,
        symbolOffset: [0, isBuy ? 12 : -12],
        itemStyle: e.observe ? { color: 'transparent', borderColor: color, borderWidth: 1.5 } : { color },
        label: { show: false },
        name: isBuy ? (e.observe ? '底部信号（观察）' : '底部信号') : '顶部信号',
      }
    })
  return {
    animation: false,
    grid: { left: 58, right: 24, top: 18, bottom: 60 },
    tooltip: {
      trigger: 'axis',
      backgroundColor: cssVar('--tooltip-bg') || cssVar('--panel'),
      borderColor: cssVar('--tooltip-border') || cssVar('--line-strong'),
      borderWidth: 1,
      textStyle: { color: inkMain, fontSize: 12 },
    },
    xAxis: {
      type: 'category',
      data: dates,
      boundaryGap: false,
      axisLine: { lineStyle: { color: line } },
      axisTick: { show: false },
      axisLabel: { color: ink, fontSize: 11 },
    },
    yAxis: {
      type: 'value',
      scale: true,
      splitLine: { lineStyle: { color: line, type: 'dashed' } },
      axisLabel: { color: ink, fontSize: 11 },
    },
    dataZoom: [
      { type: 'inside' },
      { type: 'slider', height: 18, bottom: 10, borderColor: cssVar('--line'), textStyle: { color: ink } },
    ],
    series: [
      {
        name,
        type: 'line',
        data: closes,
        showSymbol: false,
        lineStyle: { width: 1.5, color: ink },
        itemStyle: { color: ink },
        markPoint: {
          data: marks,
          tooltip: {
            formatter: markPointDateNameTooltip(' '),
          },
        },
      },
    ],
  }
}

export function asMarkers(evs: SignalEvent[] | null | undefined): Marker[] {
  return (evs ?? []).map((e) => ({ date: e.date, close: e.close, type: e.type, observe: e.observe }))
}

/** 单指标历史折线（带渐变面积与缩放条），供数据页历史预览使用。 */
export function metricLine(points: Point[], name: string, format: (v: number) => string, theme: Theme): EChartsOption {
  const ink = cssVar('--ink-2')
  const inkMain = cssVar('--ink')
  const line = cssVar('--chart-grid') || cssVar('--line')
  const accent = cssVar('--accent')
  return {
    animation: false,
    grid: { left: 60, right: 24, top: 18, bottom: 60 },
    tooltip: {
      trigger: 'axis',
      backgroundColor: cssVar('--tooltip-bg') || cssVar('--panel'),
      borderColor: cssVar('--tooltip-border') || cssVar('--line-strong'),
      borderWidth: 1,
      textStyle: { color: inkMain, fontSize: 12 },
      valueFormatter: (v: unknown) => (typeof v === 'number' ? format(v) : String(v)),
    },
    xAxis: {
      type: 'category',
      data: points.map((p) => p.date),
      boundaryGap: false,
      axisLine: { lineStyle: { color: line } },
      axisTick: { show: false },
      axisLabel: { color: ink, fontSize: 11 },
    },
    yAxis: {
      type: 'value',
      scale: true,
      splitLine: { lineStyle: { color: line, type: 'dashed' } },
      axisLabel: { color: ink, fontSize: 11, formatter: (v: number) => format(v) },
    },
    dataZoom: [
      { type: 'inside' },
      { type: 'slider', height: 18, bottom: 12, borderColor: cssVar('--line'), textStyle: { color: ink } },
    ],
    series: [
      {
        name,
        type: 'line',
        data: points.map((p) => p.value),
        showSymbol: false,
        sampling: 'lttb',
        lineStyle: { width: 1.8, color: accent },
        itemStyle: { color: accent },
        areaStyle: { color: accent, opacity: theme === 'dark' ? 0.14 : 0.1 },
      },
    ],
  }
}
