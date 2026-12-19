// V10 底部页签“估值”：历史 PE / PB 分位通道（从旧看盘页迁来，口径不变）。
// 分位按所选窗口（近 3 年 / 近 5 年 / 全历史）计算，与图表可见区间无关；可选“跟随 K 线”联动日 K 的缩放与十字光标。
import { useMemo } from 'react'
import type { SecuritySeries } from '../../../api'
import EChart, { type EChartsOption } from '../../../EChart'
import { fmtNumber } from '../../../fmt'
import { useChartTheme } from '../../../hooks/useChartTheme'
import type { echarts } from '../../../echarts'
import { pageHref } from '../../../navigationModel'
import { MissingBlock } from '../../../ui/StateViews'
import { hashHref } from '../../../ui/stateViewsModel'

export type ValTab = 'pe' | 'pb' | 'both'
export type ValWin = '3y' | '5y' | 'all'

/** 最新值分位以及 20% / 50% / 80% 历史分位带阈值（样本少于 20 个返回 null）。 */
function percentileBands(xs: (number | null)[]) {
  const idx = xs.map((x, i) => (x !== null && x > 0 ? i : -1)).filter((i) => i >= 0)
  if (idx.length < 20) return null
  const vals = idx.map((i) => xs[i] as number)
  const last = vals[vals.length - 1]
  const below = vals.filter((v) => v < last).length
  const equal = vals.filter((v) => v === last).length
  const sorted = [...vals].sort((a, b) => a - b)
  const q = (p: number) => sorted[Math.min(sorted.length - 1, Math.max(0, Math.floor((sorted.length - 1) * p)))]
  return { last, pct: ((below + 0.5 * equal) / vals.length) * 100, n: vals.length, from: idx[0], p20: q(0.2), p50: q(0.5), p80: q(0.8) }
}

export type ValuationModel = NonNullable<ReturnType<typeof useValuationModel>>

/** 估值通道模型（在页面层计算，便于把可见区间联动交给日 K）。没有估值数据返回 null。 */
export function useValuationModel(data: SecuritySeries | null, valTab: ValTab, valWin: ValWin) {
  const chartTheme = useChartTheme()
  return useMemo(() => {
    if (!data?.peTtm && !data?.pb) return null
    const winBars = valWin === '3y' ? 756 : valWin === '5y' ? 1260 : data.dates.length
    const startCut = Math.max(0, data.dates.length - winBars)
    const pe = percentileBands((data.peTtm ?? []).slice(startCut))
    const pb = percentileBands((data.pb ?? []).slice(startCut))
    if (!pe && !pb) return null
    const ink = chartTheme.css('--ink-2')
    const inkMain = chartTheme.css('--ink')
    const line = chartTheme.css('--chart-grid') || chartTheme.css('--line')
    const cold = chartTheme.css('--t-cold-2'), hot = chartTheme.css('--t-hot-2')
    const coldBg = chartTheme.css('--t-cold-bg'), hotBg = chartTheme.css('--t-hot-bg')
    const absFrom = startCut + Math.min(pe?.from ?? Infinity, pb?.from ?? Infinity)
    const dates = data.dates.slice(absFrom)
    const peSeries = (data.peTtm ?? []).slice(absFrom).map((x) => (x !== null && x > 0 ? x : null))
    const pbSeries = (data.pb ?? []).slice(absFrom)
    let lastMv: number | null = null
    const mv = data.totalMv ?? []
    for (let i = mv.length - 1; i >= 0; i--) if (mv[i] != null && (mv[i] as number) > 0) { lastMv = mv[i] as number; break }
    const effectiveTab: ValTab = valTab === 'pe' && !pe ? 'pb' : valTab === 'pb' && !pb ? 'pe' : valTab
    const tooltip = {
      trigger: 'axis' as const,
      backgroundColor: chartTheme.css('--tooltip-bg') || chartTheme.css('--panel'),
      borderColor: chartTheme.css('--tooltip-border') || chartTheme.css('--line-strong'),
      borderWidth: 1,
      textStyle: { color: inkMain, fontSize: 12 },
      valueFormatter: (v: unknown) => (typeof v === 'number' ? fmtNumber(v, 2) : ''),
    }
    const xAxis = { type: 'category' as const, data: dates, boundaryGap: false, axisLine: { lineStyle: { color: line } }, axisTick: { show: false }, axisLabel: { color: ink, fontSize: 11 } }
    const dataZoom = [{ type: 'inside' as const }, { type: 'slider' as const, height: 16, bottom: 4, borderColor: chartTheme.css('--line'), textStyle: { color: ink } }]
    let option: EChartsOption
    if (effectiveTab === 'both') {
      option = {
        animation: false, tooltip, legend: { top: 0, left: 0, textStyle: { color: ink, fontSize: 12 }, itemWidth: 14, itemHeight: 3 },
        grid: { left: 48, right: 48, top: 26, bottom: 36 }, xAxis, dataZoom,
        yAxis: [
          { type: 'value', scale: true, splitLine: { lineStyle: { color: line, type: 'dashed' } }, axisLabel: { color: ink, fontSize: 11 } },
          { type: 'value', scale: true, splitLine: { show: false }, axisLabel: { color: ink, fontSize: 11 } },
        ],
        series: [
          { name: 'PE(TTM)（左轴）', type: 'line', data: peSeries, showSymbol: false, connectNulls: false, lineStyle: { width: 1.8, color: chartTheme.css('--accent') }, itemStyle: { color: chartTheme.css('--accent') } },
          { name: 'PB（右轴）', type: 'line', yAxisIndex: 1, data: pbSeries, showSymbol: false, lineStyle: { width: 1.5, color: chartTheme.css('--t-hot-1') }, itemStyle: { color: chartTheme.css('--t-hot-1') } },
        ],
      }
    } else {
      const isPe = effectiveTab === 'pe'
      const b = (isPe ? pe : pb)!
      const c = isPe ? chartTheme.css('--accent') : chartTheme.css('--t-hot-1')
      option = {
        animation: false, tooltip, legend: { top: 0, left: 0, textStyle: { color: ink, fontSize: 12 }, itemWidth: 14, itemHeight: 3 },
        grid: { left: 48, right: 20, top: 26, bottom: 36 }, xAxis, dataZoom,
        yAxis: { type: 'value', scale: true, splitLine: { lineStyle: { color: line, type: 'dashed' } }, axisLabel: { color: ink, fontSize: 11 } },
        series: [{
          name: isPe ? 'PE(TTM)' : '市净率 PB', type: 'line', data: isPe ? peSeries : pbSeries, showSymbol: false, connectNulls: false,
          lineStyle: { width: 2, color: c }, itemStyle: { color: c },
          markLine: {
            silent: true, symbol: 'none', lineStyle: { type: 'dashed', width: 1.1 }, label: { fontSize: 10.5, position: 'insideEndTop' },
            data: [
              { yAxis: b.p20, lineStyle: { color: cold }, label: { formatter: `20% 低估 ${fmtNumber(b.p20, 2)}`, color: cold } },
              { yAxis: b.p50, lineStyle: { color: ink }, label: { formatter: `50% 中位 ${fmtNumber(b.p50, 2)}`, color: ink } },
              { yAxis: b.p80, lineStyle: { color: hot }, label: { formatter: `80% 高估 ${fmtNumber(b.p80, 2)}`, color: hot } },
            ],
          },
          markArea: { silent: true, data: [[{ yAxis: 0, itemStyle: { color: coldBg } }, { yAxis: b.p20 }], [{ yAxis: b.p80, itemStyle: { color: hotBg } }, { yAxis: Math.max(b.p80 * 1.4, b.last * 1.1) }]] },
        }],
      }
    }
    return { pe, pb, lastMv, option, effectiveTab, from: data.dates[absFrom], dates }
  }, [data, valTab, valWin, chartTheme])
}

const zone = (pct: number) => (pct <= 25 ? ['tag-cold', '低估机会区'] : pct >= 75 ? ['tag-hot', '高估警戒区'] : ['tag-muted', '合理区间'])

export function ValuationTab({ model, setValTab, valWin, setValWin, follow, setFollow, onChartReady, kind = 'stock' }: {
  model: ValuationModel | null
  setValTab: (t: ValTab) => void
  valWin: ValWin
  setValWin: (w: ValWin) => void
  follow: boolean
  setFollow: (on: boolean) => void
  onChartReady: (chart: echarts.ECharts) => () => void
  /** 证券类别：指数的估值在估值页，缺数据时给那里的入口。 */
  kind?: string
}) {
  if (!model) {
    return kind === 'index' || kind === 'ofund'
      ? <MissingBlock className="m-3" reason={kind === 'index' ? '指数的估值分位在估值页' : '场外基金没有估值分位'} action={kind === 'index' ? { label: '去估值页', href: hashHref(pageHref('valuation')) } : null} />
      : <MissingBlock className="m-3" reason="没有历史估值：回填日线扩展数据后才有 PE / PB 分位" action={{ label: '去数据健康补齐', href: hashHref(pageHref('data')) }} />
  }
  const { pe, pb } = model
  const concl = pe
    ? `市盈率 ${fmtNumber(pe.last, 1)}，处于${valWin === '3y' ? '近 3 年' : valWin === '5y' ? '近 5 年' : '全历史'} ${fmtNumber(pe.pct, 0)}% 分位（${zone(pe.pct)[1]}）`
    : pb ? `市净率 ${fmtNumber(pb.last, 2)}，处于 ${fmtNumber(pb.pct, 0)}% 分位（${zone(pb.pct)[1]}）；亏损或没有市盈率` : ''
  return (
    <div>
      <p className="wconcl"><b>{concl}</b>{model.lastMv != null ? ` · 总市值 ${fmtNumber(model.lastMv, 1)} 亿` : ''} · 样本自 {model.from}</p>
      <div className="wtools">
        <div className="seg">{(['3y', '5y', 'all'] as ValWin[]).map((w) => <button key={w} type="button" className={valWin === w ? 'on' : ''} onClick={() => setValWin(w)}>{w === '3y' ? '近 3 年' : w === '5y' ? '近 5 年' : '全历史'}</button>)}</div>
        <div className="seg">
          {pe && <button type="button" className={model.effectiveTab === 'pe' ? 'on' : ''} onClick={() => setValTab('pe')}>PE 分位通道</button>}
          {pb && <button type="button" className={model.effectiveTab === 'pb' ? 'on' : ''} onClick={() => setValTab('pb')}>PB 分位通道</button>}
          {pe && pb && <button type="button" className={model.effectiveTab === 'both' ? 'on' : ''} onClick={() => setValTab('both')}>PE / PB 双轴</button>}
        </div>
        <label className="flex cursor-pointer items-center gap-1.5 text-xs text-[var(--ink-2)]" title="开启后估值图缩放与十字光标跟随日 K；分时与分钟 K 不联动">
          <input type="checkbox" className="h-3.5 w-3.5 accent-[var(--accent)]" checked={follow} onChange={() => setFollow(!follow)} />跟随日 K
        </label>
        {pe && <span className={`tag ${zone(pe.pct)[0]}`}>PE {fmtNumber(pe.pct, 0)}% 分位 · 机会线 {fmtNumber(pe.p20, 1)} · 警戒线 {fmtNumber(pe.p80, 1)}</span>}
        {pb && <span className={`tag ${zone(pb.pct)[0]}`}>PB {fmtNumber(pb.pct, 0)}% 分位</span>}
      </div>
      <div className="px-2 pb-1"><EChart option={model.option} height={250} onReady={onChartReady} /></div>
    </div>
  )
}
