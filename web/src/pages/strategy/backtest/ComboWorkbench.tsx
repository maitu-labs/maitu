import { fmtNumber, signedPct } from '../../../fmt'
import { useEffect, useState, type FormEvent } from 'react'
import { Play, Plus, X } from 'lucide-react'
import { api, type ComboMetrics, type ComboResult, type ComboRun, type StrategyItem, type Sufficiency } from '../../../api'
import { strategyApi } from '../../../api/endpoints'
import { BacktestSufficiencyNotice } from './BacktestSufficiencyNotice'
import { backtestConclusion } from '../../../backtestConclusion'
import { BacktestConclusion } from '../../../ui/BacktestConclusion'
import { isInsufficient } from '../../../ui/stateViewsModel'
import EChart from '../../../EChart'
import { cssVar } from '../../../cssVar'
import { useTheme } from '../../../theme'
import ResearchReportActions from '../../../ResearchReport'
import { comboReport } from '../../../researchReports'
import { ErrorState } from '../../../ui/StateViews'
import { BacktestWorkbench } from './BacktestWorkbench'
import { DateField } from '../../../ui/TimeDateField'

// 温度计子策略按首页在用的那套参数算（后端 combo 的口径）；200 日均线与买入持有基准沿用后端的线。
const thermo = [
  ['valuation', '估值档持仓'], ['layered', '估值底仓 + 温度计加减仓'], ['thermometer', '温度计信号持仓'],
  ['ma200', '200 日均线择时'], ['hold', '沪深300 买入持有（基准）'],
] as const
/** v6-W6（方案 6.2 末条）：子策略列表从 /api/strategies 取；母组合接口只认已保存的条件择时与轮动（cs:<id>）。 */
const savedComboId = (item: StrategyItem) => (/^cs:\d+$/.test(item.key) ? Number(item.key.slice(3)) : null)
const rebalanceModes: [ComboRun['rebalance'], string][] = [
  ['fixed_monthly', '固定权重 · 每月'], ['fixed_quarterly', '固定权重 · 每季'],
  ['inverse_vol_monthly', '逆波动率 · 每月'], ['inverse_vol_quarterly', '逆波动率 · 每季'],
]
const metricNumber = (value: number | null) => value == null ? '—' : fmtNumber(value,2)

export default function ComboWorkbench() {
  const [saved, setSaved] = useState<StrategyItem[]>([])
  const [rows, setRows] = useState([{ key: 'temp:layered', weight: 50 }, { key: 'temp:ma200', weight: 50 }])
  const [period, setPeriod] = useState<ComboRun['period']>({ from: '', to: '', split: '2021-01-01', costBps: 0 })
  const [rebalance, setRebalance] = useState<ComboRun['rebalance']>('fixed_monthly')
  const [result, setResult] = useState<Sufficiency & ComboResult>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    let active = true
    strategyApi.list(false).then(({ items }) => { if (active) setSaved(items.filter((item) => savedComboId(item) !== null)) }, (err: Error) => { if (active) setError(err.message) })
    return () => { active = false }
  }, [])

  const run = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    setBusy(true)
    setError('')
    try {
      setResult(await api.comboBacktest({
        members: rows.map(row => row.key.startsWith('temp:') ? { thermo: row.key.slice(5) } : { strategyId: Number(row.key.slice(6)) }),
        weights: rows.map(row => row.weight), period, rebalance,
      }))
    } catch (err) { setError((err as Error).message) }
    finally { setBusy(false) }
  }

  const invalid = rows.some(row => !row.key || !Number.isFinite(row.weight))
  // v5 W8（方案 5.3、6.6）：母组合是策略回测的第 6 个工作台（#/strategy/backtest?workbench=combo），统一“左参数 + 右结果”。
  // 运行按钮在参数栏标题上（收起时挪到结果区顶部），用 form 属性提交左栏的表单。日期框按回车只确认日期，不提交表单（避免用到还没确认的旧值）。
  return <BacktestWorkbench workbench="combo" paramsTitle="母组合配置"
    paramsActions={<button type="submit" form="combo-workbench-form" className="btn btn-primary h-7 px-2.5 text-xs" disabled={busy || invalid}><Play size={13} />{busy ? '正在回测…' : '运行母组合'}</button>}
    params={<form id="combo-workbench-form" className="grid gap-3" onSubmit={run}
      onKeyDown={(e) => { if (e.key === 'Enter' && e.target instanceof HTMLInputElement && e.target.type === 'text') e.preventDefault() }}>
      <fieldset disabled={busy} className="grid gap-2">
        {rows.map((row, i) => <div className="grid items-end gap-2 grid-cols-[minmax(0,1fr)_4.5rem_auto]" key={i}>
          <label className="field min-w-0"><span>子策略 {i + 1}</span><select required value={row.key} onChange={e => setRows(rows.map((item, index) => index === i ? { ...item, key: e.target.value } : item))}>
            <option value="">选择子策略</option>
            <optgroup label="大盘择时（首页在用的参数）">{thermo.map(([key, label]) => <option key={key} value={`temp:${key}`} disabled={rows.some((r, j) => j !== i && r.key === `temp:${key}`)}>{label}</option>)}</optgroup>
            {saved.length > 0 && <optgroup label="策略库里的我的 / AI 策略">{saved.map(item => <option key={item.key} value={`saved:${savedComboId(item)}`} disabled={rows.some((r, j) => j !== i && r.key === `saved:${savedComboId(item)}`)}>{item.name} · {item.kindLabel}</option>)}</optgroup>}
          </select></label>
          <label className="field" title="按比例归一化"><span>权重</span><input aria-label={`初始权重 ${i + 1}`} type="number" min="0" step="any" required value={Number.isFinite(row.weight) ? row.weight : ''} onChange={e => setRows(rows.map((item, index) => index === i ? { ...item, weight: e.target.valueAsNumber } : item))} /></label>
          <button type="button" aria-label={`移除子策略 ${i + 1}`} className="btn btn-ghost" disabled={rows.length <= 2} onClick={() => setRows(rows.filter((_, index) => index !== i))}><X size={15} /></button>
        </div>)}
        <button type="button" className="btn btn-ghost justify-self-start" disabled={rows.length >= 6} onClick={() => setRows([...rows, { key: '', weight: 25 }])}><Plus size={14} /> 添加子策略</button>
        <div className="bt-form-2">
          <label className="col-span-2" title="逆波动率使用最近 60 个共同交易日收益，至少积累 20 个收益样本后生效"><span>配置与再平衡</span><select value={rebalance} onChange={e => setRebalance(e.target.value as ComboRun['rebalance'])}>{rebalanceModes.map(([value, text]) => <option key={value} value={value}>{text}</option>)}</select></label>
          <label><span>起始日</span><DateField allowEmpty placeholder="留空自动" value={period.from} onCommit={from => setPeriod({ ...period, from })} /></label>
          <label><span>结束日</span><DateField allowEmpty placeholder="留空到最新" value={period.to} onCommit={to => setPeriod({ ...period, to })} /></label>
          <label title="之前为样本内，之后为样本外"><span>样本外起始</span><DateField allowEmpty value={period.split} onCommit={split => setPeriod({ ...period, split })} /></label>
          <label title="母组合再平衡按双边成交额收取；同时作为温度计子策略自身的交易成本"><span>交易成本</span><span className="bt-unit"><input type="number" min={0} max={200} step={1} value={period.costBps ?? 0} onChange={e => setPeriod({ ...period, costBps: Math.min(200, Math.max(0, e.target.valueAsNumber || 0)) })} /><span>bp</span></span></label>
        </div>
      </fieldset>
    </form>}>
    {error && <ErrorState error={error} />}
    {!result && !error && <div className="panel p-5 text-sm text-[var(--ink-2)]" aria-live="polite">{busy ? '正在回测母组合…' : '在左栏选好子策略和权重后点“运行母组合”。'}</div>}
    {result && <BacktestConclusion conclusion={backtestConclusion({
      subject: '这个组合', from: result.summary.from || result.dates[0], to: result.summary.to || result.dates.at(-1), cagr: result.summary.cagr, maxDD: result.summary.maxDD,
      insufficient: isInsufficient(result),
    })} />}
    {result && <BacktestSufficiencyNotice value={result} />}
    {result && <ComboReport result={result} />}
  </BacktestWorkbench>
}

function ComboReport({ result }: { result: ComboResult }) {
  useTheme()
  const { dates, members, comparison } = result
  const labels = members.map((member, i) => members.filter(item => item.name === member.name).length > 1 ? `${i + 1}. ${member.name}` : member.name)
  const equity = [{ type: 'line', name: '母组合', data: result.equity, showSymbol: false, lineStyle: { width: 2.5 }, emphasis: { focus: 'series' } },
    ...members.map((member, i) => ({ type: 'line', name: labels[i], data: member.equity, showSymbol: false, lineStyle: { width: 1.1 }, emphasis: { focus: 'series' } }))]
  return <>
    <ResearchReportActions report={comboReport(result)} />
    <section className="panel space-y-2 p-3">
      <div className="flex flex-wrap items-baseline justify-between gap-2"><strong>净值与回撤</strong><span className="muted small mono">{dates[0]} – {dates.at(-1)} · {dates.length} 个共同交易日 · 再平衡 {result.rebalances} 次{result.costBps ? ` · 累计交易成本 ${signedPct(-(result.totalCost ?? 0))}（${result.costBps}bp）` : ''}</span></div>
      <EChart height={284} option={{ tooltip: { trigger: 'axis' }, legend: { type: 'scroll', top: 2 }, grid: { left: 48, right: 18, top: 34, bottom: 24 },
        xAxis: { type: 'category', data: dates, boundaryGap: false }, yAxis: { type: 'value', scale: true }, series: equity }} />
      <EChart height={132} option={{ tooltip: { trigger: 'axis', valueFormatter: (value: unknown) => signedPct(Number(value)) }, grid: { left: 48, right: 18, top: 6, bottom: 22 },
        xAxis: { type: 'category', data: dates, boundaryGap: false }, yAxis: { type: 'value', axisLabel: { formatter: (value: number) => signedPct(value, 0) } },
        series: [{ type: 'line', name: '母组合回撤', data: result.drawdown, showSymbol: false, lineStyle: { color: cssVar('--accent') }, areaStyle: { opacity: 0.16 } }] }} />
    </section>
    <section className="panel space-y-2 p-3">
      <div className="flex flex-wrap justify-between gap-2"><strong>样本内外表现</strong><span className="small muted">样本外起始日 {result.split}</span></div>
      <div className="table-scroll"><table className="table static"><thead><tr><th>样本</th><th>区间</th><th className="num">累计收益</th><th className="num">年化收益</th><th className="num">夏普</th><th className="num">最大回撤</th></tr></thead><tbody>
        <MetricRow label="全区间" metrics={result.summary} />
        <MetricRow label="样本内" metrics={result.inSample} />
        <MetricRow label="样本外" metrics={result.outSample} />
      </tbody></table></div>
      <div className="flex flex-wrap gap-x-4 gap-y-1 small">
        <span>夏普差值 {metricNumber(comparison.sharpeDelta)}{comparison.sharpeMember && ` · 对照 ${comparison.sharpeMember}`}</span>
        <span>最大回撤改善 {fmtNumber((comparison.drawdownDelta ?? 0) * 100,2)} 个百分点 · 对照 {comparison.drawdownMember}</span>
      </div>
    </section>
    <section className="panel space-y-2 p-3">
      <div className="flex flex-wrap justify-between gap-2"><strong>子策略日收益相关性</strong><span className="small muted">Pearson · 共同交易日</span></div>
      <div className="table-scroll"><table className="table static corr"><thead><tr><th>子策略</th>{labels.map(label => <th key={label}>{label}</th>)}<th>初始权重</th><th>期末权重</th><th title="逐日（上一日权重 × 当日收益）累计，合计减去交易成本等于母组合累计收益">收益贡献</th></tr></thead>
        <tbody>{labels.map((label, i) => <tr key={label}><th scope="row">{label}</th>{result.correlation[i].map((value, j) => <td key={labels[j]} className="num mono">{metricNumber(value)}</td>)}
          <td className="num mono">{signedPct(result.initialWeights[i])}</td><td className="num mono">{signedPct(result.finalWeights[i])}</td><td className="num mono">{signedPct(result.contributions?.[i])}</td></tr>)}</tbody>
      </table></div>
    </section>
    <section className="panel space-y-2 p-3">
      <div className="flex flex-wrap justify-between gap-2"><strong>分年度收益</strong><span className="small muted">对照 {comparison.benchmarkMember}</span></div>
      <div className="table-scroll"><table className="table static"><thead><tr><th>年份</th><th className="num">母组合</th><th className="num">对照</th><th className="num">超额</th><th className="num">最大回撤</th></tr></thead><tbody>
        {result.yearly.map(year => <tr key={year.year}><td>{year.year}</td><td className="num mono">{signedPct(year.return)}</td><td className="num mono">{signedPct(year.benchmark)}</td><td className="num mono">{signedPct(year.excess)}</td><td className="num mono">{signedPct(year.maxDD)}</td></tr>)}
      </tbody></table></div>
    </section>
  </>
}

function MetricRow({ label, metrics }: { label: string; metrics?: ComboMetrics }) {
  return <tr><td>{label}</td><td className="nowrap">{metrics ? `${metrics.from} – ${metrics.to}` : '—'}</td><td className="num mono">{signedPct(metrics?.totalRet)}</td>
    <td className="num mono">{signedPct(metrics?.cagr)}</td><td className="num mono">{metricNumber(metrics?.sharpe ?? null)}</td><td className="num mono">{signedPct(metrics?.maxDD)}</td></tr>
}
