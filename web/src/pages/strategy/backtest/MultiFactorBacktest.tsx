import { signedPct } from '../../../fmt'
import { useEffect, useMemo, useRef, useState } from 'react'
import { Info, Play, X } from 'lucide-react'
import { api, ApiError, type MultiFactorResult, type MultiFactorScreen, type MultiFactorSpec, type Sufficiency } from '../../../api'
import { RebalanceTable } from './RebalanceTable'
import { BacktestSufficiencyNotice } from './BacktestSufficiencyNotice'
import { backtestConclusion } from '../../../backtestConclusion'
import { queueWaitText } from '../../../computeWait'
import { BacktestConclusion } from '../../../ui/BacktestConclusion'
import { HoverTip, TermLabel } from '../../../ui/Term'
import { historyView } from '../../../relativeHistory'
import { isInsufficient } from '../../../ui/stateViewsModel'
import { useFullMarketBackfill } from '../../../useFullMarketBackfill'
import EChart, { type EChartsOption } from '../../../EChart'
import { useChartTheme } from '../../../hooks/useChartTheme'
import { useVisibilityPoll } from '../../../hooks/useVisibilityPoll'
import { MF_FACTORS, benchmarkMessage, carriedFromScreener, cleanWeights, defaultMultiFactorSpec, summaryTiles, totalWeight, visibleFactorKeys } from '../../../multiFactor'
import { describeScreen, screenUsesCurrentState, withoutScreenKeys } from '../../../multiFactorScreen'
import { findPreset } from '../../../screenerPresets'
import { AIBacktestReviewButton } from '../../../ui/AIWorkflowButtons'
import { multiFactorReport } from '../../../researchReports'
import { ErrorState } from '../../../ui/StateViews'
import { BacktestWorkbench } from './BacktestWorkbench'
import { fitNavLegend, navGrid } from './navLegend'
import { ResultTabs } from '../../../ui/ResultTabs'
import { DateField } from '../../../ui/TimeDateField'
import type { WorkbenchEdit } from '../edit/editModel'

// P9-C4 多股多因子截面回测工作台：本地全市场复权日线 + 估值 / 财报 / 分红 + 通达信主行业，
// 决策日 T 选股、T+1 收盘调仓；方案可保存并在模拟盘生成当期调仓提案。

// 回测进行中隔这么久问一次是不是还在排队。
const WAIT_POLL_MS = 3000

/** 接口里存的权重是归一化后的小数，界面上按百分数编辑（与原来“已保存”方案载入时同一换算）。 */
function fromSaved(spec: MultiFactorSpec): MultiFactorSpec {
  return { ...defaultMultiFactorSpec(), ...spec, weights: Object.fromEntries(Object.entries(spec.weights ?? {}).map(([k, v]) => [k, Math.round(v * 100)])) }
}

/**
 * 多因子工作台。v6-W6（方案 6.2）：套在策略编辑页的统一页头里：方案名称、保存与“已保存”标签移到页头和策略库。回测请求和默认值不变。
 */
export default function MultiFactorBacktest({ edit, prefill }: { edit: WorkbenchEdit<MultiFactorSpec>; prefill?: Partial<MultiFactorSpec> }) {
  const carried = carriedFromScreener(prefill)
  const [spec, setSpec] = useState<MultiFactorSpec>(() => (edit.spec ? fromSaved(edit.spec) : { ...defaultMultiFactorSpec(), ...prefill }))
  const preset = spec.presetId ? findPreset(spec.presetId) : undefined
  const [progress, setProgress] = useState<Awaited<ReturnType<typeof api.multiFactorBenchmark>>>()
  const [deferred, setDeferred] = useState<MultiFactorSpec>()
  const [result, setResult] = useState<MultiFactorResult | null>(null)
  const [sufficiency, setSufficiency] = useState<Sufficiency>()
  const backfill = useFullMarketBackfill()
  const [elapsed, setElapsed] = useState(0)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [openRebalance, setOpenRebalance] = useState<string>('')
  const [resultTab, setResultTab] = useState<'nav' | 'yearly' | 'rebalances'>('nav')
  const [shortHistory, setShortHistory] = useState(false)
  const [runId, setRunId] = useState('')
  const [waitText, setWaitText] = useState('')
  useVisibilityPoll(({ active }) => api.multiFactorWait(runId).then((w) => { if (active()) setWaitText(queueWaitText(w.queuedBehind, w.waitedSec)) }, () => {}),
    busy ? WAIT_POLL_MS : null, { key: runId })
  const abort = useRef<AbortController | null>(null)
  useEffect(() => () => abort.current?.abort(), [])
  // 页头的保存按当前 spec（权重去掉 0）提交：每次改动都报给编辑页。
  const { onSpec } = edit
  useEffect(() => { onSpec({ ...spec, weights: cleanWeights(spec.weights) }) }, [spec, onSpec])
  // 选股条件里的行业 / 板块是代码，展示时换成名称（未同步板块时原样显示代码）
  const needBoardNames = Boolean(spec.screen?.industry || spec.screen?.board || spec.screen?.exclude)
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
    if (!preset && totalWeight(weights) <= 0) { setError('至少一个因子权重须大于 0'); return }
    abort.current?.abort()
    const ctrl = new AbortController()
    abort.current = ctrl
    setBusy(true)
    setError('')
    setWaitText('')
    const id = `${Date.now()}-${Math.random().toString(36).slice(2)}`
    setRunId(id)
    try {
      const r = await api.multiFactorBacktest({ ...spec, weights }, ctrl.signal, id)
      setResult(r.result)
      setShortHistory(false)
      setOpenRebalance('')
      setSufficiency(r)
      setElapsed(r.elapsedMs)
    } catch (e) {
      if (!ctrl.signal.aborted) setError(e instanceof ApiError ? e.message : String(e))
    } finally {
      if (abort.current === ctrl) setBusy(false)
    }
  }

  // 补齐后仅接续点过运行的同一份参数。改参数或离开页面不替用户提交。
  const message = benchmarkMessage(progress, spec)
  useVisibilityPoll(async ({ active }) => {
    const p = await api.multiFactorBenchmark(spec).catch(() => null)
    if (!p || !active()) return
    setProgress(p)
    if (deferred && !benchmarkMessage(p, deferred)) {
      setDeferred(undefined)
      if (deferred === spec) void run()
    }
  }, !progress || progress.message ? 10_000 : null, { immediate: true, key: JSON.stringify([spec.presetId, spec.screen, !!spec.weights.value, !!spec.weights.pb]) })

  const chart = useChartTheme()
  const navOption = useMemo<EChartsOption | null>(() => {
    if (!result || result.dates.length === 0) return null
    return {
      animation: false,
      tooltip: { trigger: 'axis', valueFormatter: (v: unknown) => Number(v).toFixed(4) },
      legend: { top: 0, textStyle: { color: chart.ink2 } },
      grid: [{ left: 52, right: 18, ...navGrid(0, 380) }, { left: 52, right: 18, top: '76%', bottom: 24 }],
      xAxis: [
        { type: 'category', data: result.dates, boundaryGap: false, axisLabel: { show: false }, axisLine: { lineStyle: { color: chart.line } } },
        { type: 'category', data: result.dates, boundaryGap: false, gridIndex: 1, axisLabel: { color: chart.ink3 }, axisLine: { lineStyle: { color: chart.line } } },
      ],
      yAxis: [
        { type: 'value', scale: true, splitLine: { lineStyle: { color: chart.grid } }, axisLabel: { color: chart.ink3 } },
        { type: 'value', gridIndex: 1, max: 0, splitNumber: 2, splitLine: { lineStyle: { color: chart.grid } },
          axisLabel: { color: chart.ink3, hideOverlap: true, showMaxLabel: true, formatter: (v: number) => `${Number((v * 100).toFixed(2))}%` } },
      ],
      series: [
        { type: 'line', name: '多因子组合', data: result.equity, showSymbol: false, lineStyle: { width: 2, color: chart.accent }, itemStyle: { color: chart.accent } },
        { type: 'line', name: '沪深300 全收益（含分红）', data: result.bench, showSymbol: false, lineStyle: { width: 1.2, color: chart.ink3 }, itemStyle: { color: chart.ink3 } },
        { type: 'line', name: '回撤', data: result.drawdown, xAxisIndex: 1, yAxisIndex: 1, showSymbol: false, lineStyle: { width: 1, color: chart.bad }, itemStyle: { color: chart.bad }, areaStyle: { opacity: 0.15, color: chart.bad } },
      ],
    }
  }, [result, chart])

  const weightSum = totalWeight(cleanWeights(spec.weights))
  const history = (!shortHistory && result?.presetHistory) || result?.history
  const view = historyView(history)
  const waiting = !!message && deferred === spec
  const runLabel = busy ? '回测中…' : waiting ? '等待对照数据' : '运行回测'
  return (
    <BacktestWorkbench workbench="multifactor" paramsTitle={preset ? '按原方案复算' : '多因子方案参数'}
      paramsActions={<button type="button" className="btn btn-primary h-7 px-2.5 text-xs" disabled={busy || waiting} title={busy ? (spec.screen ? '每期另建选股截面，较慢' : '逐期截面计算，约 0.3 秒 / 期') : undefined} onClick={() => message ? setDeferred(spec) : void run()}><Play size={13} />{runLabel}</button>}
      params={preset ? <section className="grid gap-2 text-sm" aria-label="内置选股原方案">
        <strong>{preset.name}</strong>
        <span>{preset.desc}</span>
        <span>{{ monthly: '每月', biweekly: '每两周', weekly: '每周' }[spec.rebalance]}末按原排序取前 {spec.topN} 只，等权持有</span>
        <span className="mono">{spec.from} 至 {spec.to || '最新'}</span>
        <span className="muted text-xs" title="费用和调仓条件沿用选股回测。跟踪时按最新完整收盘截面计算目标。">单边成本 {spec.costBps} bp · 卖出另收印花税 {spec.stampDutyBps} bp</span>
      </section> : <>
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
          <div><label>起始日<DateField allowEmpty value={spec.from} onCommit={(from) => patch({ from })} /></label>
            {!spec.screen && spec.rebalance === 'monthly' && spec.from > '2015-01-01' &&
              <button type="button" className="text-xs text-[var(--accent)] hover:underline" onClick={() => patch({ from: '2015-01-01' })}>从 2015 年看</button>}
          </div>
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
      </>}>
      <p className="m-0 text-xs text-[var(--ink-3)]" title="库里可能缺少已退市股票，财报用的是更正后的数，历史 ST 按现在的名称判断，实际结果可能更差。">收盘后选股，下一交易日收盘调仓，按复权价格计算收益</p>
      {message && <p className="notice" role="status">{message}{waiting ? '，补齐后自动回测' : ''}</p>}
      {error && <ErrorState error={error} />}
      {busy && waitText && <p className="m-0 text-xs text-[var(--ink-2)]" role="status" data-compute-wait="">{waitText}</p>}
      {!result && !error && !waiting && <div className="panel p-5 text-sm text-[var(--ink-2)]" aria-live="polite">{busy ? '正在逐期计算截面并调仓…' : preset ? '点“运行回测”核对逐期名单。保存后可按最新收盘数据跟踪。' : '在左栏设好区间和因子权重后点“运行回测”。'}</div>}

      {result && (
        <>
          {!isInsufficient(sufficiency) && <BacktestConclusion conclusion={backtestConclusion({
            subject: edit.subject, from: result.dates[0], to: result.dates.at(-1), cagr: result.summary.cagr, maxDD: result.summary.maxDD,
            base: { label: '沪深300 全收益（含分红）', cagr: result.summary.benchCAGR }, inclusiveTie: !!preset, insufficient: isInsufficient(sufficiency),
          })} actions={<AIBacktestReviewButton kind="multifactor" className="btn-ghost h-7 px-2 text-xs" report={multiFactorReport(result)} metrics={{ summary: result.summary, spec: result.spec, rebalances: result.rebalances.length, avgTurnover: result.rebalances.length ? result.rebalances.reduce((sum, x) => sum + x.turnover, 0) / result.rebalances.length : 0 }} warnings={result.warnings} />} />}
          <BacktestSufficiencyNotice value={sufficiency}
            remedy={`${backfill.remedy}；选股条件很窄时，也可以放宽条件或减少持股数`}
            eta={backfill.eta}
            action={backfill.action} />
          {backfill.notice && <p className="muted m-0 text-xs" role="status">{backfill.notice}</p>}
          {!isInsufficient(sufficiency) && edit.compare}
          {view && <section aria-label="相对沪深300 全收益" className="panel space-y-1 p-3 text-sm">
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
              <strong>相对沪深300 全收益</strong>
              <HoverTip tip={<span className="whitespace-pre-line">{view.tip}</span>} className="inline-flex cursor-help text-[var(--ink-3)]">
                <Info size={14} aria-label="年度胜负和落后天数的算法" />
              </HoverTip>
              <span className="mono muted text-xs">{view.range}</span>
              {result.presetHistory && <button type="button" className="text-xs text-[var(--accent)] hover:underline" onClick={() => setShortHistory(!shortHistory)}>
                {shortHistory ? '查看长区间' : '只看本次区间'}
              </button>}
            </div>
            <div className="flex flex-wrap items-baseline gap-x-4 gap-y-1">
              <span>{view.counts}</span>
              {view.loss && <span className="text-[var(--warn)]">{view.loss}</span>}
              {view.duration && <span>{view.duration}</span>}
            </div>
          </section>}
          {/* v6.1 P2-3：净值、分年度、逐期调仓明细（月频 5 年就有 60 行）原来一路平铺，改成标签页，只显示选中的一块。 */}
          <ResultTabs label="多因子回测结果" value={resultTab} onChange={setResultTab} tabs={[
            { key: 'nav', label: '净值对比' }, { key: 'yearly', label: '分年度' }, { key: 'rebalances', label: `逐期调仓明细（${result.rebalances.length} 期）` },
          ]} />
          {resultTab === 'nav' && <>
          <section className="panel space-y-2 p-3">
            <div className="flex flex-wrap items-baseline justify-between gap-2">
              <strong>净值对比沪深300 全收益（含分红）</strong>
              <span className="muted small mono">{result.dates[0]} – {result.dates.at(-1)} · 调仓 {result.rebalances.length} 次 · 耗时 {(elapsed / 1000).toFixed(1)}s</span>
            </div>
            {!isInsufficient(sufficiency) && <div className="grid grid-cols-2 gap-2 sm:grid-cols-5">
              {summaryTiles(result.summary).map(([label, value]) => (
                <div key={label} className="rounded-lg border border-[var(--line)] p-2"><div className="muted text-[11px]"><TermLabel label={label} /></div><div className="mono text-sm font-semibold">{value}</div></div>
              ))}
            </div>}
            {navOption && <EChart option={navOption} height={380} onReady={fitNavLegend} />}
            {result.warnings.length > 0 && <ul className="m-0 list-disc pl-5 text-xs text-[var(--ink-3)]">{result.warnings.map((w) => <li key={w}>{w}</li>)}</ul>}
          </section>
          </>}
          {resultTab === 'yearly' && <>
          <section className="panel space-y-2 p-3">
            <strong>分年度收益</strong>
            {view && <span className="muted ml-2 text-xs">{view.range}</span>}
            <div className="table-scroll"><table className="table static"><thead><tr>
              <th>年份</th>{!isInsufficient(sufficiency) && <th className="num">超额</th>}
              <th className="num">组合</th><th className="num">沪深300 全收益（含分红）</th>
              {!isInsufficient(sufficiency) && <th className="num">最大回撤</th>}
            </tr></thead><tbody>
              {(history?.years ?? result.yearly).map((y) => <tr key={y.year}>
                <td>{y.year}{'partial' in y && y.partial ? '（部分）' : ''}</td>
                {'missing' in y && y.missing ? <td colSpan={4} className="muted">缺少交易日、因子或候选股</td> : <>
                  {!isInsufficient(sufficiency) && <td className={`num mono ${view?.worstYear === y.year ? 'font-semibold text-[var(--warn)]' : ''}`}>{signedPct(y.excess, 2)}</td>}
                  <td className="num mono">{signedPct(y.return, 2)}</td><td className="num mono">{signedPct(y.benchmark, 2)}</td>
                  {!isInsufficient(sufficiency) && <td className="num mono">{signedPct(y.maxDD)}</td>}
                </>}
              </tr>)}
            </tbody></table></div>
          </section>
          </>}
          {resultTab === 'rebalances' && <>
          <section className="panel space-y-2 p-3">
            <strong>逐期调仓明细</strong>
            <RebalanceTable rows={result.rebalances} preset={!!preset} open={openRebalance} onOpen={setOpenRebalance} />
          </section>
          </>}
        </>
      )}
    </BacktestWorkbench>
  )
}
