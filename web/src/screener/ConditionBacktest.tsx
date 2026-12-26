import { useEffect, useEffectEvent, useMemo, useRef, useState, type ReactNode } from 'react'
import { History, Play, RotateCw } from 'lucide-react'
import { api, ApiError, type ScreenerBacktestJob } from '../api'
import { pct, signedPct } from '../fmt'
import { multiFactorHref, replayPrefill } from '../multiFactor'
import type { ScreenerFilter } from '../screenerFilters'
import { useVisibilityPoll } from '../hooks/useVisibilityPoll'
import { HelpTip } from '../ui/HelpTip'
import { Term } from '../ui/Term'
import { backtestKey, backtestProgressText, backtestRequest } from './nlModel'
import { backtestedOnText, beijingDay, readBacktestCache, wideHint, writeBacktestEntry, type BacktestEntry } from './backtestCache'

// v4 P11：选股结果表上方“这组条件过去 3 年回测”（方案 7.5）。
// v7 W4（方案 5.5、C2）：不再进页、改条件后自动排队——只有点“回测这组条件”（或重试、重新回测）才发起，一次点击一次请求。
// 离开时还在排队或在跑的条件记在本地，回来按任务 id 接着查，不重新发起；跑完的只记“算过”，回来自动再提交一次，由服务端决定用不用上次的结果。

const POLL_MS = 3000

const storage = {
  get: (k: string) => { try { return localStorage.getItem(k) } catch { return null } },
  set: (k: string, v: string) => { try { localStorage.setItem(k, v) } catch { /* optional */ } },
}
const cached = (key: string): BacktestEntry | undefined => readBacktestCache(storage.get)[key]
const remember = (key: string, entry: BacktestEntry | null) => writeBacktestEntry(storage.get, storage.set, key, entry)

/** 这一行当前显示什么：idle 是“回测这组条件”按钮。 */
type View = { k: 'idle' } | { k: 'loading'; text: string } | { k: 'job'; job: ScreenerBacktestJob } | { k: 'error'; msg: string }

type Props = {
  onFilled: () => void
  filter: ScreenerFilter
  calendarRevision: number | undefined
  dataVersion: string | undefined
  /** 当前结果已按这组条件筛完（没有在加载）；没筛完时按钮不可点。 */
  ready: boolean
  /** 不回测的原因（场内基金、历史截面等）；为空时可以回测。 */
  disabledReason?: string
  /** 这组条件命中多少只（超过 500 只时提示先收窄，仍可回测）。 */
  total?: number
}

export default function ConditionBacktest({ onFilled, filter, calendarRevision, dataVersion, ready, disabledReason, total }: Props) {
  const req = useMemo(() => backtestRequest(filter), [filter])
  const key = useMemo(() => calendarRevision == null || !dataVersion ? '' : backtestKey(req, calendarRevision, dataVersion), [req, calendarRevision, dataVersion])
  const [view, setView] = useState<View>({ k: 'idle' })
  const [deferred, setDeferred] = useState('')
  const [gap, setGap] = useState<{ key: string; message: string }>()
  const benchmark = gap?.key === key ? gap.message : ''
  useVisibilityPoll(async ({ active }) => {
    const p = await api.multiFactorBenchmark(req).catch(() => null)
    if (!p || !active()) return
    if (benchmark && !p.screener) onFilled()
    setGap({ key, message: p.screener ?? '' })
  }, ready && key && !disabledReason && (gap?.key !== key || benchmark) ? 10_000 : null, { immediate: true, key })
  const [revisit, setRevisit] = useState('')
  const [doneAt, setDoneAt] = useState('')
  const lastId = useRef('')
  // 每次换条件或重新发起都换一个令牌；旧令牌的回调（轮询、提交结果）一律丢弃。
  const token = useRef(0)
  const timer = useRef(0)
  const stop = () => { token.current += 1; window.clearTimeout(timer.current) }

  /** 收到任务状态：排队或在跑就 3 秒后再查；跑完记到本地。 */
  const settle = (j: ScreenerBacktestJob, k: string, t: number) => {
    if (t !== token.current) return
    setView({ k: 'job', job: j })
    if (j.state === 'queued' || j.state === 'running') { follow(j.id, k, POLL_MS); return }
    if (j.state === 'done' && j.result) setDoneAt(j.completedAt ? beijingDay(Date.parse(j.completedAt)) : '')
    // 算完的只记“算过”，不记结果：本地的键里没有股票清单、简称这些，记结果的话改了 ST 之后会一直显示旧数。
    // 回到这组条件时自动再提交一次，数据没变的话服务端零点几秒就返回上次的结果。失败的不记，下次再点重新算。
    remember(k, j.state === 'done' && j.result ? { id: j.id, done: true, at: Date.now() } : null)
  }
  const follow = (id: string, k: string, delay: number) => {
    const t = token.current
    timer.current = window.setTimeout(() => {
      api.screenerBacktest(id).then((j) => settle(j, k, t), (e: Error) => {
        if (t !== token.current) return
        // 任务在服务端已经没了（被新任务取代的排队任务、服务重启）：忘掉这条记录，回到按钮。
        if (e instanceof ApiError && e.status === 404) { remember(k, null); setView({ k: 'idle' }); return }
        setView({ k: 'error', msg: e.message })
      })
    }, delay)
  }

  // 进页、换条件：只看本地记录。没点过的条件、键变了（数据版本或日历变了）的条件不发起回测。
  useEffect(() => {
    stop()
    setDoneAt('')
    setRevisit('')
    const entry = disabledReason || !key ? undefined : cached(key)
    if (entry?.done) {
      setView({ k: 'loading', text: '正在取上次的回测…' })
      setRevisit(key) // 这组条件算完过：自动再提交一次（见下面的 revisit）
    } else if (entry) {
      setView({ k: 'loading', text: '正在查询上次的回测…' })
      follow(entry.id, key, 0) // 上次离开时还在跑：接着查
    } else {
      setView({ k: 'idle' })
    }
    return stop
    // follow / stop 只读 ref 与稳定的 setState
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, disabledReason])

  /** 点“回测这组条件”、重试、重新回测：一次点击发一次请求。 */
  const start = () => {
    if (!ready || !key || disabledReason) return
    if (benchmark) { setDeferred(JSON.stringify(req)); return }
    submit(false)
  }
  /** auto：回到算完过的条件时自动提交，不强制重算；失败了回到按钮，不报错。 */
  const submit = (auto: boolean) => {
    stop()
    remember(key, null)
    setDoneAt('')
    setView({ k: 'loading', text: auto ? '正在取上次的回测…' : '正在提交回测…' })
    const t = token.current
    const k = key
    // 撤掉本组件上一次发起、已被这次取代的排队任务（已在跑的服务端会跑完；同一任务服务端不撤）。
    api.startScreenerBacktest({ ...req, force: !auto && view.k === 'job' && view.job.state === 'done', replaces: lastId.current || undefined }).then((j) => {
      lastId.current = j.id
      if (j.state === 'queued' || j.state === 'running') remember(k, { id: j.id, at: Date.now() })
      settle(j, k, t)
    }, (e: unknown) => {
      if (t !== token.current) return
      setView(auto ? { k: 'idle' } : { k: 'error', msg: e instanceof ApiError || e instanceof Error ? e.message : String(e) })
    })
  }

  // 回到算完过的同一组条件（键里的数据版本和日历都没变）：自动提交一次非强制的回测，由服务端的结果缓存决定要不要真算。
  const again = useEffectEvent(() => { if (benchmark) setView({ k: 'idle' }); else submit(true) })
  useEffect(() => {
    if (!revisit) return
    setRevisit('')
    if (revisit === key && !disabledReason) again()
  }, [revisit, key, disabledReason])

  // 只接续用户明确点过且条件未变的回测，等列表刷新拿到新的数据版本再发起。
  const resume = useEffectEvent(start)
  useEffect(() => {
    if (!deferred) return
    if (deferred !== JSON.stringify(req) || disabledReason) { setDeferred(''); return }
    if (benchmark || !ready || !key) return
    setDeferred('')
    resume()
  }, [benchmark, deferred, ready, key, req, disabledReason])

  const job = view.k === 'job' ? view.job : undefined
  const r = job?.state === 'done' ? job.result : undefined
  const replay = r ? replayPrefill(r.spec) : undefined
  const hint = wideHint(total)
  const retry = <button type="button" className="btn btn-ghost h-6 px-1.5 text-xs" disabled={!ready} onClick={start}><RotateCw className="h-3 w-3" />重试</button>
  let body: ReactNode
  if (disabledReason) {
    body = <>
      <button type="button" className="btn h-6 px-2 text-xs" disabled>回测这组条件</button>
      <span className="text-[var(--ink-3)]">{disabledReason}</span>
    </>
  } else if (benchmark && deferred) {
    body = <span role="status">{benchmark}，补齐后自动回测</span>
  } else if (view.k === 'error') {
    body = <><span className="text-[var(--ink-2)]">{view.msg}</span>{retry}</>
  } else if (view.k === 'idle') {
    body = (
      <>
        <button type="button" className="btn h-6 px-2 text-xs" disabled={!ready} onClick={start}
          title="按这组条件，每个月按当时的数据重新筛一遍、挑前 10 只等权持有，看过去 3 年的年化、超额与最大回撤">
          <Play className="h-3 w-3" aria-hidden="true" />回测这组条件（过去 3 年，通常不到半分钟）
        </button>
        {hint && <span className="text-[var(--ink-3)]">{hint}</span>}
      </>
    )
  } else if (view.k === 'loading') {
    body = <span className="text-[var(--ink-2)]" role="status">{view.text}</span>
  } else if (job && (job.state === 'queued' || job.state === 'running')) {
    body = <span className="text-[var(--ink-2)]" role="status">{backtestProgressText(job.state, job.position, job.elapsedMs, job.estimateSec, job.queuedBehind)}</span>
  } else if (job?.state === 'failed') {
    body = <><span className="text-[var(--ink-2)]">{job.error}</span>{retry}</>
  } else if (r && !r.usable) {
    body = <span className="text-[var(--ink-2)]">样本不够，不给年化：{r.reason}</span>
  } else if (r) {
    body = (
      <>
        <span className="text-[var(--ink)]">
          <Term k="cagr">年化</Term> <b className={`mono ${r.cagr >= 0 ? 'up' : 'down'}`}>{signedPct(r.cagr, 1)}</b>
          ，沪深300 全收益（含分红）<span className="mono">{signedPct(r.benchCAGR, 1)}</span>
          ，<Term k="excess">超额</Term> <b className={`mono ${r.excessCAGR >= 0 ? 'up' : 'down'}`}>{signedPct(r.excessCAGR, 1)}</b>
          ，<Term k="maxDD">最大回撤</Term> <span className="mono">{pct(r.maxDD, 1)}</span>
        </span>
        <span className="text-[var(--ink-3)]">{r.from} ~ {r.to} · {r.ranking}挑前 10 只、每月调仓</span>
      </>
    )
  }
  const finished = job?.state === 'done' && !disabledReason
  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1 border-b border-[var(--line)] bg-[var(--bg-subtle)] px-4 py-2 text-xs"
      data-ux-block="condition-backtest" data-help-key="condition-backtest" title={r ? [r.note, ...(r.warnings ?? [])].join('\n') : undefined}>
      <History className="h-3.5 w-3.5 text-[var(--accent)]" aria-hidden="true" />
      <strong className="text-[var(--ink)]">这组条件过去 3 年回测</strong>
      <HelpTip helpKey="condition-backtest" label="这组条件过去 3 年回测" />
      {body}
      {finished && (
        <span className="ml-auto inline-flex items-center gap-2">
          {doneAt && <span className="mono text-[var(--ink-3)]">{backtestedOnText(doneAt)}</span>}
          <button type="button" className="btn btn-ghost h-6 px-1.5 text-xs" disabled={!ready} onClick={start} title="按最新数据重新回测这组条件（通常不到半分钟）"><RotateCw className="h-3 w-3" />重新回测</button>
          {replay && <a className="text-[var(--accent)] no-underline hover:underline" href={multiFactorHref(replay)} title="在多因子回测里用同一方案复算，看净值曲线与每次调仓">复算 →</a>}
        </span>
      )}
    </div>
  )
}
