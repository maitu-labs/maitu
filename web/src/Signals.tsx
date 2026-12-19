import { useCallback, useEffect, useMemo, useState } from 'react'
import { Radio } from 'lucide-react'
import { api, type ScoreSeries, type SignalsResp } from './api'
import EChart from './EChart'
import { asMarkers, priceWithSignals } from './charts'
import { EVENT_TEXT, fmt, humanizeReason, PHASE_HINT, PHASE_TEXT, TIER_SHORT } from './temperature'
import { useChartTheme } from './hooks/useChartTheme'
import { ErrorState, LoadingState, EmptyState } from './ui/StateViews'
import { zeroSignalReason } from './pages/strategy/trackOverviewModel'
import { HelpTip } from './ui/HelpTip'

const FILTERS = [
  { key: 'signal', label: '正式买卖信号', types: ['BUY_DIP', 'SELL_PEAK'] },
  { key: 'state', label: '含观察区与警戒区变化', types: ['BUY_DIP', 'SELL_PEAK', 'ARMED_BOTTOM', 'ARMED_TOP', 'DISARMED'] },
  { key: 'tier', label: '估值档位切换', types: ['VALUATION_TIER_CHANGE'] },
  { key: 'all', label: '全部记录', types: [] as string[] },
] as const

const TYPE_CLASS: Record<string, string> = {
  BUY_DIP: 'tag-cold',
  SELL_PEAK: 'tag-hot',
  ARMED_BOTTOM: 'tag-muted',
  ARMED_TOP: 'tag-warn',
  DISARMED: 'tag-muted',
  VALUATION_TIER_CHANGE: 'tag-muted',
  DATA_DEGRADED: 'tag-warn',
}

/**
 * 择时信号（V14 起并入“策略与战绩”页，作为其中一节，不再是独立页面）。
 * 正式信号为 0 时说明原因：缺数据的“降级日”状态机不武装、不触发（engine/signal.go），不能让用户以为模型从不发信号。
 */
export default function Signals() {
  const [data, setData] = useState<SignalsResp | null>(null)
  const [prices, setPrices] = useState<ScoreSeries | null>(null)
  const [filter, setFilter] = useState<(typeof FILTERS)[number]['key']>('signal')
  const [error, setError] = useState('')
  const chartTheme = useChartTheme()

  const load = useCallback(() => {
    setError('')
    api.signals().then(setData, (e: Error) => setError(e.message))
    api.scores().then(setPrices, (e: Error) => setError(e.message))
  }, [])
  useEffect(() => { load() }, [load])

  const shown = useMemo(() => {
    const f = FILTERS.find((x) => x.key === filter)!
    const evs = data?.events ?? []
    return (f.types.length ? evs.filter((e) => (f.types as readonly string[]).includes(e.type)) : evs).slice().reverse()
  }, [data, filter])

  const option = useMemo(() => {
    void chartTheme // priceWithSignals 内部读取 CSS 变量：主题切换（chartTheme 变化）时重建
    if (!prices || !data || prices.dates.length === 0) return null
    const idx = prices.series.tS.findIndex((x) => x !== null)
    if (idx < 0) return null
    return priceWithSignals(prices.dates.slice(idx), prices.series.close.slice(idx), asMarkers(data.events))
  }, [prices, data, chartTheme])

  if (error) return <section id="timing-signals" aria-label="择时信号"><ErrorState title="择时信号加载失败" error={error} onRetry={load} /></section>
  if (!data) return <section id="timing-signals" aria-label="择时信号"><LoadingState rows={2} label="正在加载择时信号…" /></section>
  const nSignals = data.events.filter((e) => e.type === 'BUY_DIP' || e.type === 'SELL_PEAK').length
  const degradedDays = data.events.filter((e) => e.type === 'DATA_DEGRADED').length

  return (
    <section id="timing-signals" aria-label="择时信号" className="flex flex-col gap-3" data-ux-block="timing-signals" data-help-key="timing-signals">
      {/* v5 W8：标题下的介绍句（两步确认的原理）和“流程”说明框收进 ⓘ（help/strategy.ts 的 timing-signals）。 */}
      <h2 className="m-0 flex items-center gap-1 text-base font-semibold">择时信号<HelpTip helpKey="timing-signals" label="择时信号" /></h2>

      {/* 通俗化当前状态解释卡 */}
      <section className="panel flex flex-col gap-3 p-4">
        <div className="space-y-1">
          <div className="flex items-center gap-2">
            <Radio className="h-4 w-4 text-[var(--accent)]" />
            <span className="text-xs font-semibold text-[var(--ink-2)]">当前所处阶段：</span>
            <strong className="text-base text-[var(--ink)]">{PHASE_TEXT[data.phase] ?? '平稳观望'}</strong>
            <span className="tag tag-muted mono">历史正式买卖信号 {nSignals} 次</span>
          </div>
          <p className="m-0 text-xs leading-relaxed text-[var(--ink-2)]">
            {PHASE_HINT[data.phase] ?? PHASE_HINT.IDLE}
          </p>
          {nSignals === 0 && <p className="m-0 text-xs leading-relaxed text-[var(--warn)]" data-ux-block="timing-zero-reason">
            {zeroSignalReason(degradedDays)}
          </p>}
        </div>
      </section>

      {option && (
        <section className="panel">
          <div className="panel-head">
            <strong>历史买卖信号分布</strong>
            <span className="muted text-xs" title="▲ 底部买入信号 · ▼ 顶部减仓信号；空心代表高估区的轻仓观察信号">▲ 买入 · ▼ 减仓</span>
          </div>
          <EChart option={option} height={320} />
        </section>
      )}

      <section className="panel overflow-hidden">
        <div className="panel-head border-b border-[var(--line)]">
          <strong>信号与阶段变动明细</strong>
          <div className="seg" role="group" aria-label="事件筛选" style={{ marginLeft: 'auto' }}>
            {FILTERS.map((f) => (
              <button key={f.key} className={f.key === filter ? 'on' : ''} aria-pressed={f.key === filter} onClick={() => setFilter(f.key)}>
                {f.label}
              </button>
            ))}
          </div>
        </div>
        {shown.length === 0 ? (
          <EmptyState title="没有符合筛选条件的记录。" action={filter !== 'all' ? { label: '看全部记录', onClick: () => setFilter('all') } : null} />
        ) : (
          <div className="table-scroll">
            <table className="table static">
              <thead>
                <tr>
                  <th>日期</th>
                  <th>信号类型</th>
                  <th className="num">指数收盘</th>
                  <th className="num">市场温度</th>
                  <th>当时估值</th>
                  <th>触发原因说明</th>
                </tr>
              </thead>
              <tbody>
                {shown.map((e, i) => (
                  <tr key={`${e.date}-${e.type}-${i}`}>
                    <td className="mono">{e.date}</td>
                    <td>
                      <span className={`tag ${TYPE_CLASS[e.type] ?? 'tag-muted'}`}>{EVENT_TEXT[e.type] ?? e.type}</span>
                      {e.observe && <span className="tag tag-muted" style={{ marginLeft: 4 }}>仅观察</span>}
                    </td>
                    <td className="num mono">{fmt(e.close, 2)}</td>
                    <td className="num mono">{fmt(e.tS)}°</td>
                    <td>{e.tier ? `${TIER_SHORT[e.tier] ?? e.tier} (${fmt(e.v, 0)})` : '—'}</td>
                    <td className="muted">{humanizeReason(e.reason)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </section>
  )
}
