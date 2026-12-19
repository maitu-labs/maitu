import { useCallback, useEffect, useMemo, useState } from 'react'
import { FlaskConical, Play } from 'lucide-react'
import { api } from '../../api'
import type { TrackOverview } from '../../api/types'
import { pageHref } from '../../navigationModel'
import Signals from '../../Signals'
import { AIInsightCard } from '../../ui/AIInsight'
import { HelpTip } from '../../ui/HelpTip'
import { HoverTip, Term } from '../../ui/Term'
import { PageHeader } from '../../ui/PageHeader'
import { Panel } from '../../ui/Panel'
import { TrackRecordChipView } from '../../ui/TrackRecordChip'
import {
  emptyRowText, GROUP_LABEL, METRIC_COLUMNS, oneValueCell, overviewHeadline, pendingRowText, positionVerdictText, rowTrackRecord, sortRows,
  TIER_META, TIER_ORDER, tierExplain, type OverviewCell,
} from './trackOverviewModel'
import { BACKTEST_WORKBENCHES } from './workbenches'
import './strategy.css'

const HORIZONS = [5, 20, 60] as const

const TONE_TEXT: Record<NonNullable<OverviewCell['tone']>, string> = {
  up: 'up', down: 'down', warn: 'text-[var(--warn)]', muted: 'text-[var(--ink-3)]',
}

const TIER_CLASS = { ok: 'tag-ok', warn: 'tag-warn', muted: 'tag-muted' } as const

/**
 * v5 W8（方案 6.6、U7）：信号战绩表。每格只放一个值（有回测取回测，没有回测取上线跟踪），口径和另一边的数进悬停；
 * 上线跟踪合成每行一个紧凑战绩徽章（“超额 +10.5% · 上线 7/30”，样本没攒够时是进度）；表头贴着顶栏吸顶（strategy.css）。
 */
function OverviewTable({ data }: { data: TrackOverview }) {
  const rows = sortRows(data.rows)
  const minSamples = data.minSamples
  let lastGroup = ''
  return (
    <div className="track-table-wrap" data-ux-block="signal-table">
      <table className="table static track-overview">
        <thead>
          <tr>
            <th>信号</th>
            <th>分档</th>
            {METRIC_COLUMNS.map((col) => <th key={col.key} className="num"><Term k={col.term}>{col.label}</Term></th>)}
            <th><Term k="liveTrack">战绩</Term></th>
          </tr>
        </thead>
        <tbody>
          {rows.flatMap((row) => {
            const out = []
            if (row.group !== lastGroup) {
              lastGroup = row.group
              out.push(
                <tr key={`group-${row.group}`} className="track-group">
                  <th colSpan={METRIC_COLUMNS.length + 3} scope="colgroup" className="text-xs font-semibold text-[var(--ink-2)]">{GROUP_LABEL[row.group]}</th>
                </tr>,
              )
            }
            const tier = TIER_META[row.tier]
            const cells = METRIC_COLUMNS.map((col) => ({ key: col.key, cell: oneValueCell(row, col.fn, minSamples) }))
            out.push(
              <tr key={`${row.kind}-${row.subject}`} data-tier={row.tier}>
                <td className="align-top">
                  {row.desc
                    ? <HoverTip tip={row.desc} className="font-medium text-[var(--ink)]">{row.label}</HoverTip>
                    : <span className="font-medium text-[var(--ink)]">{row.label}</span>}
                </td>
                <td className="align-top">
                  <span className={`tag ${TIER_CLASS[tier.tone]}`} title={tier.hint}>{tier.label}</span>
                  {/* v4 P12：分档原因（固定分档规则，不是 AI）。v5 起原因收进“为什么”，格子里只留分档。 */}
                  <details className="tier-why mt-1 max-w-[16rem] text-[11px] leading-snug text-[var(--ink-3)]">
                    <summary className="cursor-pointer select-none text-[var(--accent)]">为什么</summary>
                    <p className="m-0 mt-1 text-[var(--ink-2)]">{row.tierReason}</p>
                    <ul className="mt-1 list-disc space-y-0.5 pl-4 text-[var(--ink-2)]">
                      {tierExplain(row, minSamples).map((line) => <li key={line}>{line}</li>)}
                    </ul>
                  </details>
                </td>
                {cells.every((c) => !c.cell)
                  ? <td colSpan={METRIC_COLUMNS.length} className="align-top text-xs text-[var(--ink-3)]" title={emptyRowText(row)}>{pendingRowText(row)}</td>
                  : cells.map(({ key, cell }) => (
                    <td key={key} className={`num align-top ${cell?.tone ? TONE_TEXT[cell.tone] : ''}`} title={cell?.title} data-side={cell?.side}>
                      <span className="mono">{cell?.text}</span>
                      {cell?.side === 'live' && <span className="track-side-tag">上线</span>}
                    </td>
                  ))}
                <td className="align-top">
                  <TrackRecordChipView compact data={rowTrackRecord(row, data.horizon, minSamples)} />
                </td>
              </tr>,
            )
            return out
          })}
        </tbody>
      </table>
    </div>
  )
}

function BacktestEntry() {
  return (
    <Panel title={<span className="flex items-center gap-1.5"><FlaskConical className="h-4 w-4 text-[var(--accent)]" />回测一个策略</span>}
      aria-label="回测入口" data-ux-block="backtest-entry" helpKey="backtest-entry"
      actions={<a className="btn btn-primary no-underline" data-ux-block="run-backtest" href={pageHref('backtest')}><Play className="h-4 w-4" />运行回测</a>}>
      <div className="grid grid-cols-2 gap-2 p-3 sm:grid-cols-3 xl:grid-cols-6">
        {BACKTEST_WORKBENCHES.map((wb) => (
          <a key={wb.key} href={pageHref('backtest', wb.key === 'thermo' ? undefined : { workbench: wb.key })} title={wb.desc}
            className="rounded-md border border-[var(--line)] px-3 py-2 text-sm font-medium text-[var(--ink)] no-underline hover:border-[var(--accent)]">
            {wb.label}
          </a>
        ))}
      </div>
    </Panel>
  )
}

/** 策略 · 信号战绩（#/strategy/signals）：战绩总览表在首屏；其下是回测入口与择时信号。“怎么用这张表”在标题 ⓘ 的帮助抽屉里（L3）。 */
export default function StrategyHome() {
  const [horizon, setHorizon] = useState<(typeof HORIZONS)[number]>(20)
  const [data, setData] = useState<TrackOverview | null>(null)
  const [error, setError] = useState('')

  const load = useCallback((h: number) => {
    setError('')
    setData(null)
    api.trackOverview(h).then(setData, (e: Error) => setError(e.message))
  }, [])
  useEffect(() => { load(horizon) }, [load, horizon])

  const position = useMemo(() => data?.rows.find((row) => row.kind === 'position'), [data])
  const positionText = data ? positionVerdictText(data) : ''

  return (
    <div className="page">
      <PageHeader title="信号战绩" page="signals" actions={
        <div className="seg" role="group" aria-label="看几个交易日后的表现">
          {HORIZONS.map((h) => (
            <button key={h} type="button" className={h === horizon ? 'on' : ''} aria-pressed={h === horizon} onClick={() => setHorizon(h)}>{h} 日</button>
          ))}
        </div>
      } />

      {positionText && (
        <div role="note" data-ux-block="position-verdict"
          className={`rounded-md border px-3 py-2 text-sm ${position?.tier === 'avoid' ? 'border-[var(--warn)] text-[var(--warn)]' : 'border-[var(--line)] text-[var(--ink-2)]'}`}>
          {positionText}
          <HelpTip helpKey="position-verdict" label="仓位建议靠不靠谱" className="ml-1 align-middle" />
          {position?.backtest.available && <a className="ml-2 text-xs no-underline" href={pageHref('backtest')}>看回测明细 →</a>}
        </div>
      )}

      <Panel title="信号战绩总览" meta={`看 ${horizon} 日后`} className="track-panel" aria-label="信号战绩总览" data-ux-block="track-overview" helpKey="track-overview"
        conclusion={data ? <span data-ux-block="conclusion-overview">{overviewHeadline(data)}</span> : undefined}
        actions={<span className="flex flex-wrap gap-1.5 text-xs">
          {TIER_ORDER.map((tier) => (
            <span key={tier} className={`tag ${TIER_CLASS[TIER_META[tier].tone]}`} title={TIER_META[tier].hint}>{TIER_META[tier].label}</span>
          ))}
        </span>}
        error={error || undefined} onRetry={() => load(horizon)}
        loading={!error && !data} loadingLabel="正在汇总信号战绩…">
        {data && <OverviewTable data={data} />}
      </Panel>

      {/* v4 P12：没配模型时是规则摘要；v5 起数字走 EvidenceText（淡虚线 + 悬停出处，“依据”开关里看证据表），不再显示角标。 */}
      <AIInsightCard kind="track_overview" subject={String(horizon)} title="AI 解读这张表" ruleTitle="这张表说明了什么" />

      <BacktestEntry />

      <Signals />
    </div>
  )
}
