import { fmtNumber, signedPct } from '../../../fmt'
import { useMemo, useState, type ReactNode } from 'react'
import EChart, { type EChartsOption } from '../../../EChart'
import { drawdownSeries, monthlyReturns, relativeEquity, rollingReturns, tradeDistribution, type TradeObservation } from './backtestVisualData'
import { useChartTheme } from '../../../hooks/useChartTheme'
import { EmptyState } from '../../../ui/StateViews'

type Mode = 'equity' | 'log' | 'alpha'
type ChartColor = { ink: string; line: string; accent: string; up: string; down: string; panel: string }
type Props = {
  dates: readonly string[]; equity: readonly number[]; benchEquity: readonly number[]; position?: readonly (number | null)[]
  trades?: readonly TradeObservation[]; label?: string; toolbar?: ReactNode
}

const displayModes: Record<Mode, string> = { equity: '净值曲线', log: '对数坐标', alpha: '相对基准超额净值' }
const percentage = (value: unknown) => typeof value === 'number' ? `${fmtNumber(value,2)}%` : '—'
const valueAxis = (name: string, color: ChartColor, extra: Record<string, unknown> = {}) => ({
  type: 'value', name, nameGap: 9, nameTextStyle: { color: color.ink, fontSize: 11 },
  axisLabel: { color: color.ink, fontSize: 11 }, splitLine: { lineStyle: { color: color.line } }, ...extra,
})

function timeAxis(dates: readonly string[], color: ChartColor, show = true, gridIndex = 0) {
  return { type: 'category', gridIndex, data: dates, boundaryGap: false, axisTick: { show: false },
    axisLabel: { show, color: color.ink, hideOverlap: true, fontSize: 11 } }
}

function axisTooltip(color: ChartColor) {
  return { trigger: 'axis', confine: true, backgroundColor: color.panel, borderColor: color.line, textStyle: { color: color.ink, fontSize: 12 } }
}

function line(name: string, data: readonly (number | null)[], color: string, extra: Record<string, unknown> = {}) {
  return { name, type: 'line', data, showSymbol: false, itemStyle: { color }, lineStyle: { color, width: 1.7 }, ...extra }
}

function linkedOption(dates: readonly string[], equity: readonly number[], benchmark: readonly number[], position: Props['position'], label: string, mode: Mode, c: ChartColor): EChartsOption {
  const percentAxis = { axisLabel: { color: c.ink, fontSize: 11, formatter: '{value}%' } }
  const drawdown = drawdownSeries(equity).map(value => value === null ? null : value * 100)
  const invested = (position ?? []).map(value => value == null ? null : value * 100)
  const positive = (values: readonly number[]) => values.map(value => value > 0 ? value : null)
  const top = mode === 'alpha'
    ? [line('策略 / 基准', relativeEquity(equity, benchmark), c.accent, {
        markLine: { silent: true, symbol: 'none', label: { show: false }, lineStyle: { color: c.ink, type: 'dashed' }, data: [{ yAxis: 1 }] },
      })]
    : [line(label, mode === 'log' ? positive(equity) : equity, c.accent),
      line('基准净值', mode === 'log' ? positive(benchmark) : benchmark, c.ink, { lineStyle: { color: c.ink, type: 'dashed', width: 1.2 } })]
  return {
    animation: false,
    tooltip: { ...axisTooltip(c), valueFormatter: (v: unknown) => typeof v === 'number' ? fmtNumber(v,3) : '—' },
    legend: { type: 'scroll', top: 1, left: 58, right: 13, textStyle: { color: c.ink }, data: top.map(s => s.name) },
    axisPointer: { link: [{ xAxisIndex: 'all' }] },
    grid: [{ left: 56, right: 16, top: 43, height: '34%' }, { left: 56, right: 16, top: '49%', height: '17%' },
      { left: 56, right: 16, top: '73%', bottom: 44 }],
    xAxis: [timeAxis(dates, c, false), timeAxis(dates, c, false, 1), timeAxis(dates, c, true, 2)],
    yAxis: [valueAxis(mode === 'alpha' ? '相对净值' : '净值', c, { type: mode === 'log' ? 'log' : 'value', scale: true }),
      valueAxis('回撤', c, { gridIndex: 1, max: 0, ...percentAxis }), valueAxis('仓位', c, { gridIndex: 2, min: 0, max: 100, interval: 50, ...percentAxis })],
    dataZoom: [{ type: 'inside', xAxisIndex: [0, 1, 2] }, { type: 'slider', xAxisIndex: [0, 1, 2], bottom: 6, height: 15, borderColor: c.line }],
    series: [...top, line('水下回撤', drawdown, c.down, { xAxisIndex: 1, yAxisIndex: 1, areaStyle: { color: c.down, opacity: 0.16 }, tooltip: { valueFormatter: percentage } }),
      line('收盘仓位', invested, c.accent, { xAxisIndex: 2, yAxisIndex: 2, step: 'end', tooltip: { valueFormatter: percentage } })],
  }
}

export default function BacktestVisuals({ dates, equity, benchEquity, position, trades, label = '策略净值', toolbar }: Props) {
  const [mode, setMode] = useState<Mode>('equity')
  const chartTheme = useChartTheme()
  const color = useMemo<ChartColor>(() => ({ ink: chartTheme.ink2, line: chartTheme.css('--chart-grid'), accent: chartTheme.accent,
    up: chartTheme.css('--cn-up'), down: chartTheme.css('--cn-down'), panel: chartTheme.panel }), [chartTheme])
  const linked = useMemo(() => linkedOption(dates, equity, benchEquity, position, label, mode, color), [dates, equity, benchEquity, position, label, mode, color])
  const months = useMemo(() => monthlyReturns(dates, equity), [dates, equity])
  const rolling = useMemo<EChartsOption | null>(() => {
    const values = rollingReturns(equity, benchEquity)
    if (!values.some(v => v.strategy !== null)) return null
    const times100 = (value: number | null) => value === null ? null : value * 100
    return { animation: false, tooltip: { ...axisTooltip(color), valueFormatter: percentage },
      legend: { type: 'scroll', top: 2, right: 12, left: 12, textStyle: { color: color.ink } },
      grid: { left: 55, right: 16, bottom: 34, top: 47 }, xAxis: timeAxis(dates.slice(250), color),
      yAxis: valueAxis('', color, { axisLabel: { color: color.ink, formatter: '{value}%' } }),
      series: [line('策略收益', values.slice(250).map(v => times100(v.strategy)), color.accent),
        line('基准收益', values.slice(250).map(v => times100(v.base)), color.ink),
        line('超额（收益差）', values.slice(250).map(v => times100(v.excess)), color.up)],
    }
  }, [dates, equity, benchEquity, color])
  const distribution = useMemo(() => trades ? tradeDistribution(trades) : null, [trades])
  const tradeOptions = useMemo(() => {
    if (!distribution?.points.length) return null
    const hist: EChartsOption = { animation: false, grid: { top: 20, left: 34, right: 12, bottom: 45 },
      tooltip: axisTooltip(color), xAxis: { type: 'category', data: distribution.buckets.map(b => b.label),
        axisLabel: { color: color.ink, interval: 0, fontSize: 10, hideOverlap: true, formatter: (label: string) => label.replace('～', '\n～') } },
      yAxis: valueAxis('轮次', color, { minInterval: 1 }),
      series: [{ name: '已平仓交易', type: 'bar', barMaxWidth: 36, data: distribution.buckets.map(b => ({ value: b.count, itemStyle: { color: b.negative ? color.down : color.up } })) }],
    }
    const scatter: EChartsOption = { animation: false, grid: { top: 24, left: 45, right: 17, bottom: 36 }, tooltip: { ...axisTooltip(color), trigger: 'item',
      valueFormatter: (v: unknown) => Array.isArray(v) ? `${v[0]} 个交易日 · ${percentage(v[1])}` : '—' },
      xAxis: valueAxis('', color, { min: 0, minInterval: 1 }), yAxis: valueAxis('收益率', color, { axisLabel: { color: color.ink, formatter: '{value}%' } }),
      series: [{ name: '持仓天数与收益', type: 'scatter', symbolSize: 7, data: distribution.points.map(p => ({ value: p, itemStyle: { color: p[1] < 0 ? color.down : color.up } })) }],
    }
    return { hist, scatter }
  }, [distribution, color])

  const cell = (value: number | null) => value == null || value === 0 ? undefined : {
    color: 'var(--ink)',
    background: `color-mix(in srgb, ${value < 0 ? 'var(--cn-down)' : 'var(--cn-up)'} ${8 + Math.min(Math.abs(value) * 220, 26)}%, var(--panel))`,
  }

  return <div className="min-w-0 space-y-4" aria-label="专业回测图表">
    <section className="panel min-w-0" aria-label="净值、回撤与仓位三联图">
      <div className="panel-head flex-wrap gap-2 border-b border-[var(--line)]">
        <h2 className="m-0 text-base font-semibold">净值、回撤与仓位</h2>
        {toolbar}
        <div className="seg ml-auto" role="group" aria-label="净值显示方式">
          {(Object.entries(displayModes) as [Mode, string][]).map(([key, text]) => <button key={key} type="button" aria-pressed={mode === key} className={mode === key ? 'on' : ''} onClick={() => setMode(key)}>{text}</button>)}
        </div>
      </div>
      <div className="px-2 py-2"><EChart option={linked} height={400} /></div>
    </section>

    {/* v6.1 P2-3：热力矩阵超过 8 年时在框里滚动，滚动收益与盈亏分布宽屏并排，免得“专业图表”一个标签就占三屏多。 */}
    <section className="panel min-w-0 overflow-hidden" aria-label="月度收益热力矩阵">
      <div className="panel-head border-b border-[var(--line)]"><h2 className="m-0 text-base font-semibold">月度收益热力矩阵</h2></div>
      <div className="table-scroll max-h-80 overflow-y-auto">
        <table className="table static text-xs tabular-nums">
          <thead><tr><th scope="col">年份</th>{Array.from({ length: 12 }, (_, i) => <th key={i} scope="col" className="num">{i + 1}月</th>)}<th scope="col" className="num">全年</th></tr></thead>
          <tbody>{months.map(row => <tr key={row.year}>
            <th scope="row">{row.year}</th>{[...row.months, row.total].map((v, i) => <td key={i} className={`num whitespace-nowrap ${i === 12 ? 'font-semibold' : ''}`} style={cell(v)}>{signedPct(v !== null && Math.abs(v) < 0.0005 ? 0 : v)}</td>)}
          </tr>)}</tbody>
        </table>
      </div>
    </section>

    <div className={distribution ? 'grid min-w-0 gap-4 xl:grid-cols-2' : 'min-w-0'}>
    <section className="panel min-w-0" aria-label="滚动 250 日收益与超额">
      <div className="panel-head border-b border-[var(--line)]"><h2 className="m-0 text-base font-semibold">滚动 250 日收益与超额</h2></div>
      {rolling ? <div className="px-2 py-2"><EChart option={rolling} height={260} /></div> : <EmptyState title="首个滚动收益需要覆盖 250 个交易日的变化。" action={null} />}
    </section>

    {distribution && <section className="panel min-w-0" aria-label="交易盈亏分布">
      <div className="panel-head border-b border-[var(--line)]"><h2 className="m-0 text-base font-semibold">交易盈亏分布</h2></div>
      {tradeOptions ? <div className="grid gap-1 p-3 lg:grid-cols-2 xl:grid-cols-1">
        <div className="min-w-0"><h3 className="m-0 pl-2 text-xs font-medium">已平仓交易的收益区间</h3><EChart option={tradeOptions.hist} height={205} /></div>
        <div className="min-w-0"><h3 className="m-0 pl-2 text-xs font-medium">持仓天数与单笔收益率</h3><EChart option={tradeOptions.scatter} height={205} /></div>
      </div> : <EmptyState title="暂无已平仓交易。" action={null} />}
    </section>}
    </div>
  </div>
}
