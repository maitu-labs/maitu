// Q-LINK 接线：把 K 线渲染器报告的可见日期区间与十字光标日期联动到估值图。
// 只更新估值图 dataZoom（不重建 option），rAF 节流；纯日期换算在 valuationLink.ts。
import { useCallback, useEffect, useRef } from 'react'
import type { echarts } from '../../echarts'
import { valuationCrosshairIndex, valuationFollowPlan, valuationZoomRange } from './valuationLink'

export type KlineVisibleRange = { from: string; to: string } | null

export function useValuationLink({ enabled, dates, option }: { enabled: boolean; dates: string[]; option: unknown }) {
  const chartRef = useRef<echarts.ECharts | null>(null)
  const datesRef = useRef(dates)
  datesRef.current = dates
  const enabledRef = useRef(enabled)
  enabledRef.current = enabled
  const lastRangeRef = useRef<KlineVisibleRange>(null)
  const frameRef = useRef(0)
  const appliedKeyRef = useRef('')
  const prevEnabledRef = useRef(enabled)

  const applyZoom = useCallback((range: KlineVisibleRange) => {
    const chart = chartRef.current
    if (!chart || !range) return
    const zoom = valuationZoomRange(range, datesRef.current)
    if (!zoom) return
    const key = `${zoom.startValue}:${zoom.endValue}`
    if (key === appliedKeyRef.current) return
    appliedKeyRef.current = key
    chart.setOption(
      { dataZoom: [{ startValue: zoom.startValue, endValue: zoom.endValue }, { startValue: zoom.startValue, endValue: zoom.endValue }] },
      { lazyUpdate: true },
    )
  }, [])

  const onChartReady = useCallback((chart: echarts.ECharts) => {
    chartRef.current = chart
    return () => { chartRef.current = null }
  }, [])

  const onVisibleRange = useCallback((range: KlineVisibleRange) => {
    if (!enabledRef.current) return
    lastRangeRef.current = range
    if (frameRef.current) return
    frameRef.current = requestAnimationFrame(() => {
      frameRef.current = 0
      applyZoom(lastRangeRef.current)
    })
  }, [applyZoom])

  const onCrosshairDate = useCallback((date: string | null) => {
    const chart = chartRef.current
    if (!chart || !enabledRef.current) return
    const index = valuationCrosshairIndex(date, datesRef.current)
    if (index === null) {
      chart.dispatchAction({ type: 'hideTip' })
      chart.dispatchAction({ type: 'updateAxisPointer', currTrigger: 'leave' })
    } else {
      chart.dispatchAction({ type: 'showTip', seriesIndex: 0, dataIndex: index })
    }
  }, [])

  // RL3：关闭跟随（true→false）时把估值图 dataZoom 复位到 0–100%；
  // 开启时 option 重建或重新开启按最近可见区间重新对齐；关闭期间 option 重建不动用户独立缩放。
  useEffect(() => {
    const { action, actions } = valuationFollowPlan(prevEnabledRef.current, enabled)
    prevEnabledRef.current = enabled
    appliedKeyRef.current = ''
    const chart = chartRef.current
    if (action === 'reset' && chart) {
      chart.setOption(
        { dataZoom: [
          { start: 0, end: 100, startValue: null, endValue: null },
          { start: 0, end: 100, startValue: null, endValue: null },
        ] },
        { lazyUpdate: true },
      )
    }
    // RM2：关闭跟随时清掉残留提示框与轴指针，避免复位缩放后仍显示旧值。
    if (chart) for (const a of actions) chart.dispatchAction(a)
    if (action === 'align' && lastRangeRef.current) applyZoom(lastRangeRef.current)
  }, [enabled, option, applyZoom])

  useEffect(() => () => cancelAnimationFrame(frameRef.current), [])

  return { onChartReady, onVisibleRange, onCrosshairDate }
}
