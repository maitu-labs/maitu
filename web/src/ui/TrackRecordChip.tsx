import { useEffect, useState } from 'react'
import { api } from '../api'
import type { TrackRecord, TrackRecordKind } from '../api/types'
import { compactTrackView, trackRecordView } from './trackRecordModel'
import { multiFactorHref } from '../multiFactor'

type Props = {
  kind: TrackRecordKind
  /** 标的：仓位与择时省略即为沪深300（CN）；选股方案为方案 id；个股为六位代码 */
  subject?: string
  /** 前瞻期（交易日），默认 20 */
  horizon?: 1 | 5 | 20 | 60
  /** 紧凑形态：一行“回测超额 +10.5% · 上线 7/30”（v6 加“回测”二字），完整战绩在悬停里（每个方案只放一个徽章时用）。 */
  compact?: boolean
  className?: string
}

const TONE_CLASS = {
  warn: 'border-[var(--warn)] text-[var(--warn)]',
  ok: 'border-[var(--line-strong)] text-[var(--ink-2)]',
  muted: 'border-[var(--line)] text-[var(--ink-3)]',
} as const

/** 紧凑战绩徽章：“回测超额 +10.5% · 上线 7/30”；样本没攒够时带一条细进度条；悬停（title）看完整战绩。 */
function CompactChip({ data, now, className }: { data: TrackRecord; now: Date; className: string }) {
  const view = compactTrackView(data, now)
  return (
    <span data-ux-block="track-record" data-verdict={data.verdict} data-compact="" role="note" aria-label="信号战绩" title={view.title || undefined}
      className={`mt-track-chip ${TONE_CLASS[view.tone]} ${className}`}>
      <span>{view.text}</span>
      {view.progress && (
        <span className="mt-track-progress" role="progressbar" aria-valuemin={0} aria-valuemax={view.progress.min} aria-valuenow={view.progress.count}
          aria-label={`上线样本 ${view.progress.count}/${view.progress.min}`}>
          <span style={{ width: `${Math.round((view.progress.count / view.progress.min) * 100)}%` }} />
        </span>
      )}
    </span>
  )
}

/** 战绩条的纯展示部分（便于在 Node 里渲染测试）。compact 时是一行的紧凑徽章。 */
export function TrackRecordChipView({ data, now = new Date(), className = '', compact = false }: { data: TrackRecord; now?: Date; className?: string; compact?: boolean }) {
  if (compact) return <CompactChip data={data} now={now} className={className} />
  const view = trackRecordView(data, now)
  return (
    <div
      data-ux-block="track-record"
      data-verdict={data.verdict}
      role="note"
      aria-label="信号战绩"
      title={view.title || undefined}
      className={`inline-flex max-w-full flex-wrap items-center gap-x-2 gap-y-0.5 rounded-md border px-2 py-1 text-xs tabular-nums ${TONE_CLASS[view.tone]} ${className}`}
    >
      <span className={view.tone === 'warn' ? 'font-medium' : ''}>{view.backtest}</span>
      <span aria-hidden="true" className="text-[var(--ink-3)]">｜</span>
      <span className={view.tone === 'warn' ? 'text-[var(--ink-2)]' : ''}>{view.live}</span>
      {view.replay && (
        <a href={multiFactorHref(view.replay)} className="text-[var(--accent)] hover:underline" onClick={(e) => e.stopPropagation()}
          title="用同一方案（区间、因子、筛选条件、成本）在多因子回测里重算一遍，可逐期查看选出的股票">复算 ›</a>
      )}
    </div>
  )
}

/** 信号战绩条：回测战绩 ｜ 上线后真实跟踪。跑输基线用 --warn 色直接写出来。 */
export function TrackRecordChip({ kind, subject = '', horizon = 20, compact = false, className = '' }: Props) {
  const [data, setData] = useState<TrackRecord>()
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    let alive = true
    setFailed(false)
    api.trackRecord(kind, subject, horizon).then(
      (d) => { if (alive) setData(d) },
      () => { if (alive) setFailed(true) },
    )
    return () => { alive = false }
  }, [kind, subject, horizon])
  if (!data) {
    return (
      <div data-ux-block="track-record" aria-label="信号战绩" className={`text-xs text-[var(--ink-3)] ${className}`}>
        {failed ? (compact ? '战绩读不到' : '战绩暂时读不到，稍后刷新再看') : (compact ? '战绩读取中…' : '正在读取历史战绩…')}
      </div>
    )
  }
  return <TrackRecordChipView data={data} className={className} compact={compact} />
}
