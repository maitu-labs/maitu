import { fmtNumber, signedPct } from '../../fmt'
import { useMemo, useState } from 'react'
import { api, type FrontierPoint, type PortfolioAdvanced as AdvancedData, type PortfolioAllocation, type PortfolioStress } from '../../api'
import EChart, { type EChartsOption } from '../../EChart'
import { useChartTheme } from '../../hooks/useChartTheme'
import { portfolioBenchmark } from './portfolioView'
import { ErrorState } from '../../ui/StateViews'

export const METHOD_NAMES: Record<string, string> = { inverse_vol: '逆波动率', risk_parity: '风险平价', min_variance: '最小方差', max_sharpe: '最大夏普' }
const percent = (value: number) => `${fmtNumber(100 * value,1)}%`
const point = (row: FrontierPoint) => [row.vol * 100, row.ret * 100]

function StressCell({ stats }: { stats: PortfolioStress | null }) {
  if (!stats) return <td className="muted">覆盖不足</td>
  return <td className="whitespace-nowrap text-xs tabular-nums">
    <div className="font-medium">{signedPct(stats.return)}</div>
    <div className="muted">回撤 {signedPct(stats.maxDrawdown)}</div>
    <div className="muted">{stats.recoveryDays === null ? '截至样本末未修复' : stats.recoveryDays === 0 ? '无回撤' : `修复 ${stats.recoveryDays} 日`}</div>
  </td>
}

export default function PortfolioAdvanced({ id, onTrial }: { id: number; onTrial: (solution: PortfolioAllocation) => void }) {
  const [maxWeight, setMaxWeight] = useState('100')
  const [data, setData] = useState<AdvancedData>()
  const [selected, setSelected] = useState('risk_parity')
  const [working, setWorking] = useState(false)
  const [error, setError] = useState('')
  const chartTheme = useChartTheme()
  const allocation = data?.allocation
  const solution = allocation?.allocations?.find(item => item.method === selected)

  const load = async () => {
    setWorking(true)
    setError('')
    try { setData(await api.advancedPortfolio(id, Number(maxWeight) / 100)) }
    catch (e) { setData(undefined); setError(e instanceof Error ? e.message : String(e)) }
    finally { setWorking(false) }
  }

  const frontier = useMemo<EChartsOption | null>(() => {
    if (!allocation?.cloud?.length) return null
    const accent = chartTheme.css('--accent'), ink = chartTheme.css('--ink-2')
    return { animation: false, tooltip: { trigger: 'item', confine: true,
      valueFormatter: (value: unknown) => Array.isArray(value) ? `${fmtNumber(Number(value[0]),2)}% 年化波动 · ${fmtNumber(Number(value[1]),2)}% 年化收益` : '—' },
      grid: { top: 44, bottom: 49, left: 55, right: 32 },
      legend: { type: 'scroll', top: 0, left: 8, right: 10 },
      xAxis: { type: 'value', name: '年化波动', nameLocation: 'middle', nameGap: 27, scale: true, axisLabel: { formatter: '{value}%' } },
      yAxis: { type: 'value', name: '年化收益', nameGap: 10, scale: true, axisLabel: { formatter: '{value}%' } },
      series: [
        { name: '可行组合样本', type: 'scatter', data: allocation.cloud.map(point), symbolSize: 4, itemStyle: { color: ink, opacity: .38 } },
        { name: '采样有效前沿', type: 'line', showSymbol: false, data: (allocation.frontier ?? []).map(point), lineStyle: { color: accent, width: 2 } },
        { name: '优化权重', type: 'scatter', symbolSize: 9, data: (allocation.allocations ?? []).map(item => ({ name: METHOD_NAMES[item.method], value: point(item) })), itemStyle: { color: chartTheme.css('--warn') } },
      ],
    }
  }, [allocation, chartTheme])

  const heatmap = useMemo<EChartsOption | null>(() => {
    if (!allocation?.corr || allocation.assets.length < 2) return null
    const axes = allocation.assets.map(asset => asset.label || asset.key)
    const values = allocation.corr.flatMap((row, y) => row.flatMap((value, x) => value == null ? [] : [[x, y, +fmtNumber(value,3)]]))
    return { animation: false, grid: { top: 8, left: 78, right: 18, bottom: 65 },
      tooltip: { trigger: 'item', confine: true, valueFormatter: (v: unknown) => Array.isArray(v) ? `相关系数 ${fmtNumber(Number(v[2]),3)}` : '—' },
      xAxis: { type: 'category', data: axes, axisLabel: { rotate: 25, width: 75, overflow: 'truncate', hideOverlap: true } },
      yAxis: { type: 'category', data: axes, axisLabel: { width: 66, overflow: 'truncate', hideOverlap: true } },
      visualMap: { min: -1, max: 1, length: 130, orient: 'horizontal', left: 'center', bottom: 1,
        textStyle: { color: chartTheme.css('--ink-2') }, inRange: { color: [chartTheme.css('--t-cold-2'), chartTheme.css('--panel'), chartTheme.css('--t-hot-2')] } },
      series: [{ type: 'heatmap', data: values, label: { show: axes.length <= 6, color: chartTheme.css('--ink') } }],
    }
  }, [allocation, chartTheme])

  return <div className="min-w-0 space-y-4">
    <section className="panel min-w-0 overflow-hidden" aria-label="权重优化与有效前沿">
      <div className="panel-head flex-wrap border-b border-[var(--line)]">
        <strong>权重优化与有效前沿</strong>
        <label className="ml-auto flex items-center gap-2 text-xs">单资产上限<input type="number" min={1} max={100} step="any" value={maxWeight} onChange={(e) => setMaxWeight(e.target.value)} className="h-8 w-20 rounded border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2" />%</label>
        <button type="button" className="btn" disabled={working || !(Number(maxWeight) > 0 && Number(maxWeight) <= 100)} onClick={() => void load()}>{working ? '计算中…' : '计算优化与压力情景'}</button>
      </div>
      {error && <ErrorState error={error} className="m-3" />}
      {!data && !error && <p className="muted m-0 px-4 py-3 text-xs">上限用于最小方差、最大夏普和前沿采样。风险平价按风险贡献分配。</p>}
      {allocation?.note && <p className="muted px-4 text-xs">{allocation.note}</p>}
      {allocation?.missing.length ? <p className="muted px-4 text-xs">无可用重叠行情：{allocation.missing.map(key => key.split(':').at(-1)).join('、')}</p> : null}
      {frontier && <><p className="muted m-0 px-4 pt-3 text-xs tabular-nums">{allocation?.from} 至 {allocation?.to} · {allocation?.samples} 组共同交易日收益 · 300 个权重样本</p>
        <div className="p-2"><EChart option={frontier} height={285} /></div></>}
      {solution && <>
        <div className="flex flex-wrap items-center gap-2 border-y border-[var(--line)] px-4 py-2 text-xs">
          <label className="flex items-center gap-1.5">查看权重<select value={selected} onChange={(e) => setSelected(e.target.value)}>
            {allocation?.allocations?.map(item => <option key={item.method} value={item.method}>{METHOD_NAMES[item.method]}</option>)}
          </select></label>
          <span className="muted tabular-nums">年化收益 {signedPct(solution.ret)} · 波动 {percent(solution.vol)} · 夏普 {fmtNumber(solution.sharpe,2) ?? '—'}</span>
          {(solution.method === 'risk_parity' || solution.method === 'max_sharpe') && <button type="button" className="btn ml-auto" onClick={() => onTrial(solution)}>试算{METHOD_NAMES[solution.method]}</button>}
        </div>
        <div className="table-scroll max-h-64 overflow-auto"><table className="table static"><thead><tr><th>标的</th><th className="num">建议权重</th><th className="num">风险贡献</th></tr></thead>
          <tbody>{allocation?.assets.map(asset => <tr key={asset.key}><th scope="row">{asset.label}</th><td className="num">{percent(solution.weights[asset.key])}</td><td className="num">{percent(solution.riskContribution[asset.key])}</td></tr>)}</tbody>
        </table></div>
      </>}
    </section>

    {heatmap && <section className="panel min-w-0" aria-label="共同交易日相关性"><div className="panel-head border-b border-[var(--line)]"><strong>共同交易日相关性</strong></div>
      <div className="p-2"><EChart option={heatmap} height={290} /></div>
    </section>}

    {data && <section className="panel min-w-0 overflow-hidden" aria-label="历史压力情景">
      <div className="panel-head border-b border-[var(--line)]"><strong>历史压力情景</strong><span className="muted text-xs">窗口起点按目标权重买入；修复日数自最大回撤低点起计。</span></div>
      <div className="table-scroll"><table className="table static"><thead><tr><th>情景与有效区间</th><th>当前组合</th><th>等权组合</th><th>{portfolioBenchmark}</th></tr></thead><tbody>
        {data.stress.map(item => <tr key={item.name}>
          <th scope="row"><div>{item.name}</div><div className="muted whitespace-nowrap text-xs tabular-nums">{item.dataFrom || item.from || '—'} 至 {item.dataTo || item.to || '—'}</div></th>
          <StressCell stats={item.portfolio} /><StressCell stats={item.equal} /><StressCell stats={item.benchmark} />
        </tr>)}
      </tbody></table></div>
    </section>}
  </div>
}

