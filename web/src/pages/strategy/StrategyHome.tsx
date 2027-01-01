import { Fragment, useCallback, useEffect, useMemo, useId, useRef, useState, type ReactNode } from 'react'
import { BellOff, BellRing } from 'lucide-react'
import type { SignalOverview, SignalRow } from '../../api/types'
import { signalApi } from '../../api/endpoints'
import { useLatest } from '../../hooks/useLatest'
import { useNarrowTable } from '../../hooks/useNarrowTable'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { SignalEvidence } from './SignalEvidence'
import Signals from './Signals'
import { AIInsightCard } from '../../ui/AIInsight'
import { ChannelHint } from '../../ui/ChannelHint'
import { HelpTip } from '../../ui/HelpTip'
import { HoverTip, Term } from '../../ui/Term'
import { PageHeader } from '../../ui/PageHeader'
import { Panel } from '../../ui/Panel'
import {
  backtestEmptyText, backtestExcessCell, backtestHitCell, backtestSamplesCell, backtestVerdictCell, GROUP_LABEL, headlineText, liveCollectingCell,
  liveAnswers, liveExcessCell, liveRecordCell, liveSettled, liveVerdictCell, presetSignalRow, pushHint, sessionWithPreset, shortDate, signalRowLink, sortRows, type LiveAnswer, type SignalCell,
} from './trackOverviewModel'
import { findPreset } from '../../screenerPresets'
import { SCREENER_INIT, readScreenerSession, writeScreenerSession } from '../../screenerFilters'
import { hashHref } from '../../ui/stateViewsModel'
import './strategy.css'

const HORIZONS = [5, 20, 60] as const
const readPreset = () => new URLSearchParams(location.hash.split('?')[1] ?? '').get('preset') ?? ''

const TONE_TEXT: Record<NonNullable<SignalCell['tone']>, string> = {
  up: 'up', down: 'down', warn: 'text-[var(--warn)]', muted: 'text-[var(--ink-3)]',
}

// v7-W3：去掉独立的“推送”列（12 行里 11 行是空的），支持推送的行把开关放在行尾。
const COLS = 8

/** 一格：值放在 L1 悬停里写口径；evidence 标明是回测还是上线（方案 7.2 第 1 项）。 */
function Cell({ cell, evidence, num = false, colSpan, trailing }: { cell: SignalCell | null; evidence: 'backtest' | 'live'; num?: boolean; colSpan?: number; trailing?: ReactNode }) {
  if (!cell) return <td colSpan={colSpan}>{trailing}</td>
  const body = <>
    <HoverTip tip={<span className="whitespace-pre-line">{cell.tip}</span>} data-evidence={evidence} className={num ? 'mono' : ''}>{cell.text}</HoverTip>
    {cell.sub && <div className="track-sub">{cell.sub}</div>}
  </>
  return (
    <td colSpan={colSpan} className={`align-top ${num ? 'num' : ''} ${cell.tone ? TONE_TEXT[cell.tone] : ''}`}>
      {trailing ? <div className="flex items-start justify-between gap-2"><div className="min-w-0">{body}</div>{trailing}</div> : body}
    </td>
  )
}

/** v7-W3：信号名称做成链接（策略 → 编辑页；选股方案 → 选股页并选中；仓位、择时 → 估值与温度计）。 */
function SignalName({ row }: { row: SignalRow }) {
  const link = signalRowLink(row)
  const tipId = useId()
  const label = link
    ? <a className="font-medium text-[var(--ink)] hover:underline" href={hashHref(link.href)} aria-describedby={row.desc ? tipId : undefined} data-jump="signal-row" onClick={() => { if (link.preset) selectScreenerPreset(link.preset) }}>{row.label}</a>
    : <span className="font-medium text-[var(--ink)]">{row.label}</span>
  if (!row.desc) return label
  return link ? <HoverTip tip={row.desc} focusable={false} tipId={tipId}>{label}</HoverTip> : <HoverTip tip={row.desc}>{label}</HoverTip>
}

/** 选股方案行：把选股页的会话换成这个方案（选股页进页时按会话恢复并选中它）。找不到方案时只跳页。 */
function selectScreenerPreset(id: string) {
  const preset = findPreset(id)
  if (preset) writeScreenerSession(sessionWithPreset(readScreenerSession(), SCREENER_INIT, preset))
}

function PushToggle({ row, onChange }: { row: SignalRow; onChange: (row: SignalRow, enabled: boolean) => void }) {
  if (!row.push.configurable) return null
  const on = row.push.enabled
  const Icon = on ? BellRing : BellOff
  return (
    <button type="button" className={`btn btn-ghost h-7 gap-1 px-2 text-xs ${on && row.push.master ? '' : 'text-[var(--ink-3)]'}`} aria-pressed={on}
      title={pushHint(row)} onClick={() => onChange(row, !on)}>
      <Icon className="h-3.5 w-3.5" aria-hidden="true" />{on ? '推送开' : '推送关'}
    </button>
  )
}

/**
 * v6-W3（方案 6.4）：信号表现表。表头分“历史回测”“上线以来”两组，没有一格同时出现两种来源；
 * 每个数字悬停写口径（对比谁、样本怎么数）。上线不满 30 个到期样本时平均超额和结论合成一格“积累中”。
 */
function OverviewTable({ data, onPush, preset, locate }: {
  data: SignalOverview; onPush: (row: SignalRow, enabled: boolean) => void
  preset: string; locate: (el: HTMLTableRowElement | null) => void
}) {
  const rows = sortRows(data.rows)
  const narrow = useNarrowTable()
  const h = data.horizon
  const target = presetSignalRow(rows, preset)
  const asOf = target ? readScreenerSession().filter.asOf : ''
  let lastGroup = ''
  return (
    <div className="track-table-wrap" data-ux-block="signal-table">
      {preset && !target && <p role="status" className="px-3 text-sm">没有找到这个选股方案的上线记录。</p>}
      <table className="table static track-overview">
        <thead>
          <tr>
            <th rowSpan={2} scope="col">信号</th>
            <th colSpan={4} scope="colgroup" className="track-colgroup" data-col="backtest">历史回测（用过去的数据算）</th>
            <th colSpan={3} scope="colgroup" className="track-colgroup" data-col="live">
              {data.liveSince ? `上线以来（本机 ${shortDate(data.liveSince)} 起）` : '上线以来（本机还没有记录）'}
            </th>
          </tr>
          <tr>
            <th className="num" data-col="backtest"><Term k="sampleSize">样本</Term><span className="sr-only">（回测）</span></th>
            <th className="num" data-col="backtest"><Term k="hitRate">命中率</Term><span className="sr-only">（回测）</span></th>
            <th className="num" data-col="backtest"><Term k="excess">平均超额</Term><span className="sr-only">（回测）</span></th>
            <th data-col="backtest">结论<span className="sr-only">（回测）</span></th>
            <th className="num" data-col="live"><Term k="liveTrack">记录 / 到期</Term><span className="sr-only">（上线）</span></th>
            <th className="num" data-col="live">平均超额<span className="sr-only">（上线）</span></th>
            <th data-col="live">结论<span className="sr-only">（上线）</span></th>
          </tr>
        </thead>
        <tbody>
          {rows.map((row) => {
            const head = row.group !== lastGroup
            lastGroup = row.group
            const bt = row.backtest
            const push = row.push.configurable ? <PushToggle row={row} onChange={onPush} /> : undefined
            return (
              <Fragment key={row.key}>
                {head && (
                  <tr className="track-group">
                    <th colSpan={COLS} scope="colgroup" className="text-xs font-semibold text-[var(--ink-2)]">{GROUP_LABEL[row.group]}</th>
                  </tr>
                )}
                <tr data-row={row.key} data-backtest={bt.verdict} data-live={row.live.verdict}
                  tabIndex={row === target ? -1 : undefined} className={row === target ? 'track-target' : undefined} ref={row === target && h === 20 ? locate : undefined}>
                  <td className="align-top">
                    <SignalName row={row} />
                    {row === target && <div className="text-xs text-[var(--ink-2)]">选股截面：{asOf || '最新'}，请核对日期</div>}
                  </td>
                  {bt.available
                    ? !narrow && <>
                      <Cell cell={backtestSamplesCell(row)} evidence="backtest" num />
                      <Cell cell={backtestHitCell(row)} evidence="backtest" num />
                      <Cell cell={backtestExcessCell(row)} evidence="backtest" num />
                      <Cell cell={backtestVerdictCell(row)} evidence="backtest" />
                    </>
                    : !narrow && <td colSpan={4} className="align-top text-xs text-[var(--ink-3)]">{backtestEmptyText(row)}</td>}
                  {narrow ? <td colSpan={COLS - 1}><SignalEvidence row={row} horizon={h} push={push} /></td> : <>
                    <Cell cell={liveRecordCell(row, h)} evidence="live" num />
                    {liveSettled(row)
                      ? <>
                        <Cell cell={liveExcessCell(row)} evidence="live" num />
                        <Cell cell={liveVerdictCell(row)} evidence="live" trailing={push} />
                      </>
                      : <Cell cell={liveCollectingCell(row, h)} evidence="live" colSpan={2} trailing={push} />}
                  </>}
                </tr>
              </Fragment>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

/** v11-P1：一个问题一个答案，下面一行小字写依据。 */
function Answer({ question, answer }: { question: string; answer: LiveAnswer }) {
  return (
    <div>
      <dt>{question}</dt>
      <dd>
        <strong className={answer.tone === 'warn' ? 'text-[var(--warn)]' : ''}>
          {answer.tip ? <HoverTip tip={<span className="whitespace-pre-line">{answer.tip}</span>} data-evidence={answer.evidence}>{answer.text}</HoverTip> : answer.text}
        </strong>
        <small>{answer.sub}</small>
      </dd>
    </div>
  )
}

/** 策略 · 信号表现（#/strategy/signals）：先答两个问题（对错、比拿着沪深300 多赚还是少赚），再是两段表；其下是“AI 解读这张表”和默认折叠的择时信号明细。读表说明在 ⓘ 里（L3）。 */
export default function StrategyHome() {
  const [horizon, setHorizon] = useState<(typeof HORIZONS)[number]>(20)
  const [preset, setPreset] = useState(readPreset)
  const located = useRef(false)
  useEffect(() => {
    const onHash = () => {
      located.current = false
      setPreset(readPreset())
      setHorizon(20)
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])
  const locate = useCallback((el: HTMLTableRowElement | null) => {
    if (!el || located.current) return
    located.current = true
    el.scrollIntoView({ block: 'center', inline: 'nearest' })
    // 定位时不触发名称的说明。按 Tab 仍可进入链接查看。
    el.focus({ preventScroll: true })
  }, [])
  const [data, setData] = useState<SignalOverview | null>(null)
  const [error, setError] = useState('')
  const [pushError, setPushError] = useState('')

  const requests = useLatest()
  const load = useCallback(async (h: number, active?: () => boolean) => {
    const task = requests.start()
    if (!active) {
      setError('')
      setData(null)
    }
    try {
      const next = await signalApi.overview(h, task.signal)
      if (!task.current() || (active && !active())) return
      if (next.horizon !== h) throw new Error('信号表现期限不符，请重试')
      setData(next)
    } catch (e) {
      if (task.current() && !active) setError(e instanceof Error ? e.message : String(e))
    }
  }, [requests])
  useEffect(() => { void load(horizon) }, [load, horizon])
  const updating = data?.rows.filter(row => row.backtest.updating).map(row => row.key).join(',')
  useVisibilityPoll(({ active }) => load(horizon, active), updating ? 60_000 : null, { key: horizon })

  const onPush = useCallback((row: SignalRow, enabled: boolean) => {
    setPushError('')
    signalApi.setPush(row.key, enabled).then(
      (res) => setData((cur) => cur && { ...cur, rows: cur.rows.map((r) => (r.kind === row.kind ? { ...r, push: res.push } : r)) }),
      (e: Error) => setPushError(e.message),
    )
  }, [])

  const answers = useMemo(() => (data ? liveAnswers(data) : null), [data])

  return (
    <div className="page">
      <PageHeader title="信号表现" page="signals" actions={
        <div className="seg" role="group" aria-label="看几个交易日后的表现">
          {HORIZONS.map((h) => (
            <button key={h} type="button" className={h === horizon ? 'on' : ''} aria-pressed={h === horizon}
              onClick={() => { if (h !== horizon) { requests.cancel(); setData(null); setHorizon(h) } }}>{h} 日</button>
          ))}
        </div>
      } />

      {data && (
        <p role="note" className="m-0 text-sm text-[var(--ink-2)]" data-ux-block="signal-live-since">
          {headlineText(data)}
          <HelpTip helpKey="signal-live-since" label="上线以来怎么算" className="ml-1 align-middle" />
        </p>
      )}

      {answers && (
        <section className="panel track-answers" aria-label="首页仓位建议的上线表现" data-ux-block="position-verdict">
          <h2>首页仓位建议，上线以来</h2>
          <dl>
            <Answer question="对了几次，错了几次" answer={answers.hit} />
            <Answer question="和一直拿着沪深300 比" answer={answers.money} />
          </dl>
        </section>
      )}

      <Panel title="各类信号" meta={`看 ${horizon} 日后`} className="track-panel" aria-label="信号表现" data-ux-block="track-overview" helpKey="signal-overview"
        error={error || undefined} onRetry={() => load(horizon)}
        loading={!error && !data} loadingLabel="正在汇总信号表现…">
        {data && <OverviewTable data={data} onPush={onPush} preset={preset} locate={locate} />}
        <ChannelHint feature="timing" active={!!data?.rows.some((row) => row.push.configurable && row.push.enabled && row.push.master)} className="px-3 py-2" />
        {pushError && <p role="alert" className="m-0 px-3 py-2 text-xs text-[var(--warn)]">推送开关没改成：{pushError}</p>}
      </Panel>

      {/* 没配模型时是规则摘要（基于两段结构，不提分档）；数字走 EvidenceText。 */}
      {data && <AIInsightCard key={updating} kind="track_overview" subject={String(horizon)} title="AI 解读这张表" ruleTitle="这张表说明了什么" />}

      <Signals collapsed />
    </div>
  )
}
