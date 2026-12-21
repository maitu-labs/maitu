import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { History, Play, RotateCw } from 'lucide-react'
import { api, ApiError, type ScreenerBacktestJob } from '../api'
import { pct, signedPct } from '../fmt'
import { multiFactorHref, replayPrefill } from '../multiFactor'
import type { ScreenerFilter } from '../screenerFilters'
import { HelpTip } from '../ui/HelpTip'
import { Term } from '../ui/Term'
import { backtestKey, backtestProgressText, backtestRequest } from './nlModel'
import { backtestedOnText, beijingDay, readBacktestCache, wideHint, writeBacktestEntry, type BacktestEntry } from './backtestCache'

// v4 P11：选股结果表上方“这组条件过去 3 年回测”（方案 7.5）。
// v7 W4（方案 5.5、C2）：不再进页、改条件后自动排队——点“回测这组条件”才跑（盘中不占后端算力）。
// 点过的条件记在本地：跑完的再进来直接显示结果和“回测于 mm-dd”；离开时还在跑的，回来按任务 id 接着查，不重新发起。

const POLL_MS = 3000

const storage = {
  get: (k: string) => { try { return localStorage.getItem(k) } catch { return null } },
  set: (k: string, v: string) => { try { localStorage.setItem(k, v) } catch { /* optional */ } },
}
const cached = (key: string): BacktestEntry | undefined => readBacktestCache(storage.get)[key]
const remember = (key: string, entry: BacktestEntry | null) => writeBacktestEntry(storage.get, storage.set, key, entry)

type Props = {
  filter: ScreenerFilter
  /** 当前结果已按这组条件筛完（没有在加载）。 */
  ready: boolean
  /** 不回测的原因（场内基金、历史截面等）；为空时可以回测。 */
  disabledReason?: string
  /** 这组条件命中多少只（超过 500 只时提示先收窄，仍可回测）。 */
  total?: number
}

export default function ConditionBacktest({ filter, ready, disabledReason, total }: Props) {
  const req = useMemo(() => backtestRequest(filter), [filter])
  const key = useMemo(() => backtestKey(req), [req])
  const [job, setJob] = useState<ScreenerBacktestJob | null>(null)
  const [doneAt, setDoneAt] = useState('')
  const [error, setError] = useState('')
  // 用户对哪组条件点了几次“回测”（含重试、重新回测）。按条件记：换了条件就回到“没点过”，不会替新条件自动发起。
  const [clicks, setClicks] = useState<{ key: string; n: number }>({ key: '', n: 0 })
  const clicked = clicks.key === key ? clicks.n : 0
  const lastId = useRef('')

  useEffect(() => {
    if (disabledReason) return
    let stopped = false
    let timer = 0
    setError('')
    const settle = (j: ScreenerBacktestJob) => {
      setJob(j)
      if (j.state === 'queued' || j.state === 'running') { poll(j.id, POLL_MS); return }
      if (j.state === 'done' && j.result) {
        const day = beijingDay(Date.now())
        setDoneAt(day)
        remember(key, { id: j.id, result: j.result, doneAt: day, at: Date.now() })
      } else {
        remember(key, null) // 失败的不记，下次再点重新算
      }
    }
    const poll = (id: string, delay: number) => {
      timer = window.setTimeout(() => {
        api.screenerBacktest(id).then((j) => { if (!stopped) settle(j) }, (e: Error) => {
          if (stopped) return
          // 服务重启后任务没了：忘掉这条记录，回到“回测这组条件”按钮。
          if (e instanceof ApiError && e.status === 404) { remember(key, null); setJob(null); return }
          setError(e.message)
        })
      }, delay)
    }
    const entry = cached(key)
    if (clicked === 0) {
      // 进页或换条件：只看本地记录，不发起回测。
      setDoneAt(entry?.doneAt ?? '')
      if (entry?.result) setJob({ id: entry.id, state: 'done', position: 0, elapsedMs: 0, estimateSec: 0, result: entry.result })
      else {
        setJob(null)
        if (entry) poll(entry.id, 0) // 上次离开时还在跑：接着查
      }
      return () => { stopped = true; window.clearTimeout(timer) }
    }
    if (!ready) return
    // 撤掉本组件上一次发起、已被这次取代的排队任务（已在跑的服务端会跑完留作缓存）。
    const replaces = lastId.current && lastId.current !== entry?.id ? lastId.current : undefined
    api.startScreenerBacktest({ ...req, replaces }).then((j) => {
      lastId.current = j.id
      if (j.state === 'queued' || j.state === 'running') remember(key, { id: j.id, at: Date.now() })
      if (!stopped) settle(j)
    }, (e: unknown) => { if (!stopped) setError(e instanceof ApiError || e instanceof Error ? e.message : String(e)) })
    return () => { stopped = true; window.clearTimeout(timer) }
    // key 已包含 req 的全部内容
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, ready, disabledReason, clicked])

  const start = () => {
    remember(key, null)
    setJob(null)
    setDoneAt('')
    setClicks((c) => ({ key, n: (c.key === key ? c.n : 0) + 1 }))
  }
  const r = job?.state === 'done' ? job.result : undefined
  const replay = r ? replayPrefill(r.spec) : undefined
  const hint = wideHint(total)
  let body: ReactNode
  if (disabledReason) {
    body = <span className="text-[var(--ink-3)]">{disabledReason}</span>
  } else if (error) {
    body = <><span className="text-[var(--ink-2)]">{error}</span><button type="button" className="btn btn-ghost h-6 px-1.5 text-xs" onClick={start}><RotateCw className="h-3 w-3" />重试</button></>
  } else if (!job && clicked === 0 && !cached(key)) {
    body = (
      <>
        <button type="button" className="btn h-6 px-2 text-xs" disabled={!ready} onClick={start}
          title="按这组条件，每个月按当时的数据重新筛一遍、挑前 10 只等权持有，看过去 3 年的年化、超额与最大回撤">
          <Play className="h-3 w-3" aria-hidden="true" />回测这组条件（过去 3 年，约 3–4 分钟）
        </button>
        {hint && <span className="text-[var(--warn)]">{hint}</span>}
      </>
    )
  } else if (!job) {
    body = <span className="text-[var(--ink-2)]" role="status">{clicked ? '正在提交回测…' : '正在查询上次的回测…'}</span>
  } else if (job.state === 'queued' || job.state === 'running') {
    body = <span className="text-[var(--ink-2)]" role="status">{backtestProgressText(job.state, job.position, job.elapsedMs, job.estimateSec)}</span>
  } else if (job.state === 'failed') {
    body = <><span className="text-[var(--ink-2)]">{job.error}</span><button type="button" className="btn btn-ghost h-6 px-1.5 text-xs" onClick={start}><RotateCw className="h-3 w-3" />重试</button></>
  } else if (r && !r.usable) {
    body = <span className="text-[var(--ink-2)]">样本不够，不给年化：{r.reason}</span>
  } else if (r) {
    body = (
      <>
        <span className="text-[var(--ink)]">
          <Term k="cagr">年化</Term> <b className={`mono ${r.cagr >= 0 ? 'up' : 'down'}`}>{signedPct(r.cagr, 1)}</b>
          ，沪深300 <span className="mono">{signedPct(r.benchCAGR, 1)}</span>
          ，<Term k="excess">超额</Term> <b className={`mono ${r.excessCAGR >= 0 ? 'up' : 'down'}`}>{signedPct(r.excessCAGR, 1)}</b>
          ，<Term k="maxDD">最大回撤</Term> <span className="mono">{pct(r.maxDD, 1)}</span>
        </span>
        <span className="text-[var(--ink-3)]">{r.from} ~ {r.to} · {r.ranking}挑前 10 只、每月调仓</span>
      </>
    )
  }
  const finished = job?.state === 'done' && !disabledReason && !error
  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1 border-b border-[var(--line)] bg-[var(--bg-subtle)] px-4 py-2 text-xs"
      data-ux-block="condition-backtest" data-help-key="condition-backtest" title={r?.note}>
      <History className="h-3.5 w-3.5 text-[var(--accent)]" aria-hidden="true" />
      <strong className="text-[var(--ink)]">这组条件过去 3 年回测</strong>
      <HelpTip helpKey="condition-backtest" label="这组条件过去 3 年回测" />
      {body}
      {finished && (
        <span className="ml-auto inline-flex items-center gap-2">
          {doneAt && <span className="mono text-[var(--ink-3)]">{backtestedOnText(doneAt)}</span>}
          <button type="button" className="btn btn-ghost h-6 px-1.5 text-xs" disabled={!ready} onClick={start} title="按最新数据重新回测这组条件（约 3–4 分钟）"><RotateCw className="h-3 w-3" />重新回测</button>
          {replay && <a className="text-[var(--accent)] no-underline hover:underline" href={multiFactorHref(replay)} title="在多因子回测里用同一方案复算，看净值曲线与每次调仓">复算 →</a>}
        </span>
      )}
    </div>
  )
}
