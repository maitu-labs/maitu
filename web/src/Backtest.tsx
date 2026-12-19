import { fmtNumber, signedPct } from './fmt'
import { markPointDateNameTooltip } from './ui/escapeHtml'
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { CheckSquare, ChevronDown, ChevronRight, Eye, EyeOff, FlaskConical, Layers, Play, Plus, RotateCcw, Save, ShieldCheck, Square, Trash2, TrendingUp, X } from 'lucide-react'
import { api, type AblationResp, type BacktestRespWithBreakdown, type FullParams, type ParamsResp, type RiskFreeMode, type ValuationMode } from './api'
import EChart, { type EChartsOption } from './EChart'
import { TIER_SHORT, VALUATION_ANCHORS } from './temperature'
import { useChartTheme } from './hooks/useChartTheme'
import BacktestSignals from './BacktestSignals'
import BacktestVisuals from './BacktestVisuals'
const CustomStrategy = lazy(() => import('./CustomStrategy'))
const RotationStrategy = lazy(() => import('./RotationStrategy'))
const MultiFactorBacktest = lazy(() => import('./MultiFactorBacktest'))
// v5 W8：温度计实验室（参数网格）和多策略母组合迁进来，作为第 5、6 个工作台（原组件复用）。
const TemperatureLab = lazy(() => import('./TemperatureLab'))
const ComboWorkbench = lazy(() => import('./ComboWorkbench'))
import ResearchReportActions from './ResearchReport'
import { temperatureReport } from './researchReports'
const Robustness = lazy(() => import('./Robustness'))
import { useConfirm, useToast } from './ui/Feedback'
import { onTabListKeyDown } from './ui/tabKeys'
import { readBacktestRoute, type Workbench } from './backtestRoute'
import { BacktestWorkbench } from './BacktestWorkbench'
import { BACKTEST_WORKBENCHES } from './pages/strategy/workbenches'
import { PageHeader } from './ui/PageHeader'
import { DateField } from './ui/TimeDateField'
import './pages/strategy/strategy.css'
import { AIBacktestReviewButton } from './ui/AIWorkflowButtons'
import { InsufficientState } from './ui/StateViews'
import { KpiStrip } from './ui/KpiStrip'
import { isInsufficient, toneOf } from './ui/stateViewsModel'
import { neverTradedReason, strategyLacksData } from './backtestRows'
import { replaceHashQuery } from './hashRoute'
import { useLatest } from './hooks/useLatest'
import { isPageHash } from './navigationModel'
import { backtestConclusion, thermoBaseline } from './backtestConclusion'
import { BacktestConclusion } from './ui/BacktestConclusion'
import { Term } from './ui/Term'
import { HelpTip } from './ui/HelpTip'
import { AIInsightCard } from './ui/AIInsight'
import { BacktestBreakdown } from './BacktestBreakdown'
import { matchesTrackConfig } from './backtestBreakdownModel'

/** unit：输入框后缀单位（v5：参数的括号说明改成后缀或悬停）。 */
type Field = { path: string; label: string; step?: number; hint?: string; bool?: boolean; rule?: boolean; unit?: string }
type Group = { title: string; defaultOpen?: boolean; advanced?: boolean; fields: Field[] }
type TabKey = 'equity' | 'visuals' | 'signals' | 'robust' | 'ablation'

const BEGINNER_PRESETS: { id: string; label: string; desc: string; apply: (base: FullParams) => FullParams }[] = [
  {
    id: 'balanced',
    label: '稳健均衡',
    desc: '估值定底仓 + 极端温度加减仓，仅估值高估时卖顶',
    apply: (base) => {
      let p = structuredClone(base)
      p = setPath(p, 'skipTPct', true)
      p = setPath(p, 'signal.topOnlyExpensive', true)
      p = setPath(p, 'position.baseCheap', 0.8)
      p = setPath(p, 'position.baseFair', 0.5)
      p = setPath(p, 'position.baseExpensive', 0.2)
      p = setPath(p, 'position.step', 0.2)
      p = withLayeredRule(p) // 风格模板都是分层持仓
      return p
    },
  },
  {
    id: 'defensive',
    label: '防守控回撤',
    desc: '降低中高估值底仓，任意估值档过热均果断减仓',
    apply: (base) => {
      let p = structuredClone(base)
      p = setPath(p, 'skipTPct', true)
      p = setPath(p, 'signal.topOnlyExpensive', false)
      p = setPath(p, 'position.baseCheap', 0.7)
      p = setPath(p, 'position.baseFair', 0.4)
      p = setPath(p, 'position.baseExpensive', 0.1)
      p = setPath(p, 'position.step', 0.25)
      p = withLayeredRule(p) // 风格模板都是分层持仓
      return p
    },
  },
  {
    id: 'aggressive',
    label: '逆向积极抄底',
    desc: '低估区高仓位进攻，冰点信号加大加仓步长',
    apply: (base) => {
      let p = structuredClone(base)
      p = setPath(p, 'skipTPct', true)
      p = setPath(p, 'signal.topOnlyExpensive', true)
      p = setPath(p, 'position.baseCheap', 0.9)
      p = setPath(p, 'position.baseFair', 0.6)
      p = setPath(p, 'position.baseExpensive', 0.25)
      p = setPath(p, 'position.step', 0.3)
      p = withLayeredRule(p) // 风格模板都是分层持仓
      return p
    },
  },
]

const SCHEMA: Group[] = [
  {
    title: '核心规则开关',
    defaultOpen: true,
    advanced: true, // v4 P12：算法开关进“高级”（展开高级设置时默认展开）
    fields: [
      { path: 'skipTPct', label: '使用直通平滑温度', bool: true, hint: '方案 C：温度直接用加权得分平滑，不再取近 3 年二次分位' },
      { path: 'signal.topOnlyExpensive', label: '仅在估值偏贵时发顶部减仓信号', bool: true, hint: '估值便宜或合理时避免过早卖飞牛市主升浪' },
    ],
  },
  {
    title: '分层目标仓位比例',
    defaultOpen: true,
    fields: [
      { path: 'position.rule', label: '仓位只看估值', rule: true,
        hint: '便宜满仓、昂贵空仓、合理维持（V14b 起默认）。勾选时首页仓位只看估值档，下面的底仓与加减仓步长不起作用；取消勾选则按分层底仓 + 温度计加减仓给仓位' },
      { path: 'position.baseCheap', label: '低估便宜底仓', step: 0.05 },
      { path: 'position.baseFair', label: '估值合理底仓', step: 0.05 },
      { path: 'position.baseExpensive', label: '高估偏贵底仓', step: 0.05 },
      { path: 'position.step', label: '信号加减仓步长', step: 0.05, hint: '底部信号加仓、顶部信号减仓的幅度' },
    ],
  },
  {
    title: '估值分档阈值',
    advanced: true,
    fields: [
      { path: 'cheapBelow', label: '便宜线 V ≤' },
      { path: 'expensiveAbove', label: '昂贵线 V ≥' },
      { path: 'tierHysteresis', label: '切换缓冲带', hint: '避免在分界线附近频繁来回切换' },
      { path: 'valuationWindow', label: '估值分位窗口', step: 10, unit: '日' },
    ],
  },
  {
    title: '四维度温度权重',
    advanced: true,
    fields: [
      { path: 'weights.0', label: '权重：资金热度', step: 0.1 },
      { path: 'weights.1', label: '权重：杠杆情绪', step: 0.1 },
      { path: 'weights.2', label: '权重：市场广度', step: 0.1 },
      { path: 'weights.3', label: '权重：价格动量', step: 0.1 },
      { path: 'timingWindow', label: '分位窗口', step: 10, unit: '日' },
      { path: 'emaSpan', label: '温度平滑天数' },
      { path: 'extreme', label: '单维度极端阈值' },
    ],
  },
  {
    title: '底部观察与确认细则',
    advanced: true,
    fields: [
      { path: 'signal.armLowCheap', label: `底部观察线（${TIER_SHORT.cheap}）` },
      { path: 'signal.armLowFair', label: `底部观察线（${TIER_SHORT.fair}）` },
      { path: 'signal.armLowExpensive', label: `底部观察线（${TIER_SHORT.expensive}）` },
      { path: 'signal.rebound', label: '企稳回暖幅度' },
      { path: 'signal.riseDays', label: '连续回升天数' },
      { path: 'signal.cooldownLowEx', label: '静默解除温度 >' },
    ],
  },
  {
    title: '顶部警戒与确认细则',
    advanced: true,
    fields: [
      { path: 'signal.armHighCheap', label: `顶部警戒线（${TIER_SHORT.cheap}）` },
      { path: 'signal.armHighFair', label: `顶部警戒线（${TIER_SHORT.fair}）` },
      { path: 'signal.armHighExpensive', label: `顶部警戒线（${TIER_SHORT.expensive}）` },
      { path: 'signal.pullback', label: '见顶回落幅度' },
      { path: 'signal.rsiExit', label: '日 RSI 跌破' },
      { path: 'signal.cooldownHighEx', label: '静默解除温度 <' },
    ],
  },
  {
    title: '观察期通用阈值',
    advanced: true,
    fields: [
      { path: 'signal.minExtremeDims', label: '最少极端维度数' },
      { path: 'signal.divergenceGap', label: '背离幅度' },
      { path: 'signal.armTimeout', label: '观察超时天数' },
      { path: 'signal.disarmMid', label: '解除观察中线' },
    ],
  },
]

const STRAT_META: Record<string, { short: string; colorVar: string; rule: string }> = {
  thermometer: { short: '纯温度计', colorVar: '--accent', rule: '仅靠温度计底部信号满仓，顶部信号空仓' },
  layered: { short: '分层持仓', colorVar: '--t-cold-2', rule: '按估值档设定底仓，再用温度计底部/顶部信号加减仓（V14b 之前的默认仓位规则；走步校准仍跑输纯估值档）' },
  valuation: { short: '纯估值档', colorVar: '--t-hot-1', rule: '估值进入便宜档满仓，进入昂贵档空仓，合理档维持上一档（V14b 起的默认仓位规则）' },
  ma200: { short: '200日均线', colorVar: '--dim-2', rule: '收盘价站上 200 日均线满仓，跌破空仓' },
  hold: { short: '买入持有', colorVar: '--ink-2', rule: '全程 100% 满仓持有沪深300（基准对照）' },
}

function getPath(p: FullParams, path: string): unknown {
  return path.split('.').reduce<unknown>((o, k) => (o as Record<string, unknown>)?.[k], p)
}

/** 改回分层持仓：去掉 position.rule（空值不进 JSON，与后端历史参数一致，不会被当成“试验参数”）。 */
function withLayeredRule(p: FullParams): FullParams {
  const next = structuredClone(p)
  const position = next.position as Record<string, unknown> | undefined
  if (position) delete position.rule
  return next
}

function setPath(p: FullParams, path: string, v: number | boolean | string): FullParams {
  const next = structuredClone(p)
  const keys = path.split('.')
  let o = next as unknown as Record<string, unknown>
  for (const k of keys.slice(0, -1)) o = o[k] as Record<string, unknown>
  o[keys[keys.length - 1]] = v
  return next
}

function dirClass(x: number | null) {
  if (x === null || Math.abs(x) < 0.0005) return ''
  return x > 0 ? 'up' : 'down'
}

export default function Backtest() {
  const [meta, setMeta] = useState<ParamsResp | null>(null)
  const [params, setParams] = useState<FullParams | null>(null)
  const [from, setFrom] = useState('2014-01-01')
  const [split, setSplit] = useState('2021-01-01')
  const [costBps, setCostBps] = useState(5)
  const [execLag, setExecLag] = useState(1)
  const [riskFree, setRiskFree] = useState<RiskFreeMode>('fixed')
  const [cashYield, setCashYield] = useState<'none' | 'fixed' | 'bond10y'>('none')
  const [cashRate, setCashRate] = useState(0.02)
  const [benchmark, setBenchmark] = useState<'price' | 'total_return'>('price')
  const [res, setRes] = useState<BacktestRespWithBreakdown | null>(null)
  const [ablation, setAblation] = useState<AblationResp | null>(null)
  const [ablationBusy, setAblationBusy] = useState(false)
  const [tab, setTab] = useState<TabKey>('equity')
  const [visualStrategy, setVisualStrategy] = useState('')
  const [launch, setLaunch] = useState(readBacktestRoute)
  const [workbench, setWorkbenchState] = useState<Workbench>(launch.workbench)
  // WP-8 U9：切换工作台时写回 #/backtest?workbench=…；策略 id、轮动池与多因子预填只属于进入时的工作台，一并清掉。
  const setWorkbench = useCallback((next: Workbench) => {
    setWorkbenchState(next)
    replaceHashQuery('backtest', { workbench: next === 'thermo' ? null : next, strategy: null, universe: null, mf: null, screen: null, target: null })
  }, [])
  const thermoStarted = useRef(false)

  // 支持多选勾选曲线对比 + 可点击展开/再次点击取消单策略检视
  const [visibleStrats, setVisibleStrats] = useState<string[]>(['layered', 'thermometer', 'valuation', 'ma200', 'hold'])
  const [selectedStrat, setSelectedStrat] = useState<string | null>(null)
  const [showAdvanced, setShowAdvanced] = useState(false)

  const [openGroups, setOpenGroups] = useState<Record<string, boolean>>(() =>
    Object.fromEntries(SCHEMA.map((g) => [g.title, !!g.defaultOpen])),
  )
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [noData, setNoData] = useState(false)
  const [notice, setNotice] = useState('')
  const [name, setName] = useState('')
  const [paramsOpen, setParamsOpen] = useState(true)
  const [shortViewport, setShortViewport] = useState(() => window.matchMedia('(max-height: 790px), (max-width: 767px)').matches)
  const [comparisonPreference, setComparisonPreference] = useState<boolean | null>(null)
  const comparisonOpen = comparisonPreference ?? !shortViewport
  const equityHeight = shortViewport ? 288 : 390
  const chartTheme = useChartTheme()
  const confirm = useConfirm()
  const toast = useToast()

  useEffect(() => {
    const media = window.matchMedia('(max-height: 790px), (max-width: 767px)')
    const resize = () => setShortViewport(media.matches)
    media.addEventListener('change', resize)
    return () => media.removeEventListener('change', resize)
  }, [])

  useEffect(() => {
    const onHash = () => {
      if (!isPageHash(location.hash, 'backtest')) return
      const next = readBacktestRoute()
      setLaunch(next)
      setWorkbenchState(next.workbench)
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  // WP-8 U13：主回测与消融可取消；新一次运行会中止上一次，卸载时自动中止。
  const runRequest = useLatest()
  const ablationRequest = useLatest()
  const cancelRun = useCallback(() => { runRequest.cancel(); setBusy(false) }, [runRequest])
  const cancelAblation = useCallback(() => { ablationRequest.cancel(); setAblationBusy(false) }, [ablationRequest])

  const run = useCallback(
    async (p: FullParams | null) => {
      const task = runRequest.start()
      setBusy(true)
      setError('')
      try {
        const out = await api.backtest(p, { from, split, costBps, execLag, riskFree, cashYield, cashRate, benchmark }, task.signal)
        if (!task.current()) return
        // 空库或区间内没有数据时后端返回空结果（200），按空状态处理而不是报错，并引导去同步。
        const empty = !out.result.dates?.length || !out.result.strategies?.length
        setNoData(empty)
        if (empty) {
          setRes(null)
          return
        }
        setRes(out)
        setVisibleStrats((cur) => {
          const allNames = out.result.strategies.map((s) => s.name)
          const valid = cur.filter((x) => allNames.includes(x))
          return valid.length > 0 ? valid : allNames
        })
      } catch (e) {
        if (!task.current()) return
        setNoData(false)
        setError(e instanceof Error ? e.message : String(e))
      } finally {
        if (task.current()) setBusy(false)
      }
    },
    [from, split, costBps, execLag, riskFree, cashYield, cashRate, benchmark, runRequest],
  )

  const runAblation = useCallback(
    async (p: FullParams | null) => {
      const task = ablationRequest.start()
      setAblationBusy(true)
      setError('')
      try {
        const out = await api.ablation(p, { from, split, costBps, execLag, riskFree, cashYield, cashRate, benchmark }, task.signal)
        if (task.current()) setAblation(out)
      } catch (e) {
        if (task.current()) setError(e instanceof Error ? e.message : String(e))
      } finally {
        if (task.current()) setAblationBusy(false)
      }
    },
    [from, split, costBps, execLag, riskFree, cashYield, cashRate, benchmark, ablationRequest],
  )

  const loadMeta = useCallback(() => {
    return api.params().then((m) => {
      const sets = m.sets ?? []
      setMeta({ ...m, sets })
      const active = sets.find((s) => s.active)
      setParams((cur) => cur ?? structuredClone(active?.params ?? m.defaults))
      return active?.params ?? m.defaults
    })
  }, [])

  useEffect(() => {
    if (workbench !== 'thermo' || thermoStarted.current) return
    thermoStarted.current = true
    loadMeta().then(
      (p) => run(p),
      (e) => setError(e.message),
    )
  }, [loadMeta, run, workbench])

  const active = meta?.sets.find((s) => s.active)
  const dirty = res && active && res.paramsVersion !== active.version

  async function save(activate: boolean) {
    if (!params) return
    setError('')
    setNotice('')
    try {
      await api.saveParams(name.trim(), params, activate)
      await loadMeta()
      setNotice(activate ? '已保存并设为生效，首页与信号已按新参数重算。' : '已保存参数方案。')
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    }
  }

  const r = res?.result
  const runInsufficient = isInsufficient(res)
  const allStratNames = r?.strategies.map((s) => s.name) ?? []
  const allChecked = allStratNames.length > 0 && allStratNames.every((n) => visibleStrats.includes(n))

  const toggleVisible = (stratName: string) => {
    setVisibleStrats((cur) => {
      if (cur.includes(stratName)) {
        return cur.length > 1 ? cur.filter((x) => x !== stratName) : cur
      }
      return [...cur, stratName]
    })
  }

  const toggleInspect = (stratName: string) => {
    setSelectedStrat((cur) => (cur === stratName ? null : stratName))
    // 若点击检视某条未勾选的策略，顺带确保它在图上可见
    setVisibleStrats((cur) => (cur.includes(stratName) ? cur : [...cur, stratName]))
  }

  const activeStratObj = selectedStrat ? r?.strategies.find((s) => s.name === selectedStrat) ?? null : null
  const activeMeta = STRAT_META[activeStratObj?.name ?? 'layered'] ?? STRAT_META.layered

  // 净值 + 联动回撤双联图：支持任意勾选多条或全部策略清晰同屏对比；未单选检视时所有勾选策略均清晰展示！
  const equityOption = useMemo<EChartsOption | null>(() => {
    if (!r || r.dates.length === 0) return null
    const ink = chartTheme.css('--ink-2')
    const inkMain = chartTheme.css('--ink')
    const line = chartTheme.css('--chart-grid') || chartTheme.css('--line')
    const splitDate = r.dates.find((d) => d >= split)
    const shownStrategies = r.strategies.filter((s) => visibleStrats.includes(s.name))
    const hasInspect = !!activeStratObj
    const drawdownHeight = Math.round(equityHeight * 0.26)

    const ddOf = (eq: number[]) => {
      let peak = 0
      return eq.map((v) => {
        if (v > peak) peak = v
        return peak > 0 ? +fmtNumber((v / peak - 1) * 100,2) : 0
      })
    }

    return {
      animation: false,
      axisPointer: { link: [{ xAxisIndex: 'all' }] },
      grid: [
        { left: 52, right: 20, top: 25, bottom: drawdownHeight + 72 },
        { left: 52, right: 20, height: drawdownHeight, bottom: 40 },
      ],
      tooltip: {
        trigger: 'axis',
        backgroundColor: chartTheme.css('--tooltip-bg') || chartTheme.css('--panel'),
        borderColor: chartTheme.css('--tooltip-border') || chartTheme.css('--line-strong'),
        borderWidth: 1,
        textStyle: { color: inkMain, fontSize: 12 },
        valueFormatter: (v: unknown) => (typeof v === 'number' ? fmtNumber(v,2) : String(v)),
      },
      legend: { show: false },
      xAxis: [
        {
          type: 'category',
          data: r.dates,
          boundaryGap: false,
          axisLine: { lineStyle: { color: line } },
          axisTick: { show: false },
          axisLabel: { show: false },
        },
        {
          type: 'category',
          gridIndex: 1,
          data: r.dates,
          boundaryGap: false,
          axisLine: { lineStyle: { color: line } },
          axisTick: { show: false },
          axisLabel: { color: ink, fontSize: 11, hideOverlap: true },
        },
      ],
      yAxis: [
        {
          type: 'value',
          scale: true,
          name: '净值',
          nameGap: 10,
          nameTextStyle: { color: ink, fontSize: 11 },
          splitLine: { lineStyle: { color: line, type: 'dashed' } },
          axisLabel: { color: ink, fontSize: 11 },
        },
        {
          type: 'value',
          gridIndex: 1,
          max: 0,
          name: '回撤%',
          nameGap: 10,
          nameTextStyle: { color: ink, fontSize: 11 },
          splitLine: { lineStyle: { color: line, type: 'dashed' } },
          axisLabel: { color: ink, fontSize: 11, formatter: (v: number) => `${v}%` },
        },
      ],
      dataZoom: [
        { type: 'inside', xAxisIndex: [0, 1] },
        { type: 'slider', xAxisIndex: [0, 1], height: 13, bottom: 6, borderColor: chartTheme.css('--line'), textStyle: { color: ink } },
      ],
      series: [
        ...shownStrategies.map((s, idx) => {
          const c = chartTheme.css(STRAT_META[s.name]?.colorVar ?? '--ink-2')
          const isSel = hasInspect ? s.name === activeStratObj!.name : true
          return {
            id: `${s.name}-equity`,
            name: s.label,
            type: 'line' as const,
            xAxisIndex: 0,
            yAxisIndex: 0,
            data: s.equity,
            showSymbol: false,
            z: isSel ? 10 : 3,
            lineStyle: {
              width: hasInspect ? (isSel ? 2.8 : 1.4) : s.name === 'layered' ? 2.4 : 1.8,
              color: c,
              opacity: hasInspect ? (isSel ? 1 : 0.5) : 0.95,
            },
            itemStyle: { color: c },
            tooltip: { valueFormatter: (v: unknown) => typeof v === 'number' ? `净值 ${fmtNumber(v,3)}` : '—' },
            markLine:
              idx === 0 && splitDate
                ? {
                    symbol: 'none',
                    silent: true,
                    lineStyle: { color: chartTheme.css('--warn'), type: 'dashed', width: 1.2, opacity: 0.8 },
                    label: {
                      formatter: `样本外 ${splitDate} →`,
                      color: chartTheme.css('--warn'),
                      backgroundColor: chartTheme.css('--panel'),
                      padding: [2, 6],
                      borderRadius: 4,
                      fontSize: 11,
                      position: 'end' as const,
                    },
                    data: [{ xAxis: splitDate }],
                  }
                : undefined,
          }
        }),
        ...shownStrategies.map((s) => {
          const c = chartTheme.css(STRAT_META[s.name]?.colorVar ?? '--ink-2')
          const isSel = hasInspect ? s.name === activeStratObj!.name : true
          return {
            id: `${s.name}-drawdown`,
            name: s.label,
            type: 'line' as const,
            xAxisIndex: 1,
            yAxisIndex: 1,
            data: ddOf(s.equity),
            showSymbol: false,
            z: isSel ? 10 : 2,
            lineStyle: {
              width: hasInspect ? (isSel ? 1.9 : 1.0) : 1.4,
              color: c,
              opacity: hasInspect ? (isSel ? 0.95 : 0.35) : 0.85,
            },
            itemStyle: { color: c },
            tooltip: { valueFormatter: (v: unknown) => typeof v === 'number' ? `回撤 ${fmtNumber(v,2)}%` : '—' },
            areaStyle: hasInspect && isSel ? { color: c, opacity: 0.16 } : !hasInspect && shownStrategies.length === 1 ? { color: c, opacity: 0.14 } : undefined,
          }
        }),
      ],
    }
  }, [r, visibleStrats, activeStratObj, split, chartTheme, equityHeight])

  const ablationOption = useMemo<EChartsOption | null>(() => {
    if (!ablation?.rows?.length) return null
    const ink = chartTheme.css('--ink-2')
    const inkMain = chartTheme.css('--ink')
    const line = chartTheme.css('--chart-grid') || chartTheme.css('--line')
    const accent = chartTheme.css('--accent')
    const cold = chartTheme.css('--t-cold-2')
    const warn = chartTheme.css('--warn')
    const baseOutVal = +fmtNumber(ablation.rows[0].out.valRet * 100,1)
    const names = ablation.rows.map((row) => row.label.replace(/（.*?）/g, ''))
    return {
      animation: false,
      grid: { left: 52, right: 24, top: 34, bottom: 54 },
      tooltip: {
        trigger: 'axis',
        axisPointer: { type: 'shadow' },
        backgroundColor: chartTheme.css('--tooltip-bg') || chartTheme.css('--panel'),
        borderColor: chartTheme.css('--tooltip-border') || chartTheme.css('--line-strong'),
        borderWidth: 1,
        textStyle: { color: inkMain, fontSize: 12 },
        valueFormatter: (v: unknown) => (typeof v === 'number' ? `${v >= 0 ? '+' : ''}${fmtNumber(v,1)}%` : String(v)),
      },
      legend: { top: 0, left: 0, textStyle: { color: ink, fontSize: 12 }, itemWidth: 12, itemHeight: 8 },
      xAxis: {
        type: 'category',
        data: names,
        axisLine: { lineStyle: { color: line } },
        axisLabel: { color: ink, fontSize: 11, rotate: 18, interval: 0 },
      },
      yAxis: {
        type: 'value',
        splitLine: { lineStyle: { color: line, type: 'dashed' } },
        axisLabel: { color: ink, fontSize: 11, formatter: (v: number) => `${v}%` },
      },
      series: [
        {
          name: '全区间·分层收益',
          type: 'bar',
          barMaxWidth: 22,
          data: ablation.rows.map((row) => +fmtNumber(row.all.layeredRet * 100,1)),
          itemStyle: { color: accent, borderRadius: [4, 4, 0, 0] },
        },
        {
          name: '样本外·分层收益',
          type: 'bar',
          barMaxWidth: 22,
          data: ablation.rows.map((row) => +fmtNumber(row.out.layeredRet * 100,1)),
          itemStyle: { color: cold, borderRadius: [4, 4, 0, 0] },
          markLine: {
            silent: true,
            symbol: 'none',
            lineStyle: { color: warn, type: 'dashed', width: 1.4 },
            label: { formatter: `估值档样本外基线 ${baseOutVal >= 0 ? '+' : ''}${baseOutVal}%`, color: warn, fontSize: 11, position: 'insideEndTop' },
            data: [{ yAxis: baseOutVal }],
          },
        },
      ],
    }
  }, [ablation, chartTheme])

  const inspector = useMemo(() => {
    if (!r || !activeStratObj || r.dates.length === 0) return null
    const ink = chartTheme.css('--ink-2')
    const inkMain = chartTheme.css('--ink')
    const line = chartTheme.css('--chart-grid') || chartTheme.css('--line')
    const buyColor = chartTheme.css('--t-cold-2')
    const sellColor = chartTheme.css('--t-hot-2')
    const stratColor = chartTheme.css(activeMeta.colorVar)
    const splitDate = r.dates.find((d) => d >= split)

    const allSigs = r.signals ?? []
    const stratName = activeStratObj.name
    const matched = allSigs.filter((s) => {
      if (stratName === 'thermometer') return s.source === 'thermometer'
      if (stratName === 'layered') return s.source === 'thermometer' || s.source === 'valuation'
      if (stratName === 'valuation') return s.source === 'valuation'
      if (stratName === 'ma200') return s.source === 'ma200'
      return false
    })

    const marks = matched
      .filter((s) => s.close !== null)
      .map((s) => {
        const isBuy = s.side > 0
        const isValInLayered = stratName === 'layered' && s.source === 'valuation'
        const color = isValInLayered ? chartTheme.css('--t-hot-1') : isBuy ? buyColor : sellColor
        const label =
          s.source === 'valuation'
            ? isBuy
              ? '估值进入便宜档'
              : '估值进入昂贵档'
            : s.source === 'ma200'
              ? isBuy
                ? '上穿 MA200 买入'
                : '跌破 MA200 卖出'
              : isBuy
                ? s.observe
                  ? '温度计底部（观察·不入仓）'
                  : '温度计底部买入'
                : '温度计顶部减仓'
        return {
          coord: [s.date, s.close],
          symbol: isValInLayered ? 'diamond' : isBuy ? 'triangle' : 'path://M0,0 L10,0 L5,10 Z',
          symbolSize: isValInLayered ? 9 : 11,
          symbolOffset: [0, isValInLayered ? 0 : isBuy ? 12 : -12],
          itemStyle: s.observe ? { color: 'transparent', borderColor: color, borderWidth: 1.5 } : { color },
          label: { show: false },
          name: label,
        }
      })

    const hasPos = !!activeStratObj.position && activeStratObj.position.length === r.dates.length
    const posPct = hasPos ? activeStratObj.position!.map((p) => +fmtNumber(p * 100,1)) : []

    const option: EChartsOption = {
      animation: false,
      axisPointer: { link: [{ xAxisIndex: 'all' }] },
      tooltip: {
        trigger: 'axis',
        backgroundColor: chartTheme.css('--tooltip-bg') || chartTheme.css('--panel'),
        borderColor: chartTheme.css('--tooltip-border') || chartTheme.css('--line-strong'),
        borderWidth: 1,
        textStyle: { color: inkMain, fontSize: 12 },
      },
      grid: hasPos
        ? [
            { left: 56, right: 24, top: 24, height: '56%' },
            { left: 56, right: 24, top: '70%', bottom: 48 },
          ]
        : [{ left: 56, right: 24, top: 24, bottom: 52 }],
      xAxis: hasPos
        ? [
            { type: 'category', data: r.dates, boundaryGap: false, axisLine: { lineStyle: { color: line } }, axisLabel: { show: false }, axisTick: { show: false } },
            { type: 'category', gridIndex: 1, data: r.dates, boundaryGap: false, axisLine: { lineStyle: { color: line } }, axisTick: { show: false }, axisLabel: { color: ink, fontSize: 11 } },
          ]
        : [{ type: 'category', data: r.dates, boundaryGap: false, axisLine: { lineStyle: { color: line } }, axisTick: { show: false }, axisLabel: { color: ink, fontSize: 11 } }],
      yAxis: hasPos
        ? [
            { type: 'value', scale: true, name: '沪深300', nameTextStyle: { color: ink, fontSize: 11 }, splitLine: { lineStyle: { color: line, type: 'dashed' } }, axisLabel: { color: ink, fontSize: 11 } },
            { type: 'value', gridIndex: 1, min: 0, max: 100, interval: 50, name: '仓位%', nameTextStyle: { color: ink, fontSize: 11 }, splitLine: { lineStyle: { color: line, type: 'dashed' } }, axisLabel: { color: ink, fontSize: 11, formatter: (v: number) => `${v}%` } },
          ]
        : [{ type: 'value', scale: true, name: '沪深300', nameTextStyle: { color: ink, fontSize: 11 }, splitLine: { lineStyle: { color: line, type: 'dashed' } }, axisLabel: { color: ink, fontSize: 11 } }],
      dataZoom: [
        { type: 'inside', xAxisIndex: hasPos ? [0, 1] : [0] },
        { type: 'slider', xAxisIndex: hasPos ? [0, 1] : [0], height: 18, bottom: 8, borderColor: chartTheme.css('--line'), textStyle: { color: ink } },
      ],
      series: [
        {
          name: '沪深300',
          type: 'line',
          data: r.close,
          showSymbol: false,
          lineStyle: { width: 1.5, color: inkMain, opacity: 0.85 },
          itemStyle: { color: inkMain },
          markPoint: marks.length
            ? {
                data: marks,
                tooltip: {
                  formatter: markPointDateNameTooltip(' · '),
                },
              }
            : undefined,
          markLine: splitDate
            ? {
                symbol: 'none',
                silent: true,
                lineStyle: { color: chartTheme.css('--warn'), type: 'dashed', width: 1, opacity: 0.65 },
                label: { show: false },
                data: [{ xAxis: splitDate }],
              }
            : undefined,
        },
        ...(hasPos
          ? [
              {
                name: `${activeMeta.short}仓位`,
                type: 'line' as const,
                step: 'end' as const,
                xAxisIndex: 1,
                yAxisIndex: 1,
                showSymbol: false,
                data: posPct,
                lineStyle: { width: 1.8, color: stratColor },
                itemStyle: { color: stratColor },
                areaStyle: { color: stratColor, opacity: 0.16 },
              },
            ]
          : []),
      ],
    }

    return { option, count: matched.length, hasPos }
  }, [r, activeStratObj, activeMeta, split, chartTheme])

  const thermoSignals = (r?.signals ?? []).filter((s) => s.source === 'thermometer')
  const degradedDays = (r?.events ?? []).filter((e) => e.type === 'DATA_DEGRADED').length
  const stratOf = (k: string) => r?.strategies.find((s) => s.name === k)
  const layered = stratOf('layered')
  const thermo = stratOf('thermometer')
  const valBase = stratOf('valuation')
  const holdBase = stratOf('hold')
  const focusStrat = activeStratObj ?? layered ?? thermo
  const strategyForVisuals = r?.strategies.find((strategy) => strategy.name === visualStrategy) ?? focusStrat
  const benchmarkRet = r?.benchmark && r.benchmark.length > 0 ? r.benchmark[r.benchmark.length - 1] - 1 : null
  // V14：结果第一行是白话结论——选中的策略（默认分层持仓）对照“只看估值”（只看估值本身对照买入持有）。
  const conclusionBase = focusStrat ? thermoBaseline(focusStrat.name) : null
  const conclusionBaseStrat = conclusionBase ? stratOf(conclusionBase.name) : undefined
  const conclusion = r && r.days > 0 && focusStrat && !strategyLacksData(focusStrat, runInsufficient)
    ? backtestConclusion({
      subject: `「${STRAT_META[focusStrat.name]?.short ?? focusStrat.label}」`, from: r.from, to: r.to, cagr: focusStrat.cagr, maxDD: focusStrat.maxDD,
      base: conclusionBase && conclusionBaseStrat && !strategyLacksData(conclusionBaseStrat, runInsufficient) ? { label: conclusionBase.label, cagr: conclusionBaseStrat.cagr } : null,
      insufficient: runInsufficient,
    })
    : null
  // V14b：仓位规则已是“只看估值”时，补一句首页实际用的规则表现，免得用户把分层持仓的结论当成首页建议。
  const ruleIsValuation = (params?.position as { rule?: string } | undefined)?.rule === 'valuation'
  const ruleNote = ruleIsValuation && focusStrat?.name !== 'valuation' && valBase && !strategyLacksData(valBase, runInsufficient) && r && r.days > 0
    ? backtestConclusion({ subject: '首页仓位现用的「纯估值档」', from: r.from, to: r.to, cagr: valBase.cagr, maxDD: valBase.maxDD,
      base: holdBase ? { label: '买入持有', cagr: holdBase.cagr } : null, insufficient: runInsufficient })
    : null

  // v4 P12：左栏“常用”只放仓位比例；其余规则开关、阈值与算法细则进“高级”（默认折叠）。
  const commonGroups = SCHEMA.filter((g) => !g.advanced)
  const advancedGroups = SCHEMA.filter((g) => g.advanced)
  const advancedChanged = [split !== '2021-01-01', execLag !== 1, riskFree !== 'fixed', cashYield !== 'none', !!params?.valuationMode].filter(Boolean).length
    + (params && meta ? advancedGroups.flatMap((g) => g.fields).filter((f) => getPath(params, f.path) !== getPath(meta.defaults, f.path)).length : 0)
  const renderParamGroups = (p: FullParams, groups: Group[]) => (
    <div className="divide-y divide-[var(--line)] border-t border-[var(--line)]">
      {groups.map((g) => {
        const isOpen = !!openGroups[g.title]
        return (
          <div key={g.title} className="py-2">
            <button
              type="button"
              aria-expanded={isOpen}
              onClick={() => setOpenGroups((o) => ({ ...o, [g.title]: !o[g.title] }))}
              className="flex w-full items-center justify-between py-1 text-left text-xs font-semibold text-[var(--ink)] hover:text-[var(--accent)]"
            >
              <span>{g.title}</span>
              {isOpen ? <ChevronDown className="h-3.5 w-3.5 text-[var(--ink-3)]" /> : <ChevronRight className="h-3.5 w-3.5 text-[var(--ink-3)]" />}
            </button>
            {isOpen && (
              <div className="mt-2 space-y-2 pb-1">
                {g.fields.map((f) =>
                  f.rule ? (
                    <label key={f.path} className="field-check text-xs" title={f.hint}>
                      <input type="checkbox" className="accent-[var(--accent)]" checked={getPath(p, f.path) === 'valuation'}
                        onChange={(e) => setParams(e.target.checked ? setPath(p, f.path, 'valuation') : withLayeredRule(p))} />
                      <span>{f.label}</span>
                    </label>
                  ) : f.bool ? (
                    <label key={f.path} className="field-check text-xs" title={f.hint}>
                      <input type="checkbox" className="accent-[var(--accent)]" checked={!!getPath(p, f.path)}
                        onChange={(e) => setParams(setPath(p, f.path, e.target.checked))} />
                      <span>{f.label}</span>
                    </label>
                  ) : (
                    <label key={f.path} className="field-inline text-xs" title={f.hint}>
                      <span>{f.label}</span>
                      <span className={f.unit ? 'bt-unit' : 'contents'}>
                        <input type="number" step={f.step ?? 1} value={(getPath(p, f.path) as number) ?? ''}
                          onChange={(e) => {
                            const v = e.target.valueAsNumber
                            if (!Number.isNaN(v)) setParams(setPath(p, f.path, v))
                          }} />
                        {f.unit && <span>{f.unit}</span>}
                      </span>
                    </label>
                  ),
                )}
              </div>
            )}
          </div>
        )
      })}
    </div>
  )

  return (
    <div className="page">
      {/* v5 W8（方案 6.6）：标题下介绍句删掉（各工作台做什么在分段按钮的悬停里，口径在 ⓘ 帮助抽屉里）；6 个工作台一组分段。 */}
      <PageHeader title="策略回测" page="backtest"
        badge={workbench === 'thermo' && res ? <span className={`tag ${dirty ? 'tag-warn' : 'tag-ok'}`}>{dirty ? '试验参数（未覆盖线上）' : '与线上生效参数一致'}</span> : undefined} />
      <div className="seg backtest-workbenches self-start" role="group" aria-label="回测工作台">
        {BACKTEST_WORKBENCHES.map((wb) => (
          <button key={wb.key} type="button" className={workbench === wb.key ? 'on' : ''} aria-pressed={workbench === wb.key} title={wb.desc} onClick={() => setWorkbench(wb.key)}>
            {wb.label}
          </button>
        ))}
      </div>

      <Suspense fallback={<div className="panel muted">正在加载策略工作台…</div>}>
      {workbench === 'custom' ? (
        <CustomStrategy key={launch.strategyId ?? (launch.target ? `${launch.target.kind}:${launch.target.code}` : 'custom')} initialStrategyId={launch.workbench === 'custom' ? launch.strategyId : undefined} initialTarget={launch.target} />
      ) : workbench === 'rotation' ? (
        <RotationStrategy key={`${launch.strategyId ?? ''}:${launch.pool?.join(',') ?? ''}`} initialPool={launch.pool} initialStrategyId={launch.workbench === 'rotation' ? launch.strategyId : undefined} />
      ) : workbench === 'multifactor' ? (
        <MultiFactorBacktest key={JSON.stringify(launch.mf ?? {})} prefill={launch.mf} />
      ) : workbench === 'lab' ? (
        <TemperatureLab embedded />
      ) : workbench === 'combo' ? (
        <ComboWorkbench />
      ) : (
        <>

      {error && (
        <div className="error" role="alert">
          {error}
        </div>
      )}
      {notice && (
        <div className="ok-note" role="status">
          {notice}
        </div>
      )}

      <BacktestWorkbench workbench="thermo" paramsTitle="回测方案与参数" open={paramsOpen} onOpenChange={setParamsOpen}
        paramsActions={<>
                <button
                  type="button"
                  className="btn btn-ghost h-7 px-2 text-xs"
                  disabled={busy || !active}
                  title="恢复当前线上生效参数"
                  onClick={() => {
                    const p = structuredClone(active!.params)
                    setParams(p)
                    run(p)
                  }}
                >
                  <RotateCcw className="h-3 w-3" />
                  还原
                </button>
                <button
                  type="button"
                  className="btn btn-primary h-7 px-2.5 text-xs"
                  data-ux-block="run-backtest"
                  disabled={busy || !params}
                  onClick={() => run(params)}
                >
                  <Play className="h-3 w-3" />
                  {busy ? '计算中…' : '运行回测'}
                </button>
                {busy && (
                  <button type="button" className="btn btn-ghost h-7 px-2 text-xs" onClick={cancelRun} title="中止本次回测计算">
                    <X className="h-3 w-3" />
                    取消
                  </button>
                )}
        </>}
        params={<div>
              {/* 内置 + 自定义风格模板 */}
              {params && meta && (
                <div className="mb-3 space-y-2">
                  <div className="flex items-center justify-between">
                    <span className="text-[11px] font-semibold text-[var(--ink-2)]">风格模板（一键切换）</span>
                    <button
                      type="button"
                      className="inline-flex items-center gap-0.5 text-[11px] text-[var(--accent)] hover:underline"
                      onClick={() => {
                        const el = document.getElementById('mt-param-name-input')
                        el?.focus()
                        el?.scrollIntoView({ behavior: 'smooth', block: 'center' })
                      }}
                    >
                      <Plus className="h-3 w-3" />
                      存为自定义模板
                    </button>
                  </div>
                  <div className="grid grid-cols-1 gap-1.5">
                    {BEGINNER_PRESETS.map((pr) => (
                      <button
                        key={pr.id}
                        type="button"
                        disabled={busy}
                        onClick={() => {
                          const next = pr.apply(meta.defaults)
                          setParams(next)
                          setName(pr.label.replace(/（推荐）/, ''))
                          run(next)
                        }}
                        className="flex flex-col rounded-lg border border-[var(--line)] bg-[var(--bg-subtle)] px-2.5 py-2 text-left transition-colors hover:border-[var(--accent)] hover:bg-[var(--panel-2)]"
                      >
                        <span className="text-xs font-semibold text-[var(--ink)]">{pr.label}</span>
                        <span className="text-[11px] text-[var(--ink-3)]">{pr.desc}</span>
                      </button>
                    ))}
                  </div>

                  {meta.sets.length > 0 && (
                    <div className="space-y-1 pt-1">
                      <div className="text-[11px] font-semibold text-[var(--ink-2)]">我的自定义模板（{meta.sets.length}）</div>
                      <div className="grid grid-cols-1 gap-1.5">
                        {meta.sets.map((s) => {
                          const isCurrent = res?.paramsVersion === s.version
                          const pos = s.params.position as { baseCheap: number; baseFair: number; baseExpensive: number; step: number } | undefined
                          return (
                            <div
                              key={s.version}
                              className={`group flex items-start justify-between gap-1.5 rounded-lg border px-2.5 py-1.5 transition-colors ${
                                isCurrent
                                  ? 'border-[var(--accent)] bg-[var(--accent-soft)]/35'
                                  : 'border-[var(--line)] bg-[var(--panel)] hover:border-[var(--accent)]'
                              }`}
                            >
                              <button
                                type="button"
                                disabled={busy}
                                onClick={() => {
                                  const next = structuredClone(s.params)
                                  setParams(next)
                                  setName(s.name || '')
                                  run(next)
                                }}
                                className="min-w-0 flex-1 text-left"
                              >
                                <div className="flex items-center gap-1.5">
                                  <span className="truncate text-xs font-semibold text-[var(--ink)]">{s.name || s.version.slice(0, 8)}</span>
                                  {s.active && <span className="tag tag-ok px-1.5 py-0 text-[11px]">生效中</span>}
                                </div>
                                {pos && (
                                  <div className="mt-0.5 text-[11px] mono text-[var(--ink-3)]">
                                    底仓 {Math.round(pos.baseCheap * 100)}%/{Math.round(pos.baseFair * 100)}%/{Math.round(pos.baseExpensive * 100)}% · 步长 ±{Math.round(pos.step * 100)}%
                                  </div>
                                )}
                              </button>
                              {!s.active && (
                                <button
                                  type="button"
                                  title="删除该自定义模板"
                                  aria-label="删除该自定义模板"
                                  className="mt-0.5 rounded p-1 text-[var(--ink-3)] opacity-70 hover:bg-[var(--panel-2)] hover:text-[var(--bad)] hover:opacity-100"
                                  onClick={async () => {
                                    const ok = await confirm({
                                      title: `删除模板「${s.name || s.version.slice(0, 8)}」`,
                                      message: '删除后不可恢复，确认删除该自定义风格模板？',
                                      confirmText: '确认删除',
                                      danger: true,
                                    })
                                    if (!ok) return
                                    try {
                                      await api.deleteParams(s.version)
                                      await loadMeta()
                                      toast.success('已删除自定义模板')
                                    } catch (e) {
                                      toast.error(e instanceof Error ? e.message : String(e))
                                    }
                                  }}
                                >
                                  <Trash2 className="h-3.5 w-3.5" />
                                </button>
                              )}
                            </div>
                          )
                        })}
                      </div>
                    </div>
                  )}
                </div>
              )}

              {/* v4 P12：参数分“常用 / 高级”，高级默认折叠（首屏控件减半）；高级里改过的项数写在折叠按钮上，不会藏起来就忘了 */}
              <div className="space-y-2 border-t border-[var(--line)] pt-3 pb-3" data-param-tier="common">
                <div className="text-[11px] font-semibold text-[var(--ink-2)]">常用</div>
                <label className="field-inline">
                  <span>回测起点</span>
                  <DateField allowEmpty value={from} onCommit={setFrom} aria-label="回测起点" />
                </label>
                <label className="field-inline" title="单边换手交易成本（基点，10 bp = 万分之十 = 0.1%）">
                  <span>交易费率</span>
                  <span className="bt-unit"><input type="number" min={0} max={200} step={5} value={costBps} onChange={(e) => setCostBps(Math.max(0, e.target.valueAsNumber || 0))} /><span>bp</span></span>
                </label>
                <label className="field-inline"><span>比较基准</span><select value={benchmark} onChange={(e) => setBenchmark(e.target.value as typeof benchmark)}><option value="price">沪深300价格指数</option><option value="total_return">沪深300全收益指数</option></select></label>
              </div>

              {params && renderParamGroups(params, commonGroups)}

              <button
                type="button"
                aria-expanded={showAdvanced}
                aria-controls="backtest-advanced-params"
                onClick={() => setShowAdvanced((v) => !v)}
                className="mt-2 flex w-full items-center justify-center gap-1 rounded-lg border border-dashed border-[var(--line-strong)] py-1.5 text-center text-xs text-[var(--ink-2)] hover:border-[var(--accent)] hover:text-[var(--accent)]"
              >
                {showAdvanced ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
                {showAdvanced ? '收起高级设置' : '高级设置：样本外、成交口径、利率与算法细则'}
                {!showAdvanced && advancedChanged > 0 && <span className="tag tag-warn px-1.5 py-0 text-[11px]">与默认不同 {advancedChanged} 项</span>}
              </button>

              {showAdvanced && (
                <div id="backtest-advanced-params" data-param-tier="advanced">
                  <div className="space-y-2 pt-3 pb-3">
                    <div className="text-[11px] font-semibold text-[var(--ink-2)]">高级</div>
                    {params && <label className="field-inline">
                      <span>估值参考锚</span>
                      <select value={params.valuationMode ?? 'erp'} onChange={(e) => {
                        const mode = e.target.value as ValuationMode
                        setParams({ ...params, valuationMode: mode === 'erp' ? undefined : mode })
                      }}>
                        {Object.entries(VALUATION_ANCHORS).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
                      </select>
                    </label>}
                    <label className="field-inline" title="分界线之前为「样本内」（调参参考区间），分界线之后为「样本外」（盲考验证区间，防过拟合）">
                      <span><Term k="outSample">样本外</Term>分界</span>
                      <DateField allowEmpty value={split} onCommit={setSplit} aria-label="样本外分界" />
                    </label>
                    <label className="field-inline">
                      <span>择时成交口径</span>
                      <select value={execLag} onChange={(e) => setExecLag(Number(e.target.value))}>
                        <option value={1}>下一交易日收盘</option>
                        <option value={0}>信号日收盘</option>
                      </select>
                    </label>
                    <label className="field-inline">
                      <span>无风险利率</span>
                      <select value={riskFree} onChange={(e) => setRiskFree(e.target.value === 'bond10y' ? 'bond10y' : 'fixed')}>
                        <option value="fixed">固定 2%</option>
                        <option value="bond10y">本地十年期国债</option>
                      </select>
                    </label>
                    <label className="field-inline" title="空仓现金按日计息">
                      <span>现金收益</span>
                      <select value={cashYield} onChange={(e) => setCashYield(e.target.value as typeof cashYield)}><option value="none">不计息</option><option value="fixed">固定年化</option><option value="bond10y">本地十年期国债</option></select>
                    </label>
                    {cashYield === 'fixed' && <label className="field-inline"><span>现金年化</span><span className="bt-unit"><input type="number" min={0} max={20} step={0.1} value={cashRate * 100} onChange={(e) => setCashRate(Math.max(0, e.target.valueAsNumber || 0) / 100)} /><span>%</span></span></label>}
                  </div>
                  {params && renderParamGroups(params, advancedGroups)}
                </div>
              )}

              <div className="mt-3 space-y-2.5 border-t border-[var(--line)] pt-3">
                <div className="flex items-center gap-1.5">
                  <input
                    id="mt-param-name-input"
                    className="h-8 min-w-0 flex-1 rounded-lg border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2.5 text-xs text-[var(--ink)] placeholder:text-[var(--ink-3)] focus:border-[var(--accent)] focus:outline-none"
                    placeholder="输入自定义模板名称…"
                    value={name}
                    maxLength={40}
                    onChange={(e) => setName(e.target.value)}
                  />
                  <button className="btn h-8 px-2.5 text-xs" disabled={!name.trim()} onClick={() => save(false)} title="保存为自定义风格模板">
                    <Save className="h-3.5 w-3.5" />
                    保存模板
                  </button>
                  <button
                    className="btn btn-primary h-8 px-2.5 text-xs"
                    disabled={!name.trim()}
                    onClick={async () => {
                      const ok = await confirm({
                        title: '设为日常生效方案',
                        message: '设为生效后，首页温度计与择时信号都将按这套参数计算。确定继续？',
                        confirmText: '确认生效',
                      })
                      if (ok) {
                        await save(true)
                        toast.success(`模板「${name.trim()}」已设为生效`)
                      }
                    }}
                  >
                    应用
                  </button>
                </div>
                {notice && <div className="text-xs text-[var(--ok)]">{notice}</div>}
              </div>
        </div>}>
        {/* 右侧：核心结论 KPI + 工作区 Tab */}
        <div className="flex min-w-0 flex-col gap-4">
          <BacktestConclusion conclusion={conclusion} actions={res && r && r.days > 0 ? <>
            <AIBacktestReviewButton kind="temperature" className="btn-ghost h-7 px-2 text-xs" report={temperatureReport(r, visibleStrats, res.paramsVersion)} metrics={{ config: r.config, strategies: Object.fromEntries(r.strategies.map((x) => [x.name, { totalRet: x.totalRet, cagr: x.cagr, maxDD: x.maxDD, exposure: x.exposure, switches: x.switches, sharpe: x.sharpe, turnover: x.turnover }])) }} />
            <HelpTip helpKey="conclusion" label="回测结论" />
          </> : null} />
          {ruleNote && <p className="m-0 -mt-2 text-xs text-[var(--ink-2)]" data-ux-block="rule-note">{ruleNote.text}<a className="ml-1" href="#/strategy">看各信号战绩</a></p>}
          {r && r.days > 0 && focusStrat && (
            <KpiStrip
              aria-label="回测核心结论"
              items={[
                {
                  key: 'total',
                  label: `${focusStrat.label} · 累计收益`,
                  value: strategyLacksData(focusStrat, runInsufficient) ? '算不出' : signedPct(focusStrat.totalRet),
                  tone: strategyLacksData(focusStrat, runInsufficient) ? 'warn' : toneOf(focusStrat.totalRet),
                  sub: strategyLacksData(focusStrat, runInsufficient) ? '缺数据，整段没有持仓依据' : `年化 ${signedPct(focusStrat.cagr)} · 平均仓位 ${Math.round(focusStrat.exposure * 100)}%`,
                },
                {
                  key: 'maxdd',
                  label: `${focusStrat.label} · 最大回撤`,
                  value: signedPct(focusStrat.maxDD),
                  tone: 'down',
                  sub: `纯估值 ${strategyLacksData(valBase, runInsufficient) ? '算不出' : valBase ? signedPct(valBase.maxDD) : '—'} · 死拿不动 ${holdBase ? signedPct(holdBase.maxDD) : '—'}`,
                },
                {
                  key: 'valuation',
                  label: '纯估值基线收益',
                  value: strategyLacksData(valBase, runInsufficient) ? '算不出' : valBase ? signedPct(valBase.totalRet) : '—',
                  tone: strategyLacksData(valBase, runInsufficient) ? 'warn' : toneOf(valBase?.totalRet),
                  sub: strategyLacksData(valBase, runInsufficient) ? '缺估值数据，无法对比' : valBase ? `${focusStrat.totalRet >= valBase.totalRet ? '超额' : '相差'} ${signedPct(focusStrat.totalRet - valBase.totalRet)}` : '',
                },
                {
                  key: 'benchmark',
                  label: `${r?.benchmarkName ?? '沪深300价格指数'}基准`,
                  value: benchmarkRet !== null ? signedPct(benchmarkRet) : holdBase ? signedPct(holdBase.totalRet) : '—',
                  tone: toneOf(holdBase?.totalRet),
                  sub: `${r?.config.cashYield === 'none' ? '空仓不计息' : r?.config.cashYield === 'fixed' ? `空仓现金年化 ${fmtNumber((r.config.cashRate ?? 0) * 100,1)}%` : '空仓按本地十年期国债计息'} · 期间触发 ${thermoSignals.length} 次温度信号`,
                },
              ]}
            />
          )}

          {/* v4 P12：结论下方“收益从哪来”（规则拆解）+ AI 在同一份拆解上解释原因 */}
          {res && r && r.days > 0 && focusStrat && !strategyLacksData(focusStrat, runInsufficient) && res.breakdown?.[focusStrat.name] && (
            <div className="grid grid-cols-1 gap-4 2xl:grid-cols-[minmax(0,1.25fr)_minmax(0,1fr)]">
              <BacktestBreakdown breakdown={res.breakdown[focusStrat.name]} strategyLabel={`「${STRAT_META[focusStrat.name]?.short ?? focusStrat.label}」`} />
              {matchesTrackConfig(r.config, !!active && res.paramsVersion === active.version)
                ? <AIInsightCard kind="backtest_explain" subject={focusStrat.name} title="AI 解释：这段收益为什么是这样" ruleTitle="收益拆解：这段收益为什么是这样" />
                : (
                  <p className="panel m-0 p-3 text-xs leading-relaxed text-[var(--ink-3)]" role="note">
                    右侧的解读卡只针对“线上生效参数 + 默认设置”的回测（和信号战绩同一份数据），这样它引用的每个数字都能核对。
                    当前是试验参数或改了设置：左边的拆解照常按本次结果计算；想看解读，点左栏“还原”并用默认设置重新运行。
                  </p>
                )}
            </div>
          )}

          <div className="tabs-bar" role="tablist" aria-label="回测结果视图" onKeyDown={(e) => onTabListKeyDown(e, false)}>
            <button type="button" role="tab" aria-selected={tab === 'equity'} tabIndex={tab === 'equity' ? 0 : -1} className={`tab-btn ${tab === 'equity' ? 'on' : ''}`} onClick={() => setTab('equity')}>
              <TrendingUp className="h-4 w-4" />
              策略净值对比
            </button>
            <button type="button" role="tab" aria-selected={tab === 'visuals'} tabIndex={tab === 'visuals' ? 0 : -1} className={`tab-btn ${tab === 'visuals' ? 'on' : ''}`} onClick={() => setTab('visuals')}>专业图表</button>
            <button type="button" role="tab" aria-selected={tab === 'signals'} tabIndex={tab === 'signals' ? 0 : -1} className={`tab-btn ${tab === 'signals' ? 'on' : ''}`} onClick={() => setTab('signals')}>
              <FlaskConical className="h-4 w-4" />
              信号胜率评估
              {thermoSignals.length > 0 && <span className="tag tag-muted">{thermoSignals.length}</span>}
            </button>
            <button type="button" role="tab" aria-selected={tab === 'robust'} tabIndex={tab === 'robust' ? 0 : -1} className={`tab-btn ${tab === 'robust' ? 'on' : ''}`} onClick={() => setTab('robust')}>
              <ShieldCheck className="h-4 w-4" />
              参数稳健性检验
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={tab === 'ablation'} tabIndex={tab === 'ablation' ? 0 : -1}
              className={`tab-btn ${tab === 'ablation' ? 'on' : ''}`}
              onClick={() => {
                setTab('ablation')
                if (!ablation && !ablationBusy) runAblation(params)
              }}
            >
              <Layers className="h-4 w-4" />
              维度贡献拆解
            </button>
          </div>

          {!busy && (noData || (r && r.days === 0)) && <InsufficientState className="panel"
            title="没有可回测的温度数据"
            missing={res?.reason || '所选区间没有可回测的温度数据：核心指数与市场指标尚未同步'}
            impact="算不出温度计策略的收益、回撤和与基线的对比"
            remedy="在「数据同步」同步核心指数与市场指标（含 2005 年以来的历史），完成后回到这里重新运行"
            eta="首次同步约 1–2 分钟"
            action={{ label: '去数据同步', href: '#/data' }} />}
          {!busy && res && r && r.days > 0 && isInsufficient(res) && <InsufficientState compact
            title="数据不全，下面的统计不能当结论"
            missing={res.reason}
            impact="受影响的策略收益、回撤会显示成 0 或明显失真，不能据此判断策略好坏"
            remedy="在「数据同步」补齐缺失的指标（或把回测起点往前调），再重新运行回测"
            action={{ label: '去数据同步', href: '#/data' }} />}
          {res && r && r.days > 0 && <ResearchReportActions report={temperatureReport(r, visibleStrats, res.paramsVersion)} />}

          {r && r.days > 0 && tab === 'equity' && (
            <>
              <section className="panel overflow-hidden" aria-label="策略收益对比">
                <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--line)] px-3 py-1.5">
                  <div className="flex flex-wrap items-center gap-2">
                    <strong className="text-sm font-semibold">策略收益对比</strong>
                    <span className="text-xs text-[var(--ink-2)]">
                      {r.from} ~ {r.to}
                    </span>
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5">
                    <button
                      type="button"
                      className="btn btn-ghost h-7 px-2.5 text-xs"
                      onClick={() => {
                        setVisibleStrats(allStratNames)
                        setSelectedStrat(null)
                      }}
                    >
                      <CheckSquare className="h-3.5 w-3.5" />
                      全选曲线
                    </button>
                    <button
                      type="button"
                      className="btn btn-ghost h-7 px-2.5 text-xs"
                      onClick={() => {
                        setVisibleStrats(['layered', 'hold'])
                        setSelectedStrat(null)
                      }}
                    >
                      核心 vs 基准
                    </button>
                    {selectedStrat && (
                      <button
                        type="button"
                        className="btn btn-ghost h-7 px-2.5 text-xs text-[var(--accent)]"
                        onClick={() => setSelectedStrat(null)}
                      >
                        <X className="h-3.5 w-3.5" />
                        取消单策略高亮
                      </button>
                    )}
                    <button type="button" className="btn btn-ghost h-7 px-2.5 text-xs" aria-controls="strategy-comparison-table"
                      aria-expanded={comparisonOpen} onClick={() => setComparisonPreference(!comparisonOpen)}>
                      {comparisonOpen ? '收起对比表' : '展开对比表'}
                    </button>
                  </div>
                </div>

                {comparisonOpen ? <div className="table-scroll" id="strategy-comparison-table">
                  <table className="table strategy-comparison">
                    <thead>
                      <tr>
                        <th className="w-10 text-center">
                          <button
                            type="button"
                            title={allChecked ? '仅保留分层持仓' : '勾选全部策略'}
                            aria-label={allChecked ? '仅保留分层持仓' : '勾选全部策略'}
                            onClick={() => setVisibleStrats(allChecked ? ['layered'] : allStratNames)}
                            className="inline-flex items-center justify-center text-[var(--ink-2)] hover:text-[var(--accent)]"
                          >
                            {allChecked ? <CheckSquare className="h-4 w-4 text-[var(--accent)]" /> : <Square className="h-4 w-4" />}
                          </button>
                        </th>
                        <th>策略</th>
                        <th className="num"><Term k="totalRet">总收益</Term></th>
                        <th className="num"><Term k="cagr">年化收益</Term></th>
                        <th className="num"><Term k="maxDD">最大回撤</Term></th>
                        <th className="num"><Term k="sharpe">夏普</Term></th>
                        <th className="num"><Term k="sortino">下跌风险比</Term></th>
                        <th className="num"><Term k="calmar">收益回撤比</Term></th>
                        <th className="num"><Term k="infoRatio">超额稳定度</Term></th>
                        <th className="num"><Term k="turnover">累计换手</Term></th>
                        <th className="num"><Term k="exposure">平均仓位</Term></th>
                        <th className="num"><Term k="switches">调仓次数</Term></th>
                        <th className="num">买卖点明细</th>
                      </tr>
                    </thead>
                    <tbody>
                      {r.strategies.map((s) => {
                        const m = STRAT_META[s.name]
                        const checked = visibleStrats.includes(s.name)
                        const isSel = s.name === selectedStrat
                        return (
                          <tr
                            key={s.name}
                            onClick={() => toggleInspect(s.name)}
                            className={`${isSel ? 'selected' : ''} ${!checked ? 'opacity-55' : ''}`}
                          >
                            <td className="text-center" onClick={(e) => e.stopPropagation()}>
                              <input
                                type="checkbox"
                                checked={checked}
                                onChange={() => toggleVisible(s.name)}
                                aria-label={`在图表中显示 ${s.label}`}
                                className="h-4 w-4 cursor-pointer accent-[var(--accent)]"
                              />
                            </td>
                            <td>
                              <div className="flex items-center gap-2" title={m?.rule}>
                                <span
                                  className="h-2.5 w-2.5 shrink-0 rounded-full"
                                  style={{ background: `var(${m?.colorVar ?? '--ink-2'})` }}
                                />
                                <span className={isSel ? 'font-semibold text-[var(--accent)]' : 'font-medium'}>{s.label}</span>
                              </div>
                            </td>
                            {strategyLacksData(s, runInsufficient) ? <td colSpan={10} className="text-xs text-[var(--warn)]" title={res?.reason}>缺数据，算不出（整段没有持仓依据，0% 不是真实结果）</td>
                              : neverTradedReason(s, degradedDays) ? <td colSpan={10} className="text-xs text-[var(--ink-3)]">{neverTradedReason(s, degradedDays)}</td> : <>
                            <td className={`num mono font-semibold ${dirClass(s.totalRet)}`}>{signedPct(s.totalRet)}</td>
                            <td className={`num mono ${dirClass(s.cagr)}`}>{signedPct(s.cagr)}</td>
                            <td className="num mono down">{signedPct(s.maxDD)}</td>
                            <td className="num mono">{fmtNumber(s.sharpe,2) ?? '—'}</td>
                            <td className="num mono">{fmtNumber(s.sortino,2) ?? '—'}</td>
                            <td className="num mono">{fmtNumber(s.calmar,2) ?? '—'}</td>
                            <td className="num mono">{fmtNumber(s.informationRatio,2) ?? '—'}</td>
                            <td className="num mono">{signedPct(s.turnover ?? null)}</td>
                            <td className="num mono">{Math.round(s.exposure * 100)}%</td>
                            <td className="num mono">{s.switches}</td>
                            </>}
                            <td className="num">
                              <button type="button" className={`inline-flex items-center gap-1 text-xs ${isSel ? 'font-semibold text-[var(--accent)]' : 'text-[var(--ink-2)]'}`}
                                title={m?.rule} aria-label={`${isSel ? '收起' : '查看'}${s.label}买卖点`} onClick={(e) => { e.stopPropagation(); toggleInspect(s.name) }}>
                                {isSel ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                                {isSel ? '收起' : '查看'}
                              </button>
                            </td>
                          </tr>
                        )
                      })}
                    </tbody>
                  </table>
                </div> : <div className="flex gap-2 overflow-x-auto px-3 py-1.5" role="group" aria-label="图表策略曲线">
                  {r.strategies.map((s) => {
                    const checked = visibleStrats.includes(s.name)
                    const meta = STRAT_META[s.name]
                    return <button key={s.name} type="button" title={meta?.rule} aria-pressed={checked} onClick={() => toggleVisible(s.name)}
                      className={`inline-flex shrink-0 items-center gap-1.5 rounded border border-[var(--line)] px-2 py-1 text-xs ${checked ? 'text-[var(--ink)]' : 'text-[var(--ink-3)]'}`}>
                      <span aria-hidden className="h-2 w-2 rounded-full" style={{ background: `var(${meta?.colorVar ?? '--ink-2'})`, opacity: checked ? 1 : 0.45 }} />
                      {s.label}
                    </button>
                  })}
                </div>}

                {equityOption && (
                  <div className="border-t border-[var(--line)] px-2 py-1.5" role="region" aria-label="策略净值与回撤">
                    <EChart option={equityOption} height={equityHeight} />
                  </div>
                )}
              </section>

              {inspector && activeStratObj && (
                <section className="panel overflow-hidden">
                  <div className="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--line)] px-5 py-3">
                    <div>
                      <div className="flex flex-wrap items-center gap-2">
                        <span
                          className="h-2.5 w-2.5 rounded-full"
                          style={{ background: `var(${activeMeta.colorVar})` }}
                        />
                        <strong className="text-sm font-semibold">
                          {activeStratObj.label} · 买卖点与仓位变化
                        </strong>
                        <span className="tag tag-muted mono">
                          {activeStratObj.switches} 次调仓 · 平均仓位 {Math.round(activeStratObj.exposure * 100)}%
                        </span>
                      </div>
                      <p className="mt-1 mb-0 text-xs text-[var(--ink-2)]">
                        {activeMeta.rule}
                        {activeStratObj.name === 'layered' && '（▲▼ 为温度计加减仓信号，◆ 为估值档底仓切换点）'}
                        {activeStratObj.name === 'thermometer' && '（▲ 底部买入，▼ 顶部减仓，空心为高估时的观察信号）'}
                      </p>
                    </div>

                    <div className="flex items-center gap-2">
                      <div className="seg">
                        {r.strategies.map((s) => (
                          <button
                            key={s.name}
                            type="button"
                            className={s.name === activeStratObj.name ? 'on' : ''}
                            onClick={() => setSelectedStrat(s.name)}
                          >
                            {STRAT_META[s.name]?.short ?? s.label}
                          </button>
                        ))}
                      </div>
                      <button type="button" className="btn btn-ghost h-8 px-2.5 text-xs" onClick={() => setSelectedStrat(null)}>
                        <X className="h-3.5 w-3.5" />
                        关闭明细
                      </button>
                    </div>
                  </div>
                  <div className="p-3">
                    <EChart option={inspector.option} height={inspector.hasPos ? 420 : 320} />
                  </div>
                </section>
              )}
            </>
          )}

          {r && r.days > 0 && tab === 'visuals' && strategyForVisuals && <BacktestVisuals
            dates={r.dates} equity={strategyForVisuals.equity} benchEquity={holdBase?.equity ?? []} position={strategyForVisuals.position}
            label={strategyForVisuals.label}
            toolbar={<label className="flex items-center gap-2 text-xs">分析策略
              <select value={strategyForVisuals.name} onChange={(event) => setVisualStrategy(event.target.value)}>
                {r.strategies.map((s) => <option key={s.name} value={s.name}>{s.label}</option>)}
              </select>
            </label>}
          />}

          {r && r.days > 0 && tab === 'signals' && <BacktestSignals r={r} split={split} />}

          {tab === 'robust' && (
            <>
              <Suspense fallback={<div className="muted">正在加载稳健性分析…</div>}><Robustness params={params} from={from} split={split} /></Suspense>
              {r && r.corr && r.corrNames && (
                <section className="panel overflow-hidden">
                  <div className="panel-head border-b border-[var(--line)]">
                    <strong>维度相关系数</strong>
                    <span className="muted text-xs">两两相关 &gt; 0.8 时可考虑合并或降权</span>
                  </div>
                  <div className="table-scroll">
                    <table className="table static corr">
                      <thead>
                        <tr>
                          <th></th>
                          {r.corrNames.map((n) => (
                            <th key={n} className="num">
                              {n}
                            </th>
                          ))}
                        </tr>
                      </thead>
                      <tbody>
                        {r.corr.map((row, i) => (
                          <tr key={i}>
                            <td className="font-medium">{r.corrNames![i]}</td>
                            {row.map((x, k) => (
                              <td
                                key={k}
                                className={`num mono ${x !== null && i !== k && Math.abs(x) > 0.8 ? 'warn-text' : ''}`}
                              >
                                {x === null ? '—' : fmtNumber(x,2)}
                              </td>
                            ))}
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </section>
              )}
            </>
          )}

          {tab === 'ablation' && (
            <section className="panel overflow-hidden">
              <div className="panel-head border-b border-[var(--line)]">
                <Layers className="h-4 w-4 text-[var(--accent)]" />
                <strong>维度与规则开关贡献拆解</strong>
                <span className="muted text-xs">
                  单维度、留一法与结构开关在样本内（&lt; {split}）及样本外（≥ {split}）的收益与回撤对照
                </span>
                <button
                  type="button"
                  className="btn btn-primary"
                  style={{ marginLeft: 'auto' }}
                  disabled={ablationBusy || !params}
                  onClick={() => runAblation(params)}
                >
                  <Play className="h-3.5 w-3.5" />
                  {ablationBusy ? '计算中…' : '重跑拆解'}
                </button>
                {ablationBusy && (
                  <button type="button" className="btn btn-ghost" onClick={cancelAblation} title="中止本次消融计算">
                    <X className="h-3.5 w-3.5" />
                    取消
                  </button>
                )}
              </div>
              {ablation ? (
                <>
                  <div className="border-b border-[var(--line)] bg-[var(--bg-subtle)] px-5 py-2 text-xs text-[var(--ink-2)] mono">
                    区间 {ablation.from} 起 · 样本外分界 {ablation.split} · 单边成本 {ablation.costBps} bps · {ablation.execLag ? '下一交易日' : '信号日'}收盘成交 · 耗时 {ablation.elapsedMs} ms
                  </div>
                  {ablationOption && (
                    <div className="border-b border-[var(--line)] p-3">
                      <EChart option={ablationOption} height={270} />
                    </div>
                  )}
                  <div className="table-scroll">
                    <table className="table static">
                      <thead>
                        <tr>
                          <th>方案</th>
                          <th className="num nowrap">全区间·纯温度计</th>
                          <th className="num nowrap">全区间·分层持仓</th>
                          <th className="num nowrap">最大回撤(分层)</th>
                          <th className="num nowrap">样本内·温度计 / 分层</th>
                          <th className="num nowrap"><Term k="outSample">样本外</Term>·温度计 / 分层</th>
                          <th className="num nowrap">买 / 卖次数</th>
                          <th></th>
                        </tr>
                      </thead>
                      <tbody>
                        {ablation.rows.map((row) => (
                          <tr key={row.key}>
                            <td>
                              <div className="font-medium text-[var(--ink)]">{row.label}</div>
                              <div className="text-[11px] text-[var(--ink-3)]">{row.desc}</div>
                            </td>
                            <td className={`num mono nowrap font-semibold ${dirClass(row.all.thermoRet)}`}>{signedPct(row.all.thermoRet)}</td>
                            <td className={`num mono nowrap font-semibold ${dirClass(row.all.layeredRet)}`}>{signedPct(row.all.layeredRet)}</td>
                            <td className="num mono nowrap down">{signedPct(row.all.layeredDD)}</td>
                            <td className="num mono small nowrap">
                              <span className={dirClass(row.in.thermoRet)}>{signedPct(row.in.thermoRet)}</span> /{' '}
                              <span className={dirClass(row.in.layeredRet)}>{signedPct(row.in.layeredRet)}</span>
                            </td>
                            <td className="num mono small nowrap">
                              <span className={dirClass(row.out.thermoRet)}>{signedPct(row.out.thermoRet)}</span> /{' '}
                              <span className={dirClass(row.out.layeredRet)}>{signedPct(row.out.layeredRet)}</span>
                            </td>
                            <td className="num mono small nowrap">
                              {row.all.buys} / {row.all.sells}
                            </td>
                            <td className="num">
                              {row.key !== 'base' && (
                                <button
                                  type="button"
                                  className="btn btn-ghost"
                                  onClick={() => {
                                    const next = structuredClone(row.params)
                                    setParams(next)
                                    setTab('equity')
                                    run(next)
                                    setNotice(`已载入方案「${row.label}」并重跑回测，未覆盖线上生效参数。`)
                                  }}
                                >
                                  试用
                                </button>
                              )}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </>
              ) : (
                <div className="empty">{ablationBusy ? '正在对 10 组维度与规则方案执行回测对比…' : '点击右上角“重跑拆解”查看各维度贡献。'}</div>
              )}
            </section>
          )}
        </div>
      </BacktestWorkbench>
        </>
      )}
      </Suspense>
    </div>
  )
}
