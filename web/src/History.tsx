import { fmtNumber, round, signedPct } from './fmt'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { Activity, ArrowDownRight, ArrowUpRight, Flame, Snowflake, TrendingUp } from 'lucide-react'
import { api, type ScoreSeries } from './api'
import EChart, { cssVar, type EChartsOption } from './EChart'
import ERPChart from './ERPChart'
import { useTheme } from './theme'
import { useJobFinished } from './hooks/useJobFinished'
import GlobalMarketHistory from './GlobalMarketHistory'
import StyleCompass from './StyleCompass'
import { EmptyState, ErrorState } from './ui/StateViews'
import { PageHeader } from './ui/PageHeader'
import { Panel } from './ui/Panel'

const RANGES = [
  { key: '1y', label: '1 年', years: 1 },
  { key: '3y', label: '3 年', years: 3 },
  { key: '5y', label: '5 年', years: 5 },
  { key: 'all', label: '全部', years: 0 },
] as const

const DIMS = [
  { key: 't1', label: '资金热度', varName: '--dim-1' },
  { key: 't2', label: '杠杆情绪', varName: '--dim-2' },
  { key: 't3', label: '市场广度', varName: '--t-cold-1' },
  { key: 't4', label: '价格动量', varName: '--dim-4' },
] as const

const OVERLAY_INDICES = [
  { code: '000001', label: '上证指数', color: '#2563eb' },
  { code: '399001', label: '深证成指', color: '#7c3aed' },
  { code: '399006', label: '创业板指', color: '#ea580c' },
  { code: '000688', label: '科创50', color: '#0ea5e9' },
  { code: '000905', label: '中证500', color: '#0891b2' },
  { code: '000852', label: '中证1000', color: '#9333ea' },
  { code: '000985', label: '中证全指(全A)', color: '#ca8a04' },
] as const

type DimKey = (typeof DIMS)[number]['key']

/** 模型口径的股债利差分位（估值页传入，和 ERP 专题的自然年窗口分位并排显示）。 */
export type ModelERP = { percentile: number; window: string; date?: string }

/**
 * “估值与历史”页（#/research/history）。v5 W9：图表正文抽成 HistoryCharts，估值页的“历史”标签直接复用；
 * 这一页在 W11 改为跳转到 #/research/valuation?tab=history 之前照常可用。
 */
export default function History() {
  return (
    <div className="page">
      <PageHeader title="估值与历史" page="history" />
      <HistoryCharts />
    </div>
  )
}

/** 历史图表正文：股债利差历史、沪深300 / 温度 / 估值三图联动、风格罗盘、跨市场走势。不含页面外壳与标题。 */
export function HistoryCharts({ modelERP }: { modelERP?: ModelERP }) {
  const [data, setData] = useState<ScoreSeries | null>(null)
  const [error, setError] = useState('')
  const [range, setRange] = useState<(typeof RANGES)[number]['key']>('5y')
  const [activeDims, setActiveDims] = useState<Record<DimKey, boolean>>({
    t1: false,
    t2: false,
    t3: false,
    t4: false,
  })
  const [activeIndices, setActiveIndices] = useState<string[]>([])
  const [indexCache, setIndexCache] = useState<Record<string, Record<string, number>>>({})
  const [loadingIdx, setLoadingIdx] = useState<string[]>([])
  const { theme } = useTheme()

  const loadScores = useCallback(() => {
    api.scores().then((next) => { setData(next); setError('') }, (e: Error) => setError(e.message))
  }, [])
  useEffect(() => { loadScores() }, [loadScores])
  // WP-5 U3：后台同步结束后重新加载温度历史。
  useJobFinished(loadScores)

  const toggleIndex = (code: string) => {
    setActiveIndices((prev) => {
      const exists = prev.includes(code)
      if (exists) return prev.filter((x) => x !== code)
      if (!indexCache[code]) {
        setLoadingIdx((l) => (l.includes(code) ? l : [...l, code]))
        api
          .indicesHistory([code], '2005-01-01')
          .then((r) => {
            if (r.series[code]) {
              setIndexCache((c) => ({ ...c, [code]: r.series[code] }))
            }
          })
          .finally(() => setLoadingIdx((l) => l.filter((x) => x !== code)))
      }
      return [...prev, code]
    })
  }

  const firstUseful = useMemo(() => {
    if (!data) return 0
    const i = data.series.tS.findIndex((x) => x !== null)
    return i < 0 ? 0 : i
  }, [data])

  const sliceInfo = useMemo(() => {
    if (!data || data.dates.length === 0) return null
    const dates = data.dates.slice(firstUseful)
    const r = RANGES.find((x) => x.key === range)!
    let startIdx = 0
    if (r.years > 0) {
      const d = new Date(dates[dates.length - 1])
      d.setFullYear(d.getFullYear() - r.years)
      const iso = d.toISOString().slice(0, 10)
      const idx = dates.findIndex((x) => x >= iso)
      startIdx = idx < 0 ? 0 : idx
    }
    const closes = data.series.close.slice(firstUseful + startIdx).filter((x): x is number => x !== null)
    const tss = data.series.tS.slice(firstUseful + startIdx).filter((x): x is number => x !== null)
    const vs = data.series.v.slice(firstUseful + startIdx).filter((x): x is number => x !== null)
    const th = data.thresholds

    const cFirst = closes[0] ?? null
    const cLast = closes[closes.length - 1] ?? null
    const cRet = cFirst && cLast ? cLast / cFirst - 1 : null
    const cHigh = closes.length ? Math.max(...closes) : null
    const cLow = closes.length ? Math.min(...closes) : null

    const tsLast = tss[tss.length - 1] ?? null
    const tsAvg = tss.length ? tss.reduce((a, b) => a + b, 0) / tss.length : null
    const coldDays = tss.filter((x) => x <= th.extreme).length
    const hotDays = tss.filter((x) => x >= 100 - th.extreme).length

    const vLast = vs[vs.length - 1] ?? null
    const cheapDays = vs.filter((x) => x <= th.cheap).length
    const expDays = vs.filter((x) => x >= th.expensive).length

    return {
      startValue: dates[startIdx] ?? dates[0],
      fromDate: dates[startIdx] ?? dates[0],
      toDate: dates[dates.length - 1],
      days: dates.length - startIdx,
      cLast,
      cRet,
      cHigh,
      cLow,
      tsLast,
      tsAvg,
      coldPct: tss.length ? coldDays / tss.length : 0,
      hotPct: tss.length ? hotDays / tss.length : 0,
      coldDays,
      hotDays,
      vLast,
      cheapPct: vs.length ? cheapDays / vs.length : 0,
      expPct: vs.length ? expDays / vs.length : 0,
    }
  }, [data, firstUseful, range])

  const option = useMemo<EChartsOption | null>(() => {
    if (!data || data.dates.length === 0 || !sliceInfo) return null
    const ink = cssVar('--ink-2')
    const inkMain = cssVar('--ink')
    const line = cssVar('--chart-grid') || cssVar('--line')
    const accent = cssVar('--accent')
    const cold = cssVar('--t-cold-bg')
    const hot = cssVar('--t-hot-bg')
    const th = data.thresholds
    const dates = data.dates.slice(firstUseful)
    const col = (k: keyof ScoreSeries['series']) => data.series[k].slice(firstUseful)
    const hasOverlay = activeIndices.some((c) => indexCache[c])
    const baseIdx = Math.max(0, dates.findIndex((d) => d >= sliceInfo.startValue))

    // 多指数叠加时以所选区间起点做归一化涨跌幅（%），让不同点位量级的指数可精准同屏对比
    const normSeries = (raw: (number | null)[]) => {
      if (!hasOverlay) return raw
      let base: number | null = null
      for (let i = baseIdx; i < raw.length; i++) {
        if (raw[i] != null && (raw[i] as number) > 0) {
          base = raw[i] as number
          break
        }
      }
      if (!base) return raw
      return raw.map((v) => (v == null ? null : round(((v / base!) - 1) * 100, 2)))
    }

    const hs300Raw = col('close')
    const hs300Data = normSeries(hs300Raw)
    const extraIndexSeries = OVERLAY_INDICES.filter((idx) => activeIndices.includes(idx.code) && indexCache[idx.code]).map((idx) => {
      const mp = indexCache[idx.code]
      const aligned = dates.map((d) => (mp[d] !== undefined ? mp[d] : null))
      return {
        name: idx.label,
        type: 'line' as const,
        xAxisIndex: 0,
        yAxisIndex: 0,
        showSymbol: false,
        connectNulls: true,
        data: normSeries(aligned),
        lineStyle: { width: 1.5, color: idx.color },
        itemStyle: { color: idx.color },
      }
    })

    const grids = [
      { left: 58, right: 24, top: 36, height: '29%' },
      { left: 58, right: 24, top: '42%', height: '24%' },
      { left: 58, right: 24, top: '71%', height: '18%' },
    ]
    const axis = (i: number) => ({
      type: 'category' as const,
      gridIndex: i,
      data: dates,
      boundaryGap: false,
      axisLine: { lineStyle: { color: line } },
      axisLabel: { color: ink, fontSize: 11, show: i === 2 },
      axisTick: { show: i === 2 },
    })
    const yAxis = (i: number, opts: object) => ({
      type: 'value' as const,
      gridIndex: i,
      splitLine: { lineStyle: { color: line, type: 'dashed' } },
      axisLabel: { color: ink, fontSize: 11 },
      ...opts,
    })
    const band = (lo: number, hi: number) => ({
      silent: true,
      data: [
        [{ yAxis: 0, itemStyle: { color: cold } }, { yAxis: lo }],
        [{ yAxis: hi, itemStyle: { color: hot } }, { yAxis: 100 }],
      ],
    })

    return {
      animation: false,
      axisPointer: { link: [{ xAxisIndex: 'all' }] },
      tooltip: {
        trigger: 'axis',
        backgroundColor: cssVar('--tooltip-bg') || cssVar('--panel'),
        borderColor: cssVar('--tooltip-border') || cssVar('--line-strong'),
        borderWidth: 1,
        textStyle: { color: inkMain, fontSize: 12 },
        axisPointer: { type: 'line', lineStyle: { color: cssVar('--line-strong'), type: 'dashed' } },
      },
      legend: { top: 0, right: 24, textStyle: { color: ink, fontSize: 12 }, itemWidth: 14, itemHeight: 3 },
      grid: grids,
      xAxis: [axis(0), axis(1), axis(2)],
      yAxis: [
        yAxis(0, {
          scale: true,
          name: hasOverlay ? '相对涨跌幅 %' : '沪深300',
          nameTextStyle: { color: ink, fontSize: 11 },
          axisLabel: { color: ink, fontSize: 11, formatter: hasOverlay ? (v: number) => `${v > 0 ? '+' : ''}${v}%` : undefined },
        }),
        yAxis(1, { min: 0, max: 100, interval: 20, name: '温度 T_s', nameTextStyle: { color: ink, fontSize: 11 } }),
        yAxis(2, { min: 0, max: 100, interval: 25, name: '估值 V', nameTextStyle: { color: ink, fontSize: 11 } }),
      ],
      dataZoom: [
        { type: 'inside', xAxisIndex: [0, 1, 2], startValue: sliceInfo.startValue },
        {
          type: 'slider',
          xAxisIndex: [0, 1, 2],
          startValue: sliceInfo.startValue,
          bottom: 4,
          height: 18,
          borderColor: cssVar('--line'),
          textStyle: { color: ink },
        },
      ],
      series: [
        {
          name: '沪深300',
          type: 'line',
          xAxisIndex: 0,
          yAxisIndex: 0,
          showSymbol: false,
          data: hs300Data,
          lineStyle: { width: 1.8, color: inkMain },
          itemStyle: { color: inkMain },
          areaStyle: hasOverlay
            ? undefined
            : { color: inkMain, opacity: theme === 'dark' ? 0.07 : 0.06 },
        },
        ...extraIndexSeries,
        {
          name: '择时温度 T_s',
          type: 'line',
          xAxisIndex: 1,
          yAxisIndex: 1,
          showSymbol: false,
          data: col('tS'),
          lineStyle: { width: 2, color: accent },
          itemStyle: { color: accent },
          markArea: band(th.extreme, 100 - th.extreme),
        },
        ...DIMS.filter((d) => activeDims[d.key]).map((d) => ({
          name: d.label,
          type: 'line' as const,
          xAxisIndex: 1,
          yAxisIndex: 1,
          showSymbol: false,
          data: col(d.key),
          lineStyle: { width: 1.2, color: cssVar(d.varName), opacity: 0.85 },
          itemStyle: { color: cssVar(d.varName) },
        })),
        {
          name: '估值 V',
          type: 'line',
          xAxisIndex: 2,
          yAxisIndex: 2,
          showSymbol: false,
          data: col('v'),
          lineStyle: { width: 1.8, color: cssVar('--t-hot-1') },
          itemStyle: { color: cssVar('--t-hot-1') },
          markArea: band(th.cheap, th.expensive),
          markLine: {
            silent: true,
            symbol: 'none',
            label: { color: ink, fontSize: 10, position: 'insideEndTop' },
            lineStyle: { type: 'dashed', width: 1, opacity: 0.65 },
            data: [
              { yAxis: th.cheap, lineStyle: { color: cssVar('--t-cold-2') }, label: { formatter: `便宜 ≤${th.cheap}` } },
              { yAxis: th.expensive, lineStyle: { color: cssVar('--t-hot-2') }, label: { formatter: `昂贵 ≥${th.expensive}` } },
            ],
          },
        },
      ],
    }
  }, [data, firstUseful, sliceInfo, activeDims, activeIndices, indexCache, theme])

  const toggleDim = (k: DimKey) => setActiveDims((prev) => ({ ...prev, [k]: !prev[k] }))

  const rangeSeg = (
    <div className="seg" role="group" aria-label="时间范围">
      {RANGES.map((r) => (
        <button key={r.key} type="button" className={r.key === range ? 'on' : ''} aria-pressed={r.key === range} onClick={() => setRange(r.key)}>
          {r.label}
        </button>
      ))}
    </div>
  )

  return (
    <div className="grid min-w-0 gap-3" data-ux-block="valuation-history">
      <ERPChart modelERP={modelERP} />

      {error && <ErrorState title="温度与估值走势读取失败" error={error} onRetry={loadScores} />}

      {/* 区间动态 KPI 概览条 */}
      {sliceInfo && (
        <div className="grid grid-cols-2 gap-3.5 xl:grid-cols-4">
          <div className="panel p-4">
            <div className="flex items-center justify-between text-xs text-[var(--ink-2)]">
              <span>沪深300 区间表现</span>
              <TrendingUp className="h-3.5 w-3.5 text-[var(--ink-3)]" />
            </div>
            <div className="mt-1.5 flex items-baseline gap-2">
              <span className="text-2xl font-bold tracking-tight mono">
                {sliceInfo.cLast?.toLocaleString('zh-CN', { maximumFractionDigits: 1 }) ?? '—'}
              </span>
              {sliceInfo.cRet !== null && (
                <span className={`inline-flex items-center text-xs font-semibold mono ${sliceInfo.cRet >= 0 ? 'up' : 'down'}`}>
                  {sliceInfo.cRet >= 0 ? <ArrowUpRight className="h-3.5 w-3.5" /> : <ArrowDownRight className="h-3.5 w-3.5" />}
                  {signedPct(sliceInfo.cRet)}
                </span>
              )}
            </div>
            <div className="mt-1 text-xs text-[var(--ink-3)] mono">
              区间 {fmtNumber(sliceInfo.cLow,0)} ~ {fmtNumber(sliceInfo.cHigh,0)}
            </div>
          </div>

          <div className="panel p-4">
            <div className="flex items-center justify-between text-xs text-[var(--ink-2)]">
              <span title="0–100：越低市场越冷清，越高越过热">择时温度 T_s</span>
              <Activity className="h-3.5 w-3.5 text-[var(--accent)]" />
            </div>
            <div className="mt-1.5 flex items-baseline gap-2">
              <span className="text-2xl font-bold tracking-tight mono text-[var(--accent)]">
                {sliceInfo.tsLast !== null ? fmtNumber(sliceInfo.tsLast,1) : '—'}
              </span>
              <span className="text-xs text-[var(--ink-2)] mono">
                均值 {sliceInfo.tsAvg !== null ? fmtNumber(sliceInfo.tsAvg,1) : '—'}
              </span>
            </div>
            <div className="mt-1 flex items-center gap-3 text-xs mono">
              <span className="inline-flex items-center gap-1 text-[var(--t-cold-2)]">
                <Snowflake className="h-3 w-3" />
                冰点 {fmtNumber(sliceInfo.coldPct * 100,0)}% ({sliceInfo.coldDays}日)
              </span>
              <span className="inline-flex items-center gap-1 text-[var(--t-hot-2)]">
                <Flame className="h-3 w-3" />
                过热 {fmtNumber(sliceInfo.hotPct * 100,0)}% ({sliceInfo.hotDays}日)
              </span>
            </div>
          </div>

          <div className="panel p-4">
            <div className="flex items-center justify-between text-xs text-[var(--ink-2)]">
              <span>估值背景 V</span>
              <span className="text-[11px] text-[var(--ink-3)]">近 10 年分位</span>
            </div>
            <div className="mt-1.5 flex items-baseline gap-2">
              <span className="text-2xl font-bold tracking-tight mono text-[var(--t-hot-1)]">
                {sliceInfo.vLast !== null ? fmtNumber(sliceInfo.vLast,1) : '—'}
              </span>
            </div>
            <div className="mt-1 flex items-center gap-3 text-xs text-[var(--ink-2)] mono">
              <span>便宜区 {fmtNumber(sliceInfo.cheapPct * 100,0)}%</span>
              <span>·</span>
              <span>昂贵区 {fmtNumber(sliceInfo.expPct * 100,0)}%</span>
            </div>
          </div>

          <div className="panel p-4">
            <div className="text-xs text-[var(--ink-2)]">统计窗口</div>
            <div className="mt-1.5 text-lg font-semibold tracking-tight mono">
              {sliceInfo.days.toLocaleString()} <span className="text-xs font-normal text-[var(--ink-2)]">个交易日</span>
            </div>
            <div className="mt-1 text-xs text-[var(--ink-3)] mono">
              {sliceInfo.fromDate} ~ {sliceInfo.toDate}
            </div>
          </div>
        </div>
      )}

      {/* 图表主卡 + 多指数叠加 + 维度叠加胶囊 */}
      <Panel title="沪深300 · 温度 · 估值" helpKey="history-chart" actions={rangeSeg} data-ux-block="history-chart">
        <div className="flex flex-col gap-2.5 border-b border-[var(--line)] px-4 py-2.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-xs font-medium text-[var(--ink-2)]">叠加主要指数：</span>
              <span className="inline-flex items-center gap-1.5 rounded-full border border-[var(--line-strong)] bg-[var(--panel-2)] px-2.5 py-1 text-xs font-semibold text-[var(--ink)]">
                <span className="h-2 w-2 rounded-full bg-[var(--ink)]" />
                沪深300（基准）
              </span>
              {OVERLAY_INDICES.map((idx) => {
                const on = activeIndices.includes(idx.code)
                const loading = loadingIdx.includes(idx.code)
                return (
                  <button
                    key={idx.code}
                    type="button"
                    aria-pressed={on}
                    onClick={() => toggleIndex(idx.code)}
                    className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs font-medium transition-colors ${
                      on
                        ? 'border-[var(--accent)] bg-[var(--accent-soft)] text-[var(--ink)]'
                        : 'border-[var(--line)] bg-transparent text-[var(--ink-2)] hover:border-[var(--line-strong)] hover:text-[var(--ink)]'
                    }`}
                  >
                    <span className="h-2 w-2 rounded-full" style={{ background: idx.color, opacity: on ? 1 : 0.45 }} />
                    {idx.label}
                    {loading && <span className="text-[11px] text-[var(--ink-3)]">…</span>}
                  </button>
                )
              })}
            </div>
            {activeIndices.length > 0 && (
              <span className="text-[11px] text-[var(--accent)]">按区间起点归一化 %</span>
            )}
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-xs font-medium text-[var(--ink-2)]">叠加温度子维度：</span>
              {DIMS.map((d) => {
                const on = activeDims[d.key]
                const hasData = !!data && data.series[d.key].some((v) => v !== null)
                return (
                  <button
                    key={d.key}
                    type="button"
                    aria-pressed={on}
                    disabled={!hasData}
                    title={hasData ? `叠加/隐藏${d.label}历史曲线` : '当前数据集中该维度暂无历史序列'}
                    onClick={() => toggleDim(d.key)}
                    className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs font-medium transition-colors ${
                      !hasData
                        ? 'cursor-not-allowed border-[var(--line)] opacity-45'
                        : on
                          ? 'border-[var(--accent)] bg-[var(--accent-soft)] text-[var(--ink)]'
                          : 'border-[var(--line)] bg-transparent text-[var(--ink-2)] hover:border-[var(--line-strong)] hover:text-[var(--ink)]'
                    }`}
                  >
                    <span
                      className="h-2 w-2 rounded-full"
                      style={{ background: `var(${d.varName})`, opacity: on ? 1 : 0.4 }}
                    />
                    {d.label}
                    {!hasData && <span className="text-[11px] text-[var(--ink-3)]">(无数据)</span>}
                  </button>
                )
              })}
            </div>
          </div>
        </div>

        <div className="p-3">
          {option ? (
            <EChart option={option} height={600} />
          ) : (
            data && <EmptyState title="还没有温度历史" hint="同步核心指标后自动生成。" action={{ label: '去数据同步', href: '#/data' }} />
          )}
        </div>
      </Panel>

      <StyleCompass />

      <GlobalMarketHistory from={sliceInfo?.fromDate ?? '2021-01-01'} hs300={Object.fromEntries((data?.dates ?? []).flatMap((date, index) => {
        const close = data?.series.close[index]
        return close == null ? [] : [[date, close]]
      }))} />
    </div>
  )
}
