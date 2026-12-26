import { fmtNumber, signedPct } from '../../fmt'
import { useEffect, useState } from 'react'
import { ArrowUpRight } from 'lucide-react'
import { api, type StyleGroup } from '../../api'
import { pageHref } from '../../navigationModel'
import EChart from '../../EChart'
import { cssVar } from '../../cssVar'
import { useTheme } from '../../theme'
import { Delta } from '../../ui/Delta'
import { Panel } from '../../ui/Panel'

export default function StyleCompass() {
  const [groups, setGroups] = useState<StyleGroup[]>()
  const [error, setError] = useState('')
  useEffect(() => {
    let active = true
    api.styleCompass().then(({ groups }) => { if (active) setGroups(groups) }, (err: Error) => { if (active) setError(err.message) })
    return () => { active = false }
  }, [])

  return <Panel title="市场风格罗盘" helpKey="style-compass" error={error} loading={!error && !groups} loadingLabel="正在读取本地风格比价…"
    empty={groups?.length === 0 && { title: '暂无可对齐的指数与 ETF 日线', hint: '补齐宽基指数与 ETF 日线后自动出现。', action: { label: '去数据健康', href: '#/system/data' } }}
    bodyClassName="grid gap-3 p-3 sm:grid-cols-2 lg:grid-cols-3 2xl:grid-cols-5" data-ux-block="style-compass">
    {groups?.map(group => <StyleCard key={group.id} group={group} />)}
  </Panel>
}

function StyleCard({ group }: { group: StyleGroup }) {
  useTheme()
  const { id, title, left, right, etfPool, asOf, stale, behindTradingDays, momentum20, momentum60, percentile, samples, leader, series } = group
  // v6-W7：用这组 ETF 新建一条轮动策略（策略编辑页，旧“策略回测”页已删）。
  const href = pageHref('strategy-edit', { kind: 'rotation', universe: etfPool.join(',') })
  return <article className="min-w-0 space-y-2 rounded-[var(--radius)] border border-[var(--line)] bg-[var(--panel-2)] p-3" aria-labelledby={`style-${id}`}>
    <div className="flex flex-wrap items-center justify-between gap-1">
      <h3 id={`style-${id}`} className="m-0 text-base font-semibold">{title}</h3>
      <span className={stale ? 'muted small' : 'small text-[var(--accent)]'}>{leader}</span>
    </div>
    <div className="flex flex-wrap items-center gap-1.5 muted small mono">
      <span>{left.code} / {right.code}{!stale && ` · ${asOf}`}</span>
      {stale && <span className="tag tag-muted" title={`落后 ${behindTradingDays} 个交易日`}>数据截至 {asOf.slice(5)}</span>}
    </div>
    {series.length > 0 && <EChart height={96} option={{
      grid: { left: 6, right: 6, top: 8, bottom: 19 },
      tooltip: { trigger: 'axis', valueFormatter: (value: unknown) => fmtNumber(Number(value),4) },
      xAxis: { type: 'category', boundaryGap: false, data: series.map(point => point.date), axisLabel: { fontSize: 9, formatter: '{value}', hideOverlap: true } },
      yAxis: { type: 'value', scale: true, show: false },
      series: [{ type: 'line', name: '比价', data: series.map(point => point.value), showSymbol: series.length === 1, lineStyle: { width: 2, color: cssVar('--accent') }, itemStyle: { color: cssVar('--accent') } }],
    }} />}
    {series.length === 0 && <div className="muted small py-3">近一年暂无共同日线</div>}
    <dl className="grid grid-cols-3 gap-1 text-xs">
      <div><dt className="muted">20 日</dt><dd><Delta value={momentum20} digits={1} /></dd></div>
      <div><dt className="muted">60 日</dt><dd><Delta value={momentum60} digits={1} /></dd></div>
      <div title={`实际覆盖 ${samples} 个交易日`}><dt className="muted">五年分位</dt><dd className="mono">{signedPct(percentile, 0)}</dd></div>
    </dl>
    <a className="btn btn-ghost" href={href} aria-label={`用${title}的 ETF 池做轮动回测`}>轮动回测 <ArrowUpRight size={13} /></a>
  </article>
}

