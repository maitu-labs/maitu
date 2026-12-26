import { fmtNumber } from '../../fmt'
import { useState } from 'react'
import { api } from '../../api'
import { OvernightDetails } from '../../OvernightDetails'
import EChart from '../../EChart'
import { ErrorState } from '../../ui/StateViews'

const markets = [
  ['SPX', '标普500'], ['NDX', '纳斯达克100'], ['HSTECH', '恒生科技'], ['DXY', '美元指数'],
  ['GOLD', 'COMEX 黄金'], ['VIX', 'VIX'], ['US10Y', '中美10年期国债利差'],
] as const
type MarketResponse = Awaited<ReturnType<typeof api.globalMarketHistory>>

export default function GlobalMarketHistory({ from, hs300 }: { from: string; hs300: Record<string, number> }) {
  const [selected, setSelected] = useState<string[]>(['SPX', 'NDX', 'HSTECH'])
  const [data, setData] = useState<MarketResponse | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const load = async () => {
    setBusy(true)
    setError('')
    try { setData(await api.globalMarketHistory(selected, from)) }
    catch (e) { setError(e instanceof Error ? e.message : String(e)) }
    finally { setBusy(false) }
  }
  const series: Record<string, Record<string, number>> = data ? { ...data.series, '000300': hs300 } : {}
  const priceSeries = Object.entries(series).filter(([code]) => code !== 'CN10Y' && code !== 'US10Y')
  const dates = [...new Set(priceSeries.flatMap(([, points]) => Object.keys(points).filter((date) => date >= from)))].sort()
  const rateDates = Object.keys(data?.series.US10Y ?? {}).filter((date) => date >= from && data?.series.CN10Y?.[date] !== undefined).sort()

  return <section className="panel p-4">
    <div className="flex flex-wrap items-center justify-between gap-3">
      <h2 className="m-0 text-base font-semibold">跨市场走势</h2>
      <OvernightDetails recent />
      <button type="button" className="btn" disabled={busy || !selected.length} onClick={load}>{busy ? '载入中…' : '载入所选指标'}</button>
    </div>
    <div className="my-3 flex flex-wrap gap-3 text-xs">
      {markets.map(([code, label]) => <label className="flex items-center gap-1.5" key={code}>
        <input type="checkbox" disabled={busy} checked={selected.includes(code)} onChange={(e) => setSelected(e.target.checked ? [...selected, code] : selected.filter((item) => item !== code))} />{label}
      </label>)}
    </div>
    {error && <ErrorState error={error} />}
    {data && Object.keys(data.errors).length > 0 && <p className="muted text-xs" role="status">{Object.keys(data.errors).join('、')} 上游暂不可用，已有历史仍可查看。</p>}
    {data && dates.length > 0 && <EChart height={300} option={{
      legend: {}, tooltip: { trigger: 'axis' }, grid: { left: 60, right: 22, top: 38, bottom: 35 },
      xAxis: { type: 'category', data: dates }, yAxis: { type: 'value', name: '涨跌幅 %', scale: true },
      series: priceSeries.flatMap(([code, points]) => {
        const first = dates.find((date) => points[date] > 0)
        if (!first) return []
        return [{ name: markets.find(([key]) => key === code)?.[1] ?? '沪深300', type: 'line', showSymbol: false, connectNulls: true,
          data: dates.map((date) => points[date] === undefined ? null : +fmtNumber((points[date] / points[first] - 1) * 100,2)) }]
      }),
    }} />}
    {data?.series.US10Y && (rateDates.length > 0 ? <>
      <h3 className="mt-4 text-base font-semibold">中美10年期国债利差</h3>
      <EChart height={240} option={{
        tooltip: { trigger: 'axis' }, grid: { left: 62, right: 22, top: 25, bottom: 35 },
        xAxis: { type: 'category', data: rateDates }, yAxis: { type: 'value', name: '基点', scale: true },
        series: [{ name: '中国 − 美国', type: 'line', showSymbol: false, data: rateDates.map((date) => Math.round((data.series.CN10Y[date] - data.series.US10Y[date]) * 100)) }],
      }} />
    </> : <p className="muted text-xs">所选区间缺少同日中美国债收益率。</p>)}
    {data && <p className="muted text-xs">{Object.entries(data.sources).map(([code, source]) => `${code} · ${source}`).join('　')}</p>}
  </section>
}

