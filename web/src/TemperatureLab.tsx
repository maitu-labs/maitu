import { Fragment, useMemo, useRef, useState } from 'react'
import { api, type FullParams, type TemperatureLabResp } from './api'
import { fmtNumber } from './fmt'
import { useToast } from './ui/Feedback'
import EChart, { type EChartsOption } from './EChart'
import { EmptyState, LoadingState, ErrorState } from './ui/StateViews'
import { BacktestWorkbench } from './BacktestWorkbench'
import { PageHeader } from './ui/PageHeader'

// V16：参数名与白话解释；v5 起解释只在悬停里（L1），未运行时不再只剩一张表单。
const PARAM_LABEL: Record<string, string> = { baseCheap: '便宜底仓', baseFair: '合理底仓', baseExpensive: '昂贵底仓', step: '加减仓步长', cheapBelow: '便宜阈值', expensiveAbove: '昂贵阈值', emaSpan: '平滑窗口' }
const PARAM_HINT: Record<string, string> = {
  baseCheap: '估值便宜时的基础仓位，0.8 即 80%',
  baseFair: '估值合理时的基础仓位',
  baseExpensive: '估值昂贵时的基础仓位',
  step: '温度过冷或过热时，在底仓上加减多少仓位',
  cheapBelow: '温度低于这个值算“冷”，开始加仓',
  expensiveAbove: '温度高于这个值算“热”，开始减仓',
  emaSpan: '温度平滑的天数，越大越不容易来回折腾',
}

const input = 'h-8 rounded border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2 text-xs mono text-[var(--ink)]'

/** embedded：嵌在策略回测页里（不再画页面外壳）；单独打开旧地址 #/research/temperature-lab 时为 false（W11 之前保留）。 */
export default function TemperatureLab({ embedded = false }: { embedded?: boolean }) {
  const [values, setValues] = useState({ baseCheap: '0.6,0.8', baseFair: '0.4,0.5', baseExpensive: '0.2', step: '0.1,0.2', cheapBelow: '25,30', expensiveAbove: '70,75', emaSpan: '3,5' })
  const [result, setResult] = useState<TemperatureLabResp>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [expandedVersion, setExpandedVersion] = useState<string | null>(null)
  const controller = useRef<AbortController | null>(null)
  const toast = useToast()
  const parse = (value: string) => value.split(/[,，\s]+/).filter(Boolean).map(Number).filter(Number.isFinite)
  const run = async () => {
    controller.current?.abort()
    const next = new AbortController()
    controller.current = next
    setBusy(true); setError('')
    try {
      setResult(await api.temperatureLab({ trainMonths: 36, testMonths: 12, stepMonths: 12, grid: { baseCheap: parse(values.baseCheap), baseFair: parse(values.baseFair), baseExpensive: parse(values.baseExpensive), step: parse(values.step), cheapBelow: parse(values.cheapBelow), expensiveAbove: parse(values.expensiveAbove), emaSpan: parse(values.emaSpan) } }, next.signal))
    } catch (e) {
      if (!(e instanceof DOMException && e.name === 'AbortError')) setError(e instanceof Error ? e.message : String(e))
    } finally {
      if (controller.current === next) { controller.current = null; setBusy(false) }
    }
  }
  const cancel = () => controller.current?.abort()
  const savePending = async (params: FullParams) => {
    try { await api.saveParams('温度计实验室候选（待确认）', params, false); toast.success('候选参数集已保存，请在参数页确认生效') }
    catch (e) { setError(e instanceof Error ? e.message : String(e)) }
  }
  const heatmap = useMemo<EChartsOption | null>(() => {
    const points = result?.heatmap ?? []
    if (!points.length) return null
    const xs = [...new Set(points.map((point) => point.x))].sort((a, b) => a - b)
    const ys = [...new Set(points.map((point) => point.y))].sort((a, b) => a - b)
    const data = points.map((point) => [xs.indexOf(point.x), ys.indexOf(point.y), point.value])
    return { tooltip: { formatter: (item: unknown) => { const value = (item as { value?: number[] }).value ?? []; return `便宜底仓 ${fmtNumber(xs[value[0]], 2)}<br/>合理底仓 ${fmtNumber(ys[value[1]], 2)}<br/>综合分 ${fmtNumber(value[2], 2)}` } }, grid: { top: 24, right: 20, bottom: 42, left: 56 }, xAxis: { type: 'category', data: xs.map((value) => fmtNumber(value, 2)), name: '便宜底仓' }, yAxis: { type: 'category', data: ys.map((value) => fmtNumber(value, 2)), name: '合理底仓' }, visualMap: { min: Math.min(...points.map((point) => point.value)), max: Math.max(...points.map((point) => point.value)), precision: 2, calculable: true, orient: 'horizontal', left: 'center', top: 0 }, series: [{ type: 'heatmap', data, label: { show: xs.length * ys.length <= 36, formatter: (item: unknown) => fmtNumber(((item as { value?: number[] }).value ?? [])[2], 2) } }] }
  }, [result])
  const oosChart = useMemo<EChartsOption | null>(() => {
    const curve = result?.oosCurve
    const curveDates = curve?.dates ?? []
    if (!curveDates.length) return null
    const dates: string[] = [], equity: (number | null)[] = [], benchmark: (number | null)[] = []
    const breaks = new Set(curve?.breaks ?? [])
    const curveEquity = curve?.equity ?? []
    const curveBenchmark = curve?.benchmark ?? []
    curveDates.forEach((date, index) => {
      if (breaks.has(index)) {
        dates.push('')
        equity.push(null)
        benchmark.push(null)
      }
      dates.push(date)
      equity.push(curveEquity[index] ?? null)
      benchmark.push(curveBenchmark[index] ?? null)
    })
    return { tooltip: { trigger: 'axis' }, legend: { top: 0, data: ['样本外策略', '沪深300'] }, grid: { top: 52, right: 20, bottom: 36, left: 52 }, xAxis: { type: 'category', data: dates }, yAxis: { type: 'value', scale: true }, series: [{ type: 'line', name: '样本外策略', data: equity, showSymbol: false }, { type: 'line', name: '沪深300', data: benchmark, showSymbol: false }] }
  }, [result])
  const lastCompleteTestTo = result?.lastCompleteTestTo ?? ''
  // v5 W8（方案 5.3、6.6）：参数网格是策略回测的第 5 个工作台（#/strategy/backtest?workbench=lab），统一“左参数 + 右结果”。
  // 参数说明从每个输入框下的灰字改成悬停（L1）；口径（滚动窗、样本外、只生成待确认参数集）在帮助抽屉里。
  const workbench = <BacktestWorkbench workbench="lab" paramsTitle="参数网格"
    paramsActions={<>
      <button type="button" className="btn btn-primary h-7 px-2.5 text-xs" disabled={busy} onClick={run} title="单次最多 2,000 组，可以随时取消">{busy ? '搜索中…' : '运行参数网格'}</button>
      {busy && <button type="button" className="btn btn-ghost h-7 px-2 text-xs" onClick={cancel}>取消</button>}
    </>}
    params={<>
      <p className="m-0 text-xs text-[var(--ink-3)]">每格可填多个值，用逗号分隔</p>
      <div className="bt-form">
        {Object.entries(values).map(([key, value]) => <label key={key} title={PARAM_HINT[key]}><span>{PARAM_LABEL[key]}</span><input className={input} value={value} onChange={(e) => setValues((current) => ({ ...current, [key]: e.target.value }))} /></label>)}
      </div>
    </>}>
    {error && <ErrorState error={error} />}
    {!result && busy && <section className="panel p-4"><LoadingState inline label="正在逐组回测参数网格，组数多时可能要几十秒到几分钟…" /></section>}
    {!result && !busy && !error && <section className="panel" data-ux-block="lab-empty"><EmptyState title="还没有运行参数网格" hint="点「运行参数网格」后，这里会按样本外成绩列出候选参数，并和当前生效参数对比收益、夏普与回撤；觉得更好的可以保存为待确认参数集。默认网格共 64 组。" action={{ label: '运行参数网格', onClick: () => void run(), disabled: busy }} /></section>}
    {result && <section className="panel overflow-hidden"><div className="panel-head"><strong>样本外候选排序</strong><span className="muted text-xs">共 {result.count} 组 · {result.windows ?? 0} 个滚动窗（训练 {result.trainMonths ?? 36} 个月 / 测试 {result.testMonths ?? 12} 个月） · 当前生效 {result.activeVersion}</span></div><div className="grid grid-cols-1 gap-2 border-b border-[var(--line)] bg-[var(--bg-subtle)] p-3 text-xs sm:grid-cols-3"><span>当前生效样本外夏普 <strong className="mono">{fmtNumber(result.activeOutSharpe, 2)}</strong></span><span>当前生效样本外收益 <strong className="mono">{fmtNumber((result.activeOutReturn ?? 0) * 100, 1)}%</strong></span><span>当前生效样本外回撤 <strong className="mono">{fmtNumber((result.activeOutDrawdown ?? 0) * 100, 1)}%</strong></span></div>{(result.inertDims ?? []).length ? <div className="border-b border-[var(--line)] px-3 py-2 text-xs text-[var(--ink-2)]">以下维度在本样本内对结果无影响：{(result.inertDims ?? []).join('、')}</div> : null}<div className="table-scroll"><table className="table static"><thead><tr><th>排名</th><th>参数版本</th><th className="num">样本外夏普</th><th className="num">样本外收益</th><th className="num">最大回撤</th><th className="num">稳定性惩罚</th><th className="num">综合分</th><th>操作</th></tr></thead><tbody>{(result.candidates ?? []).map((candidate, index) => { const expanded = expandedVersion === candidate.version; const equivalent = (candidate.equivalentCount ?? 0) > 1; return <Fragment key={candidate.version}><tr><td>{index + 1}</td><td className="mono">{candidate.version}{equivalent && <button type="button" className="btn btn-ghost ml-2 h-7 px-2 text-xs" onClick={() => setExpandedVersion(expanded ? null : candidate.version)}>{expanded ? '收起' : `等价参数 ${candidate.equivalentCount} 组`}</button>}</td><td className="num mono">{fmtNumber(candidate.outSharpe, 2)}</td><td className="num mono">{fmtNumber(candidate.outReturn * 100, 1)}%</td><td className="num mono">{fmtNumber(candidate.outDrawdown * 100, 1)}%</td><td className="num mono">{fmtNumber(candidate.stabilityPenalty, 2)}</td><td className="num mono font-semibold">{fmtNumber(candidate.score, 2)}</td><td><button type="button" className="btn btn-ghost h-7 px-2 text-xs" onClick={() => savePending(candidate.params)}>生成待确认参数集</button></td></tr>{expanded && (candidate.equivalentParams ?? []).map((params, equivalentIndex) => { const values = params as Record<string, unknown>; return <tr key={`${candidate.version}-${equivalentIndex}`}><td></td><td colSpan={7} className="text-xs text-[var(--ink-2)]">{(candidate.equivalentVersions ?? [])[equivalentIndex] ?? candidate.version}：<span className="mono">低估线 {fmtNumber(Number(values.cheapBelow), 2)} · 昂贵线 {fmtNumber(Number(values.expensiveAbove), 2)} · EMA {fmtNumber(Number(values.emaSpan), 0)} · 底仓 {JSON.stringify(values.position ?? {})}</span></td></tr> })}</Fragment> })}</tbody></table></div></section>}
    {result && (heatmap || oosChart) && <section className="grid gap-3 lg:grid-cols-2"><div className="panel overflow-hidden"><div className="panel-head"><strong>参数二维热力图</strong><span className="muted text-xs">便宜底仓 × 合理底仓，颜色为样本外综合分</span></div>{heatmap && <div className="p-2"><EChart option={heatmap} height={300} /></div>}</div><div className="panel overflow-hidden"><div className="panel-head"><strong>样本外拼接曲线</strong><span className="muted text-xs">按滚动测试窗连接，避免把训练区间成绩混入{lastCompleteTestTo && ` · 最后一个完整测试窗截至 ${lastCompleteTestTo}`}</span></div>{oosChart && <div className="p-2"><EChart option={oosChart} height={300} /></div>}</div></section>}
  </BacktestWorkbench>
  if (embedded) return workbench
  return <div className="page">
    <PageHeader title="温度计模型研究实验室" page="temperature-lab" />
    {lastCompleteTestTo && <p className="m-0 text-xs text-[var(--ink-3)]">最后一个完整测试窗截至 {lastCompleteTestTo}</p>}
    {workbench}
  </div>
}
