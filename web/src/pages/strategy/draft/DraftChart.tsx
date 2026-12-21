import { useMemo } from 'react'
import EChart, { type EChartsOption } from '../../../EChart'
import { useChartTheme } from '../../../hooks/useChartTheme'

// v6-W4b：草稿页的净值图（方案 6.3）：策略净值、基准灰色虚线、样本外分界竖线。数据来自回测接口，不在前端算收益。

export type DraftCurve = { dates: string[]; equity: number[]; benchEquity: number[]; split?: string; benchLabel: string }

export default function DraftChart({ curve }: { curve: DraftCurve }) {
  const c = useChartTheme()
  const option = useMemo<EChartsOption>(() => {
    const splitDate = curve.split ? curve.dates.find((d) => d >= curve.split!) : undefined
    return {
      animation: false,
      tooltip: { trigger: 'axis', backgroundColor: c.tooltipBg || c.panel, borderColor: c.tooltipBorder || c.lineStrong, borderWidth: 1, textStyle: { color: c.ink, fontSize: 12 } },
      legend: { top: 2, left: 8, textStyle: { color: c.ink2, fontSize: 12 } },
      grid: { left: 48, right: 16, top: 32, bottom: 28 },
      xAxis: { type: 'category', data: curve.dates, boundaryGap: false, axisLine: { lineStyle: { color: c.line } }, axisLabel: { color: c.ink2, fontSize: 11 } },
      yAxis: { type: 'value', scale: true, splitLine: { lineStyle: { color: c.grid || c.line, type: 'dashed' } }, axisLabel: { color: c.ink2, fontSize: 11 } },
      series: [
        {
          name: '策略（回测）', type: 'line', data: curve.equity, showSymbol: false, lineStyle: { width: 2, color: c.accent }, itemStyle: { color: c.accent },
          markLine: splitDate ? {
            symbol: 'none', silent: true, lineStyle: { color: c.warn, type: 'dashed', width: 1.2 },
            label: { formatter: '样本外 →', color: c.warn, fontSize: 11, position: 'insideEndTop' }, data: [{ xAxis: splitDate }],
          } : undefined,
        },
        { name: curve.benchLabel, type: 'line', data: curve.benchEquity, showSymbol: false, lineStyle: { width: 1.4, color: c.ink3 || c.ink2, type: 'dashed' }, itemStyle: { color: c.ink3 || c.ink2 } },
      ],
    }
  }, [curve, c])
  return <EChart option={option} height={260} />
}
