import { useCallback, useEffect, useRef, useState } from 'react'
import { CheckCircle2, CircleDashed, CircleSlash, LoaderCircle, Pause, Play, TriangleAlert } from 'lucide-react'
import { api, type InitPhase, type InitStatus } from '../../api'
import { INIT_PHASE_STATE_TEXT, initHasProgress, initHeadline, initNow, initPhaseNote, initPhasePercent, initSettledSignature, initVisible } from '../../initModel'
import { ErrorState } from '../../ui/StateViews'

const errorText = (e: unknown) => (e instanceof Error ? e.message : String(e)) || '未知错误'

function PhaseIcon({ phase }: { phase: InitPhase }) {
  switch (phase.state) {
    case 'done': return <CheckCircle2 className="h-4 w-4 shrink-0 text-[var(--ok)]" aria-hidden />
    case 'running': return <LoaderCircle className="h-4 w-4 shrink-0 animate-spin text-[var(--accent)] motion-reduce:animate-none" aria-hidden />
    case 'partial':
    case 'failed': return <TriangleAlert className="h-4 w-4 shrink-0 text-[var(--warn)]" aria-hidden />
    case 'skipped': return <CircleSlash className="h-4 w-4 shrink-0 text-[var(--ink-3)]" aria-hidden />
    default: return <CircleDashed className="h-4 w-4 shrink-0 text-[var(--ink-3)]" aria-hidden />
  }
}

/**
 * V3：首次初始化进度。初始化期间每 3 秒读取一次状态，某个阶段结束就调用 onPhaseSettled 让页面重新加载数据
 * （阶段首尾相接，任务结束事件可能被下一个阶段的开始盖住，不能只靠它刷新）。
 * full：首页还没有任何温度时的整块进度；compact：已有温度、后台仍在补数据时的一条进度带。
 */
export function InitProgress({ variant, onPhaseSettled }: { variant: 'full' | 'compact'; onPhaseSettled?: () => void }) {
  const [status, setStatus] = useState<InitStatus | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const settled = useRef<string | null>(null)
  const latestCallback = useRef(onPhaseSettled)
  useEffect(() => { latestCallback.current = onPhaseSettled })

  const apply = useCallback((next: InitStatus) => {
    setStatus(next)
    const signature = initSettledSignature(next)
    if (settled.current !== null && signature !== settled.current) latestCallback.current?.()
    settled.current = signature
  }, [])

  useEffect(() => {
    let disposed = false
    let timer: number | undefined
    const poll = async () => {
      let next: InitStatus | null = null
      try {
        next = await api.initStatus()
        if (!disposed) apply(next)
      } catch {
        // 下一轮重试
      }
      if (disposed) return
      const delay = next?.state === 'running' ? 3000 : next?.state === 'paused' ? 10000 : 30000
      timer = window.setTimeout(() => { void poll() }, delay)
    }
    void poll()
    return () => {
      disposed = true
      window.clearTimeout(timer)
    }
  }, [apply])

  const act = async (action: 'start' | 'pause' | 'resume') => {
    setBusy(true)
    setError('')
    try {
      apply(await api.initAction(action))
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }

  if (!status) return null
  const needsStart = status.state === 'idle' && status.needed
  if (variant === 'compact' && !initVisible(status)) return null
  if (variant === 'full' && !initVisible(status) && !needsStart && status.state !== 'done') return null

  const controls = (
    <div className="flex flex-wrap items-center gap-2">
      {status.state === 'running' && (
        <button type="button" className="btn btn-ghost h-7 px-2 text-xs" disabled={busy} onClick={() => act('pause')}>
          <Pause className="h-3.5 w-3.5" />暂停
        </button>
      )}
      {status.state === 'paused' && (
        <button type="button" className="btn btn-primary h-7 px-2 text-xs" disabled={busy} onClick={() => act('resume')}>
          <Play className="h-3.5 w-3.5" />继续
        </button>
      )}
      {needsStart && (
        <button type="button" className="btn btn-primary" disabled={busy} onClick={() => act('start')}>
          <Play className="h-3.5 w-3.5" />{busy ? '正在开始…' : '开始初始化'}
        </button>
      )}
    </div>
  )

  if (variant === 'compact') {
    return (
      <section className="notice flex flex-wrap items-center gap-x-3 gap-y-1.5" aria-label="初始化进度" role="status">
        <LoaderCircle className={`h-4 w-4 shrink-0 text-[var(--accent)] ${status.state === 'running' ? 'animate-spin motion-reduce:animate-none' : ''}`} aria-hidden />
        <span className="font-medium">{initHeadline(status)}</span>
        <ol className="m-0 flex list-none flex-wrap items-center gap-x-3 gap-y-1 p-0 text-xs">
          {status.phases.map((phase) => (
            <li key={phase.key} className="flex items-center gap-1" title={`${INIT_PHASE_STATE_TEXT[phase.state]} · 解锁：${phase.unlocks}${phase.detail ? ` · ${phase.detail}` : ''}`}>
              <PhaseIcon phase={phase} />
              <span className={phase.state === 'done' ? 'text-[var(--ink)]' : 'text-[var(--ink-2)]'}>{phase.label}</span>
              {initHasProgress(phase) && <span className="mono text-[var(--ink-3)]">{initPhasePercent(phase)}%</span>}
            </li>
          ))}
        </ol>
        {(status.waiting || initNow(status)) && <span className="muted text-xs tabular-nums">{status.waiting || initNow(status)}</span>}
        <div className="ml-auto">{controls}</div>
        {error && <span className="error text-xs" role="alert">{error}</span>}
      </section>
    )
  }

  return (
    <section className="panel p-5" aria-label="初始化进度">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="m-0 text-base font-semibold">{initHeadline(status)}</h2>
          <p className="muted mt-1 mb-0 text-xs">
            {needsStart
              ? '定时任务未开启，需要手动开始。初始化会分阶段补齐数据，每完成一个阶段就解锁对应功能。'
              : '不需要点任何按钮：系统会自动分阶段补齐数据，每完成一个阶段就解锁对应功能，本页自动刷新。'}
          </p>
        </div>
        {controls}
      </div>
      <ol className="m-0 mt-4 grid list-none gap-2 p-0">
        {status.phases.map((phase, index) => {
          const percent = initPhasePercent(phase)
          return (
            <li key={phase.key} className="rounded-lg border border-[var(--line)] bg-[var(--bg-subtle)] px-3 py-2.5">
              <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                <PhaseIcon phase={phase} />
                <span className="text-sm font-semibold text-[var(--ink)]">{index + 1}. {phase.label}</span>
                <span className="text-xs text-[var(--ink-2)]">解锁：{phase.unlocks}</span>
                <span className={`ml-auto text-xs ${phase.state === 'partial' || phase.state === 'failed' ? 'text-[var(--warn)]' : 'text-[var(--ink-3)]'}`}>{INIT_PHASE_STATE_TEXT[phase.state]}</span>
              </div>
              {initHasProgress(phase) && percent !== null && (
                <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-[var(--line)]" role="progressbar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={percent} aria-label={`${phase.label}进度`}>
                  <div className="h-full rounded-full bg-[var(--accent)]" style={{ width: `${percent}%` }} />
                </div>
              )}
              {initPhaseNote(phase, status) && <p className="muted mt-1.5 mb-0 text-xs">{initPhaseNote(phase, status)}</p>}
            </li>
          )
        })}
      </ol>
      {status.waiting && <p className="muted mt-3 mb-0 text-xs" role="status">{status.waiting}</p>}
      {error && <ErrorState error={error} className="mt-3 mb-0" />}
    </section>
  )
}
