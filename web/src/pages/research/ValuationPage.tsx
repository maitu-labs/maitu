import { bjDate, fmtNumber } from '../../fmt'
import { escapeHtml } from '../../ui/escapeHtml'
import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from 'react'
import {
  AlertTriangle,
  ArrowDownRight,
  ArrowRight,
  ArrowUpRight,
  ChevronRight,
  Compass,
  Flame,
  Minus,
  Radio,
  RefreshCw,
  Thermometer,
  TrendingUp,
  Wallet,
} from 'lucide-react'
import { api, type DayScore, type Sufficiency, type MarketBreadth, type ModelHealth, type Num, type Overview as OverviewData, type RadarResp, type SectorETFRow } from '../../api'
import type { RadarRowETF } from '../../api/types'
import { SecName } from '../../ui/SecName'
import { quoteHash, isQuoteTarget } from '../../quoteTargets'
import ResearchBrief from '../../ResearchBrief'
import EChart, { type EChartsOption } from '../../EChart'
import { EVENT_TEXT, fmt, humanizeReason, PHASE_TEXT, TIER_COLOR, TIER_SHORT, VALUATION_ANCHORS, temperatureMissingLine, valuationWindowLabel, zoneOf } from '../../temperature'
import { useChartTheme } from '../../hooks/useChartTheme'
import MarketBreadthPanel from './MarketBreadth'
import { useLatest } from '../../hooks/useLatest'
import { useJobFinished } from '../../hooks/useJobFinished'
import { EmptyState, ErrorState, InsufficientState, MissingBlock, MissingValue, SpinnerBlock } from '../../ui/StateViews'
import { PageHeader } from '../../ui/PageHeader'
import { HelpTip } from '../../ui/HelpTip'
import { HoverTip, Term } from '../../ui/Term'
import { isInsufficient } from '../../ui/stateViewsModel'
import { DIM_INPUT_ROLES, VALUATION_INPUT_ROLES, lackingInputs, lackingSentence, radarLagDate, radarMissingSentence, splitRadarRows } from './overviewInsufficient'
import { useFullMarketBackfill } from '../../useFullMarketBackfill'
import { replaceHashQuery } from '../../hashRoute'
import { HOME_STRATEGY_KEY, isPageHash, pageHref } from '../../navigationModel'
import { DataBlockedNotice } from './PositionBlocked'
import { TrackRecordChip } from '../../ui/TrackRecordChip'
import { positionRuleNote } from '../../ui/trackRecordModel'
import { VALUATION_TABS, modelMissingReason, readValuationRoute, scoreDayFor, type ValuationTab } from './valuationModel'

// v5 W9：原“估值与历史”页的图表并入本页“历史”标签（按需加载，不进估值页首屏分块）。
const HistoryCharts = lazy(() => import('./History').then((m) => ({ default: m.HistoryCharts })))

type GaugeZone = { from: number; to: number; color: string; label?: string }
const overviewTabs = VALUATION_TABS
type OverviewTab = ValuationTab
const readOverviewRoute = () => readValuationRoute(location.hash)

/** v7-W3：宽基指数的看盘页地址；代码为空或不是看盘目标（如全收益指数 H00300）时返回空串。能否打开看盘页由接口的 watchable 决定。 */
function radarIndexHref(code: string | undefined): string {
  return code && isQuoteTarget('index', code) ? quoteHash({ kind: 'index', code }) : ''
}

/** 估值雷达气泡的点击：进该指数的看盘页（悬停提示照常，图上没有缩放手势）。 */
function bindRadarClick(chart: { on: (event: 'click', handler: (p: unknown) => void) => void; off: (event: 'click', handler: (p: unknown) => void) => void }) {
  const onClick = (p: unknown) => {
    const href = radarIndexHref((p as { data?: { code?: string } }).data?.code)
    if (href) location.hash = href
  }
  chart.on('click', onClick)
  return () => chart.off('click', onClick)
}

function GaugeMeter({
  value,
  prev,
  color,
  zones,
  marks,
}: {
  value: Num
  prev: Num
  color: string
  zones: GaugeZone[]
  marks: number[]
}) {
  const clamped = value !== null ? Math.min(100, Math.max(0, value)) : null
  const cx = 140
  const cy = 122
  const r = 92
  const strokeW = 13

  const polar = (v: number, rad = r) => {
    const radAngle = Math.PI * (1 - v / 100)
    return { x: cx + rad * Math.cos(radAngle), y: cy - rad * Math.sin(radAngle) }
  }

  const arcPath = (from: number, to: number) => {
    const gap = 0.7
    const a = Math.min(to, from + (from === 0 ? 0 : gap))
    const b = Math.max(a, to - (to === 100 ? 0 : gap))
    const p1 = polar(a)
    const p2 = polar(b)
    return `M ${fmtNumber(p1.x,2)} ${fmtNumber(p1.y,2)} A ${r} ${r} 0 0 1 ${fmtNumber(p2.x,2)} ${fmtNumber(p2.y,2)}`
  }

  const needle = clamped !== null ? polar(clamped, r) : null
  const needleTip = clamped !== null ? polar(clamped, r - 18) : null

  return (
    <div className="relative mx-auto flex w-full max-w-[300px] flex-col items-center pt-1">
      <svg viewBox="0 0 280 148" className="h-[144px] w-full overflow-visible" aria-hidden>
        <path
          d={`M ${cx - r} ${cy} A ${r} ${r} 0 0 1 ${cx + r} ${cy}`}
          fill="none"
          stroke="var(--line)"
          strokeWidth={strokeW}
          strokeLinecap="round"
        />
        {zones.map((z) => (
          <path
            key={`${z.from}-${z.to}`}
            d={arcPath(z.from, z.to)}
            fill="none"
            stroke={z.color}
            strokeWidth={strokeW}
            strokeLinecap="butt"
            opacity={0.85}
          />
        ))}
        {[0, ...marks, 100].map((m) => {
          const pIn = polar(m, r - strokeW / 2 - 3)
          const pOut = polar(m, r + strokeW / 2 + 2)
          const pLbl = polar(m, r + strokeW / 2 + 13)
          return (
            <g key={m}>
              <line
                x1={pIn.x}
                y1={pIn.y}
                x2={pOut.x}
                y2={pOut.y}
                stroke="var(--line-strong)"
                strokeWidth={m === 0 || m === 100 ? 1 : 1.5}
              />
              <text
                x={pLbl.x}
                y={pLbl.y + 3}
                textAnchor="middle"
                fill="var(--ink-3)"
                fontSize="10"
                className="mono"
              >
                {m}
              </text>
            </g>
          )
        })}
        {needle && needleTip && (
          <g>
            <line
              x1={needleTip.x}
              y1={needleTip.y}
              x2={needle.x}
              y2={needle.y}
              stroke={color}
              strokeWidth={3}
              strokeLinecap="round"
            />
            <circle
              cx={needle.x}
              cy={needle.y}
              r={7.5}
              fill={color}
              stroke="var(--panel)"
              strokeWidth={3}
              style={{ filter: `drop-shadow(0 0 6px ${color})` }}
            />
          </g>
        )}
      </svg>

      <div className="-mt-[68px] flex flex-col items-center">
        <span className="text-3xl leading-none font-bold tracking-tight mono" style={{ color }}>
          {fmt(value)}°
        </span>
        <div className="mt-1.5">
          <Delta cur={value} prev={prev} />
        </div>
      </div>
    </div>
  )
}

function Delta({ cur, prev }: { cur: Num; prev: Num }) {
  if (cur === null || prev === null) return null
  const d = cur - prev
  if (Math.abs(d) < 0.05) {
    return (
      <span className="inline-flex items-center gap-1 rounded-full bg-[var(--panel-2)] px-2 py-0.5 text-xs text-[var(--ink-2)] mono">
        <Minus className="h-3 w-3" />
        较前日持平
      </span>
    )
  }
  const up = d > 0
  return (
    <span
      className={`inline-flex items-center gap-0.5 rounded-full px-2 py-0.5 text-xs font-medium mono ${
        up
          ? 'bg-[color-mix(in_srgb,var(--t-hot-2)_14%,transparent)] text-[var(--t-hot-2)]'
          : 'bg-[color-mix(in_srgb,var(--t-cold-2)_14%,transparent)] text-[var(--t-cold-2)]'
      }`}
    >
      {up ? <ArrowUpRight className="h-3.5 w-3.5" /> : <ArrowDownRight className="h-3.5 w-3.5" />}
      {up ? '+' : ''}
      {fmtNumber(d,1)}
      <span className="ml-0.5 text-[11px] opacity-80">较前日</span>
    </span>
  )
}

type Dim = { name: string; code: string; score: Num; weight: number; raw: string; enabled: boolean; hint: string }

function dims(d: DayScore, weights: number[]): Dim[] {
  return [
    {
      name: '资金交投热度',
      code: '热度',
      score: d.t[0],
      weight: weights[0] ?? 0,
      enabled: weights[0] > 0,
      raw: `换手率 ${fmt(d.heat, 2, '%')}`,
      hint: '全市场成交活跃度相对近 3 年的分位位置',
    },
    {
      name: '两融杠杆情绪',
      code: '杠杆',
      score: d.t[1],
      weight: weights[1] ?? 0,
      enabled: weights[1] > 0,
      raw: `融资买入占比 ${fmt(d.leverage, 1, '%')}`,
      hint: '融资资金追涨意愿，越低说明散户杠杆越谨慎',
    },
    {
      name: '个股赚钱效应（广度）',
      code: '广度',
      score: d.t[2],
      weight: weights[2] ?? 0,
      enabled: weights[2] > 0,
      raw: `站上半年/年线 ${fmt(d.breadth, 1, '%')}`,
      hint: '全市场站上自身 200 日均线的股票比例',
    },
    {
      name: '指数价格趋势',
      code: '动量',
      score: d.t[3],
      weight: weights[3] ?? 0,
      enabled: weights[3] > 0,
      raw: `日 RSI ${fmt(d.rsiD, 0)} / 周 RSI ${fmt(d.rsiW, 0)}`,
      hint: '日线与周线强弱指标综合得分',
    },
  ]
}

function OverviewSkeleton() {
  return (
    <div className="page animate-pulse">
      <div className="h-28 rounded-2xl border border-[var(--line)] bg-[var(--panel)]" />
      <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
        <div className="h-60 rounded-xl border border-[var(--line)] bg-[var(--panel)]" />
        <div className="h-60 rounded-xl border border-[var(--line)] bg-[var(--panel)]" />
      </div>
      <div className="h-36 rounded-xl border border-[var(--line)] bg-[var(--panel)]" />
    </div>
  )
}


/**
 * V8：旧首页的研究内容（宽基估值雷达与市场广度、温度计四维与走势、行业 ETF 温度榜、算法推导、盘后简报）
 * 移到研究区 #/research/valuation，首页“今日”只留结论。这里不再放“同步今日数据”按钮：同步自动进行，
 * 手动修复只在数据健康中心。
 */
export default function ValuationPage() {
  const [data, setData] = useState<OverviewData>()
  const [radar, setRadar] = useState<RadarResp | null>(null)
  const [sectors, setSectors] = useState<(Sufficiency & { asOf: string; items: SectorETFRow[] }) | null>(null)
  const [breadth, setBreadth] = useState<MarketBreadth>()
  const [breadthError, setBreadthError] = useState('')
  const [radarBusy, setRadarBusy] = useState(false)
  const [radarError, setRadarError] = useState('')
  const [route, setRoute] = useState(readOverviewRoute)
  const [section, setSectionState] = useState<OverviewTab>(route.tab)
  // 切换 tab 时写回 #/research/valuation?tab=…（默认 tab 不写）。
  const setSection = useCallback((tab: OverviewTab) => {
    setSectionState(tab)
    replaceHashQuery('valuation', { tab: tab === 'market' ? null : tab, date: null, revision: null })
  }, [])
  // V5：面板内“数据不足”的一键操作（回填全市场日线）；补齐核心指标在顶部横幅里。
  const backfill = useFullMarketBackfill()
  const [error, setError] = useState('')
  const [modelHealth, setModelHealth] = useState<ModelHealth>()
  const [healthOpen, setHealthOpen] = useState(false)
  const chartTheme = useChartTheme()
  const radarRequest = useLatest()
  const overviewRequest = useLatest()

  useEffect(() => {
    const onHash = () => {
      if (!isPageHash(location.hash, 'valuation')) return
      const next = readOverviewRoute()
      setRoute(next)
      setSectionState(next.tab)
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  const loadRadar = useCallback((refresh = false) => {
    const task = radarRequest.start()
    setRadarBusy(true)
    setRadarError('')
    api
      .radar(refresh, task.signal)
      .then((value) => { if (task.current()) setRadar(value) }, (e: Error) => { if (task.current()) setRadarError(e.message) })
      .finally(() => { if (task.current()) setRadarBusy(false) })
  }, [radarRequest])

  const loadOverview = useCallback(() => {
    const task = overviewRequest.start()
    api.overview().then((result) => {
      if (!task.current()) return
      setData(result)
      setError('')
    }, (e: Error) => {
      if (task.current()) setError(e.message)
    })
  }, [overviewRequest])

  const reloadAll = useCallback((refreshRadar = false) => {
    loadOverview()
    api.sectorETFs().then(setSectors, () => {})
    api.marketBreadth().then((result) => { setBreadth(result); setBreadthError('') }, (e: Error) => setBreadthError(e.message))
    loadRadar(refreshRadar)
  }, [loadOverview, loadRadar])

  // 任何后台同步结束后自动刷新。
  useJobFinished(() => reloadAll(false))

  useEffect(() => {
    reloadAll(false)
    api.modelHealth().then(setModelHealth, () => {})
  }, [reloadAll])
  const radarOption = useMemo<EChartsOption | null>(() => {
    if (!radar?.items?.length) return null
    const valid = radar.items.filter((x) => !x.error && x.pePct10Y != null && x.ma200Dist != null)
    if (valid.length === 0) return null
    const ink = chartTheme.css('--ink-2')
    const inkMain = chartTheme.css('--ink')
    const line = chartTheme.css('--chart-grid') || chartTheme.css('--line')
    const cold = chartTheme.css('--t-cold-2')
    const hot = chartTheme.css('--t-hot-2')
    const accent = chartTheme.css('--accent')
    const pts = valid.map((x) => {
      const pct10 = x.pePct10Y!
      const dist = +fmtNumber(x.ma200Dist! * 100,1)
      const erp = x.erp ?? null
      const color = pct10 <= 30 ? cold : pct10 >= 70 ? hot : accent
      const value: [number, number, Num, Num, Num, Num] = [
        +fmtNumber(pct10,1), dist, erp, x.pe ?? null, x.pePct5Y ?? null, x.ret60d == null ? null : x.ret60d * 100,
      ]
      return {
        name: x.name,
        // v7-W3：点气泡进该指数的看盘页；看盘页打不开的指数（全收益、000922 这类没有日线来源的）不带代码，点了不跳。
        code: (x as RadarRowETF).watchable ? x.code : '',
        value,
        symbolSize: x.isTR ? 0 : erp == null ? 16 : Math.max(14, Math.min(34, 12 + Math.max(0, erp) * 2.4)),
        itemStyle: { color: erp == null ? 'transparent' : color, opacity: 0.86, borderColor: erp == null ? color : chartTheme.css('--panel'), borderWidth: 2 },
        label: { position: x.isTR ? ('bottom' as const) : ('top' as const) },
      }
    })
    const yVals = pts.map((p) => p.value[1])
    const yMin = Math.min(-10, Math.floor((Math.min(...yVals) - 6) / 5) * 5)
    const yMax = Math.max(10, Math.ceil((Math.max(...yVals) + 6) / 5) * 5)

    return {
      animation: false,
      grid: { left: 52, right: 26, top: 28, bottom: 42 },
      tooltip: {
        trigger: 'item',
        backgroundColor: chartTheme.css('--tooltip-bg') || chartTheme.css('--panel'),
        borderColor: chartTheme.css('--tooltip-border') || chartTheme.css('--line-strong'),
        borderWidth: 1,
        textStyle: { color: inkMain, fontSize: 12 },
        formatter: (p: unknown) => {
          const { name, value } = p as { name: string; value: [number, number, Num, Num, Num, Num] }
          const signed = (n: Num) => n == null ? '—' : `${n >= 0 ? '+' : ''}${fmt(n, 1, '%')}`
          return [
            `<strong>${escapeHtml(name)}</strong>`,
            `10年 PE 分位：<b>${fmt(value[0], 1, '%')}</b>（5年 ${fmt(value[4], 0, '%')}）`,
            `距 MA200：<b>${signed(value[1])}</b>`,
            `PE(TTM)：${fmt(value[3], 2)} · 股债利差：${fmt(value[2], 2, '%')}`,
            `60日涨跌：${signed(value[5])}`,
          ...(radarIndexHref((p as { data?: { code?: string } }).data?.code) ? [`<span style="opacity:.7">点击进看盘</span>`] : []),
          ].join('<br/>')
        },
      },
      xAxis: {
        type: 'value',
        name: 'PE 10 年分位（越低越便宜）',
        nameLocation: 'middle',
        nameGap: 24,
        nameTextStyle: { color: ink, fontSize: 11 },
        min: 0,
        max: 100,
        splitLine: { lineStyle: { color: line, type: 'dashed' } },
        axisLabel: { color: ink, fontSize: 11, formatter: (v: number) => `${v}%` },
      },
      yAxis: {
        type: 'value',
        name: '距 200日均线 (%)',
        nameTextStyle: { color: ink, fontSize: 11 },
        min: yMin,
        max: yMax,
        splitLine: { lineStyle: { color: line, type: 'dashed' } },
        axisLabel: { color: ink, fontSize: 11, formatter: (v: number) => `${v > 0 ? '+' : ''}${v}%` },
      },
      series: [
        {
          type: 'scatter',
          data: pts,
          label: { show: true, formatter: '{b}', position: 'top', distance: 5, color: inkMain, fontSize: 11, fontWeight: 500 },
          labelLayout: { hideOverlap: true, moveOverlap: 'shiftY' },
          markArea: {
            silent: true,
            data: [
              [{ xAxis: 0, itemStyle: { color: chartTheme.css('--t-cold-bg') } }, { xAxis: 30 }],
              [{ xAxis: 70, itemStyle: { color: chartTheme.css('--t-hot-bg') } }, { xAxis: 100 }],
            ],
          },
          markLine: {
            silent: true,
            symbol: 'none',
            lineStyle: { color: chartTheme.css('--line-strong'), type: 'dashed', width: 1 },
            label: { color: chartTheme.css('--ink-3'), fontSize: 10 },
            data: [
              { xAxis: 30, label: { formatter: '低估区 30%', position: 'insideEndTop' } },
              { xAxis: 70, label: { formatter: '高估区 70%', position: 'insideEndTop' } },
              { yAxis: 0, label: { formatter: 'MA200 均线', position: 'insideEndTop' } },
            ],
          },
        },
      ],
    }
  }, [radar, chartTheme])

  const chartOption = useMemo<EChartsOption | null>(() => {
    if (!data?.recent?.length) return null
    const ink = chartTheme.css('--ink-2')
    const inkMain = chartTheme.css('--ink')
    const line = chartTheme.css('--chart-grid') || chartTheme.css('--line')
    const accent = chartTheme.css('--accent')
    const tooltipBg = chartTheme.css('--tooltip-bg') || chartTheme.css('--panel')
    const tooltipBorder = chartTheme.css('--tooltip-border') || chartTheme.css('--line-strong')

    return {
      animation: false,
      grid: { left: 42, right: 58, top: 34, bottom: 28 },
      tooltip: {
        trigger: 'axis',
        backgroundColor: tooltipBg,
        borderColor: tooltipBorder,
        borderWidth: 1,
        textStyle: { color: inkMain, fontSize: 12 },
      },
      legend: { top: 0, right: 0, textStyle: { color: ink, fontSize: 12 }, itemWidth: 14, itemHeight: 3 },
      xAxis: {
        type: 'category',
        data: data.recent.map((r) => r.date),
        boundaryGap: false,
        axisLine: { lineStyle: { color: line } },
        axisTick: { show: false },
        axisLabel: { color: ink, fontSize: 11 },
      },
      yAxis: [
        {
          type: 'value',
          min: 0,
          max: 100,
          interval: 20,
          splitLine: { lineStyle: { color: line, type: 'dashed' } },
          axisLabel: { color: ink, fontSize: 11, formatter: (v: number) => `${v}°` },
        },
        {
          type: 'value',
          scale: true,
          splitLine: { show: false },
          axisLabel: { color: ink, fontSize: 11 },
        },
      ],
      series: [
        {
          name: '市场温度',
          type: 'line',
          showSymbol: false,
          smooth: 0.15,
          data: data.recent.map((r) => r.tS),
          lineStyle: { width: 2.2, color: accent },
          itemStyle: { color: accent },
          areaStyle: { color: accent, opacity: chartTheme.theme === 'dark' ? 0.17 : 0.11 },
          markArea: {
            silent: true,
            data: [
              [{ yAxis: 0, itemStyle: { color: chartTheme.css('--t-cold-bg') } }, { yAxis: 20 }],
              [{ yAxis: 80, itemStyle: { color: chartTheme.css('--t-hot-bg') } }, { yAxis: 100 }],
            ],
          },
        },
        {
          name: `${data.index} 收盘`,
          type: 'line',
          yAxisIndex: 1,
          showSymbol: false,
          data: data.recent.map((r) => r.close),
          lineStyle: { width: 1.4, color: ink, opacity: 0.75 },
          itemStyle: { color: ink },
        },
      ],
    }
  }, [data, chartTheme])

  const erpPreview = useMemo<EChartsOption | null>(() => {
    const recent = data?.recent?.slice(-60) ?? []
    const values = recent.map(row => row.erp == null ? null : row.erp * 100)
    if (values.filter(value => value !== null).length < 2) return null
    const accent = chartTheme.css('--accent')
    return { animation: false, grid: { left: 1, right: 2, top: 7, bottom: 5 },
      tooltip: { trigger: 'axis', confine: true, valueFormatter: (v: unknown) => typeof v === 'number' ? `${fmtNumber(v,2)}%` : '—' },
      xAxis: { type: 'category', show: false, boundaryGap: false, data: recent.map(row => row.date) },
      yAxis: { type: 'value', show: false, scale: true },
      series: [{ type: 'line', name: '股债利差', data: values, showSymbol: false, lineStyle: { color: accent, width: 1.6 }, itemStyle: { color: accent }, areaStyle: { color: accent, opacity: 0.08 } }],
    }
  }, [data, chartTheme])

  if (error) return <div className="page"><ErrorState title="估值与温度数据加载失败" error={error} onRetry={() => reloadAll(false)} /></div>
  if (!data) return <OverviewSkeleton />
  const d = data.last
  if (!d) {
    return (
      <div className="page">
        <PageHeader title="估值与温度计" page="valuation" />
        <EmptyState title="温度和估值还没算出来" hint="首次初始化补齐核心指标后显示，通常几分钟。" action={{ label: '看初始化进度', href: '#/today' }} />
        <MarketBreadthPanel data={breadth} error={breadthError} />
        <ResearchBrief key={`${route.date}:${route.revision}`} initialDate={route.date} />
      </div>
    )
  }

  const p = data.params
  const valuationMode = p.valuationMode ?? 'erp'
  const vWindow = valuationWindowLabel(Number(p.valuationWindow ?? 2520))
  const modelERP = valuationMode === 'erp' && d.v !== null ? { percentile: 100 - d.v, window: vWindow, date: data.prev?.date } : undefined
  const hs300Radar = radar?.items.find((item) => item.code === '000300' && !item.error && item.tier)
  // v5 W9：最新交易日温度没算出来时，表盘、四维和概况都沿用上一交易日并标明日期（和首页同一口径），
  // 缺什么只在顶部横幅写一次，卡片里不再重复一份警告，也不再出现“—°”。
  const scoreDay = scoreDayFor(d, data.prev)
  const usingPrev = scoreDay !== null && scoreDay !== d
  // v7 H3：与首页仓位卡同一句（temperatureMissingLine）：“今日温度未算出（缺…）· 上一交易日 12-17：33.9°”。
  const tempMissing = d.tS == null ? temperatureMissingLine(data.prev, data.temperatureBlocked) : null
  const zone = zoneOf(scoreDay?.tS ?? null)
  const tierColor = TIER_COLOR[d.tier] ?? 'var(--ink-2)'
  const dimList = scoreDay ? dims(scoreDay, p.weights) : []
  const posBasePct = data.position ? Math.round(data.position.base * 100) : 0
  const posOverlayPct = data.position ? Math.round(data.position.overlay * 100) : 0
  const posFinalPct = data.position ? Math.round(data.position.weight * 100) : 0
  const temperatureLacking = data.temperatureBlocked?.reason
    ?? lackingSentence(lackingInputs(data.inputs, ['index_close', 'amount', 'float_mv', 'margin_buy']), '最新交易日的温度还没算出来')
  const valuationLacking = data.positionBlocked?.reason
    ?? lackingSentence(lackingInputs(data.inputs, VALUATION_INPUT_ROLES), '估值输入不全，估值水位还没算出来')
  const valuationMissing = valuationMode !== 'neutral' && d.v === null
  const radarRows = radar ? splitRadarRows(radar.items) : { ready: [], missing: [] }
  const blockedItems = [
    ...(data.temperatureBlocked ? [{ blocked: data.temperatureBlocked, affects: '今日温度、择时信号' }] : []),
    ...(data.positionBlocked ? [{ blocked: data.positionBlocked, affects: '估值、仓位建议' }] : []),
  ]
  const ruleNote = positionRuleNote(data.position?.rule)

  return (
    <div className="page">
      <PageHeader title="估值与温度计" page="valuation" badge={<>
        <span className="tag tag-muted mono">{data.index} · {d.close?.toLocaleString('zh-CN', { minimumFractionDigits: 2 })}</span>
        <span className="text-xs text-[var(--ink-3)] mono">数据截至 {d.date}</span>
      </>} />

      {/* 缺数据警告全页只留这一处（横幅）：温度或估值算不出时列缺什么、影响什么和一键补齐；只是个别维度缺数时一行说明。 */}
      {blockedItems.length > 0 ? <DataBlockedNotice items={blockedItems} />
        : d.degraded && <div className="notice flex items-center gap-2.5" role="status">
          <AlertTriangle className="h-4 w-4 shrink-0" />
          <span>今天有维度缺数据，温度按其余维度估算。</span>
        </div>}

      <section className="panel px-4 py-3.5" aria-label="温度与估值概况" data-ux-block="valuation-summary">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <dl className="m-0 flex flex-wrap gap-x-8 gap-y-2">
            <div><dt className="muted text-xs">今日温度</dt><dd className="m-0 font-semibold">{d.tS != null
              ? <span className="text-xl tabular-nums" style={{ color: zone?.color }}>{d.tS.toFixed(1)}°</span>
              : tempMissing
                ? <HoverTip tip={tempMissing.title} data-term="temperature-fallback"><span className="text-sm font-normal text-[var(--warn)]" data-temperature-missing="">{tempMissing.text}</span></HoverTip>
                : <span className="text-xl"><MissingValue reason={temperatureLacking} /></span>}{d.tS != null && <> <span className="text-xs">{zone?.label}</span></>}</dd></div>
            <div><dt className="muted text-xs">模型估值档（V）</dt><dd className="m-0 text-xl font-semibold" style={{ color: tierColor }}>{d.tier ? TIER_SHORT[d.tier] ?? d.tier : <MissingValue reason={valuationLacking} />}</dd></div>
            <div><dt className="muted text-xs">模型目标仓位</dt><dd className="m-0 flex items-center gap-2 text-xl font-semibold tabular-nums">{data.position ? `${posFinalPct}%` : <MissingValue reason={data.positionBlocked?.reason ?? valuationLacking} />}{modelHealth && modelHealth.sufficient !== false && <button type="button" className={`tag tag-${modelHealth.status === 'green' ? 'ok' : modelHealth.status === 'yellow' ? 'warn' : 'bad'}`} onClick={() => setHealthOpen((open) => !open)} aria-expanded={healthOpen}>模型体检</button>}</dd></div>
          </dl>
          <HelpTip helpKey="valuation-summary" label="温度与估值概况" />
        </div>
        <div className="mt-2.5 flex flex-wrap items-center justify-between gap-2 border-t border-[var(--line)] pt-2 text-xs">
          <p className="m-0">{zone ? <HoverTip tip={zone.advice}><strong className="font-semibold">{PHASE_TEXT[data.phase ?? 'IDLE'] ?? '平稳观望'}</strong></HoverTip> : <strong className="font-semibold">{PHASE_TEXT[data.phase ?? 'IDLE'] ?? '平稳观望'}</strong>}</p>
          {data.position && <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
            {ruleNote ? <HoverTip tip={ruleNote}><span className="muted tabular-nums">股票 {posFinalPct}% · 现金 {Math.max(0, 100 - posFinalPct)}%（只看估值）</span></HoverTip>
              : <span className="muted tabular-nums">底仓 {posBasePct}% · 择时 {posOverlayPct > 0 ? '+' : ''}{posOverlayPct}% · 现金 {Math.max(0, 100 - posFinalPct)}%</span>}
            <TrackRecordChip kind="position" />
            <a href={pageHref('sim', { action: 'rebalance' })} title="按这个建议仓位测算模拟盘调仓清单，预览确认后才下单" className="inline-flex items-center gap-1 font-medium text-[var(--accent)] hover:underline"><Wallet size={13} />按建议模拟调仓</a>
          </div>}
        </div>
      </section>

      {healthOpen && modelHealth && modelHealth.sufficient !== false && <section className="panel" aria-label="模型体检">
        <div className="panel-head flex-wrap"><strong>模型体检</strong><span className="muted text-xs">{modelHealth.message} · {bjDate(modelHealth.generatedAt)}</span><a className="btn btn-ghost ml-auto no-underline" href={pageHref('strategy-edit', { key: HOME_STRATEGY_KEY })}>去策略编辑页调参</a></div>
        <div className="table-scroll"><table className="table static"><thead><tr><th>区间</th><th className="num">分层持仓</th><th className="num">纯温度计</th><th className="num">估值基线</th><th className="num">相对估值</th><th className="num">买入持有</th><th className="num">MA200</th></tr></thead><tbody>{modelHealth.periods.map((period) => <tr key={period.key}><td>{period.label}<div className="muted text-xs">{period.from} ~ {period.to}</div></td><td className="num mono">{fmt(period.layered * 100, 1, '%')}</td><td className="num mono">{fmt(period.thermometer * 100, 1, '%')}</td><td className="num mono">{fmt(period.valuation * 100, 1, '%')}</td><td className={`num mono ${period.excessValuation >= 0 ? 'up' : 'down'}`}>{fmt(period.excessValuation * 100, 1, '%')}</td><td className="num mono">{fmt(period.hold * 100, 1, '%')}</td><td className="num mono">{fmt(period.ma200 * 100, 1, '%')}</td></tr>)}</tbody></table></div>
      </section>}

      <div className="grid gap-3 md:grid-cols-2">
        <section className="panel min-w-0 p-4" aria-label="情绪温度计" data-ux-block="valuation-gauge">
          <h2 className="m-0 flex items-center gap-1.5 text-base font-semibold"><Thermometer size={15} className="text-[var(--accent)]" />情绪温度计<HelpTip helpKey="valuation-gauge" label="情绪温度计" />{usingPrev && scoreDay && <span className="tag tag-muted mono ml-auto font-normal">{scoreDay.date.slice(5)}</span>}</h2>
          {scoreDay?.tS == null ? <MissingBlock className="mt-3" reason="还没有算出过温度" action={{ label: '看数据健康', href: '#/system/data' }} /> : <>
            <GaugeMeter value={scoreDay.tS} prev={usingPrev ? null : data.prev?.tS ?? null} color={zone?.color ?? 'var(--ink-2)'} marks={[20, 35, 70, 80]}
              zones={[
                { from: 0, to: 20, color: 'var(--t-cold-2)' }, { from: 20, to: 35, color: 'var(--t-cold-1)' },
                { from: 35, to: 70, color: 'var(--t-neutral)' }, { from: 70, to: 80, color: 'var(--t-hot-1)' },
                { from: 80, to: 100, color: 'var(--t-hot-2)' },
              ]}
            />
          </>}
        </section>

        <section className="panel flex min-w-0 flex-col gap-2 p-4" aria-label="宏观估值与股债利差" data-ux-block="valuation-erp">
          <h2 className="m-0 flex items-center gap-1.5 text-base font-semibold"><TrendingUp size={15} className="text-[var(--accent)]" />宏观估值与股债利差<HelpTip helpKey="valuation-erp" label="宏观估值与股债利差" /></h2>
          {valuationMissing ? <MissingBlock reason={`估值水位暂缺${data.positionBlocked?.missing?.length ? `（缺${data.positionBlocked.missing.join('、')}）` : ''}`} action={{ label: '看股债利差历史', onClick: () => setSection('history') }} /> : <>
            <div className="flex flex-wrap items-baseline justify-between gap-2 text-xs">
              <span className="muted">估值水位 V{valuationMode !== 'neutral' && '（越低越便宜）'}</span>
              <span className="text-xl font-semibold tabular-nums" style={{ color: tierColor }}>{fmt(d.v, 0)}</span>
            </div>
            <p className="muted m-0 text-xs">
              {modelERP ? <>依据 <Term k="erp">股债利差</Term> {vWindow}分位 {fmt(modelERP.percentile, 1, '%')}</>
                : valuationMode === 'neutral' ? '模型关闭估值过滤'
                  : `依据 ${vWindow}${VALUATION_ANCHORS[valuationMode]}`}
            </p>
            <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--line)] pt-2 text-xs">
              <span className="muted">近 60 日股债利差</span>
              <button type="button" className="btn btn-ghost h-7" title="在“历史”标签看股债利差的完整历史" onClick={() => setSection('history')}>
                股债性价比 {fmt(d.erp === null ? null : d.erp * 100, 2, '%')}<ChevronRight size={13} />
              </button>
            </div>
            {erpPreview ? <EChart option={erpPreview} height={85} /> : <MissingBlock reason="近 60 日利差不连续，暂不画走势" action={{ label: '看完整历史', onClick: () => setSection('history') }} />}
            <p className="muted m-0 text-xs">{valuationMode === 'neutral' ? '估值档固定为合理' : `≤${p.cheapBelow} 便宜 · ≥${p.expensiveAbove} 偏贵`}</p>
          </>}
        </section>
      </div>

      <section className="panel overflow-hidden" aria-label="四维市场体检" data-ux-block="valuation-dims">
        <div className="panel-head border-b border-[var(--line)]">
          <h2 className="m-0 text-base font-semibold">四维市场体检</h2>
          <HelpTip helpKey="valuation-dims" label="四维市场体检" />
          {usingPrev && scoreDay && <span className="tag tag-muted mono">{scoreDay.date.slice(5)}</span>}
        </div>
        {dimList.length === 0 ? <MissingBlock className="m-3" reason={temperatureLacking} action={null} /> : <div className="grid grid-cols-2 gap-px bg-[var(--line)] md:grid-cols-4">
          {dimList.map(x => {
            const z = zoneOf(x.score)
            const lacking = x.enabled && x.score === null
            return <div key={x.name} className="min-w-0 bg-[var(--panel)] p-3" title={x.hint}>
              <div className="flex flex-wrap items-baseline justify-between gap-1 text-xs">
                <strong>{x.name}</strong>{lacking ? <MissingValue reason={lackingSentence(lackingInputs(data.inputs, DIM_INPUT_ROLES[x.code] ?? []), '这个维度今天还没算出来')} /> : <span className="tabular-nums" style={{ color: x.enabled ? z?.color : 'var(--ink-2)' }}>{x.enabled && x.score != null ? `${x.score.toFixed(0)}°` : '未计权'}</span>}
              </div>

              <div className="my-1.5 h-1 overflow-hidden rounded bg-[var(--bg-elevated)]" aria-hidden>
                <div className="h-full rounded" style={{ width: `${x.enabled ? x.score ?? 0 : 0}%`, background: z?.color ?? 'var(--line-strong)' }} />
              </div>
              {!lacking && <div className="muted text-xs tabular-nums">{x.raw}</div>}
            </div>
          })}
        </div>}
      </section>

      <div className="space-y-3">
        <div className="tabs-bar overflow-x-auto" role="tablist" aria-label="市场研究模块" onKeyDown={(event) => {
          const current = overviewTabs.findIndex(tab => tab.key === section)
          const last = overviewTabs.length - 1
          const next = event.key === 'ArrowRight' ? (current + 1) % overviewTabs.length : event.key === 'ArrowLeft' ? (current + last) % overviewTabs.length
            : event.key === 'Home' ? 0 : event.key === 'End' ? last : -1
          if (next < 0) return
          event.preventDefault()
          const tab = overviewTabs[next]
          setSection(tab.key)
          document.getElementById(`overview-tab-${tab.key}`)?.focus()
        }}>
          {overviewTabs.map(tab => <button key={tab.key} type="button" role="tab" aria-selected={section === tab.key} tabIndex={section === tab.key ? 0 : -1}
            id={`overview-tab-${tab.key}`} aria-controls={`overview-panel-${tab.key}`} className={`tab-btn shrink-0 ${section === tab.key ? 'on' : ''}`}
            onClick={() => setSection(tab.key)}>{tab.label}</button>)}
        </div>
        <div id={`overview-panel-${section}`} className="min-w-0 space-y-3" role="tabpanel" aria-labelledby={`overview-tab-${section}`}>
          {section === 'market' && <>
            {/* 多宽基估值雷达 */}
            <section className="panel overflow-hidden" aria-label="主流宽基指数估值比价表" data-ux-block="valuation-radar">
              <div className="panel-head border-b border-[var(--line)]">
                <Compass className="h-4 w-4 shrink-0 text-[var(--accent)]" />
                <strong className="text-sm font-semibold">主流宽基指数估值比价表</strong>
                <HelpTip helpKey="valuation-radar" label="主流宽基指数估值比价表" />
                {radar?.stale && <span className="text-xs text-[var(--ink-2)]" role="status">部分数据来自历史缓存或备用行情</span>}
                <button className="btn btn-ghost ml-auto" disabled={radarBusy} onClick={() => loadRadar(true)}>
                  <RefreshCw className={`h-3.5 w-3.5 ${radarBusy ? 'animate-spin' : ''}`} />
                  刷新
                </button>
              </div>

              {hs300Radar?.tier && d.tier && d.tier !== hs300Radar.tier && <p className="muted m-0 border-b border-[var(--line)] px-4 py-2 text-xs">
                <HoverTip tip={`模型档按${valuationMode === 'neutral' ? '估值过滤关闭' : `上一交易日的${VALUATION_ANCHORS[valuationMode]}`}划分；本表按 PE 10 年分位划档，口径不同`}>沪深300：模型「{TIER_SHORT[d.tier] ?? d.tier}」· 本表「{TIER_SHORT[hs300Radar.tier]}」</HoverTip>
              </p>}
              {radarError && <div className="px-4 py-3" role="alert">
                <span className="error">估值雷达加载失败，{radarError}</span>
                <button type="button" className="btn ml-2" disabled={radarBusy} onClick={() => loadRadar()}>重试</button>
              </div>}
              {radar && isInsufficient(radar) ? (
                <div className="grid gap-1.5 p-3">
                  <InsufficientState compact title="宽基估值暂时比不了"
                    missing={radar.reason}
                    impact="看不到大盘、中小盘、红利、科创谁更便宜"
                    remedy="中证官网时好时坏，系统会自动重试；也可以现在重新获取一次"
                    eta="通常几十秒"
                    action={{ label: radarBusy ? '正在获取…' : '重新获取', onClick: () => { void loadRadar(true) }, disabled: radarBusy }} />
                </div>
              ) : radar ? (
                <>
                  {radarOption && (
                    <div className="border-b border-[var(--line)] bg-[var(--bg-subtle)]/40 px-4 pt-3 pb-2">
                      <EChart option={radarOption} height={240} onReady={bindRadarClick} />
                    </div>
                  )}
                  <div className="table-scroll">
                    <table className="table static">
                      <thead>
                        <tr>
                          <th>宽基指数</th>
                          <th>风格定位</th>
                          <th className="num">最新点位</th>
                          <th className="num">市盈率 PE</th>
                          <th className="num">PE 10 年分位</th>
                          <th className="num">近20日 / 60日 / 1年涨跌</th>
                          <th>估值档（按 PE 10 年分位）</th>
                        </tr>
                      </thead>
                      <tbody>
                        {radarRows.ready.map((x) => {
                          const pct10 = x.pePct10Y
                          const lag = radarLagDate(x, radar.items, radar.expected)
                          const pctColor = (v: Num) =>
                            v === null ? 'var(--ink-2)' : v <= 30 ? 'var(--t-cold-2)' : v >= 70 ? 'var(--t-hot-2)' : 'var(--accent)'
                          const pFmt = (v: Num) => (v == null ? '—' : `${v >= 0 ? '+' : ''}${fmtNumber(v * 100,1)}%`)
                          const direction = (v: Num) => v == null ? 'muted' : v >= 0 ? 'up' : 'down'
                          return (
                            <tr key={x.code}>
                              <td className="nowrap">
                                {/* v7-W3：名称点进该指数的看盘页；有对应场内 ETF 的多一个链接（映射来自后端）。 */}
                                <SecName code={x.code} name={x.name} kind="index" layout="stack" className="font-medium text-[var(--ink)]" href={(x as RadarRowETF).watchable ? radarIndexHref(x.code) || undefined : undefined} />
                                {(x as RadarRowETF).etf && <div className="text-[11px] text-[var(--ink-3)]" data-jump="radar-etf">
                                  ETF <SecName code={(x as RadarRowETF).etf!} name={(x as RadarRowETF).etfName} kind="fund" href={quoteHash({ kind: 'fund', code: (x as RadarRowETF).etf! })} />
                                </div>}
                              </td>
                              <td className="nowrap">
                                <span className={`tag ${x.isTR ? 'tag-ok' : 'tag-muted'}`}>{x.style}</span>
                              </td>
                              {x.error ? (
                                <td colSpan={5} className="muted small">暂不可用：{x.error}</td>
                              ) : (
                                <>
                                  <td className="num mono nowrap">
                                    {fmtNumber(x.close,2)}
                                    {lag && <div className="small muted" title="还没取到最新收盘，这是当天的点位">{lag} 收盘</div>}
                                  </td>
                                  <td className="num mono nowrap">
                                    {x.pe !== null ? fmtNumber(x.pe,2) : '—'}
                                    {x.peDegraded && <div className="small muted">成分估算</div>}
                                    {x.peDate && x.peDate !== x.date && <div className="small muted">{x.peDate}</div>}
                                  </td>
                                  <td className="num mono nowrap">
                                    <strong style={{ color: pctColor(pct10) }}>{pct10 !== null ? `${fmtNumber(pct10,0)}%` : '—'}</strong>
                                  </td>
                                  <td className="num mono small nowrap">
                                    <span className={direction(x.ret20d)}>{pFmt(x.ret20d)}</span>
                                    {' / '}
                                    <span className={direction(x.ret60d)}>{pFmt(x.ret60d)}</span>
                                    {' / '}
                                    <span className={direction(x.ret250d)}>{pFmt(x.ret250d)}</span>
                                  </td>
                                  <td className="nowrap">
                                    {x.tier ? (
                                      <span
                                        className="tag"
                                        style={{
                                          color: TIER_COLOR[x.tier] ?? 'var(--ink-2)',
                                          background: `color-mix(in srgb, ${TIER_COLOR[x.tier] ?? 'var(--ink-2)'} 14%, transparent)`,
                                        }}
                                      >
                                        {TIER_SHORT[x.tier] ?? x.tier}
                                      </span>
                                    ) : (
                                      '—'
                                    )}
                                  </td>
                                </>
                              )}
                            </tr>
                          )
                        })}
                      </tbody>
                    </table>
                  </div>
                  {radarRows.missing.length > 0 && <p className="muted m-0 border-t border-[var(--line)] px-4 py-2 text-xs">{radarMissingSentence(radarRows.missing)}，中证官网恢复后自动补上。</p>}
                </>
              ) : (
                !radarError && <div className="empty" data-empty="">{radarBusy ? '正在获取宽基指数估值…' : '点右上角刷新加载估值表'}</div>
              )}
            </section>

            <MarketBreadthPanel data={breadth} error={breadthError} />
          </>}
          {section === 'trend' && <>
            {/* 最近信号动态 */}
            <section className="panel grid grid-cols-1 gap-5 p-5 md:grid-cols-[230px_1fr]">
              <div className="flex flex-col justify-between gap-2 md:border-r md:border-[var(--line)] md:pr-5">
                <div className="flex items-center gap-1.5 text-xs font-semibold text-[var(--ink-2)]">
                  <Radio className="h-3.5 w-3.5 text-[var(--accent)]" />
                  最近择时动态
                </div>
                <div className="flex items-center gap-2.5 py-1">
                  <span className="relative flex h-2.5 w-2.5">
                    <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-[var(--accent)] opacity-60" />
                    <span className="relative inline-flex h-2.5 w-2.5 rounded-full bg-[var(--accent)]" />
                  </span>
                  <span className="text-lg font-semibold tracking-tight text-[var(--ink)]">
                    {PHASE_TEXT[data.phase ?? 'IDLE'] ?? '平稳观望'}
                  </span>
                </div>
                <a href="#/signals" className="inline-flex items-center gap-1 text-xs font-medium text-[var(--accent)] no-underline hover:underline">
                  查看完整历史信号记录
                  <ArrowRight className="h-3.5 w-3.5" />
                </a>
              </div>

              <div className="flex min-w-0 flex-col justify-center gap-2">
                {(data.recentEvents ?? []).length === 0 ? (
                  <span className="text-xs text-[var(--ink-2)]">近期市场平稳，暂无信号变动。</span>
                ) : (
                  (data.recentEvents ?? []).map((e, i) => (
                    <div key={i} className="flex flex-wrap items-center gap-2.5 rounded-lg bg-[var(--bg-subtle)] px-3 py-2 text-xs">
                      <span className="mono shrink-0 text-[var(--ink-2)]">{e.date}</span>
                      <span className={`tag ${e.type === 'BUY_DIP' ? 'tag-cold' : e.type === 'SELL_PEAK' ? 'tag-hot' : 'tag-muted'}`}>
                        {EVENT_TEXT[e.type] ?? e.type}
                        {e.observe ? '（仅观察）' : ''}
                      </span>
                      <span className="min-w-0 flex-1 truncate text-[var(--ink-2)]">{humanizeReason(e.reason)}</span>
                    </div>
                  ))
                )}
              </div>
            </section>

            {/* 近一年趋势图 */}
            {chartOption && (
              <section className="panel overflow-hidden" aria-label="近一年温度与沪深300对照走势" data-ux-block="valuation-trend">
                <div className="panel-head border-b border-[var(--line)]">
                  <strong className="text-sm font-semibold">近一年温度与沪深300对照走势</strong>
                  <HelpTip helpKey="valuation-trend" label="近一年温度与沪深300对照走势" />
                </div>
                <div className="p-3">
                  <EChart option={chartOption} height={310} />
                </div>
              </section>
            )}

            {/* 本地行业与主题 ETF 温度冷热榜 */}
            {sectors && (isInsufficient(sectors) || sectors.items.length > 0) && (
              <section className="panel overflow-hidden" aria-label="行业与主题 ETF 温度榜" data-ux-block="sector-etf-temp">
                <div className="panel-head flex-wrap border-b border-[var(--line)]">
                  <Flame className="h-4 w-4 shrink-0 text-[var(--accent)]" />
                  <strong className="text-sm font-semibold">行业与主题 ETF 温度榜</strong>
                  <HelpTip helpKey="sector-etf-temp" label="行业与主题 ETF 温度榜" />
                  {sectors.asOf && <span className="ml-auto mono text-xs text-[var(--ink-3)]">截至 {sectors.asOf}</span>}
                </div>
                {isInsufficient(sectors) ? <div className="grid gap-1.5 p-3">
                  <InsufficientState compact title="行业 ETF 样本不足，排不出冷热"
                    missing={sectors.reason}
                    impact="看不到哪些行业处在低位、哪些已经过热"
                    remedy={`${backfill.remedy.replace('个股日线', '日线')}（回填会一并拉取场内 ETF）`}
                    eta={backfill.eta}
                    action={backfill.action}
                    secondary={{ label: '查看同步进度', href: '#/data' }} />
                  {backfill.notice && <p className="muted m-0 text-xs" role="status">{backfill.notice}</p>}
                </div> : <div className="table-scroll">
                  <table className="table">
                    <thead>
                      <tr>
                        <th>行业 / 主题 ETF</th>
                        <th>赛道分类</th>
                        <th className="num">最新价</th>
                        <th>板块温度（0°~100°）</th>
                        <th className="num">近5日</th>
                        <th className="num">近20日</th>
                        <th className="num">近60日</th>
                        <th className="num">相对年线(MA200)</th>
                      </tr>
                    </thead>
                    <tbody>
                      {sectors.items.map((etf) => {
                        const tColor =
                          etf.status === 'cold'
                            ? 'var(--t-cold-2)'
                            : etf.status === 'cool'
                              ? 'var(--t-cold-1)'
                              : etf.status === 'hot'
                                ? 'var(--t-hot-2)'
                                : 'var(--accent)'
                        const sLabel =
                          etf.status === 'cold' ? '冰点低迷' : etf.status === 'cool' ? '低温蓄势' : etf.status === 'hot' ? '短期过热' : '趋势活跃'
                        const rFmt = (v: Num) =>
                          v === null ? '—' : <span className={v > 0 ? 'up' : v < 0 ? 'down' : ''}>{`${v > 0 ? '+' : ''}${fmtNumber(v * 100,1)}%`}</span>
                        return (
                          <tr
                            key={etf.code}
                            className="cursor-pointer"
                            onClick={() => {
                              location.hash = `#/quote/fund/${etf.code}`
                            }}
                          >
                            <td className="nowrap">
                              <span className="font-medium text-[var(--ink)]">{etf.name}</span>
                              <span className="ml-2 mono text-xs text-[var(--accent)]">{etf.code}</span>
                            </td>
                            <td className="nowrap">
                              <span className="tag tag-muted">{etf.category}</span>
                            </td>
                            <td className="num mono nowrap">{fmtNumber(etf.close,3)}</td>
                            <td className="nowrap">
                              <div className="flex items-center gap-2.5">
                                <div className="h-2 w-24 overflow-hidden rounded-full bg-[var(--bg-subtle)]">
                                  <div className="h-full rounded-full" style={{ width: `${Math.min(100, Math.max(2, etf.temp))}%`, background: tColor }} />
                                </div>
                                <strong className="mono text-xs" style={{ color: tColor }}>
                                  {fmtNumber(etf.temp,0)}°
                                </strong>
                                <span className="text-[11px]" style={{ color: tColor }}>
                                  {sLabel}
                                </span>
                              </div>
                            </td>
                            <td className="num mono small nowrap">{rFmt(etf.ret5d)}</td>
                            <td className="num mono small nowrap">{rFmt(etf.ret20d)}</td>
                            <td className="num mono small nowrap">{rFmt(etf.ret60d)}</td>
                            <td className="num mono small nowrap">{rFmt(etf.distMa200)}</td>
                          </tr>
                        )
                      })}
                    </tbody>
                  </table>
                </div>}
              </section>
            )}

          </>}
          {section === 'history' && <Suspense fallback={<SpinnerBlock label="正在加载历史图表" />}><HistoryCharts modelERP={modelERP} /></Suspense>}
          {section === 'brief' && <ResearchBrief key={`${route.date}:${route.revision}`} initialDate={route.date} />}
          {section === 'model' && <section className="panel overflow-hidden">
            <div className="panel-head"><strong>生效模型</strong><span className="muted text-xs">{data.paramsName || '默认校准方案'}</span></div>
            <div className="grid grid-cols-1 gap-3 border-t border-[var(--line)] p-5 lg:grid-cols-3">
              <div className="rounded-xl border border-[var(--line)] bg-[var(--bg-subtle)] p-4 text-xs text-[var(--ink-2)]">
                <div className="font-semibold text-[var(--ink)]">宏观参考指标 · 股债性价比</div>
                <div className="mt-2 rounded-lg border border-[var(--line)] bg-[var(--panel)] px-3 py-2 mono">
                  <div>ERP = 1/PE(T-1) − Y10(T-1)</div>
                  {data.raw?.peDegraded && data.raw.pe != null && (
                    <div className="mt-1">当日成分估算 PE {fmtNumber(data.raw.pe,2)}</div>
                  )}
                  {!data.raw?.peDegraded && data.raw?.pe != null && data.raw?.bondY10 != null && (
                    <div className="mt-1 text-[var(--ink)]">
                      = 1/{fmtNumber(data.raw.pe,2)} − {fmtNumber(data.raw.bondY10,2)}% ={' '}
                      <strong className="text-[var(--accent)]">{fmt(d.erp === null ? null : d.erp * 100, 2, '%')}</strong>
                    </div>
                  )}
                </div>
                <div className="mt-2">
                  估值参考锚为 {VALUATION_ANCHORS[valuationMode]}{valuationMode !== 'neutral' && `（近 ${String(p.valuationWindow ?? 2520)} 个有效样本）`}，<strong className="mono">V = {d.v != null ? fmt(d.v) : <MissingValue reason={valuationLacking} />}</strong>
                </div>
              </div>

              <div className="rounded-xl border border-[var(--line)] bg-[var(--bg-subtle)] p-4 text-xs text-[var(--ink-2)]">
                <div className="font-semibold text-[var(--ink)]">② 择时温度合成</div>
                {d.tS == null || d.tBase == null ? <MissingBlock className="mt-2" reason={modelMissingReason(data.temperatureBlocked?.missing, temperatureLacking)} action={null} /> : <div className="mt-2 space-y-1 mono">
                  <div>加权均分 T_base = <strong className="text-[var(--ink)]">{fmt(d.tBase)}</strong></div>
                  <div>
                    平滑方式：{p.skipTPct ? `直通 EMA(${String(p.emaSpan ?? 3)})` : `二次分位 ${d.tPct != null ? fmt(d.tPct) : '（缺）'} → EMA(${String(p.emaSpan ?? 3)})`}
                  </div>
                  <div>最终温度 T_s = <strong className="text-[var(--accent)]">{d.tS.toFixed(1)}°</strong></div>
                </div>}
              </div>

              <div className="rounded-xl border border-[var(--line)] bg-[var(--bg-subtle)] p-4 text-xs text-[var(--ink-2)]">
                <div className="font-semibold text-[var(--ink)]">③ 分层仓位规则</div>
                <div className="mt-2 leading-relaxed">
                  底仓：便宜 {Math.round(((p.position as Record<string, number> | undefined)?.baseCheap ?? 0.8) * 100)}% / 合理{' '}
                  {Math.round(((p.position as Record<string, number> | undefined)?.baseFair ?? 0.5) * 100)}% / 昂贵{' '}
                  {Math.round(((p.position as Record<string, number> | undefined)?.baseExpensive ?? 0.2) * 100)}%，信号调节步长 ±
                  {Math.round(((p.position as Record<string, number> | undefined)?.step ?? 0.2) * 100)}%
                </div>
                <div className="mt-2 mono text-[11px] text-[var(--ink-3)]">参数指纹：{data.paramsVersion}</div>
              </div>
            </div>
          </section>}
        </div>
      </div>

      <p className="disclaimer">
        指标仅客观反映当前市场在历史中的冷热与估值位置，不构成具体买卖建议。
      </p>
    </div>
  )
}
