import { fmtNumber } from './fmt'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Play, Plus, Save, Trash2, X } from 'lucide-react'
import { api, type CustomStrategyItem, type RotationResult, type RotationSpec, type SecurityHit, type Sufficiency } from './api'
import { BacktestSufficiencyNotice } from './BacktestSufficiencyNotice'
import { backtestConclusion } from './backtestConclusion'
import { BacktestConclusion } from './ui/BacktestConclusion'
import { Delta } from './ui/Delta'
import { Panel } from './ui/Panel'
import { isInsufficient } from './ui/stateViewsModel'
import EChart, { type EChartsOption } from './EChart'
import BacktestVisuals from './BacktestVisuals'
import { useChartTheme } from './hooks/useChartTheme'
import { useConfirm, useToast } from './ui/Feedback'
import StrategyWatch, { strategySignalLabel } from './StrategyWatch'
import StrategyRebalance from './StrategyRebalance'
import { RotationDiagnostics } from './StrategyDiagnostics'
import TradeDetails from './TradeDetails'
import ResearchReportActions from './ResearchReport'
import { strategyReport } from './researchReports'
import { ErrorState } from './ui/StateViews'
import { BacktestWorkbench } from './BacktestWorkbench'
import { DateField } from './ui/TimeDateField'
import { SecName } from './ui/SecName'
import { addToPool, pickSecurityName, poolLabel, poolName, removeFromPool, splitCodes } from './backtestPool'

const defaults: RotationSpec = {
  universe: ['510300', '159915', '588000'], lookback: 20, factor: 'roc', frequency: 'weekly', every: 5,
  top: 1, weighting: 'equal', filter: 'positive', filterMA: 60, safeAsset: '511010',
  costBps: 5, from: '2018-01-01', to: '', split: '2023-01-01',
}
const templates: { name: string; spec: RotationSpec }[] = [
  { name: '大小盘动量轮动', spec: defaults },
  { name: '股债金全天候动量', spec: { ...defaults, universe: ['510300', '511010', '518880'], safeAsset: '', factor: 'sharpe', weighting: 'inverse_vol', frequency: 'monthly', top: 2 } },
  { name: '红利＋成长双轮驱动', spec: { ...defaults, universe: ['510880', '159915', '588000'], factor: 'slope_r2', filter: 'ma', top: 2 } },
]
const percent = (value: number) => `${fmtNumber(value * 100,1)}%`

export default function RotationStrategy({ initialPool, initialStrategyId }: { initialPool?: string[]; initialStrategyId?: number }) {
  const [spec, setSpec] = useState<RotationSpec>(() => initialPool
    ? { ...defaults, universe: initialPool, safeAsset: initialPool.includes(defaults.safeAsset) ? '' : defaults.safeAsset }
    : defaults)
  // v5 W8：标的池是代码数组（芯片显示名称 + 代码），请求里的 universe 不变。
  const [pool, setPool] = useState<string[]>(() => [...spec.universe])
  const [poolQ, setPoolQ] = useState('')
  const [poolHits, setPoolHits] = useState<SecurityHit[]>([])
  const [fundNames, setFundNames] = useState<Record<string, string>>({})
  const [indexNames, setIndexNames] = useState<Record<string, string>>({})
  const [result, setResult] = useState<(Sufficiency & RotationResult) | null>(null)
  const [resultTab, setResultTab] = useState<'summary' | 'visuals'>('summary')
  const [rulesOpen, setRulesOpen] = useState(true)
  const [saved, setSaved] = useState<CustomStrategyItem[]>([])
  const [selected, setSelected] = useState<number | undefined>()
  const [name, setName] = useState(initialPool ? '风格轮动' : templates[0].name)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const toast = useToast()
  const chartTheme = useChartTheme()
  const confirm = useConfirm()

  const applySpec = useCallback((value: RotationSpec, label: string, id?: number) => {
    setSpec(value)
    setPool([...value.universe])
    setName(label)
    setSelected(id)
  }, [])
  const inputSpec = () => ({ ...spec, universe: pool, safeAsset: spec.safeAsset.trim() })
  // 标的池与避险 ETF 的名称：逐只按代码查一次（已查过的不再查；查不到记空串，界面写“名称未知”）。
  const safeCode = spec.safeAsset.trim()
  const requested = useRef(new Set<string>())
  useEffect(() => {
    for (const code of [...pool, safeCode]) {
      if (!/^\d{6}$/.test(code) || indexNames[code] || requested.current.has(code)) continue
      requested.current.add(code)
      api.searchSecurities(code).then(
        (r) => setFundNames((cur) => ({ ...cur, [code]: pickSecurityName(r.items, code) })),
        () => setFundNames((cur) => ({ ...cur, [code]: '' })),
      )
    }
  }, [pool, safeCode, indexNames])
  // 加标的：输入 6 位代码回车直接加；输入名称时列出场内股票 / ETF 候选。
  useEffect(() => {
    const q = poolQ.trim()
    if (!q || /^\d{6}([,，、\s]+\d{6})*$/.test(q)) { setPoolHits([]); return }
    let alive = true
    const timer = window.setTimeout(() => {
      api.searchSecurities(q).then((r) => { if (alive) setPoolHits(r.items.filter((x) => x.kind === 'fund').slice(0, 8)) }, () => {})
    }, 200)
    return () => { alive = false; window.clearTimeout(timer) }
  }, [poolQ])
  // 合并后的“代码 → 名称”（宽基指数优先）；值为 undefined 表示还在查，空串表示名称未知。
  const nameOf = (code: string) => poolName(code, indexNames, fundNames)
  const names = useMemo<Record<string, string>>(() => Object.fromEntries([...pool, safeCode, ...Object.keys(result?.weights ?? {})].filter(Boolean)
    .map((code) => [code, poolName(code, indexNames, fundNames) ?? ''])), [pool, safeCode, result, indexNames, fundNames])
  const addCodes = (codes: string[], hits: SecurityHit[] = []) => {
    for (const h of hits) requested.current.add(h.code)
    if (hits.length) setFundNames((cur) => ({ ...cur, ...Object.fromEntries(hits.map((h) => [h.code, h.name])) }))
    setPool((cur) => addToPool(cur, codes))
    setPoolQ('')
    setPoolHits([])
  }
  const update = <K extends keyof RotationSpec>(key: K, value: RotationSpec[K]) => setSpec((prev) => ({ ...prev, [key]: value }))
  const loadSaved = useCallback(() => api.customStrategies().then(res => {
    // 宽基指数的名称来自策略库接口的指数清单（与后端认标的的清单同一份），轮动标的池按它优先显示名称。
    setIndexNames(Object.fromEntries((res.indices ?? []).filter((x) => !x.code.startsWith('global:')).map((x) => [x.code, x.name])))
    const items = res.items.filter(item => item.spec.rotation)
    setSaved(items)
    return items
  }), [])
  useEffect(() => {
    let active = true
    void loadSaved().then(items => {
      if (!active || !initialStrategyId) return
      const item = items.find(row => row.id === initialStrategyId)
      if (item?.spec.rotation) applySpec(item.spec.rotation, item.name, item.id)
      else setError('该轮动策略已不存在或无法读取。')
    }, (err: Error) => { if (active) setError(err.message) })
    return () => { active = false }
  }, [applySpec, initialStrategyId, loadSaved])

  const run = async (value: RotationSpec) => {
    setBusy('run')
    setError('')
    try { setResult(await api.rotationBacktest(value)) }
    catch (err) { setError(err instanceof Error ? err.message : String(err)) }
    finally { setBusy('') }
  }
  const save = async () => {
    setBusy('save')
    setError('')
    try {
      const res = await api.saveCustomStrategy({ id: selected, name, spec: { rotation: inputSpec() } })
      setSelected(res.id)
      await loadSaved()
      toast.success('轮动策略已保存')
    } catch (err) { setError(err instanceof Error ? err.message : String(err)) }
    finally { setBusy('') }
  }
  const remove = async () => {
    if (!selected || !await confirm({ title: '删除轮动策略', message: `删除「${name}」？`, confirmText: '删除', danger: true })) return
    setBusy('delete')
    setError('')
    try { await api.deleteCustomStrategy(selected); setSelected(undefined); await loadSaved() }
    catch (err) { setError(err instanceof Error ? err.message : String(err)) }
    finally { setBusy('') }
  }

  const legend = useMemo(() => ({ type: 'scroll', top: 2, left: 8, right: 12, textStyle: { color: chartTheme.css('--ink-2') }, pageTextStyle: { color: chartTheme.css('--ink-2') } }), [chartTheme])
  const chart = useMemo<EChartsOption>(() => result ? {
    tooltip: { trigger: 'axis' }, legend, grid: { left: 54, right: 22, top: 44, bottom: 28 },
    xAxis: { type: 'category', data: result.dates }, yAxis: { type: 'value', scale: true },
    series: [{ type: 'line', name: '轮动净值', data: result.equity, showSymbol: false },
      { type: 'line', name: '等权买入持有', data: result.benchEquity, showSymbol: false }],
  } : {}, [result, legend])
  const holdings = useMemo<EChartsOption>(() => result ? {
    tooltip: { trigger: 'axis', valueFormatter: (value: unknown) => percent(Number(value)) },
    legend, grid: { left: 54, right: 22, top: 44, bottom: 28 },
    xAxis: { type: 'category', data: result.dates, boundaryGap: false },
    yAxis: { type: 'value', max: 1, axisLabel: { formatter: percent } },
    series: Object.entries(result.weights).map(([code, values]) => ({
      type: 'line', name: poolLabel(code, names), stack: 'positions', showSymbol: false, step: 'end', areaStyle: {}, data: values,
    })),
  } : {}, [result, legend, names])
  const invested = useMemo(() => result?.weights.cash?.map(cash => Math.max(0, Math.min(1, 1 - cash))), [result])
  const savedItem = saved.find(item => item.id === selected)
  const summary = [pool.length ? pool.map((code) => poolLabel(code, names)).join('、') : '标的池为空', `${spec.lookback} 日${{ roc: '涨幅', sharpe: '动量／波动率', slope_r2: '趋势斜率 × R²' }[spec.factor]}`,
    spec.frequency === 'days' ? `每 ${spec.every} 个交易日调仓` : spec.frequency === 'weekly' ? '每周调仓' : '每月调仓',
    `前 ${spec.top} 只，${spec.weighting === 'equal' ? '等权' : '逆波动率'}`, spec.safeAsset ? `避险 ${poolLabel(spec.safeAsset.trim(), names)}` : '无合格标的时持现金'].join(' · ')

  const run1 = <button type="button" className="btn btn-primary h-7 px-2.5 text-xs" disabled={!!busy} onClick={() => void run(inputSpec())}><Play size={13} />{busy === 'run' ? '回测中…' : '运行回测'}</button>
  return <BacktestWorkbench workbench="rotation" paramsTitle="轮动条件" open={rulesOpen} onOpenChange={setRulesOpen} summary={summary} paramsActions={run1}
    params={<>
      <section className="grid gap-2" aria-label="轮动策略工具栏">
        <div className="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] items-center gap-2">
          <select aria-label="快捷模板" className="min-w-0" value="" disabled={!!busy} onChange={(e) => {
            const item = templates.find(t => t.name === e.target.value)
            if (item) { applySpec(item.spec, item.name); void run(item.spec) }
          }}><option value="">选择模板</option>{templates.map(item => <option key={item.name}>{item.name}</option>)}</select>
          <select aria-label="已保存策略" className="min-w-0 flex-1" value={selected ?? ''} disabled={!!busy} onChange={(e) => {
            const item = saved.find(row => String(row.id) === e.target.value)
            if (item?.spec.rotation) applySpec(item.spec.rotation, item.name, item.id)
          }}><option value="" disabled>已保存策略</option>{saved.map(item => <option key={item.id} value={item.id}>{item.name}{strategySignalLabel(item) ? ` · ${strategySignalLabel(item)}` : ''}</option>)}</select>
          <button type="button" className="btn" disabled={!!busy} onClick={() => { applySpec(structuredClone(defaults), ''); setResult(null); setRulesOpen(true) }}><Plus size={14} />新建</button>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <input aria-label="策略名称" value={name} placeholder="策略名称" maxLength={40} onChange={(e) => setName(e.target.value)} className="h-8 min-w-0 flex-1 rounded-lg border border-[var(--line)] bg-[var(--bg-subtle)] px-2 text-xs" />
          <button type="button" className="btn" disabled={!!busy || !name.trim()} onClick={save}><Save size={14} />{selected ? '更新' : '保存'}</button>
          {selected && <button type="button" className="btn btn-ghost" aria-label="删除当前策略" disabled={!!busy} onClick={remove}><Trash2 size={14} /></button>}
        </div>
      </section>
      {savedItem && <StrategyWatch key={savedItem.id} item={savedItem} onChanged={() => { void loadSaved().catch((err: Error) => setError(err.message)) }} />}
      <section className="grid gap-2 text-xs" aria-label="标的池">
        <span className="bt-form-title">标的池（{pool.length} 只）</span>
        <ul className="bt-chips" aria-label="标的池">
          {pool.map((code) => (
            <li key={code} className="bt-chip">
              {nameOf(code) === '' ? <span className="mono" title="按代码查不到宽基指数或场内基金的名称（轮动只支持这两类，代码可能有误）">{code}<span className="ml-1 text-[var(--ink-3)]">名称未知</span></span> : <SecName code={code} name={nameOf(code)} />}
              <button type="button" aria-label={`移出标的池：${poolLabel(code, names)}`} title="移出标的池" onClick={() => setPool((cur) => removeFromPool(cur, code))}><X size={12} /></button>
            </li>
          ))}
        </ul>
        <div className="relative">
          <input aria-label="加入标的" placeholder="输入代码回车，或搜名称" value={poolQ} onChange={(e) => setPoolQ(e.target.value)}
            onKeyDown={(e) => {
              if (e.key !== 'Enter') return
              e.preventDefault()
              const codes = splitCodes(poolQ).filter((code) => /^\d{6}$/.test(code))
              if (codes.length) addCodes(codes)
              else if (poolHits[0]) addCodes([poolHits[0].code], [poolHits[0]])
            }} className="w-full" />
          {poolHits.length > 0 && (
            <ul className="absolute top-full right-0 left-0 z-30 mt-1 max-h-56 list-none overflow-y-auto rounded-lg border border-[var(--line-strong)] bg-[var(--panel)] p-1 shadow-lg">
              {poolHits.map((h) => (
                <li key={h.kind + h.code}>
                  <button type="button" className="flex w-full items-center justify-between gap-2 rounded px-2 py-1.5 text-left text-xs hover:bg-[var(--panel-2)]" onClick={() => addCodes([h.code], [h])}>
                    <SecName code={h.code} name={h.name} />
                    <span className="text-[11px] text-[var(--ink-3)]">{h.kind === 'fund' ? '场内基金' : '股票'}</span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
      </section>
      <section className="bt-form-2" aria-label="轮动条件">
        <label>动量指标<select value={spec.factor} onChange={(e) => update('factor', e.target.value as RotationSpec['factor'])}><option value="roc">区间涨幅</option><option value="sharpe">动量／波动率</option><option value="slope_r2">趋势斜率 × R²</option></select></label>
        <label>回看<span className="bt-unit"><input type="number" min={2} max={500} value={spec.lookback} onChange={(e) => update('lookback', +e.target.value)} /><span>交易日</span></span></label>
        <label>调仓周期<select value={spec.frequency} onChange={(e) => update('frequency', e.target.value as RotationSpec['frequency'])}><option value="weekly">每周</option><option value="monthly">每月</option><option value="days">固定交易日</option></select></label>
        <label>持有数量<span className="bt-unit"><input type="number" min={1} value={spec.top} onChange={(e) => update('top', +e.target.value)} /><span>只</span></span></label>
        {spec.frequency === 'days' && <label>调仓间隔<span className="bt-unit"><input type="number" min={1} max={250} value={spec.every} onChange={(e) => update('every', +e.target.value)} /><span>交易日</span></span></label>}
        <label>配置权重<select value={spec.weighting} onChange={(e) => update('weighting', e.target.value as RotationSpec['weighting'])}><option value="equal">等权</option><option value="inverse_vol">逆波动率</option></select></label>
        <label title="单边交易成本（基点，5 bp = 万 5）">单边成本<span className="bt-unit"><input type="number" min={0} max={200} value={spec.costBps} onChange={(e) => update('costBps', +e.target.value)} /><span>bp</span></span></label>
        <label>避险过滤<select value={spec.filter} onChange={(e) => update('filter', e.target.value as RotationSpec['filter'])}><option value="none">关闭</option><option value="positive">动量非负</option><option value="ma">站上均线</option></select></label>
        <label>避险 ETF<input placeholder="留空持现金" value={spec.safeAsset} onChange={(e) => update('safeAsset', e.target.value)} />
          {safeCode && (nameOf(safeCode) ? <SecName className="text-[11px]" code={safeCode} name={nameOf(safeCode)} /> : nameOf(safeCode) === '' ? <span className="text-[11px] text-[var(--ink-3)]">名称未知</span> : null)}</label>
        {spec.filter === 'ma' && <label>避险均线<span className="bt-unit"><input type="number" min={2} value={spec.filterMA} onChange={(e) => update('filterMA', +e.target.value)} /><span>日</span></span></label>}
      </section>
      <section className="bt-form-2" aria-label="回测区间">
        <label>起始日期<DateField allowEmpty value={spec.from} onCommit={(v) => update('from', v)} /></label>
        <label>结束日期<DateField allowEmpty placeholder="留空到最新" value={spec.to} onCommit={(v) => update('to', v)} /></label>
        <label title="之前为样本内，之后为样本外盲考区间">样本外起始<DateField allowEmpty value={spec.split} onCommit={(v) => update('split', v)} /></label>
      </section>
    </>}>
      {error && <ErrorState error={error} />}
      {!result && <div className="panel p-5" aria-live="polite">{busy === 'run' ? '正在读取日线并计算轮动表现…' : '选择一套模板，或填写轮动条件后运行。'}</div>}
      {result && <>
        <BacktestConclusion conclusion={backtestConclusion({
          subject: '这个轮动策略', from: result.summary.from || result.dates[0], to: result.summary.to || result.dates.at(-1), cagr: result.summary.cagr, maxDD: result.summary.maxDD,
          base: { label: '等权买入持有这几只', cagr: result.summary.benchCAGR }, insufficient: isInsufficient(result),
        })} />
        <BacktestSufficiencyNotice value={result} />
        <ResearchReportActions report={strategyReport('轮动策略回测报告', `轮动标的 ${result.spec.universe.map((code) => poolLabel(code, names)).join('、')}`, result)} />
        <div className="tabs-bar" role="tablist" aria-label="轮动回测结果">
          <button type="button" role="tab" aria-selected={resultTab === 'summary'} className={`tab-btn ${resultTab === 'summary' ? 'on' : ''}`} onClick={() => setResultTab('summary')}>回测明细</button>
          <button type="button" role="tab" aria-selected={resultTab === 'visuals'} className={`tab-btn ${resultTab === 'visuals' ? 'on' : ''}`} onClick={() => setResultTab('visuals')}>专业图表</button>
        </div>
        {resultTab === 'visuals' ? <BacktestVisuals dates={result.dates} equity={result.equity} benchEquity={result.benchEquity} position={invested} label="轮动净值" /> : <>
        <Panel title="轮动净值" meta={`调仓 ${result.rebalances} 次`} actions={<span className="text-xs text-[var(--ink-3)]" title="收盘评分，下一交易日成交">累计换手 {percent(result.turnover)}{result.limitBlocked ? ` · 涨跌停未成交 ${result.limitBlocked} 次` : ''}</span>} bodyClassName="grid gap-3 p-3">
          <StrategyRebalance key={JSON.stringify(result.spec)} input={{ spec: { rotation: result.spec } }} />
          <EChart option={chart} height={300} />
          <div className="table-scroll"><table className="table static"><thead><tr><th>区间</th><th className="num">轮动收益</th><th className="num">基准收益</th><th className="num">最大回撤</th><th className="num">夏普</th></tr></thead><tbody>
            {([['全样本', result.summary], ['样本内', result.inSample], ['样本外', result.outSample]] as const).map(([label, row]) => row && <tr key={label}><th scope="row">{label}</th><td className="num"><Delta value={row.totalRet} digits={1} /></td><td className="num"><Delta value={row.benchRet} digits={1} /></td><td className="num">{percent(row.maxDD)}</td><td className="num">{fmtNumber(row.sharpe,2)}</td></tr>)}
          </tbody></table></div>
        </Panel>
        <Panel title="持仓占比" bodyClassName="p-3"><EChart option={holdings} height={260} /></Panel>
        <Panel title="分年度收益">
          <div className="table-scroll"><table className="table static"><thead><tr><th>年度</th><th className="num">轮动</th><th className="num">基准</th><th className="num">超额</th><th className="num">最大回撤</th></tr></thead><tbody>
            {result.yearly.map((row) => <tr key={row.year}><th scope="row">{row.year}</th><td className="num"><Delta value={row.return} digits={1} /></td><td className="num"><Delta value={row.benchmark} digits={1} /></td><td className="num"><Delta value={row.excess} digits={1} /></td><td className="num">{percent(row.maxDD)}</td></tr>)}
          </tbody></table></div>
        </Panel>
        <TradeDetails trades={result.trades ?? []} filename="rotation-trades.csv" />
        </>}
      </>}
      <div hidden={!rulesOpen}><RotationDiagnostics spec={inputSpec()} /></div>
  </BacktestWorkbench>
}
