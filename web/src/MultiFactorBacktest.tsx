import { pct, signedPct } from './fmt'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Play, Save, Trash2, X } from 'lucide-react'
import { api, ApiError, type MultiFactorRebalance, type MultiFactorResult, type MultiFactorScreen, type MultiFactorSpec, type MultiFactorStrategy, type Sufficiency } from './api'
import { BacktestSufficiencyNotice } from './BacktestSufficiencyNotice'
import { backtestConclusion } from './backtestConclusion'
import { BacktestConclusion } from './ui/BacktestConclusion'
import { TermLabel } from './ui/Term'
import { isInsufficient } from './ui/stateViewsModel'
import { FULL_MARKET_BACKFILL } from './insufficientCopy'
import { useFullMarketBackfill } from './useFullMarketBackfill'
import EChart, { type EChartsOption } from './EChart'
import { useChartTheme } from './hooks/useChartTheme'
import { useConfirm, useToast } from './ui/Feedback'
import { MF_FACTORS, carriedFromScreener, cleanWeights, defaultMultiFactorSpec, summaryTiles, totalWeight, visibleFactorKeys } from './multiFactor'
import { describeScreen, screenUsesCurrentState, withoutScreenKeys } from './multiFactorScreen'
import { AIBacktestReviewButton } from './ui/AIWorkflowButtons'
import { multiFactorReport } from './researchReports'
import { ErrorState } from './ui/StateViews'
import { BacktestWorkbench } from './BacktestWorkbench'
import { DateField } from './ui/TimeDateField'

// P9-C4 多股多因子截面回测工作台：本地全市场复权日线 + 估值 / 财报 / 分红 + 通达信主行业，
// 决策日 T 选股、T+1 收盘调仓，严格无未来函数；方案可保存并在模拟盘生成当期调仓提案。

// blockedText 汇总一次调仓中停牌与涨跌停导致的未成交标的。
function blockedText(r: MultiFactorRebalance) {
  const parts = [
    r.blockedBuys.length ? `停牌买不进 ${r.blockedBuys.join('、')}` : '',
    r.blockedSells.length ? `停牌卖不出 ${r.blockedSells.join('、')}` : '',
    r.limitBuys?.length ? `涨停买不进 ${r.limitBuys.join('、')}` : '',
    r.limitSells?.length ? `跌停卖不出 ${r.limitSells.join('、')}` : '',
  ].filter(Boolean)
  return parts.length ? parts.join('；') : '—'
}
export default function MultiFactorBacktest({ prefill }: { prefill?: Partial<MultiFactorSpec> }) {
  const carried = carriedFromScreener(prefill)
  const [spec, setSpec] = useState<MultiFactorSpec>(() => ({ ...defaultMultiFactorSpec(), ...prefill }))
  const [result, setResult] = useState<MultiFactorResult | null>(null)
  const [sufficiency, setSufficiency] = useState<Sufficiency>()
  const backfill = useFullMarketBackfill()
  const [elapsed, setElapsed] = useState(0)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState<MultiFactorStrategy[]>([])
  const [name, setName] = useState('')
  const [currentId, setCurrentId] = useState<number | undefined>()
  const [openRebalance, setOpenRebalance] = useState<string>('')
  const abort = useRef<AbortController | null>(null)
  const confirm = useConfirm()
  const toast = useToast()

  const loadSaved = useCallback(() => api.multiFactorStrategies().then((r) => setSaved(r.items), () => setSaved([])), [])
  useEffect(() => { void loadSaved() }, [loadSaved])
  useEffect(() => () => abort.current?.abort(), [])
  // 选股条件里的行业 / 板块是代码，展示时换成名称（未同步板块时原样显示代码）
  const needBoardNames = Boolean(spec.screen?.industry || spec.screen?.board)
  const [boardNames, setBoardNames] = useState<Record<string, string>>({})
  useEffect(() => {
    if (!needBoardNames) return
    let alive = true
    api.boards().then((r) => { if (alive) setBoardNames(Object.fromEntries(r.items.map((b) => [b.code, b.name]))) }, () => {})
    return () => { alive = false }
  }, [needBoardNames])
  const screenChips = describeScreen(spec.screen, boardNames)
  const setScreen = (screen: MultiFactorScreen | undefined) => setSpec((s) => ({ ...s, screen }))

  const patch = (p: Partial<MultiFactorSpec>) => setSpec((s) => ({ ...s, ...p }))
  const setWeight = (key: string, value: number) => setSpec((s) => ({ ...s, weights: { ...s.weights, [key]: Math.min(100, Math.max(0, value || 0)) } }))
  // v5 W8：只列非 0 的因子；改过或刚加的因子即使是 0 也留着（正在填），点 × 才移走（权重归 0）。
  const [extraFactors, setExtraFactors] = useState<string[]>([])
  const touchFactor = (key: string) => setExtraFactors((cur) => (cur.includes(key) ? cur : [...cur, key]))
  const shownFactors = visibleFactorKeys(spec.weights, extraFactors)
  const hiddenFactors = MF_FACTORS.filter(([key]) => !shownFactors.includes(key))

  const run = async () => {
    const weights = cleanWeights(spec.weights)
    if (totalWeight(weights) <= 0) { setError('至少一个因子权重须大于 0'); return }
    abort.current?.abort()
    const ctrl = new AbortController()
    abort.current = ctrl
    setBusy(true)
    setError('')
    try {
      const r = await api.multiFactorBacktest({ ...spec, weights }, ctrl.signal)
      setResult(r.result)
      setSufficiency(r)
      setElapsed(r.elapsedMs)
    } catch (e) {
      if (!ctrl.signal.aborted) setError(e instanceof ApiError ? e.message : String(e))
    } finally {
      if (abort.current === ctrl) setBusy(false)
    }
  }

  const save = async () => {
    const nm = name.trim()
    if (!nm) { setError('请填写方案名称'); return }
    try {
      const item = await api.saveMultiFactorStrategy({ id: currentId, name: nm, spec: { ...spec, weights: cleanWeights(spec.weights) } })
      setCurrentId(item.id)
      toast.success(`已保存多因子方案「${item.name}」，可在模拟盘生成调仓提案`)
      await loadSaved()
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e))
    }
  }

  const remove = async (item: MultiFactorStrategy) => {
    const ok = await confirm({ title: '删除多因子方案', message: `删除方案「${item.name}」？`, confirmText: '删除', danger: true })
    if (!ok) return
    try {
      await api.deleteMultiFactorStrategy(item.id)
      if (currentId === item.id) setCurrentId(undefined)
      await loadSaved()
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e))
    }
  }

  const chart = useChartTheme()
  const navOption = useMemo<EChartsOption | null>(() => {
    if (!result || result.dates.length === 0) return null
    return {
      animation: false,
      tooltip: { trigger: 'axis', valueFormatter: (v: unknown) => Number(v).toFixed(4) },
      legend: { top: 0, textStyle: { color: chart.ink2 } },
      grid: [{ left: 52, right: 18, top: 30, height: '58%' }, { left: 52, right: 18, top: '76%', bottom: 24 }],
      xAxis: [
        { type: 'category', data: result.dates, boundaryGap: false, axisLabel: { show: false }, axisLine: { lineStyle: { color: chart.line } } },
        { type: 'category', data: result.dates, boundaryGap: false, gridIndex: 1, axisLabel: { color: chart.ink3 }, axisLine: { lineStyle: { color: chart.line } } },
      ],
      yAxis: [
        { type: 'value', scale: true, splitLine: { lineStyle: { color: chart.grid } }, axisLabel: { color: chart.ink3 } },
        { type: 'value', gridIndex: 1, max: 0, splitLine: { lineStyle: { color: chart.grid } }, axisLabel: { color: chart.ink3, formatter: (v: number) => `${Math.round(v * 100)}%` } },
      ],
      series: [
        { type: 'line', name: '多因子组合', data: result.equity, showSymbol: false, lineStyle: { width: 2, color: chart.accent }, itemStyle: { color: chart.accent } },
        { type: 'line', name: '沪深300', data: result.bench, showSymbol: false, lineStyle: { width: 1.2, color: chart.ink3 }, itemStyle: { color: chart.ink3 } },
        { type: 'line', name: '回撤', data: result.drawdown, xAxisIndex: 1, yAxisIndex: 1, showSymbol: false, lineStyle: { width: 1, color: chart.bad }, itemStyle: { color: chart.bad }, areaStyle: { opacity: 0.15, color: chart.bad } },
      ],
    }
  }, [result, chart])

  const weightSum = totalWeight(cleanWeights(spec.weights))
  const runLabel = busy ? '回测中…' : '运行回测'
  return (
    <BacktestWorkbench workbench="multifactor" paramsTitle="多因子方案参数"
      paramsActions={<button type="button" className="btn btn-primary h-7 px-2.5 text-xs" disabled={busy} title={busy ? (spec.screen ? '每期另建选股截面，较慢' : '逐期截面计算，约 0.3 秒 / 期') : undefined} onClick={() => void run()}><Play size={13} />{runLabel}</button>}
      params={<>
      {prefill && carried.length > 0 && (
        <p className="m-0 text-xs text-[var(--ink-2)]" role="note">来自选股：已带入{carried.join('、')}</p>
      )}
      {screenChips.length > 0 && (
        <section className="space-y-1.5 text-xs" aria-label="选股条件">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <strong className="text-[var(--ink)]">选股条件（{screenChips.length} 项，逐期应用）</strong>
            <button type="button" className="btn" onClick={() => setScreen(undefined)}>清除全部条件</button>
          </div>
          <p className="muted m-0">每个调仓日先按这些条件在当日截面上重新筛选股票池（与选股页“历史截面”同口径，只用当日及以前的数据），再按下方参数过滤与打分。{screenUsesCurrentState(spec.screen) ? '行业 / 板块成分、自选清单与名称关键字只有当前值，按当前值筛选，存在后视偏差。' : ''}</p>
          <ul className="m-0 flex flex-wrap gap-1.5 p-0">
            {screenChips.map((chip) => (
              <li key={chip.label} className="inline-flex list-none items-center gap-1 rounded-full border border-[var(--line-strong)] px-2 py-0.5 text-[var(--ink-2)]">
                {chip.label}
                <button type="button" aria-label={`去掉条件：${chip.label}`} className="cursor-pointer border-0 bg-transparent p-0 text-inherit" onClick={() => setScreen(withoutScreenKeys(spec.screen, chip.keys))}><X size={12} /></button>
              </li>
            ))}
          </ul>
        </section>
      )}
      <section className="grid gap-2 text-xs" aria-label="多因子方案参数">
        <div className="bt-form-2">
          <label>起始日<DateField allowEmpty value={spec.from} onCommit={(from) => patch({ from })} /></label>
          <label>结束日<DateField allowEmpty placeholder="留空到最新" value={spec.to} onCommit={(to) => patch({ to })} /></label>
          <label>调仓频率
            <select value={spec.rebalance} onChange={(e) => patch({ rebalance: e.target.value as MultiFactorSpec['rebalance'] })}>
              <option value="monthly">每月</option><option value="biweekly">每两周</option><option value="weekly">每周</option>
            </select>
          </label>
          <label>持股数量<span className="bt-unit"><input type="number" min={3} max={50} value={spec.topN} onChange={(e) => patch({ topN: Math.trunc(e.target.valueAsNumber || 10) })} /><span>只</span></span></label>
          <label>加权方式
            <select value={spec.weighting} onChange={(e) => patch({ weighting: e.target.value === 'inv_vol' ? 'inv_vol' : 'equal' })}>
              <option value="equal">等权</option><option value="inv_vol">逆波动率</option>
            </select>
          </label>
          <label title="近 20 日日均成交额下限">日均成交额 ≥<span className="bt-unit"><input type="number" min={0} step={500} value={spec.minAvgAmount} onChange={(e) => patch({ minAvgAmount: Math.max(0, e.target.valueAsNumber || 0) })} /><span>万元</span></span></label>
          <label title="0 表示不限">单行业最多<span className="bt-unit"><input type="number" min={0} max={50} value={spec.maxPerIndustry} onChange={(e) => patch({ maxPerIndustry: Math.max(0, Math.trunc(e.target.valueAsNumber || 0)) })} /><span>只</span></span></label>
          <label title="佣金 + 滑点，单边">交易成本<span className="bt-unit"><input type="number" min={0} max={200} value={spec.costBps} onChange={(e) => patch({ costBps: Math.max(0, e.target.valueAsNumber || 0) })} /><span>bp</span></span></label>
          <label title="只在卖出时收">印花税<span className="bt-unit"><input type="number" min={0} max={100} value={spec.stampDutyBps} onChange={(e) => patch({ stampDutyBps: Math.max(0, e.target.valueAsNumber || 0) })} /><span>bp</span></span></label>
          <label className="field-check self-end"><input type="checkbox" checked={spec.excludeST} onChange={(e) => patch({ excludeST: e.target.checked })} />剔除 ST / 退市整理</label>
        </div>
      </section>
      <section className="grid gap-2 text-xs" aria-label="因子权重">
        <span className="bt-form-title">因子权重（合计 {weightSum}）</span>
        {shownFactors.map((key) => {
          const label = MF_FACTORS.find(([k]) => k === key)?.[1] ?? key
          return (
            <div key={key} className="bt-factor-row">
              <span>{label}</span>
              <input aria-label={`${label}权重`} type="number" min={0} max={100} step={5} className="input h-7 mono" value={spec.weights[key] ?? 0}
                onChange={(e) => { touchFactor(key); setWeight(key, e.target.valueAsNumber) }} />
              <button type="button" className="btn btn-ghost h-7 px-1.5" aria-label={`去掉因子：${label}`} title="去掉这个因子（权重归 0）"
                onClick={() => { setWeight(key, 0); setExtraFactors((cur) => cur.filter((k) => k !== key)) }}><X size={12} /></button>
            </div>
          )
        })}
        {hiddenFactors.length > 0 && (
          <select aria-label="加因子" value="" onChange={(e) => { if (e.target.value) touchFactor(e.target.value) }}>
            <option value="">+ 加因子</option>
            {hiddenFactors.map(([key, label]) => <option key={key} value={key}>{label}</option>)}
          </select>
        )}
      </section>
      <section className="grid gap-2 text-xs" aria-label="保存方案">
        <div className="flex flex-wrap items-center gap-2">
          <input className="input h-8 min-w-0 flex-1" placeholder="方案名称" value={name} maxLength={40} onChange={(e) => setName(e.target.value)} />
          <button type="button" className="btn" onClick={() => void save()}><Save size={14} />{currentId ? '更新方案' : '保存方案'}</button>
        </div>
        {saved.length > 0 && (
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="muted">已保存：</span>
            {saved.map((item) => (
              <span key={item.id} className={`tag ${item.id === currentId ? 'tag-ok' : 'tag-muted'} inline-flex items-center gap-1`}>
                <button type="button" className="cursor-pointer border-0 bg-transparent p-0 text-inherit" onClick={() => { setExtraFactors([]); setSpec({ ...defaultMultiFactorSpec(), ...item.spec, weights: Object.fromEntries(Object.entries(item.spec.weights).map(([k, v]) => [k, Math.round(v * 100)])) }); setName(item.name); setCurrentId(item.id) }}>{item.name}</button>
                <button type="button" aria-label={`删除${item.name}`} className="cursor-pointer border-0 bg-transparent p-0 text-inherit" onClick={() => void remove(item)}><Trash2 size={12} /></button>
              </span>
            ))}
          </div>
        )}
      </section>
      </>}>
      <p className="m-0 text-xs text-[var(--ink-3)]" title="决策日 T 只用 T 收盘及以前数据（财报须早于 T 发布），T+1 收盘按复权价调仓；股票池含已退市股票。">无未来函数：T 日选股、T+1 收盘调仓，含已退市股票</p>
      {error && <ErrorState error={error} />}
      {!result && !error && <div className="panel p-5 text-sm text-[var(--ink-2)]" aria-live="polite">{busy ? '正在逐期计算截面并调仓…' : '在左栏设好区间和因子权重后点“运行回测”。'}</div>}

      {result && (
        <>
          <BacktestConclusion conclusion={backtestConclusion({
            subject: '这个选股组合', from: result.dates[0], to: result.dates.at(-1), cagr: result.summary.cagr, maxDD: result.summary.maxDD,
            base: { label: '沪深300', cagr: result.summary.benchCAGR }, insufficient: isInsufficient(sufficiency),
          })} actions={<AIBacktestReviewButton kind="multifactor" className="btn-ghost h-7 px-2 text-xs" report={multiFactorReport(result)} metrics={{ summary: result.summary, spec: result.spec, rebalances: result.rebalances.length, avgTurnover: result.rebalances.length ? result.rebalances.reduce((sum, x) => sum + x.turnover, 0) / result.rebalances.length : 0 }} warnings={result.warnings} />} />
          <BacktestSufficiencyNotice value={sufficiency}
            remedy={`${FULL_MARKET_BACKFILL.remedy}；选股条件很窄时，也可以放宽条件或减少持股数`}
            eta={FULL_MARKET_BACKFILL.eta}
            action={backfill.action} />
          {backfill.notice && <p className="muted m-0 text-xs" role="status">{backfill.notice}</p>}
          <section className="panel space-y-2 p-3">
            <div className="flex flex-wrap items-baseline justify-between gap-2">
              <strong>净值对比沪深300</strong>
              <span className="muted small mono">{result.dates[0]} – {result.dates.at(-1)} · 调仓 {result.rebalances.length} 次 · 耗时 {(elapsed / 1000).toFixed(1)}s</span>
            </div>
            <div className="grid grid-cols-2 gap-2 sm:grid-cols-5">
              {summaryTiles(result.summary).map(([label, value]) => (
                <div key={label} className="rounded-lg border border-[var(--line)] p-2"><div className="muted text-[11px]"><TermLabel label={label} /></div><div className="mono text-sm font-semibold">{value}</div></div>
              ))}
            </div>
            {navOption && <EChart option={navOption} height={380} />}
            {result.warnings.length > 0 && <ul className="m-0 list-disc pl-5 text-xs text-[var(--ink-3)]">{result.warnings.map((w) => <li key={w}>{w}</li>)}</ul>}
          </section>
          <section className="panel space-y-2 p-3">
            <strong>分年度收益</strong>
            <div className="table-scroll"><table className="table static"><thead><tr><th>年份</th><th className="num">组合</th><th className="num">沪深300</th><th className="num">超额</th><th className="num">最大回撤</th></tr></thead><tbody>
              {result.yearly.map((y) => <tr key={y.year}><td>{y.year}</td><td className="num mono">{signedPct(y.return)}</td><td className="num mono">{signedPct(y.benchmark)}</td><td className="num mono">{signedPct(y.excess)}</td><td className="num mono">{signedPct(y.maxDD)}</td></tr>)}
            </tbody></table></div>
          </section>
          <section className="panel space-y-2 p-3">
            <strong>逐期调仓明细</strong>
            <div className="table-scroll"><table className="table static"><thead><tr><th>决策日</th><th>成交日</th><th className="num">候选</th><th className="num">单边换手</th><th className="num">成本</th><th>未成交</th><th>入选（得分 · 行业 · 权重）</th></tr></thead><tbody>
              {[...result.rebalances].reverse().map((r) => (
                <tr key={r.decision}>
                  <td className="mono nowrap">{r.decision}</td>
                  <td className="mono nowrap">{r.exec}</td>
                  <td className="num mono">{r.universe}</td>
                  <td className="num mono">{pct(r.turnover)}</td>
                  <td className="num mono">{pct(r.cost, 2)}</td>
                  <td className="text-xs">{blockedText(r)}</td>
                  <td className="text-xs">
                    <button type="button" className="cursor-pointer border-0 bg-transparent p-0 text-left text-[var(--accent)]" onClick={() => setOpenRebalance((k) => k === r.decision ? '' : r.decision)}>
                      {r.picks.length} 只{r.neutral?.length ? `（无数据因子：${r.neutral.join('、')}）` : ''}
                    </button>
                    {openRebalance === r.decision && (
                      <ul className="m-0 mt-1 list-none p-0">
                        {r.picks.map((p) => <li key={p.code}><a className="mono" href={`#/quote/stock/${p.code}`}>{p.code}</a> {p.name} · {p.score.toFixed(1)} · {p.industry || '未分类'} · {pct(p.weight)}</li>)}
                      </ul>
                    )}
                  </td>
                </tr>
              ))}
            </tbody></table></div>
          </section>
        </>
      )}
    </BacktestWorkbench>
  )
}
