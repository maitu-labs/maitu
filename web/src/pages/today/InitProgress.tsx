import { useState } from 'react'
import { CheckCircle2, CircleDashed, CircleSlash, LoaderCircle, Pause, Play, TriangleAlert } from 'lucide-react'
import { changeInit } from '../../hooks/useInitStatus'
import { useOnboarding } from '../../onboarding/useOnboarding'
import { type InitPhase, type InitStatus } from '../../api'
import { INIT_PHASE_STATE_TEXT, initHasProgress, initHeadline, initNow, initPhaseNote, initPhasePercent, initScreenerReady, initVisible } from '../../initModel'
import { ErrorState } from '../../ui/StateViews'

const errorText = (e: unknown) => (e instanceof Error ? e.message : String(e)) || '未知错误'

function pausedPhase(phase: InitPhase, status: InitStatus) {
  return status.state === 'paused' && phase.key !== 'boards' && phase.state === 'running'
}

function PhaseIcon({ phase, status }: { phase: InitPhase; status: InitStatus }) {
  if (pausedPhase(phase, status)) return <Pause className="h-4 w-4 shrink-0 text-[var(--ink-3)]" aria-hidden />
  switch (phase.state) {
    case 'done': return <CheckCircle2 className="h-4 w-4 shrink-0 text-[var(--ok)]" aria-hidden />
    case 'running': return <LoaderCircle className="h-4 w-4 shrink-0 animate-spin text-[var(--accent)] motion-reduce:animate-none" aria-hidden />
    case 'partial':
    case 'failed': return <TriangleAlert className="h-4 w-4 shrink-0 text-[var(--warn)]" aria-hidden />
    case 'skipped': return <CircleSlash className="h-4 w-4 shrink-0 text-[var(--ink-3)]" aria-hidden />
    default: return <CircleDashed className="h-4 w-4 shrink-0 text-[var(--ink-3)]" aria-hidden />
  }
}

export function InitProgress({ variant, status }: { variant: 'full' | 'compact'; status: InitStatus }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const { data } = useOnboarding(initVisible(status))
  const canScreen = initScreenerReady(status, data?.facts.screenerPending === false)

  const act = async (action: 'start' | 'pause' | 'resume') => {
    setBusy(true)
    setError('')
    try {
      await changeInit(action)
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }

  const waiting = status.state === 'paused' ? '' : status.waiting
  if (status.state === 'idle' && status.needed) {
    return (
      <section className="notice today-banner flex flex-wrap items-center gap-2" aria-label="初始化进度" role="status">
        {status.autoStarting ? '正在准备自动初始化，稍后会显示进度。' : <>
          <span className="min-w-0 flex-1">核心指标尚未补齐。初始化后可查看仓位建议和模拟账户明细。</span>
          <button type="button" className="btn btn-primary shrink-0" disabled={busy} onClick={() => act('start')}>
            <Play className="h-3.5 w-3.5" />{busy ? '正在开始…' : '开始初始化'}
          </button>
        </>}
        {error && <span className="error text-xs" role="alert">{error}</span>}
      </section>
    )
  }
  if (variant === 'compact' && !initVisible(status)) return null
  if (variant === 'full' && !initVisible(status) && status.state !== 'done') return null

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
    </div>
  )

  if (variant === 'compact') {
    return (
      <section className="notice flex flex-wrap items-center gap-x-3 gap-y-1.5" aria-label="初始化进度" role="status">
        <LoaderCircle className={`h-4 w-4 shrink-0 text-[var(--accent)] ${status.state === 'running' ? 'animate-spin motion-reduce:animate-none' : ''}`} aria-hidden />
        <span className="font-medium">{initHeadline(status)}</span>
        <ol className="m-0 flex list-none flex-wrap items-center gap-x-3 gap-y-1 p-0 text-xs">
          {status.phases.map((phase) => (
            <li key={phase.key} className="flex items-center gap-1" title={`${pausedPhase(phase, status) ? '已暂停' : INIT_PHASE_STATE_TEXT[phase.state]} · 解锁：${phase.unlocks}${phase.detail ? ` · ${phase.detail}` : ''}`}>
              <PhaseIcon phase={phase} status={status} />
              <span className={phase.state === 'done' ? 'text-[var(--ink)]' : 'text-[var(--ink-2)]'}>{phase.label}</span>
              {initHasProgress(phase) && <span className="mono text-[var(--ink-3)]">{initPhasePercent(phase)}%</span>}
            </li>
          ))}
        </ol>
        {canScreen && <span className="text-xs">选股已经可以用了，<a className="link" href="#/screener">去选股 →</a></span>}
        {(waiting || initNow(status)) && <span className="muted text-xs tabular-nums">{waiting || initNow(status)}</span>}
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
            {status.state === 'paused' ? '点击“继续”从上次的进度接着补齐数据。'
              : '不需要点任何按钮：系统会自动分阶段补齐数据，每完成一个阶段就解锁对应功能，本页自动刷新。'}
          </p>
          {canScreen && <p className="mt-1.5 mb-0 text-xs" role="status">选股已经可以用了，<a className="link" href="#/screener">去选股 →</a></p>}
        </div>
        {controls}
      </div>
      <ol className="m-0 mt-4 grid list-none gap-2 p-0">
        {status.phases.map((phase, index) => {
          const percent = initPhasePercent(phase)
          return (
            <li key={phase.key} className="rounded-lg border border-[var(--line)] bg-[var(--bg-subtle)] px-3 py-2.5">
              <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                <PhaseIcon phase={phase} status={status} />
                <span className="text-sm font-semibold text-[var(--ink)]">{index + 1}. {phase.label}</span>
                <span className="text-xs text-[var(--ink-2)]">解锁：{phase.unlocks}</span>
                <span className={`ml-auto text-xs ${phase.state === 'partial' || phase.state === 'failed' ? 'text-[var(--warn)]' : 'text-[var(--ink-3)]'}`}>{pausedPhase(phase, status) ? '已暂停' : INIT_PHASE_STATE_TEXT[phase.state]}</span>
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
      {waiting && <p className="muted mt-3 mb-0 text-xs" role="status">{waiting}</p>}
      {error && <ErrorState error={error} className="mt-3 mb-0" />}
    </section>
  )
}
