import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { type CryptoDerivatives, type CryptoDerivativesFlow, type CryptoLiqSummary, type CryptoLiquidation, type CryptoUnavailable, type DerivativesSignal } from '../../api'
import EChart, { type EChartsOption } from '../../EChart'
import { cssVar } from '../../cssVar'
import { useLiveStream } from '../../hooks/useLiveStream'
import { marketPalette, type Market } from '../../marketPalette'
import { pairLabel } from '../../cryptoListModel'
import { venueLabel } from './cryptoVenue'
import { bjAxisLabel, fmtNumber, signedPct } from '../../fmt'
import {
  basisIncomplete, chartTimeLabel, flowCardNote, fmtAnnualPct, fmtCoinQty, fmtFlowRatio, fmtLiqPrice, fmtLiqQty, fmtRatePct, fmtUsdAbbr, insufficientSignals, perpInsightKey, perpInsightSubject, signalTimes,
  liqSideLabel, liqSideTitle, liqSummaryText, liqTimeLabel, liqTotals, signalBadgeLabel, takerSideText, triggeredSignals, type LiqRow,
} from './cryptoPerp'
import { SetCompositeAlertButton } from '../../PriceAlerts'
import { perpAlertPreset } from '../../compositeConditions'
import { ErrorState } from '../../ui/StateViews'
import { HoverTip } from '../../ui/Term'
import { HelpTip } from '../../ui/HelpTip'
import { AIInsightCard } from '../../ui/AIInsight'
import { watchPerp, type PerpState } from './perpRefresh'

const DAYS_OPTIONS = [1, 7, 30]
// 时间轴刻度按北京时间（ECharts 默认跟浏览器时区）；1 天视图只标钟点，多天视图非整日刻度带日期。
const axisTime = (multiDay: boolean) => ({ type: 'time' as const, axisLabel: { fontSize: 10, hideOverlap: true, formatter: (v: number) => bjAxisLabel(v, multiDay) } })
const grid = { left: 48, right: 48, top: 18, bottom: 24 }

// DerivativesBadges：只把 status==='triggered' 的信号渲染成徽标（杠杆过热红 / 冰点蓝），hover 显示 reasons 纯文本。
export function DerivativesBadges({ signals }: { signals: DerivativesSignal[] | undefined | null }) {
  const triggered = triggeredSignals(signals)
  if (triggered.length === 0) return null
  return <>
    {triggered.map((s, i) => {
      const overheat = s.kind === 'overheat'
      const c = overheat ? 'var(--bad)' : 'var(--t-cold-1)' // 杠杆过热红 / 冰点蓝，随主题变量
      return <span key={`${s.kind}:${s.venue}:${i}`} className="inline-flex items-center rounded-full px-2 py-0.5 text-[11px] font-semibold"
        style={{ color: c, backgroundColor: `color-mix(in srgb, ${c} 14%, transparent)` }}
        title={s.reasons.join('；') + '。仅说明拥挤，未验证涨跌。'}>
        {signalBadgeLabel(s.kind)}{s.venue ? ` · ${s.venue === 'okx' ? 'OKX' : '币安'}` : ''}
      </span>
    })}
  </>
}

type LiqEvents = {
  crypto_liquidation: CryptoLiquidation
  crypto_liquidation_summary: CryptoLiqSummary
  crypto_unavailable: CryptoUnavailable
}

function ChartCard({ title, note, empty, footer, children, block, asOf }: {
  title: string; note?: string; empty: boolean; footer?: ReactNode; children?: ReactNode
  /** v8-G5：新增的两块带 data-ux-block 与 data-asof（数据时间，毫秒），供验收脚本核对可见时间。 */
  block?: string; asOf?: number
}) {
  return <div className="rounded-lg border border-[var(--line)] bg-[var(--bg-subtle)] p-2" data-ux-block={block} data-asof={asOf ? String(asOf) : undefined}>
    <div className="mb-1 flex flex-wrap items-baseline gap-x-2 px-1 text-xs">
      <strong className="text-[var(--ink)]">{title}</strong>
      {note && <span className="text-[11px] text-[var(--ink-3)]">{note}</span>}
    </div>
    {empty ? <div className="empty flex items-center justify-center text-xs" style={{ height: 200 }}>暂无数据</div> : children}
    {footer}
  </div>
}

export function Settlement({ symbol, venue, perpVenue, settled }: {
  symbol: string; venue: string; perpVenue?: string; settled: CryptoDerivatives['settled']
}) {
  return <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1 text-xs" role="group" aria-label="最近资金费率结算">
    {perpVenue && venue !== perpVenue && <strong className="text-[var(--warn)]">当前对照{venueLabel(venue)}，主图 {venueLabel(perpVenue)}</strong>}
    <span>{venueLabel(venue)} · {pairLabel(symbol)}</span>
    {settled && Number.isFinite(settled.rate) && Number.isFinite(settled.t) && settled.t > 0
      ? <>
        <strong className="mono">已结算 {signedPct(settled.rate, 4)}</strong>
        <span className="mono text-[var(--ink-2)]">北京时间 {chartTimeLabel(settled.t)}</span>
      </>
      : <span className="text-[var(--ink-2)]">暂无有效结算</span>}
  </div>
}

export function CryptoPerpPanel({ symbol, venue, perpVenue, perpVenues, onVenue, market }: {
  symbol: string; venue: string; perpVenue?: string; perpVenues: string[]; onVenue: (venue: string) => void; market: Market
}) {
  const colors = marketPalette(market)
  const [days, setDays] = useState(7)
  const [{ response, error, pending }, update] = useState<PerpState>({ response: null, error: '', pending: true })
  const [liqRows, setLiqRows] = useState<LiqRow[]>([])
  const [liqUnavailable, setLiqUnavailable] = useState(false)
  const [now, setNow] = useState(() => Date.now())

  // 父级按品种与面板交易所重建，旧请求和强平推送不能带到新合约。
  useEffect(() => watchPerp(symbol, venue, days, update), [symbol, venue, days])

  // 5 分钟合计随时间衰减，低频刷新。
  useVisibilityPoll(() => setNow(Date.now()), 30_000)

  const liqTopic = `crypto:liq:${venue}:${symbol}`
  useLiveStream<LiqEvents>(liqTopic, {
    crypto_liquidation: liq => {
      if (liq.venue !== venue || liq.symbol !== symbol) return
      setLiqRows(prev => [...prev, { kind: 'liq' as const, time: liq.time, side: liq.side, price: liq.price, qty: liq.qty, qtyUsd: liq.qtyUsd }].slice(-50))
    },
    crypto_liquidation_summary: s => {
      if (s.venue !== venue || s.symbol !== symbol) return
      setLiqRows(prev => [...prev, { kind: 'summary' as const, count: s.count, qtyUsd: s.qtyUsd, qtyUsdMissing: s.qtyUsdMissing, from: s.from, to: s.to }].slice(-50))
    },
    crypto_unavailable: u => { if (u.venue === venue) setLiqUnavailable(true) },
  }, async () => ({}))

  const totals = useMemo(() => liqTotals(liqRows, now), [liqRows, now])
  const data = response?.days === days ? response : null
  const funding = useMemo(() => data?.funding ?? [], [data])
  const oi = useMemo(() => data?.oi ?? [], [data])
  const basis = useMemo(() => data?.basis ?? [], [data])
  const lsr = useMemo(() => data?.lsr ?? [], [data])
  const latestFunding = response?.settled
  // v8-G5：主动买卖比、大户持仓多空比。服务端已按 6 小时规则筛过：没有或过期时是空数组，这时整块不出现。
  const flow = data as (CryptoDerivatives & CryptoDerivativesFlow) | null
  const taker = useMemo(() => flow?.taker ?? [], [flow])
  const topPosition = useMemo(() => flow?.topPosition ?? [], [flow])
  const takerNote = flowCardNote('taker', taker)
  const topNote = flowCardNote('topPosition', topPosition)

  const takerOption = useMemo<EChartsOption>(() => ({
    animation: false, grid,
    xAxis: axisTime(days > 1),
    yAxis: { type: 'value', name: '买卖比', scale: true, axisLabel: { fontSize: 10 }, splitLine: { show: true } },
    tooltip: { trigger: 'axis', formatter: (params: unknown) => {
      const arr = params as { value: [number, number] }[]
      const t = arr[0]?.value?.[0]
      const p = taker.find(x => x.t === t)
      if (!p) return ''
      const side = takerSideText(p.ratio)
      let s = `${chartTimeLabel(p.t)}<br/>主动买卖比 ${fmtFlowRatio(p.ratio)}${side ? `（${side}）` : ''}`
      if (p.buyVol != null && p.sellVol != null) s += `<br/>主动买入 ${fmtCoinQty(p.buyVol)} · 主动卖出 ${fmtCoinQty(p.sellVol)}（币数）`
      return s
    } },
    series: [{
      type: 'line', name: '主动买卖比', symbol: 'none', data: taker.map(p => [p.t, p.ratio]),
      markLine: { silent: true, symbol: 'none', label: { show: false }, data: [{ yAxis: 1 }], lineStyle: { type: 'dashed', color: cssVar('--ink-3') } },
    }],
  }), [taker, days])

  const topOption = useMemo<EChartsOption>(() => ({
    animation: false, grid,
    xAxis: axisTime(days > 1),
    yAxis: { type: 'value', name: '多空比', scale: true, axisLabel: { fontSize: 10 }, splitLine: { show: true } },
    tooltip: { trigger: 'axis', formatter: (params: unknown) => {
      const arr = params as { value: [number, number] }[]
      const t = arr[0]?.value?.[0]
      const p = topPosition.find(x => x.t === t)
      if (!p) return ''
      let s = `${chartTimeLabel(p.t)}<br/>大户持仓多空比 ${fmtFlowRatio(p.ratio)}`
      if (p.longPct != null && p.shortPct != null) s += `<br/>多头持仓占比 ${fmtNumber(p.longPct * 100, 1)}% · 空头持仓占比 ${fmtNumber(p.shortPct * 100, 1)}%`
      return s
    } },
    series: [{
      type: 'line', name: '大户持仓多空比', symbol: 'none', data: topPosition.map(p => [p.t, p.ratio]),
      markLine: { silent: true, symbol: 'none', label: { show: false }, data: [{ yAxis: 1 }], lineStyle: { type: 'dashed', color: cssVar('--ink-3') } },
    }],
  }), [topPosition, days])

  const fundingOption = useMemo<EChartsOption>(() => ({
    animation: false, grid,
    xAxis: axisTime(days > 1),
    yAxis: [
      { type: 'value', name: '单期 %', axisLabel: { fontSize: 10, formatter: (v: number) => `${v.toFixed(3)}` }, splitLine: { show: true } },
      { type: 'value', name: '年化 %', axisLabel: { fontSize: 10 }, splitLine: { show: false } },
    ],
    tooltip: { trigger: 'axis', formatter: (params: unknown) => {
      const arr = params as { value: [number, number] }[]
      const t = arr[0]?.value?.[0]
      const p = funding.find(x => x.t === t)
      if (!p) return ''
      return `${chartTimeLabel(p.t)}<br/>单期费率 ${fmtRatePct(p.rate)}<br/>年化 ${fmtAnnualPct(p.annualized)}`
    } },
    series: [
      { type: 'bar', name: '单期费率', data: funding.map(p => ({ value: [p.t, p.rate * 100], itemStyle: { color: p.rate >= 0 ? colors.up : colors.down } })) },
      { type: 'line', name: '年化', yAxisIndex: 1, symbol: 'none', connectNulls: false, data: funding.map(p => [p.t, p.annualized == null ? null : p.annualized * 100]) },
    ],
  }), [funding, colors, days])

  const oiOption = useMemo<EChartsOption>(() => ({
    animation: false, grid,
    xAxis: axisTime(days > 1),
    yAxis: [
      { type: 'value', name: '持仓 USD', axisLabel: { fontSize: 10, formatter: (v: number) => fmtUsdAbbr(v) }, splitLine: { show: true } },
      { type: 'value', name: '价格', axisLabel: { fontSize: 10 }, splitLine: { show: false } },
    ],
    tooltip: { trigger: 'axis', formatter: (params: unknown) => {
      const arr = params as { value: [number, number] }[]
      const t = arr[0]?.value?.[0]
      const p = oi.find(x => x.t === t)
      if (!p) return ''
      return `${chartTimeLabel(p.t)}<br/>持仓量 $${fmtUsdAbbr(p.oiUsd)}<br/>永续价格 ${p.price == null ? '—' : fmtLiqPrice(p.price)}`
    } },
    series: [
      { type: 'line', name: '持仓量 USD', symbol: 'none', data: oi.map(p => [p.t, p.oiUsd]) },
      { type: 'line', name: '永续价格', yAxisIndex: 1, symbol: 'none', connectNulls: false, data: oi.map(p => [p.t, p.price]) },
    ],
  }), [oi, days])

  const basisOption = useMemo<EChartsOption>(() => ({
    animation: false, grid,
    xAxis: axisTime(days > 1),
    yAxis: { type: 'value', name: '基差 %', axisLabel: { fontSize: 10 }, splitLine: { show: true } },
    tooltip: { trigger: 'axis', formatter: (params: unknown) => {
      const arr = params as { value: [number, number] }[]
      const t = arr[0]?.value?.[0]
      const p = basis.find(x => x.t === t)
      if (!p) return ''
      return `${chartTimeLabel(p.t)}<br/>基差率 ${fmtNumber(p.basisPct * 100, 4)}%<br/>永续 ${fmtLiqPrice(p.perp)} · 现货 ${fmtLiqPrice(p.spot)}`
    } },
    series: [{
      type: 'line', name: '基差率', symbol: 'none', data: basis.map(p => [p.t, p.basisPct * 100]),
      markLine: { silent: true, symbol: 'none', label: { show: false }, data: [{ yAxis: 0 }], lineStyle: { type: 'dashed', color: cssVar('--ink-3') } },
    }],
  }), [basis, days])

  const lsrOption = useMemo<EChartsOption>(() => ({
    animation: false, grid,
    xAxis: axisTime(days > 1),
    yAxis: { type: 'value', name: '多空比', axisLabel: { fontSize: 10 }, splitLine: { show: true } },
    tooltip: { trigger: 'axis', formatter: (params: unknown) => {
      const arr = params as { value: [number, number] }[]
      const t = arr[0]?.value?.[0]
      const p = lsr.find(x => x.t === t)
      if (!p) return ''
      let s = `${chartTimeLabel(p.t)}<br/>多空比 ${fmtNumber(p.ratio, 4)}`
      if (p.longPct != null && p.shortPct != null) s += `<br/>多头占比 ${fmtNumber(p.longPct * 100, 1)}% · 空头占比 ${fmtNumber(p.shortPct * 100, 1)}%`
      return s
    } },
    series: [{ type: 'line', name: '多空账户比', symbol: 'none', data: lsr.map(p => [p.t, p.ratio]) }],
  }), [lsr, days])

  const insufficient = insufficientSignals(response?.signals)
  const missing = [...new Set(insufficient.flatMap(s => s.reasons))]

  const panel = <section key="panel" className="panel overflow-hidden" aria-label="合约指标" data-ux-block="crypto-perp-panel">
    <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--line)] px-3 py-2">
      <div className="w-full" role="status">
        {pending ? <span className="text-xs">正在读取 {venueLabel(venue)} · {pairLabel(symbol)} 结算…</span>
          : <Settlement symbol={symbol} venue={venue} perpVenue={perpVenue} settled={latestFunding ?? null} />}
      </div>
      <div className="flex flex-wrap items-center gap-2.5">
        <strong className="text-sm font-semibold">合约指标</strong>
        <HelpTip helpKey="crypto-perp-panel" label="合约指标" />
        <DerivativesBadges signals={response?.signals} />
        {response && !pending && !error && <HoverTip tip={`${latestFunding?.annualized != null ? `年化 ${fmtAnnualPct(latestFunding.annualized)}。` : ''}${signalTimes(response.asOf)}。当前判断与告警都用最近 3 天的结算间隔估算年化。切换天数只影响图表。过热和冰点仅说明拥挤，未验证涨跌。`}>
          <span className="text-xs text-[var(--ink-2)] mono">
            {!response.signals.length && latestFunding && '未触发'}
            {' ⓘ'}
          </span>
        </HoverTip>}
        <SetCompositeAlertButton label="过热设为告警" preset={perpAlertPreset(symbol, venue, 'overheat')} />
        <SetCompositeAlertButton label="冰点设为告警" preset={perpAlertPreset(symbol, venue, 'freeze')} />
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <div className="seg" role="group" aria-label="合约交易所">
          {perpVenues.map(v => <button key={v} className={v === venue ? 'on' : ''} onClick={() => onVenue(v)}>{v === 'okx' ? 'OKX' : '币安'}</button>)}
        </div>
        <div className="seg" role="group" aria-label="天数">
          {DAYS_OPTIONS.map(d => <button key={d} className={d === days ? 'on' : ''} onClick={() => setDays(d)}>{d} 天</button>)}
        </div>
      </div>
    </div>

    {insufficient.length > 0 && (
      <div className="border-b border-[var(--line)] px-4 py-1.5 text-[11px] text-[var(--ink-3)]" role="status">
        {insufficient.map(s => signalBadgeLabel(s.kind)).join('、')}暂无法判断 · {missing.join('、')}
      </div>
    )}
    {error && <ErrorState error={error} className="mx-4 mt-2" />}

    <div className="flex flex-col gap-3 p-3 lg:flex-row">
      <div className="grid min-w-0 flex-1 grid-cols-1 gap-3 md:grid-cols-2">
        <ChartCard title="资金费率" note={funding.length ? `截至 ${chartTimeLabel(funding[funding.length - 1].t)}` : undefined} empty={funding.length === 0}>
          <EChart option={fundingOption} height={200} />
        </ChartCard>
        <ChartCard title="持仓量与价格" note="持仓 USD · 副轴永续价格" empty={oi.length === 0}>
          <EChart option={oiOption} height={200} />
        </ChartCard>
        <ChartCard title="基差" note="永续 − 现货，同一交易所，不年化" empty={basis.length === 0}
          footer={basisIncomplete(basis, days) ? <div className="px-1 text-[11px] text-[var(--ink-3)]">该交易所现货数据不足，基差序列不完整</div> : undefined}>
          <EChart option={basisOption} height={200} />
        </ChartCard>
        <ChartCard title="多空账户比" note="多头账户 / 空头账户" empty={lsr.length === 0}>
          <EChart option={lsrOption} height={200} />
        </ChartCard>
        {takerNote && <ChartCard title="主动买卖比" note={takerNote} empty={false} block="crypto-perp-taker" asOf={flow?.asOf?.taker}>
          <EChart option={takerOption} height={200} />
        </ChartCard>}
        {topNote && <ChartCard title="大户持仓多空比" note={topNote} empty={false} block="crypto-perp-top-position" asOf={flow?.asOf?.topPosition}>
          <EChart option={topOption} height={200} />
        </ChartCard>}
      </div>

      <div className="w-full shrink-0 lg:w-80">
        <div className="rounded-lg border border-[var(--line)] bg-[var(--bg-subtle)] p-2">
          <div className="mb-1 flex items-center justify-between px-1 text-xs">
            <strong>实时强平</strong>
            {liqUnavailable && <span className="tag tag-bad">实时强平不可用</span>}
          </div>
          <div className="mb-2 flex gap-3 px-1 text-[11px] text-[var(--ink-2)]">
            <span>近 5 分钟多头 <span className="mono font-semibold" style={{ color: colors.down }}>${fmtUsdAbbr(totals.long)}</span></span>
            <span>空头 <span className="mono font-semibold" style={{ color: colors.up }}>${fmtUsdAbbr(totals.short)}</span></span>
          </div>
          <div className="flex flex-col gap-1 overflow-y-auto" style={{ maxHeight: 430 }}>
            {liqRows.length === 0 && <div className="empty py-6 text-center text-xs">暂无强平推送</div>}
            {[...liqRows].reverse().map((row, i) => row.kind === 'summary'
              ? <div key={`s${i}`} className="rounded bg-[var(--panel)] px-2 py-1 text-[11px] text-[var(--ink-2)]">{liqSummaryText(row)}</div>
              : <div key={`l${i}`} className="flex items-center justify-between gap-2 rounded bg-[var(--panel)] px-2 py-1 text-[11px]">
                <span className="mono shrink-0 whitespace-nowrap text-[var(--ink-3)]">{liqTimeLabel(row.time)}</span>
                <span className={`shrink-0 whitespace-nowrap ${row.side === 'long' ? colors.downClass : colors.upClass}`} title={liqSideTitle(row.side)}>{liqSideLabel(row.side)}</span>
                <span className="mono whitespace-nowrap">{fmtLiqPrice(row.price)}</span>
                <span className="mono whitespace-nowrap text-[var(--ink-2)]">{fmtLiqQty(row.qty)}</span>
                <span className="mono whitespace-nowrap font-semibold">{row.qtyUsd == null ? '—' : `$${fmtUsdAbbr(row.qtyUsd)}`}</span>
              </div>)}
          </div>
        </div>
      </div>
    </div>
  </section>

  if (!response || error || pending) return panel
  const subject = perpInsightSubject(symbol, venue)
  const key = perpInsightKey(response)
  const insight = <AIInsightCard key={key} kind="crypto_derivatives" subject={subject} title="资金费率与多空比说明了什么" />
  if (!perpVenue) return <><div className="overflow-x-clip">{insight}</div>{panel}</>
  return <>{panel}{response.settled && <PerpInsight key={key}>{insight}</PerpInsight>}</>
}

// 收起即卸载。结算或信号改变时收起旧解读，下次展开再加载。
function PerpInsight({ children }: { children: ReactNode }) {
  const [open, setOpen] = useState(false)
  return <details className="overflow-x-clip" onToggle={e => setOpen(e.currentTarget.open)}>
    <summary className="cursor-pointer px-2 py-1 text-xs text-[var(--ink-2)]">资金费率与多空比解读</summary>
    {open && children}
  </details>
}
