import { fmtNumber } from '../../fmt'
import { useEffect, useMemo, useState } from 'react'
import { api, type ERPHistory } from '../../api'
import EChart, { type EChartsOption } from '../../EChart'
import { useChartTheme } from '../../hooks/useChartTheme'
import { fmt } from '../../temperature'
import { EmptyState, LoadingState } from '../../ui/StateViews'
import { HelpTip } from '../../ui/HelpTip'

const INDICES = [['000300', '沪深300'], ['000905', '中证500'], ['000852', '中证1000'], ['000922', '中证红利'], ['000688', '科创50']]
const PERIODS = [
  { key: '3y', label: '3年', years: 3 }, { key: '5y', label: '5年', years: 5 },
  { key: '10y', label: '10年', years: 10 }, { key: 'all', label: '全部', years: 0 },
] as const

export default function ERPChart({ id, modelERP }: { id?: string; modelERP?: { percentile: number; window: string; date?: string } }) {
  const [code, setCode] = useState('000300')
  const [period, setPeriod] = useState<(typeof PERIODS)[number]>(PERIODS[1])
  const [overlay, setOverlay] = useState<'close' | 'bondY10'>('close')
  const [response, setResponse] = useState<ERPHistory>()
  const [error, setError] = useState('')
  const [attempt, setAttempt] = useState(0)
  const chartTheme = useChartTheme()

  useEffect(() => {
    let active = true
    setResponse(undefined)
    setError('')
    api.erpHistory(code).then((data) => {
      if (active) setResponse(data)
    }, (err: Error) => {
      if (active) setError(err.message)
    })
    return () => { active = false }
  }, [code, attempt])

  const data = response?.code === code ? response : undefined
  const option = useMemo<EChartsOption | null>(() => {
    if (!data?.dates.length || data.latest === null) return null
    const date = new Date(`${data.latestDate}T00:00:00Z`)
    date.setUTCFullYear(date.getUTCFullYear() - period.years)
    const cutoff = date.toISOString().slice(0, 10)
    const first = period.years ? Math.max(0, data.dates.findIndex((d) => d >= cutoff)) : 0
    const afterLatest = data.dates.findIndex((d) => d > data.latestDate)
    const end = afterLatest >= 0 ? afterLatest : data.dates.length
    const dates = data.dates.slice(first, end)
    const values = data.erp.slice(first, end)
    const observed = values.filter((value): value is number => value !== null)
    if (!observed.length) return null
    const lower = Math.min(...observed, data.minus2Std ?? Infinity)
    const upper = Math.max(...observed, data.plus2Std ?? -Infinity)
    const pad = Math.max(0.2, (upper - lower) * 0.07)
    const ink = chartTheme.css('--ink-2')
    const grid = chartTheme.css('--chart-grid')
    const high = chartTheme.css('--cn-down')
    const low = chartTheme.css('--cn-up')
    const accent = chartTheme.css('--accent')
    const secondary = overlay === 'close' ? '指数收盘价' : '10Y 国债收益率'
    return {
      animation: false,
      textStyle: { color: ink },
      tooltip: { trigger: 'axis', confine: true, backgroundColor: chartTheme.css('--panel'), borderColor: chartTheme.css('--line'), textStyle: { color: chartTheme.css('--ink') } },
      grid: { left: 54, right: 59, top: 29, bottom: 49 },
      xAxis: { type: 'category', data: dates, boundaryGap: false, axisLabel: { color: ink, hideOverlap: true } },
      yAxis: [
        { type: 'value', name: 'ERP', min: +fmtNumber(lower - pad,2), max: +fmtNumber(upper + pad,2), axisLabel: { color: ink, formatter: '{value}%' }, splitLine: { lineStyle: { color: grid } } },
        { type: 'value', name: overlay === 'close' ? '点' : '收益率', scale: true, axisLabel: { color: ink, ...(overlay === 'bondY10' ? { formatter: '{value}%' } : {}) }, splitLine: { show: false } },
      ],
      dataZoom: [{ type: 'inside' }, { type: 'slider', bottom: 8, height: 16, borderColor: chartTheme.css('--line') }],
      series: [
        {
          name: '股债利差', type: 'line', data: values, showSymbol: false, connectNulls: false, sampling: 'lttb',
          lineStyle: { width: 1.8, color: accent }, itemStyle: { color: accent },
          tooltip: { valueFormatter: (v: number | null) => v == null ? '—' : `${fmtNumber(v,2)}%` },
          markLine: { silent: true, symbol: 'none', label: { show: false }, lineStyle: { color: ink, type: 'dashed' }, data: [{ name: '全历史均值', yAxis: data.mean }] },
          markArea: { silent: true, data: [
            [{ yAxis: data.plus1Std, itemStyle: { color: high, opacity: 0.12 } }, { yAxis: upper + pad }],
            [{ yAxis: lower - pad, itemStyle: { color: low, opacity: 0.12 } }, { yAxis: data.minus1Std }],
          ] },
        },
        {
          name: secondary, type: 'line', data: data[overlay].slice(first, end), yAxisIndex: 1, showSymbol: false, sampling: 'lttb',
          lineStyle: { color: ink, opacity: 0.65, width: 1.1 }, itemStyle: { color: ink },
          tooltip: { valueFormatter: (v: number | null) => v == null ? '—' : `${fmtNumber(v,2)}${overlay === 'close' ? ' 点' : '%'}` },
        },
      ],
    }
  }, [data, period.years, overlay, chartTheme])

  return (
    <section className="panel min-w-0" id={id} aria-label="股债利差历史" data-ux-block="erp-history" data-help-key="erp-history">
      <div className="panel-head flex-wrap gap-3 border-b border-[var(--line)]">
        <h2 className="m-0 flex items-center gap-1 text-base font-semibold">股债利差历史<HelpTip helpKey="erp-history" label="股债利差历史" /></h2>
        <div className="flex flex-wrap items-center gap-2">
          <select aria-label="ERP 宽基指数" value={code} onChange={(e) => setCode(e.target.value)}>
            {INDICES.map(([value, label]) => <option value={value} key={value}>{label}</option>)}
          </select>
          <div className="seg" role="group" aria-label="ERP 历史区间">
            {PERIODS.map((item) => <button type="button" key={item.key} className={item === period ? 'on' : ''} aria-pressed={item === period} onClick={() => setPeriod(item)}>{item.label}</button>)}
          </div>
          <select aria-label="ERP 右轴" value={overlay} onChange={(e) => setOverlay(e.target.value === 'close' ? 'close' : 'bondY10')}>
            <option value="close">指数收盘价</option><option value="bondY10">10Y 国债收益率</option>
          </select>
        </div>
      </div>
      {error ? <div className="m-3 flex flex-wrap items-center gap-3" role="alert">{error}<button type="button" className="btn" onClick={() => setAttempt(attempt + 1)}>重试</button></div>
        : !data ? <LoadingState inline label="正在读取股债利差历史…" className="px-3 py-3" />
          : option ? <>
            <dl className="m-0 flex flex-wrap items-center gap-x-6 gap-y-2 px-4 pt-3 text-xs">
              <div className="flex items-baseline gap-2"><dt className="muted">最新 ERP</dt><dd className="m-0 font-semibold tabular-nums">{fmtNumber(data.latest,2)}% · {data.latestDate}</dd></div>
              <div className="flex items-baseline gap-2"><dt className="muted">ERP {period.key === 'all' ? '全历史' : period.label}分位（越高越便宜）</dt><dd className="m-0 tabular-nums">{fmt(data.percentiles[period.key], 1, '%')}</dd></div>
              {code === '000300' && modelERP && <div className="flex items-baseline gap-2"><dt className="muted">模型 ERP {modelERP.window}分位</dt><dd className="m-0 tabular-nums">{fmt(modelERP.percentile, 1, '%')}{modelERP.date && ` · ${modelERP.date}`}</dd></div>}
              <div className="flex items-baseline gap-2"><dt className="muted">全历史均值</dt><dd className="m-0 tabular-nums">{fmtNumber(data.mean,2)}%</dd></div>
            </dl>
            <div className="px-2 py-2"><EChart option={option} height={335} /></div>
          </> : <EmptyState title="当前区间暂无可对齐的股债利差数据" hint="扩大区间，或补齐宽基估值与国债收益率。" action={{ label: '去数据健康', href: '#/system/data' }} />}
    </section>
  )
}
