import { fmtNumber, pct, signedPct } from '../../../fmt'
import { useMemo, useState, type FormEvent } from 'react'
import { api, type CustomBacktestResult, type CustomRule, type CustomSpec, type CustomStrategyItem, type DiagnosticsConfig, type RotationSpec, type ScanAxis, type ScanResult, type StrategyDiagnosticsResult, type YearlyStat } from '../../../api'
import EChart from '../../../EChart'
import { Delta } from '../../../ui/Delta'
import { Panel } from '../../../ui/Panel'
import { useChartTheme } from '../../../hooks/useChartTheme'
import { ErrorState } from '../../../ui/StateViews'


export function StrategyYearly({ years }: { years: YearlyStat[] }) {
  if (!years.length) return null
  return <Panel title="分年度收益">
    <div className="table-scroll"><table className="table static"><thead><tr><th>年度</th><th className="num">策略</th><th className="num">基准</th><th className="num">超额</th><th className="num">最大回撤</th></tr></thead><tbody>
      {years.map((row) => <tr key={row.year}><th scope="row">{row.year}</th><td className="num"><Delta value={row.return} digits={1} /></td><td className="num"><Delta value={row.benchmark} digits={1} /></td><td className="num"><Delta value={row.excess} digits={1} /></td><td className="num">{pct(row.maxDD)}</td></tr>)}
    </tbody></table></div>
  </Panel>
}

const labels = { return: '收益', sharpe: '夏普比率', maxDD: '最大回撤' }
type ScanOption = Omit<ScanAxis, 'values'> & { key: string; label: string; condition?: CustomRule }
type Compared = { id: number; name: string; result: CustomBacktestResult }

function axesFor(spec: CustomSpec): ScanOption[] {
  const options: ScanOption[] = [
    { key: 'stopLossPct', label: '止损百分比', field: 'stopLossPct' },
    { key: 'takeProfitPct', label: '止盈百分比', field: 'takeProfitPct' },
    { key: 'trailingPct', label: '移动止盈百分比', field: 'trailingPct' },
  ]
  for (const [side, rules, label] of [['buy', spec.buyRules, '买入'], ['sell', spec.sellRules, '卖出']] as const) {
    rules.forEach((rule, index) => {
      for (const [field, fieldLabel] of [['param1', '周期一'], ['param2', '周期二'], ['value', '阈值']] as const) {
        if (rule[field] === undefined || (field !== 'value' && !rule[field])) continue
        options.push({ key: `${side}-${index}-${field}`, label: `${label}条件 ${index + 1} · ${fieldLabel}`, side, rule: index, field, condition: rule })
      }
    })
  }
  return options
}

/** v6-W6：saved 不传时不显示“已保存策略对比”（编辑页的对比栏用 /api/strategies/compare 承担）。 */
export default function StrategyDiagnostics({ spec, saved }: { spec: CustomSpec; saved?: CustomStrategyItem[] }) {
  const options = axesFor(spec)
  const [x, setX] = useState<ScanOption>()
  const [y, setY] = useState<ScanOption>()
  const [xValues, setXValues] = useState('4, 6, 8, 10, 12')
  const [yValues, setYValues] = useState('5, 10, 15, 20')
  const [metric, setMetric] = useState<keyof typeof labels>('return')
  const [scan, setScan] = useState<{ result: ScanResult; axisLabels: string[] } | null>(null)
  const [ids, setIDs] = useState<number[]>([])
  const [compared, setCompared] = useState<Compared[]>([])
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')

  // 条件删除会改变索引，需要按条件本身确认扫描轴仍指向同一条规则。
  const currentOption = (selected?: ScanOption) => options.find((option) =>
    selected && option.side === selected.side && option.field === selected.field && option.condition === selected.condition,
  )
  const effectiveX = currentOption(x) ?? options[0]
  const selectedY = currentOption(y)
  const effectiveY = selectedY?.key === effectiveX.key ? undefined : selectedY

  const runScan = async () => {
    const inputs: [ScanOption, string][] = [[effectiveX, xValues]]
    if (effectiveY) inputs.push([effectiveY, yValues])
    const axes: ScanAxis[] = []
    const axisLabels: string[] = []
    for (const [option, text] of inputs) {
      const values = text.split(/[,，、\s]+/).filter(Boolean).map(Number)
      if (values.length < 2 || values.length > 12 || !values.every(Number.isFinite)) {
        setError('每个参数填写 2–12 个数值，以逗号或空格分隔')
        return
      }
      axes.push({ field: option.field, side: option.side, rule: option.rule, values })
      axisLabels.push(option.label)
    }
    setBusy('scan')
    setError('')
    try { setScan({ result: await api.scanCustomBacktest(spec, axes), axisLabels }) }
    catch (e) { setError(e instanceof Error ? e.message : String(e)) }
    finally { setBusy('') }
  }
  const compare = async () => {
    setBusy('compare')
    setError('')
    try {
      const chosen = (saved ?? []).filter((item) => ids.includes(item.id))
      setCompared(await Promise.all(chosen.map(async (item) => ({ id: item.id, name: item.name, result: (await api.runCustomBacktest(item.spec)).result }))))
    } catch (e) { setError(e instanceof Error ? e.message : String(e)) }
    finally { setBusy('') }
  }
  const values = scan?.result.cells.flatMap((row) => row.map((cell) => cell[metric])) ?? []
  const low = Math.min(...values)
  const high = Math.max(...values)
  const calendar = [...new Set(compared.flatMap(({ result }) => result.dates ?? []))].sort()

  return <section className="panel p-4">
    <h2 className="mt-0 text-base font-semibold">策略稳健性检验</h2>
    {error && <ErrorState error={error} />}
    <h3 className="mt-3 text-base font-semibold">参数扫描</h3>
    <div className="flex flex-wrap items-end gap-3 text-xs">
      <label className="grid gap-1">横轴参数<select value={effectiveX.key} onChange={(e) => {
        setX(options.find((o) => o.key === e.target.value))
        if (effectiveY?.key === e.target.value) setY(undefined)
      }}>{options.map((o) => <option key={o.key} value={o.key}>{o.label}</option>)}</select></label>
      <label className="grid gap-1">横轴取值<input value={xValues} onChange={(e) => setXValues(e.target.value)} /></label>
      <label className="grid gap-1">纵轴参数<select value={effectiveY?.key ?? ''} onChange={(e) => setY(options.find((o) => o.key === e.target.value))}><option value="">单参数扫描</option>{options.filter((o) => o.key !== effectiveX.key).map((o) => <option key={o.key} value={o.key}>{o.label}</option>)}</select></label>
      {effectiveY && <label className="grid gap-1">纵轴取值<input value={yValues} onChange={(e) => setYValues(e.target.value)} /></label>}
      <button type="button" className="btn" disabled={!!busy} onClick={runScan}>{busy === 'scan' ? '扫描中…' : '运行扫描'}</button>
    </div>
    {scan && <div className="mt-3 grid gap-2 text-xs">
      <label className="justify-self-start">热力图指标 <select value={metric} onChange={(e) => setMetric(e.target.value as keyof typeof labels)}>
        {Object.entries(labels).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
      </select></label>
      <div className="table-scroll"><table className="table static"><caption>{scan.axisLabels.join(' × ')}</caption><thead><tr><th>参数值</th>{scan.result.axes[0].values.map((value) => <th key={value} className="num">{value}</th>)}</tr></thead><tbody>
        {scan.result.cells.map((row, index) => <tr key={index}><th scope="row">{scan.result.axes[1]?.values[index] ?? '结果'}</th>{row.map((cell, column) => <td key={column} className="num" style={{ backgroundColor: `color-mix(in srgb, var(--accent) ${high > low ? 7 + (cell[metric] - low) / (high - low) * 27 : 12}%, var(--panel))` }}>{metric === 'sharpe' ? fmtNumber(cell[metric],2) : pct(cell[metric])}</td>)}</tr>)}
      </tbody></table></div>
    </div>}
    <WalkForwardDiagnostics spec={spec} axis={effectiveX} axisLabel={effectiveX.label} candidates={xValues} />
    {saved && <>
    <h3 className="mt-5 text-base font-semibold">已保存策略对比</h3>
    <div className="flex flex-wrap items-center gap-3 text-xs">
      {saved.length < 2 && <span className="muted">保存至少两条策略后可对比。</span>}
      {saved.map((item) => <label className="flex items-center gap-1.5" key={item.id}><input type="checkbox" checked={ids.includes(item.id)} disabled={ids.length >= 4 && !ids.includes(item.id)} onChange={(e) => setIDs(e.target.checked ? [...ids, item.id] : ids.filter((id) => id !== item.id))} />{item.name}</label>)}
      <button type="button" className="btn" disabled={!!busy || saved.filter((item) => ids.includes(item.id)).length < 2} onClick={compare}>{busy === 'compare' ? '对比中…' : '对比已选策略'}</button>
    </div>
    {compared.length > 0 && <>
      <EChart height={270} option={{ legend: {}, tooltip: { trigger: 'axis' }, xAxis: { type: 'category', data: calendar }, yAxis: { type: 'value', scale: true }, series: compared.map(({ name, result }) => {
        const byDate = new Map((result.dates ?? []).map((date, index) => [date, result.equity[index]]))
        return { name, type: 'line', showSymbol: false, data: calendar.map((date) => byDate.get(date) ?? null) }
      }) }} />
      <div className="table-scroll"><table className="table static"><thead><tr><th>策略</th><th>实际区间</th><th className="num">收益</th><th className="num">夏普</th><th className="num">最大回撤</th></tr></thead><tbody>{compared.map(({ id, name, result }) => <tr key={id}><th scope="row">{name}</th><td className="mono whitespace-nowrap">{result.from} 至 {result.to}</td><td className="num"><Delta value={result.summary.totalRet} digits={1} /></td><td className="num">{fmtNumber(result.summary.sharpe,2)}</td><td className="num">{pct(result.summary.maxDD)}</td></tr>)}</tbody></table></div>
    </>}
    </>}
  </section>
}

export function RotationDiagnostics({ spec }: { spec: RotationSpec }) {
  const [axis, setAxis] = useState('lookback')
  const [candidates, setCandidates] = useState('10, 20, 40, 60')
  const options = [
    { key: 'lookback', label: '回看交易日', values: '10, 20, 40, 60' },
    { key: 'top', label: '持有数量', values: `1, 2${spec.universe.length >= 3 ? ', 3' : ''}` },
    ...(spec.frequency === 'days' ? [{ key: 'every', label: '调仓间隔', values: '5, 10, 20' }] : []),
    ...(spec.filter === 'ma' ? [{ key: 'filterMA', label: '避险均线', values: '20, 60, 120' }] : []),
  ]
  const selected = options.find((item) => item.key === axis) ?? options[0]
  return <section className="panel p-4" aria-label="轮动稳健性检验">
    <div className="flex flex-wrap items-end gap-3 text-xs">
      <label className="grid gap-1">走步参数<select value={selected.key} onChange={(e) => {
        const next = options.find((o) => o.key === e.target.value) ?? options[0]
        setAxis(next.key); setCandidates(next.values)
      }}>{options.map((o) => <option value={o.key} key={o.key}>{o.label}</option>)}</select></label>
      <label className="grid gap-1">候选取值<input value={axis === selected.key ? candidates : selected.values} onChange={(e) => { setAxis(selected.key); setCandidates(e.target.value) }} /></label>
    </div>
    <WalkForwardDiagnostics spec={{ rotation: spec }} axis={{ field: selected.key }} axisLabel={selected.label}
      candidates={axis === selected.key ? candidates : selected.values} isRotation />
  </section>
}

function WalkForwardDiagnostics({ spec, axis, axisLabel, candidates, isRotation }: {
  spec: CustomSpec | { rotation: RotationSpec }; axis: Omit<ScanAxis, 'values'>; axisLabel: string; candidates: string; isRotation?: boolean
}) {
  const [trainMonths, setTrain] = useState(24)
  const [testMonths, setTest] = useState(12)
  const [stepMonths, setStep] = useState(12)
  const [runs, setRuns] = useState(1000)
  const [result, setResult] = useState<{ data: StrategyDiagnosticsResult; label: string }>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const chartTheme = useChartTheme()
  const run = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    const values = candidates.split(/[,，、\s]+/).filter(Boolean).map(Number)
    if (values.length < 2 || values.length > 12 || !values.every(Number.isFinite) || new Set(values).size !== values.length) {
      setError('请输入 2–12 个不同的候选数值。')
      return
    }
    const config: DiagnosticsConfig = { axis: { field: axis.field, side: axis.side, rule: axis.rule, values }, trainMonths, testMonths, stepMonths, runs }
    setError('')
    setBusy(true)
    try { setResult({ data: await api.strategyDiagnostics(spec, config), label: axisLabel }) }
    catch (e) { setError(e instanceof Error ? e.message : String(e)) }
    finally { setBusy(false) }
  }

  const charts = useMemo(() => {
    if (!result) return undefined
    const { walk, monteCarlo } = result.data
    const colors = [chartTheme.css('--accent'), chartTheme.css('--ink-2')]
    const walkChart = {
      animation: false, tooltip: { trigger: 'axis' }, legend: {}, grid: { left: 54, right: 20, top: 34, bottom: 32 },
      xAxis: { type: 'category', data: walk.dates }, yAxis: { type: 'value', scale: true },
      series: [walk.equity, walk.benchmark].map((data, i) => ({ type: 'line', name: ['样本外策略净值', '同区间基准'][i], showSymbol: false,
        lineStyle: { color: colors[i], type: i === 0 ? 'solid' : 'dashed' }, data })),
    }
    const stressChart = monteCarlo && {
      animation: false, tooltip: { trigger: 'axis', valueFormatter: (value: number) => pct(value) },
      grid: { left: 70, right: 24, top: 8, bottom: 24 },
      xAxis: { type: 'value', axisLabel: { formatter: pct } },
      yAxis: { type: 'category', data: ['P5', 'P25', 'P50', 'P75', 'P95'].reverse() },
      series: [{ type: 'bar', name: '终值收益', data: [monteCarlo.p95, monteCarlo.p75, monteCarlo.p50, monteCarlo.p25, monteCarlo.p5]
        .map((value) => ({ value, itemStyle: { color: chartTheme.css(value < 0 ? '--cn-down' : '--cn-up') } })) }],
    }
    return { walkChart, stressChart }
  }, [result, chartTheme])

  return <div className="mt-5 border-t border-[var(--line)] pt-3">
    <h3 className="mt-0 text-base font-semibold">走步前向与蒙特卡洛压力测试</h3>
    <form onSubmit={run} className="flex flex-wrap items-end gap-3 text-xs">
      {([
        { label: '训练窗口（月）', value: trainMonths, set: setTrain }, { label: '测试窗口（月）', value: testMonths, set: setTest },
        { label: '滚动步长（月）', value: stepMonths, set: setStep },
      ]).map(({ label, value, set }) => <label className="grid gap-1" key={label}>{label}<input type="number" required min={1} max={120}
        className="w-24" value={value || ''} onChange={(e) => set(Number(e.target.value))} /></label>)}
      <label className="grid gap-1">重抽样次数<select value={runs} onChange={(e) => setRuns(Number(e.target.value))}><option>500</option><option>1000</option></select></label>
      <button type="submit" className="btn" disabled={busy}>{busy ? '正在检验…' : '运行走步与压力测试'}</button>
    </form>
    {!isRotation && <p className="muted text-xs">走步使用参数扫描的横轴与候选取值（{axisLabel}）。</p>}
    <p className="muted text-xs">每窗按训练收益择优，随后独立回测测试窗。重抽样使用当前策略的{isRotation ? '已完成调仓区间' : '已平仓交易'}净收益。</p>
    {error && <ErrorState error={error} />}
    {result && charts && <div className="grid gap-4">
      <div>
        <h4 className="mb-1 text-sm font-semibold">样本外走步净值</h4>
        <EChart height={260} option={charts.walkChart} />
        <div className="table-scroll"><table className="table static text-xs">
          <thead><tr><th>训练窗</th><th>样本外测试窗</th><th className="num">{result.label}</th><th className="num">训练收益</th><th className="num">测试收益</th><th className="num">测试超额</th><th className="num">测试胜率</th></tr></thead>
          <tbody>{result.data.walk.windows.map((w) => <tr key={w.testFrom}>
            <td className="mono nowrap">{w.trainFrom} 至 {w.trainTo}</td><td className="mono nowrap">{w.testFrom} 至 {w.testTo}</td><td className="num mono">{w.selected}</td>
            <td className="num mono">{signedPct(w.trainRet)}</td><td className="num mono">{signedPct(w.testRet)}</td><td className="num mono">{signedPct(w.excess)}</td><td className="num mono">{w.winRate === null ? '—' : pct(w.winRate)}</td>
          </tr>)}</tbody>
        </table></div>
      </div>
      <div>
        <h4 className="mb-1 text-sm font-semibold">蒙特卡洛终值收益分位</h4>
        {result.data.monteCarlo && charts.stressChart ? <>
          <div className="flex flex-wrap gap-x-5 gap-y-1 text-xs">
            <span>最大回撤 P95 <strong className="mono">{pct(result.data.monteCarlo.drawdownP95)}</strong></span>
            <span>亏损概率 <strong className="mono">{pct(result.data.monteCarlo.lossRate)}</strong></span>
            <span className="muted">{result.data.monteCarlo.trades} 个交易样本 · {result.data.monteCarlo.runs} 次模拟 · 种子 {result.data.monteCarlo.seed}</span>
          </div>
          <EChart height={155} option={charts.stressChart} />
        </> : <p className="muted text-xs">当前只有 {result.data.tradeCount} 个已结束交易样本，至少两个样本才计算压力分位。</p>}
      </div>
    </div>}
  </div>
}
