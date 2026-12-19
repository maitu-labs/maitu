import { fmtNumber, signedPct } from './fmt'
import { markPointNameTooltip } from './ui/escapeHtml'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import ResearchReportActions from './ResearchReport'
import { strategyReport } from './researchReports'
import { Layers, Play, Plus, Save, Search, ShieldCheck, Trash2, TrendingDown, TrendingUp } from 'lucide-react'
import {
  api,
  type CustomBacktestResult,
  type CustomMetrics,
  type CustomSpec,
  type CustomStrategyItem,
  type CustomStrategyTemplate,
  type SecurityHit,
  type StrategyIndex,
  type Sufficiency,
} from './api'
import { BacktestSufficiencyNotice } from './BacktestSufficiencyNotice'
import { backtestConclusion } from './backtestConclusion'
import { BacktestConclusion } from './ui/BacktestConclusion'
import { TermLabel } from './ui/Term'
import { isInsufficient } from './ui/stateViewsModel'
import EChart, { type EChartsOption } from './EChart'
import BacktestVisuals from './BacktestVisuals'
import { useLatest } from './hooks/useLatest'
import { useChartTheme } from './hooks/useChartTheme'
import { useConfirm, useToast } from './ui/Feedback'
import StrategyWatch, { strategySignalLabel } from './StrategyWatch'
import StrategyRebalance from './StrategyRebalance'
import StrategyDiagnostics, { StrategyYearly } from './StrategyDiagnostics'
import StrategyDraft from './StrategyDraft'
import TradeDetails from './TradeDetails'

import type { BacktestTarget } from './backtestRoute'
import { copySpec, DEFAULT_SPEC, describeRules, IndexOptions, RULE_DEFS, RuleRow } from './CustomStrategyRules'
import CryptoTargetPicker from './CryptoTargetPicker'
import { CRYPTO_BACKTEST_NOTE, cryptoRuleIssues } from './cryptoTarget'
import { AIBacktestReviewButton } from './ui/AIWorkflowButtons'
import { ErrorState } from './ui/StateViews'
import { BacktestWorkbench } from './BacktestWorkbench'
import { DateField } from './ui/TimeDateField'
export default function CustomStrategy({ initialStrategyId, initialTarget }: { initialStrategyId?: number; initialTarget?: BacktestTarget }) {
  const [spec, setSpec] = useState<CustomSpec>(DEFAULT_SPEC)
  const [editingId, setEditingId] = useState<number | undefined>(undefined)
  const [stratName, setStratName] = useState('越跌越买 · 分批建仓')
  const [stratDesc, setStratDesc] = useState('')
  const [saved, setSaved] = useState<CustomStrategyItem[]>([])
  const [templates, setTemplates] = useState<CustomStrategyTemplate[]>([])
  const [plugins, setPlugins] = useState<{name: string; label: string}[]>([])
  const [indices, setIndices] = useState<StrategyIndex[]>([{ code: '000300', name: '沪深300' }])
  const [result, setResult] = useState<CustomBacktestResult | null>(null)
  const [sufficiency, setSufficiency] = useState<Sufficiency>()
  const [resultTab, setResultTab] = useState<'summary' | 'visuals'>('summary')
  const [elapsedMs, setElapsedMs] = useState(0)
  const [busy, setBusy] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [rulesOpen, setRulesOpen] = useState(true)

  // 标的搜索框（股票 / 场内 ETF）
  const [secQ, setSecQ] = useState('')
  const [secHits, setSecHits] = useState<SecurityHit[]>([])
  const [openSec, setOpenSec] = useState(false)
  const secBoxRef = useRef<HTMLDivElement>(null)
  const chartTheme = useChartTheme()
  const toast = useToast()
  const confirm = useConfirm()
  const libraryRequest = useLatest()
  const backtestRequest = useLatest()
  const searchRequest = useLatest()

  const loadLibrary = useCallback(() => {
    const task = libraryRequest.start()
    return api.customStrategies(task.signal).then(
      (r) => {
        if (!task.current()) return null
        const items = (r.items ?? []).filter(item => !item.spec.rotation)
        setSaved(items)
        setTemplates(r.templates ?? [])
        setPlugins(r.plugins ?? [])
        if (r.indices?.length) setIndices(r.indices)
        return items
      },
      (e: Error) => {
        if (task.current()) setError(`加载策略库失败：${e.message}`)
        return null
      },
    )
  }, [libraryRequest])

  const run = useCallback(async (s: CustomSpec) => {
    const task = backtestRequest.start()
    setBusy(true)
    setResult(null)
    setError('')
    try {
      const r = await api.runCustomBacktest(s, task.signal)
      if (!task.current()) return
      if (!r.result.dates?.length) {
        setResult(null)
        setError('选定区间内没有可用日线，请调整日期或先同步行情。')
        return
      }
      setResult(r.result)
      setSufficiency(r)
      setElapsedMs(r.elapsedMs)
    } catch (e) {
      if (task.current()) setError(e instanceof Error ? e.message : String(e))
    } finally {
      if (task.current()) setBusy(false)
    }
  }, [backtestRequest])

  const applySaved = useCallback((item: CustomStrategyItem) => {
    const next = copySpec(item.spec)
    setSpec(next)
    setEditingId(item.id)
    setStratName(item.name)
    setStratDesc(item.description)
    void run(next)
  }, [run])

  useEffect(() => {
    let active = true
    const library = loadLibrary()
    if (!initialStrategyId && initialTarget) {
      // v4 P12：?target=stock:600519 预填标的（P13 命令面板“回测这只”）；先查名称，查不到就用代码，照常回测。
      const { kind, code } = initialTarget
      const withTarget = (name: string) => {
        if (!active) return
        const next: CustomSpec = { ...copySpec(DEFAULT_SPEC), target: { kind, code, name } }
        setSpec(next)
        void run(next)
      }
      api.searchSecurities(code).then(
        (r) => withTarget(r.items.find((x) => x.code === code && x.kind === kind)?.name || code),
        () => withTarget(code),
      )
    } else if (!initialStrategyId) void run(DEFAULT_SPEC)
    else void library.then(items => {
      if (!active || items === null) return
      const item = items.find(row => row.id === initialStrategyId)
      if (item) applySaved(item)
      else setError('该自定义策略已不存在。')
    })
    return () => { active = false }
  }, [applySaved, initialStrategyId, initialTarget, loadLibrary, run])

  useEffect(() => {
    const onClick = (e: MouseEvent) => {
      if (secBoxRef.current && !secBoxRef.current.contains(e.target as Node)) setOpenSec(false)
    }
    document.addEventListener('mousedown', onClick)
    return () => document.removeEventListener('mousedown', onClick)
  }, [])

  useEffect(() => {
    const task = searchRequest.start()
    if (!secQ.trim()) {
      setSecHits([])
      setOpenSec(false)
      return
    }
    const t = setTimeout(() => {
      api.searchSecurities(secQ, task.signal).then(
        (r) => {
          if (!task.current()) return
          setSecHits(r.items.filter((x) => x.kind === 'stock' || x.kind === 'fund'))
          setOpenSec(true)
        },
        () => {},
      )
    }, 200)
    return () => { clearTimeout(t); searchRequest.cancel() }
  }, [secQ, searchRequest])

  const isPhased = (spec.buyStepPct ?? 0) > 0 && (spec.buyStepPct ?? 0) < spec.positionPct

  const saveCurrent = async (asNew: boolean) => {
    const name = stratName.trim()
    if (!name) {
      toast.error('请先输入策略名称')
      return
    }
    setSaving(true)
    try {
      const r = await api.saveCustomStrategy({
        id: asNew ? undefined : editingId,
        name,
        description: stratDesc.trim(),
        spec,
      })
      setEditingId(r.id)
      loadLibrary()
      toast.success(asNew || !editingId ? `已保存策略「${name}」` : `已更新策略「${name}」`)
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      setSaving(false)
    }
  }

  const benchmarkName = result?.spec.benchmark ? indices.find(({ code }) => code === result.spec.benchmark)?.name ?? result.spec.benchmark : ''

  const equityOption = useMemo<EChartsOption | null>(() => {
    if (!result || result.dates.length === 0) return null
    const ink = chartTheme.css('--ink-2'), inkMain = chartTheme.css('--ink'), line = chartTheme.css('--chart-grid') || chartTheme.css('--line')
    const accent = chartTheme.css('--accent'), cold = chartTheme.css('--t-cold-2')
    const ddOf = (xs: number[]) => {
      let peak = 0
      return xs.map((v) => {
        if (v > peak) peak = v
        return peak > 0 ? +fmtNumber((v / peak - 1) * 100,2) : 0
      })
    }
    const splitDate = spec.split ? result.dates.find((d) => d >= spec.split) : undefined
    return {
      animation: false,
      axisPointer: { link: [{ xAxisIndex: 'all' }] },
      tooltip: {
        trigger: 'axis',
        backgroundColor: chartTheme.css('--tooltip-bg') || chartTheme.css('--panel'),
        borderColor: chartTheme.css('--tooltip-border') || chartTheme.css('--line-strong'),
        borderWidth: 1,
        textStyle: { color: inkMain, fontSize: 12 },
      },
      legend: { type: 'scroll', top: 2, left: 8, right: 12, textStyle: { color: ink, fontSize: 12, width: 150, overflow: 'truncate' } },
      grid: [
        { left: 54, right: 24, top: 48, bottom: '40%' },
        { left: 54, right: 24, top: '69%', bottom: 48 },
      ],
      xAxis: [
        { type: 'category', data: result.dates, boundaryGap: false, axisLine: { lineStyle: { color: line } }, axisLabel: { show: false }, axisTick: { show: false } },
        { type: 'category', gridIndex: 1, data: result.dates, boundaryGap: false, axisLine: { lineStyle: { color: line } }, axisLabel: { color: ink, fontSize: 11 } },
      ],
      yAxis: [
        { type: 'value', scale: true, name: '净值', nameGap: 10, nameTextStyle: { color: ink, fontSize: 11 }, splitLine: { lineStyle: { color: line, type: 'dashed' } }, axisLabel: { color: ink, fontSize: 11 } },
        { type: 'value', gridIndex: 1, max: 0, name: '回撤%', nameGap: 10, nameTextStyle: { color: ink, fontSize: 11 }, splitLine: { lineStyle: { color: line, type: 'dashed' } }, axisLabel: { color: ink, fontSize: 11, formatter: (v: number) => `${v}%` } },
      ],
      dataZoom: [
        { type: 'inside', xAxisIndex: [0, 1] },
        { type: 'slider', xAxisIndex: [0, 1], height: 18, bottom: 8, borderColor: chartTheme.css('--line'), textStyle: { color: ink } },
      ],
      series: [
        {
          name: stratName.trim() || '自定义策略',
          type: 'line',
          data: result.equity,
          showSymbol: false,
          lineStyle: { width: 2.2, color: accent },
          itemStyle: { color: accent },
          markLine: splitDate
            ? {
                symbol: 'none',
                silent: true,
                lineStyle: { color: chartTheme.css('--warn'), type: 'dashed', width: 1.2 },
                label: { formatter: '样本外 →', color: chartTheme.css('--warn'), fontSize: 11, position: 'insideEndTop' },
                data: [{ xAxis: splitDate }],
              }
            : undefined,
        },
        {
          name: benchmarkName ? `基准 · ${benchmarkName}` : `买入持有 (${result.spec.target.name || result.spec.target.code})`,
          type: 'line',
          data: result.benchEquity,
          showSymbol: false,
          lineStyle: { width: 1.5, color: ink, type: 'dashed' },
          itemStyle: { color: ink },
        },
        {
          name: '策略回撤',
          type: 'line',
          xAxisIndex: 1,
          yAxisIndex: 1,
          data: ddOf(result.equity),
          showSymbol: false,
          lineStyle: { width: 1.4, color: cold },
          areaStyle: { color: cold, opacity: 0.14 },
          itemStyle: { color: cold },
        },
        {
          name: '基准回撤',
          type: 'line',
          xAxisIndex: 1,
          yAxisIndex: 1,
          data: ddOf(result.benchEquity),
          showSymbol: false,
          lineStyle: { width: 1, color: ink, type: 'dashed', opacity: 0.65 },
          itemStyle: { color: ink },
        },
      ],
    }
  }, [result, spec.split, stratName, chartTheme, benchmarkName])

  const signalOption = useMemo<EChartsOption | null>(() => {
    if (!result || result.dates.length === 0) return null
    const ink = chartTheme.css('--ink-2'), inkMain = chartTheme.css('--ink'), line = chartTheme.css('--chart-grid') || chartTheme.css('--line')
    const buyColor = chartTheme.css('--cn-up'), sellColor = chartTheme.css('--cn-down'), accent = chartTheme.css('--accent')
    const marks = (result.marks ?? []).map((m) => ({
      coord: [m.date, m.price],
      symbol: m.side === 'buy' ? 'triangle' : 'path://M0,0 L10,0 L5,10 Z',
      symbolSize: 10,
      symbolOffset: [0, m.side === 'buy' ? 11 : -11],
      itemStyle: { color: m.side === 'buy' ? buyColor : sellColor },
      name: `${m.date} ${m.side === 'buy' ? '买' : '卖'} · ${m.reason}`,
    }))
    return {
      animation: false,
      axisPointer: { link: [{ xAxisIndex: 'all' }] },
      tooltip: {
        trigger: 'axis',
        backgroundColor: chartTheme.css('--tooltip-bg') || chartTheme.css('--panel'),
        borderColor: chartTheme.css('--tooltip-border') || chartTheme.css('--line-strong'),
        borderWidth: 1,
        textStyle: { color: inkMain, fontSize: 12 },
      },
      grid: [
        { left: 56, right: 24, top: 24, height: '56%' },
        { left: 56, right: 24, top: '70%', bottom: 48 },
      ],
      xAxis: [
        { type: 'category', data: result.dates, boundaryGap: false, axisLine: { lineStyle: { color: line } }, axisLabel: { show: false }, axisTick: { show: false } },
        { type: 'category', gridIndex: 1, data: result.dates, boundaryGap: false, axisLine: { lineStyle: { color: line } }, axisLabel: { color: ink, fontSize: 11 } },
      ],
      yAxis: [
        { type: 'value', scale: true, name: result.spec.target.name || result.spec.target.code, nameTextStyle: { color: ink, fontSize: 11 }, splitLine: { lineStyle: { color: line, type: 'dashed' } }, axisLabel: { color: ink, fontSize: 11 } },
        { type: 'value', gridIndex: 1, min: 0, max: 100, interval: 50, name: '仓位%', nameTextStyle: { color: ink, fontSize: 11 }, splitLine: { lineStyle: { color: line, type: 'dashed' } }, axisLabel: { color: ink, fontSize: 11, formatter: (v: number) => `${v}%` } },
      ],
      dataZoom: [
        { type: 'inside', xAxisIndex: [0, 1] },
        { type: 'slider', xAxisIndex: [0, 1], height: 18, bottom: 8, borderColor: chartTheme.css('--line'), textStyle: { color: ink } },
      ],
      series: [
        {
          name: '标的复权走势',
          type: 'line',
          data: result.close,
          showSymbol: false,
          lineStyle: { width: 1.5, color: inkMain, opacity: 0.85 },
          markPoint: marks.length ? { data: marks, tooltip: { formatter: markPointNameTooltip } } : undefined,
        },
        {
          name: '分批持仓仓位%',
          type: 'line',
          step: 'end',
          xAxisIndex: 1,
          yAxisIndex: 1,
          showSymbol: false,
          data: result.position.map((x) => +fmtNumber(x * 100,1)),
          lineStyle: { width: 1.8, color: accent },
          areaStyle: { color: accent, opacity: 0.16 },
        },
      ],
    }
  }, [result, chartTheme])

  const periodRows = useMemo<{ label: string; m: CustomMetrics }[]>(() => {
    if (!result) return []
    const rows: { label: string; m: CustomMetrics }[] = [{ label: '全区间', m: result.summary }]
    if (result.inSample) rows.push({ label: '样本内（调参区间）', m: result.inSample })
    if (result.outSample) rows.push({ label: '样本外（盲考验证）', m: result.outSample })
    return rows
  }, [result])

  const trades = result?.trades ?? []
  const savedItem = saved.find(item => item.id === editingId)
  const rulesSummary = [
    `${spec.target.name || spec.target.code} (${spec.target.code})`,
    spec.plugin ? `策略插件 ${plugins.find(plugin => plugin.name === spec.plugin)?.label ?? spec.plugin}` : `买入 ${describeRules(spec.buyRules, spec.buyLogic, 'buy') || '未设条件'}`,
    !spec.plugin && spec.sellRules.length > 0 ? `卖出 ${describeRules(spec.sellRules, spec.sellLogic, 'sell')}` : '',
    !spec.plugin && isPhased ? `每批 ${Math.round((spec.buyStepPct ?? 0) * 100)}%` : '',
    !spec.plugin && spec.stopLossPct > 0 ? `止损 ${spec.stopLossPct}%` : '',
  ].filter(Boolean).join(' · ')

  return (
    <BacktestWorkbench workbench="custom" paramsTitle="规则与参数" open={rulesOpen} onOpenChange={setRulesOpen} summary={rulesSummary}
      paramsActions={<button type="button" className="btn btn-primary h-7 px-2.5 text-xs" disabled={busy} onClick={() => void run(spec)}><Play size={13} />{busy ? '回测中…' : '运行回测'}</button>}
      params={<>
      <section className="grid gap-2" aria-label="自定义策略工具栏">
        <div className="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] items-center gap-2">
          {templates.length > 0 && <select aria-label="快捷模板" className="min-w-0" value="" onChange={(e) => {
            const tpl = templates.find(item => item.id === e.target.value)
            if (!tpl) return
            const next = { ...copySpec(tpl.spec), execLag: 1 }
            setSpec(next); setEditingId(undefined); setStratName(tpl.name); setStratDesc(tpl.description)
            void run(next)
          }}><option value="">选择模板</option>{templates.map(tpl => <option key={tpl.id} value={tpl.id}>{tpl.name}</option>)}</select>}
          <select aria-label="已保存策略" className="min-w-0 flex-1" value={editingId ?? ''} onChange={(e) => {
            const item = saved.find(it => String(it.id) === e.target.value)
            if (item) applySaved(item)
          }}><option value="" disabled>已保存策略</option>{saved.map(it => <option key={it.id} value={it.id}>{it.name}{strategySignalLabel(it) ? ` · ${strategySignalLabel(it)}` : ''}</option>)}</select>
          <button type="button" className="btn" disabled={busy} onClick={() => {
            setSpec(structuredClone(DEFAULT_SPEC)); setEditingId(undefined); setStratName(''); setStratDesc(''); setRulesOpen(true); setResult(null)
          }}><Plus size={14} />新建</button>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <input aria-label="策略名称" value={stratName} maxLength={40} placeholder="策略名称" onChange={(e) => setStratName(e.target.value)} className="h-8 min-w-0 flex-1 rounded-lg border border-[var(--line)] bg-[var(--bg-subtle)] px-2 text-xs" />
          <button type="button" className="btn" disabled={busy || saving || !stratName.trim()} onClick={() => void saveCurrent(!editingId)}><Save size={14} />{editingId ? '更新' : '保存'}</button>
          {savedItem && <>
            <button type="button" className="btn" disabled={busy || saving || !stratName.trim()} onClick={() => void saveCurrent(true)}>另存为</button>
            <button type="button" className="btn btn-ghost" disabled={busy} aria-label="删除当前策略" onClick={async () => {
              if (!await confirm({ title: `删除策略「${savedItem.name}」`, message: '删除后不可恢复，确认删除？', confirmText: '确认删除', danger: true })) return
              try { await api.deleteCustomStrategy(savedItem.id); setEditingId(undefined); loadLibrary(); toast.success('已删除策略') }
              catch (e) { toast.error(e instanceof Error ? e.message : String(e)) }
            }}><Trash2 size={14} /></button>
          </>}
        </div>
      </section>
      <div className="grid gap-3">
        {savedItem && <StrategyWatch key={savedItem.id} item={savedItem} onChanged={loadLibrary} />}
        <section className="grid gap-2 text-xs" aria-label="回测标的与区间">
          <div className="flex flex-wrap items-center gap-2">
            <span className="bt-form-title w-full">回测标的</span>
            <select aria-label="指数标的" value={spec.target.kind === 'index' ? spec.target.code : ''} onChange={(e) => {
              const index = indices.find(({ code }) => code === e.target.value)
              if (index) setSpec((s) => ({ ...s, target: { kind: 'index', ...index } }))
            }}>
              <option value="" disabled>选择指数</option>
              <IndexOptions indices={indices} />
            </select>
            <div ref={secBoxRef} className="relative min-w-0 flex-1">
              <Search className="pointer-events-none absolute top-1/2 left-2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--ink-3)]" />
              <input
                value={secQ}
                onFocus={() => secHits.length > 0 && setOpenSec(true)}
                onChange={(e) => setSecQ(e.target.value)}
                placeholder="搜股票/ETF 如 513180…"
                className="h-7 w-full rounded-lg border border-[var(--line-strong)] bg-[var(--bg-subtle)] pr-2 pl-7 text-xs text-[var(--ink)] placeholder:text-[var(--ink-3)] focus:border-[var(--accent)] focus:outline-none"
              />
              {openSec && secHits.length > 0 && (
                <ul className="absolute top-full right-0 left-0 z-30 mt-1 max-h-56 list-none overflow-y-auto rounded-lg border border-[var(--line-strong)] bg-[var(--panel)] p-1 shadow-lg">
                  {secHits.map((h) => (
                    <li key={h.kind + h.code}>
                      <button
                        type="button"
                        onClick={() => {
                          setSpec((s) => ({ ...s, target: { kind: h.kind as 'stock' | 'fund', code: h.code, name: h.name || h.code } }))
                          setSecQ('')
                          setOpenSec(false)
                        }}
                        className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left text-xs hover:bg-[var(--panel-2)]"
                      >
                        <span className="truncate font-medium text-[var(--ink)]">
                          <span className="mono mr-1.5 text-[var(--accent)]">{h.code}</span>
                          {h.name}
                        </span>
                        <span className="text-[11px] text-[var(--ink-3)]">{h.kind === 'fund' ? 'ETF' : '股票'}</span>
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </div>
            <CryptoTargetPicker current={spec.target} onPick={(target) => setSpec((s) => ({ ...s, target, benchmark: undefined, plugin: undefined }))} />
            <span className="tag tag-cold w-full">
              当前：{spec.target.name || spec.target.code} <span className="mono">{spec.target.code}</span>
            </span>
          </div>
          {spec.target.kind === 'crypto' && <p className="m-0 w-full text-[11px] text-[var(--ink-3)]">{CRYPTO_BACKTEST_NOTE}{cryptoRuleIssues(spec).length > 0 && <span className="text-[var(--bad)]"> 当前含不适用的条件：{cryptoRuleIssues(spec).join('、')}，请删除后再回测。</span>}</p>}

          <div className="bt-form-title mt-1">区间与成交</div>
          <div className="bt-form-2">
            <label className="inline-flex items-center gap-1.5 text-[var(--ink-2)]">
              <span>基准</span>
              <select value={spec.benchmark ?? ''} disabled={spec.target.kind === 'crypto'} onChange={(e) => setSpec((s) => ({ ...s, benchmark: e.target.value || undefined }))}>
                <option value="">标的买入持有</option>
                <IndexOptions indices={indices} />
              </select>
            </label>
            <label className="inline-flex items-center gap-1.5 text-[var(--ink-2)]">
              <span>起点</span>
              <DateField allowEmpty
                value={spec.from}
                onCommit={(from) => setSpec((s) => ({ ...s, from }))}
                className="h-7 rounded border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2 text-xs mono text-[var(--ink)]"
              />
            </label>
            <label className="inline-flex items-center gap-1.5 text-[var(--ink-2)]" title="之前为样本内，之后为样本外盲考区间">
              <span>样本外分界</span>
              <DateField allowEmpty
                value={spec.split}
                onCommit={(split) => setSpec((s) => ({ ...s, split }))}
                className="h-7 rounded border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2 text-xs mono text-[var(--ink)]"
              />
            </label>
            <label className="inline-flex items-center gap-1.5 text-[var(--ink-2)]" title="单边交易费率（基点，5 bp = 万 5）">
              <span>费率</span>
              <span className="bt-unit"><input
                type="number"
                min={0}
                max={200}
                step={5}
                value={spec.costBps}
                onChange={(e) => setSpec((s) => ({ ...s, costBps: Math.max(0, e.target.valueAsNumber || 0) }))}
                className="h-7 rounded border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2 text-xs mono text-[var(--ink)]"
              /><span>bp</span></span>
            </label>
            <label className="inline-flex items-center gap-1.5 text-[var(--ink-2)]">
              <span>成交口径</span>
              <select value={spec.execLag ?? 0} onChange={(e) => setSpec((s) => ({ ...s, execLag: Number(e.target.value) }))}>
                <option value={1}>下一交易日收盘</option>
                <option value={0}>信号日收盘</option>
              </select>
            </label>
            <label className="inline-flex items-center gap-1.5 text-[var(--ink-2)]">
              <span>无风险利率</span>
              <select value={spec.riskFree ?? 'fixed'} onChange={(e) => setSpec((s) => ({ ...s, riskFree: e.target.value === 'bond10y' ? 'bond10y' : 'fixed' }))}>
                <option value="fixed">固定 2%</option>
                <option value="bond10y">本地十年期国债</option>
              </select>
            </label>
            {spec.target.kind === 'stock' && <>
              <label className="inline-flex items-center gap-1.5 text-[var(--ink-2)]">
                <span>初始资金</span>
                <span className="bt-unit"><input type="number" min={1} step={10000} value={spec.initialCash ?? 1000000}
                  onChange={(e) => setSpec((s) => ({ ...s, initialCash: e.target.valueAsNumber > 0 ? e.target.valueAsNumber : undefined }))} /><span>元</span></span>
              </label>
              <label className="field-check self-end text-[var(--ink-2)]">
                <input type="checkbox" checked={spec.roundLots ?? true} onChange={(e) => setSpec((s) => ({ ...s, roundLots: e.target.checked }))} />
                按 100 股取整
              </label>
            </>}
          </div>
        </section>

      {/* 策略构建卡片（买入 | 卖出 | 分批建仓与风控）：v5 起在左栏上下排列 */}
      <section className="grid grid-cols-1 gap-3">
        {(plugins.length > 0 || spec.plugin) && <section className="rounded-lg border border-[var(--line)] p-3">
          <label className="grid gap-1.5 text-xs">策略执行方式
            <select value={spec.plugin ?? ''} onChange={(e) => setSpec((current) => ({ ...current, plugin: e.target.value || undefined }))}>
              <option value="">可视化规则</option>
              {spec.plugin && !plugins.some((item) => item.name === spec.plugin) && <option value={spec.plugin}>{spec.plugin}（未启用）</option>}
              {plugins.map((item) => <option key={item.name} value={item.name}>{item.label}</option>)}
            </select>
          </label>
          {spec.plugin && <p className="muted text-xs">回测使用此插件返回的每日仓位和理由。</p>}
        </section>}
        {!spec.plugin && <>
        {/* 卡片 1：买入条件 */}
        <div className="flex flex-col rounded-lg border border-[var(--line)] border-t-2 border-t-[var(--cn-up)] p-3">
          <div className="mb-3 flex items-center justify-between gap-2">
            <span className="inline-flex items-center gap-1.5 text-sm font-semibold text-[var(--ink)]">
              <TrendingUp className="h-4 w-4 text-[var(--cn-up)]" />
              买入 / 加仓条件
            </span>
            <div className="seg">
              <button className={spec.buyLogic === 'and' ? 'on' : ''} onClick={() => setSpec((s) => ({ ...s, buyLogic: 'and' }))}>
                全部满足
              </button>
              <button className={spec.buyLogic === 'or' ? 'on' : ''} onClick={() => setSpec((s) => ({ ...s, buyLogic: 'or' }))}>
                任一满足
              </button>
            </div>
          </div>
          <div className="flex-1 space-y-2">
            {spec.buyRules.map((r, idx) => (
              <RuleRow
                key={idx}
                rule={r}
                side="buy"
                onChange={(next) => setSpec((s) => ({ ...s, buyRules: s.buyRules.map((x, i) => (i === idx ? next : x)) }))}
                onRemove={() => setSpec((s) => ({ ...s, buyRules: s.buyRules.filter((_, i) => i !== idx) }))}
              />
            ))}
          </div>
          <button
            type="button"
            className="btn btn-ghost mt-3 h-8 w-full justify-center border border-dashed border-[var(--line-strong)] text-xs"
            onClick={() => setSpec((s) => ({ ...s, buyRules: [...s.buyRules, RULE_DEFS.bias.defaultRule('buy')] }))}
          >
            <Plus className="h-3.5 w-3.5" />
            添加买入因子（支持 16 种指标）
          </button>
        </div>

        {/* 卡片 2：卖出条件 */}
        <div className="flex flex-col rounded-lg border border-[var(--line)] border-t-2 border-t-[var(--cn-down)] p-3">
          <div className="mb-3 flex items-center justify-between gap-2">
            <span className="inline-flex items-center gap-1.5 text-sm font-semibold text-[var(--ink)]">
              <TrendingDown className="h-4 w-4 text-[var(--cn-down)]" />
              卖出 / 减仓条件
            </span>
            <div className="seg">
              <button className={spec.sellLogic === 'or' ? 'on' : ''} onClick={() => setSpec((s) => ({ ...s, sellLogic: 'or' }))}>
                任一满足
              </button>
              <button className={spec.sellLogic === 'and' ? 'on' : ''} onClick={() => setSpec((s) => ({ ...s, sellLogic: 'and' }))}>
                全部满足
              </button>
            </div>
          </div>
          <div className="flex-1 space-y-2">
            {spec.sellRules.map((r, idx) => (
              <RuleRow
                key={idx}
                rule={r}
                side="sell"
                onChange={(next) => setSpec((s) => ({ ...s, sellRules: s.sellRules.map((x, i) => (i === idx ? next : x)) }))}
                onRemove={() => setSpec((s) => ({ ...s, sellRules: s.sellRules.filter((_, i) => i !== idx) }))}
              />
            ))}
            {spec.sellRules.length === 0 && (
              <div className="rounded-lg border border-dashed border-[var(--line)] p-3 text-center text-xs text-[var(--ink-3)]">
                未设指标卖出条件时，将仅靠右侧止盈/止损规则离场
              </div>
            )}
          </div>
          <button
            type="button"
            className="btn btn-ghost mt-3 h-8 w-full justify-center border border-dashed border-[var(--line-strong)] text-xs"
            onClick={() => setSpec((s) => ({ ...s, sellRules: [...s.sellRules, RULE_DEFS.rsi.defaultRule('sell')] }))}
          >
            <Plus className="h-3.5 w-3.5" />
            添加卖出因子
          </button>
        </div>

        {/* 卡片 3：分批建仓与止盈止损风控 */}
        <div className="flex flex-col rounded-lg border border-[var(--line)] border-t-2 border-t-[var(--accent)] p-3">
          <div className="mb-3 flex items-center justify-between gap-2">
            <span className="inline-flex items-center gap-1.5 text-sm font-semibold text-[var(--ink)]">
              <Layers className="h-4 w-4 text-[var(--accent)]" />
              分批仓位与风控
            </span>
            <div className="seg">
              <button
                className={isPhased ? 'on' : ''}
                onClick={() =>
                  setSpec((s) => ({
                    ...s,
                    buyStepPct: s.buyStepPct && s.buyStepPct < s.positionPct ? s.buyStepPct : 0.3,
                    cooldownDays: s.cooldownDays || 5,
                  }))
                }
              >
                分批建仓
              </button>
              <button
                className={!isPhased ? 'on' : ''}
                onClick={() => setSpec((s) => ({ ...s, buyStepPct: 0, sellStepPct: 0, cooldownDays: 0, addDropPct: 0 }))}
              >
                一次性满仓
              </button>
            </div>
          </div>

          <div className="grid grid-cols-2 gap-x-3 gap-y-2 text-xs">
            <label className="flex flex-col gap-1">
              <span className="text-[11px] text-[var(--ink-2)]">仓位上限</span>
              <span className="bt-unit"><input
                type="number"
                min={10}
                max={100}
                step={10}
                value={Math.round(spec.positionPct * 100)}
                onChange={(e) => setSpec((s) => ({ ...s, positionPct: Math.min(1, Math.max(0.1, (e.target.valueAsNumber || 100) / 100)) }))}
                className="h-7 rounded border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2 mono text-[var(--ink)]"
              /><span>%</span></span>
            </label>
            <label className="flex flex-col gap-1" title="0 表示一次性买满；例如 30 表示每次买入信号加仓 30%">
              <span className="text-[11px] text-[var(--ink-2)]">单次买入</span>
              <span className="bt-unit"><input
                type="number"
                min={0}
                max={100}
                step={10}
                value={Math.round((spec.buyStepPct ?? 0) * 100)}
                onChange={(e) => setSpec((s) => ({ ...s, buyStepPct: Math.min(s.positionPct, Math.max(0, (e.target.valueAsNumber || 0) / 100)) }))}
                className="h-7 rounded border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2 mono text-[var(--ink)]"
              /><span>%</span></span>
            </label>
            <label className="flex flex-col gap-1" title="0 表示一次性清仓；例如 50 表示每次卖出信号减半仓">
              <span className="text-[11px] text-[var(--ink-2)]">单次卖出</span>
              <span className="bt-unit"><input
                type="number"
                min={0}
                max={100}
                step={10}
                value={Math.round((spec.sellStepPct ?? 0) * 100)}
                onChange={(e) => setSpec((s) => ({ ...s, sellStepPct: Math.min(1, Math.max(0, (e.target.valueAsNumber || 0) / 100)) }))}
                className="h-7 rounded border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2 mono text-[var(--ink)]"
              /><span>%</span></span>
            </label>
            <label className="flex flex-col gap-1" title="连续两次加仓/减仓至少间隔的交易日数，防止连续几天一口气买满">
              <span className="text-[11px] text-[var(--ink-2)]">加减仓冷却</span>
              <span className="bt-unit"><input
                type="number"
                min={0}
                max={60}
                step={1}
                value={spec.cooldownDays ?? 0}
                onChange={(e) => setSpec((s) => ({ ...s, cooldownDays: Math.max(0, e.target.valueAsNumber || 0) }))}
                className="h-7 rounded border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2 mono text-[var(--ink)]"
              /><span>日</span></span>
            </label>
            <label className="flex flex-col gap-1" title="已有底仓时，需较上次买入价再下跌该幅度才加下一批（越跌越买）">
              <span className="text-[11px] text-[var(--ink-2)]">逢跌补仓间隔</span>
              <span className="bt-unit"><input
                type="number"
                min={0}
                max={30}
                step={1}
                value={spec.addDropPct ?? 0}
                onChange={(e) => setSpec((s) => ({ ...s, addDropPct: Math.max(0, e.target.valueAsNumber || 0) }))}
                className="h-7 rounded border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2 mono text-[var(--ink)]"
              /><span>%</span></span>
            </label>
            <label className="flex flex-col gap-1" title="自持仓最高点回落达到该比例时全部止盈离场（0 关闭）">
              <span className="text-[11px] text-[var(--ink-2)]">移动回撤止盈</span>
              <span className="bt-unit"><input
                type="number"
                min={0}
                max={50}
                step={1}
                value={spec.trailingPct}
                onChange={(e) => setSpec((s) => ({ ...s, trailingPct: Math.max(0, e.target.valueAsNumber || 0) }))}
                className="h-7 rounded border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2 mono text-[var(--ink)]"
              /><span>%</span></span>
            </label>
            <label className="flex flex-col gap-1" title="跌破持仓均价该比例时全部止损清仓（0 关闭）">
              <span className="text-[11px] text-[var(--ink-2)]">固定止损</span>
              <span className="bt-unit"><input
                type="number"
                min={0}
                max={50}
                step={1}
                value={spec.stopLossPct}
                onChange={(e) => setSpec((s) => ({ ...s, stopLossPct: Math.max(0, e.target.valueAsNumber || 0) }))}
                className="h-7 rounded border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2 mono text-[var(--ink)]"
              /><span>%</span></span>
            </label>
            <label className="flex flex-col gap-1" title="盈利达到持仓均价该比例时止盈清仓（0 关闭）">
              <span className="text-[11px] text-[var(--ink-2)]">固定止盈</span>
              <span className="bt-unit"><input
                type="number"
                min={0}
                max={300}
                step={5}
                value={spec.takeProfitPct}
                onChange={(e) => setSpec((s) => ({ ...s, takeProfitPct: Math.max(0, e.target.valueAsNumber || 0) }))}
                className="h-7 rounded border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2 mono text-[var(--ink)]"
              /><span>%</span></span>
            </label>
          </div>
          <div className="mt-2.5 flex items-center gap-1.5 text-[11px] text-[var(--ink-3)]">
            <ShieldCheck className="h-3.5 w-3.5 shrink-0 text-[var(--accent)]" />
            <span>
              {isPhased
                ? `当前：每次买 ${Math.round((spec.buyStepPct ?? 0) * 100)}%（上限 ${Math.round(spec.positionPct * 100)}%），冷却 ${spec.cooldownDays ?? 0} 日${(spec.addDropPct ?? 0) > 0 ? `，再跌 ${spec.addDropPct}% 补仓` : ''}`
                : `当前：触发信号一次性建仓 ${Math.round(spec.positionPct * 100)}%`}
            </span>
          </div>
        </div>
        </>}
      </section>

      <StrategyDraft base={spec} onApply={(draft) => {
        setSpec((current) => ({ ...current, ...draft, plugin: undefined, pluginSettings: undefined }))
        setResult(null)
        setEditingId(undefined)
      }} />
      </div>
      </>}>

      {error && <ErrorState error={error} />}

      {/* 第 3 层：全宽回测报告 */}
      {result && (
        <div className="space-y-4">
          <BacktestConclusion conclusion={backtestConclusion({
            from: result.summary.from || result.from, to: result.summary.to || result.to, cagr: result.summary.cagr, maxDD: result.summary.maxDD,
            base: { label: benchmarkName ? `基准${benchmarkName}` : '买入持有', cagr: result.summary.benchCAGR }, insufficient: isInsufficient(sufficiency),
          })} actions={<AIBacktestReviewButton kind="custom" className="btn-ghost h-7 px-2 text-xs" report={strategyReport('自定义策略回测报告', [result.spec.target.code, result.spec.target.name].filter(Boolean).join(' '), result)} metrics={{ summary: result.summary, inSample: result.inSample, outSample: result.outSample }} />} />
          <BacktestSufficiencyNotice value={sufficiency} />
          <ResearchReportActions report={strategyReport('自定义策略回测报告', [result.spec.target.code, result.spec.target.name].filter(Boolean).join(' '), result)} />
          <StrategyRebalance key={JSON.stringify(result.spec)} input={{ spec: result.spec }} />
          <StrategyYearly years={result.yearly ?? []} />
          <section className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
            {[
              { label: '累计收益', val: signedPct(result.summary.totalRet, 1), sub: `基准 ${signedPct(result.summary.benchRet, 1)}`, cls: result.summary.totalRet >= 0 ? 'up' : 'down' },
              { label: '年化收益', val: signedPct(result.summary.cagr, 1), sub: `基准 ${signedPct(result.summary.benchCAGR, 1)}`, cls: result.summary.cagr >= 0 ? 'up' : 'down' },
              { label: '最大回撤', val: signedPct(result.summary.maxDD, 1), sub: `基准 ${signedPct(result.summary.benchMaxDD, 1)}`, cls: 'down' },
              { label: '夏普比率', val: fmtNumber(result.summary.sharpe,2), sub: `耗时 ${elapsedMs}ms`, cls: '' },
              { label: '交易胜率', val: signedPct(result.summary.winRate, 0), sub: `盈亏比 ${fmtNumber(result.summary.profitFactor,2)}`, cls: '' },
              { label: '轮次 / 仓位', val: `${result.summary.trades} 轮`, sub: `平均仓位 ${signedPct(result.summary.exposure, 0)}`, cls: '' },
            ].map((k) => (
              <div key={k.label} className="panel p-3.5">
                <div className="text-[11px] text-[var(--ink-3)]"><TermLabel label={k.label} /></div>
                <div className={`mt-1 text-lg font-bold mono ${k.cls || 'text-[var(--ink)]'}`}>{k.val}</div>
                <div className="mt-0.5 text-[11px] mono text-[var(--ink-3)]">{k.sub}</div>
              </div>
            ))}
          </section>

          <div className="tabs-bar" role="tablist" aria-label="单标的回测结果">
            <button type="button" role="tab" aria-selected={resultTab === 'summary'} className={`tab-btn ${resultTab === 'summary' ? 'on' : ''}`} onClick={() => setResultTab('summary')}>回测明细</button>
            <button type="button" role="tab" aria-selected={resultTab === 'visuals'} className={`tab-btn ${resultTab === 'visuals' ? 'on' : ''}`} onClick={() => setResultTab('visuals')}>专业图表</button>
          </div>
          {!!result.ohlcFallbackDays && <p className="muted text-xs">{result.ohlcFallbackDays} 个交易日缺少指数高低价，ATR 使用收盘价估算。</p>}
          {resultTab === 'visuals' ? <BacktestVisuals dates={result.dates} equity={result.equity} benchEquity={result.benchEquity}
            position={result.position} trades={trades} label={stratName.trim() || '自定义策略'} /> : <>
          {equityOption && (
            <section className="panel overflow-hidden">
              <div className="panel-head border-b border-[var(--line)]">
                <strong>策略净值与回撤对比</strong>
                <span className="muted text-xs mono">
                  {result.spec.target.name || result.spec.target.code} · {result.from} ~ {result.to}（{result.days} 个交易日） · {result.spec.execLag ? '下一交易日' : '信号日'}收盘成交
                </span>
              </div>
              <div className="p-3">
                <EChart option={equityOption} height={380} />
              </div>
            </section>
          )}

          {periodRows.length > 0 && (
            <section className="panel overflow-hidden">
              <div className="panel-head border-b border-[var(--line)]">
                <strong>全区间 / 样本内 / 样本外分段检验</strong>
                <span className="muted text-xs">样本外表现同样跑赢基准，说明策略未过拟合</span>
              </div>
              <div className="table-scroll">
                <table className="table static">
                  <thead>
                    <tr>
                      <th>区间</th>
                      <th>起止日期</th>
                      <th className="num">策略总收益</th>
                      <th className="num">基准总收益</th>
                      <th className="num">策略年化</th>
                      <th className="num">最大回撤</th>
                      <th className="num">夏普</th>
                      <th className="num">胜率</th>
                      <th className="num">交易轮次</th>
                    </tr>
                  </thead>
                  <tbody>
                    {periodRows.map(({ label, m }) => (
                      <tr key={label}>
                        <td className="font-medium">{label}</td>
                        <td className="mono small text-[var(--ink-2)]">
                          {m.from} ~ {m.to}
                        </td>
                        <td className={`num mono font-semibold ${m.totalRet >= 0 ? 'up' : 'down'}`}>{signedPct(m.totalRet, 1)}</td>
                        <td className="num mono text-[var(--ink-2)]">{signedPct(m.benchRet, 1)}</td>
                        <td className={`num mono ${m.cagr >= 0 ? 'up' : 'down'}`}>{signedPct(m.cagr, 1)}</td>
                        <td className="num mono down">{signedPct(m.maxDD, 1)}</td>
                        <td className="num mono">{fmtNumber(m.sharpe,2)}</td>
                        <td className="num mono">{signedPct(m.winRate, 0)}</td>
                        <td className="num mono">{m.trades}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </section>
          )}

          {signalOption && (
            <section className="panel overflow-hidden">
              <div className="panel-head border-b border-[var(--line)]">
                <strong>标的买卖点与分批仓位阶梯图</strong>
                <span className="muted text-xs">红三角 ▲ 建仓/加仓 · 绿倒三角 ▼ 减仓/清仓（悬停查看具体仓位与触发因子）</span>
              </div>
              <div className="p-3">
                <EChart option={signalOption} height={360} />
              </div>
            </section>
          )}

          <TradeDetails trades={trades} target={result.spec.target} filename="custom-trades.csv" />
          </>}
        </div>
      )}
      <div hidden={!rulesOpen}>{!spec.plugin && <StrategyDiagnostics spec={spec} saved={saved} />}</div>
    </BacktestWorkbench>
  )
}

