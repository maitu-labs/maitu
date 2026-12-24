import { useCallback, useEffect, useRef, useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { api, type FactorResearchResp } from '../../api'
import type { FactorResearchFreshness } from '../../api/types'
import FactorResearchPanel from './FactorResearchPanel'
import { ErrorState, LoadingState } from '../../ui/StateViews'
import { pageHref } from '../../navigationModel'
import { PageHeader } from '../../ui/PageHeader'
import { factorAsOfText, factorWaitText } from './factorsModel'

type Research = FactorResearchResp & FactorResearchFreshness

// 后台算最新一期时隔几秒重取一次；最多约 5 分钟（首次全量约 1–2 分钟，ARM 小机器更慢）。
const POLL_MS = 5000
const POLL_MAX = 60
// 一次都没算过时要等到有结果为止，前面可能还有别的计算在排：最多约 30 分钟。
const PENDING_POLL_MAX = 360

/**
 * V16：研究区“因子研究”（#/research/factors）。结果面板复用选股页的 FactorResearchPanel，
 * 面板先给一句话结论与强弱图（V13），原表折叠为“明细”；样本不足时给出“缺什么 · 怎么补”。选股页的因子研究 tab 已移到这里。
 * v5 W9：标题下的介绍句删掉（Rank IC、IR 的解释改成列名上的术语悬停，页面用途在标题 ⓘ 里）。
 * v7-W5：进页先显示上一次算好的结果，顶部一行写“基于 mm-dd 的数据”；本地数据更新了就在后台算最新一期，算完自动换上。
 * 一次都没算过时才整块等待（首次约 1–2 分钟）：接口先回 pending，页面隔几秒再问，排队时写明在等什么。
 */
export default function FactorsPage() {
  const [research, setResearch] = useState<Research | null>(null)
  const [waiting, setWaiting] = useState<FactorResearchFreshness | null>(null)
  const [busy, setBusy] = useState(true)
  const [error, setError] = useState('')
  const polls = useRef(0)
  const timer = useRef(0)
  const alive = useRef(true)

  const load = useCallback((manual: boolean) => {
    window.clearTimeout(timer.current)
    if (manual) polls.current = 0
    setBusy(true)
    setError('')
    let pending = false
    api.factorResearch().then((r) => {
      if (!alive.current) return // 已经离开这一页：不再接着问，排队的那份由后端撤掉
      const next = r as Research
      if (next.pending) {
        if (polls.current >= PENDING_POLL_MAX) {
          setError('等了很久还没算完，稍后再点重试')
          return
        }
        pending = true
        polls.current += 1
        setWaiting(next)
        timer.current = window.setTimeout(() => load(false), POLL_MS)
        return
      }
      setResearch(next)
      if (next.stale && next.updating && polls.current < POLL_MAX) {
        polls.current += 1
        timer.current = window.setTimeout(() => load(false), POLL_MS)
      }
    }, (e: unknown) => setError(e instanceof Error ? e.message : String(e))).finally(() => {
      if (pending) return
      setWaiting(null)
      setBusy(false)
    })
  }, [])

  useEffect(() => {
    alive.current = true
    load(true)
    return () => {
      alive.current = false
      window.clearTimeout(timer.current)
    }
  }, [load])

  const waitText = factorWaitText(waiting)
  const asOf = research ? factorAsOfText(research, polls.current >= POLL_MAX) : ''

  return (
    <div className="page" data-ux-block="factor-research">
      <PageHeader title="因子研究" page="factors" actions={<>
        <a className="btn btn-ghost no-underline" href={pageHref('screener')}>用因子选股</a>
        <button type="button" className="btn" disabled={busy} onClick={() => load(true)}>
          <RefreshCw className={`h-3.5 w-3.5 ${busy ? 'animate-spin motion-reduce:animate-none' : ''}`} aria-hidden />
          刷新结果
        </button>
      </>} />
      {asOf && !error && (
        <p className="mb-2 text-xs text-[var(--ink-2)]" data-factor-asof="" data-stale={research?.stale ? '1' : '0'} role="status">{asOf}</p>
      )}
      {error && !research
        ? <ErrorState title="因子研究计算失败" error={error} onRetry={() => load(true)} />
        : busy && !research
          ? <section className="panel"><LoadingState inline className="px-4 py-5" label="正在逐只统计全市场各月的因子和之后的收益，第一次要一两分钟（之后进页直接显示上次的结果）…" />{waitText && <p className="m-0 px-4 pb-4 text-xs text-[var(--ink-2)]" data-factor-wait="" role="status">{waitText}</p>}</section>
          : research && <FactorResearchPanel research={research} />}
    </div>
  )
}
