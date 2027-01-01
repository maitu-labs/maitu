import { useEffect, useRef, useState } from 'react'
import { LoaderCircle } from 'lucide-react'
import { JobDetails, jobSummary, useRunningJob } from '../JobStatusPill'
import { beijingClock, beijingHM, statusCapsuleView } from '../topBarModel'
import { HealthProblems, useDataHealthFeed } from './HealthDot'
import { useMarketStatus } from './MarketStatus'
import './shell.css'

/**
 * v5 W2（方案 5.2，决策 D8）状态胶囊：`● 休市 10:39 · 4 异常`，后台任务运行时加一个进度点。
 * 合并原来顶栏的市场时钟（MarketStatus）、“● 数据”状态点（HealthDot）与任务胶囊（JobStatusPill），取数来源不变：
 * 市场状态 /api/market/status、数据健康 /api/data/health、后台任务 /api/jobs（推送）。
 * 点开是一个浮层：市场状态、运行中的任务（进度、日志、取消）、有问题的数据域（每项一个修复按钮），最下面链到数据健康页。
 * 这里是数据健康轮询与任务结束提示的唯一挂载方。
 */
export function StatusCapsule() {
  const [open, setOpen] = useState(false)
  const box = useRef<HTMLDivElement>(null)
  const { status, serverNow } = useMarketStatus()
  const feed = useDataHealthFeed()
  const job = useRunningJob()

  useEffect(() => {
    if (!open) return
    const onKey = (event: KeyboardEvent) => { if (event.key === 'Escape') setOpen(false) }
    const onPointer = (event: PointerEvent) => { if (!box.current?.contains(event.target as Node)) setOpen(false) }
    const onHash = () => setOpen(false)
    window.addEventListener('keydown', onKey)
    window.addEventListener('hashchange', onHash)
    document.addEventListener('pointerdown', onPointer)
    return () => {
      window.removeEventListener('keydown', onKey)
      window.removeEventListener('hashchange', onHash)
      document.removeEventListener('pointerdown', onPointer)
    }
  }, [open])

  const summary = job ? jobSummary(job) : null
  const view = statusCapsuleView({
    marketLabel: status?.label,
    live: status?.live,
    clock: beijingHM(serverNow),
    problems: feed.problems.length,
    minor: feed.minor.length > 0,
    critical: feed.health?.critical === true,
    healthFailed: feed.failed && !feed.health,
    initializing: feed.health?.initializing === true,
    job: summary && { phase: job?.cancelRequested ? '正在取消' : summary.phase, progress: summary.progress },
  })
  const close = () => setOpen(false)
  return (
    <div ref={box} className="relative" data-ux-block="status-capsule">
      <button type="button" className="status-capsule" aria-haspopup="dialog" aria-expanded={open} aria-label={view.label} title={view.label}
        data-ux-block="health-dot" data-status={feed.health?.status ?? (feed.failed ? 'missing' : 'pending')} onClick={() => setOpen((value) => !value)}>
        <span className={`status-dot ${status?.live ? 'live' : 'idle'}`} aria-hidden />
        <span className="mono tabular-nums" data-ux-block="market-status" data-phase={status?.phase}>{view.text}{view.text && ' '}<span className={view.text ? 'status-capsule-clock' : undefined}>{view.clock}</span></span>
        {view.warn && <span className={`status-capsule-warn ${view.warnTone === 'bad' ? 'bad' : ''}`}>{view.warn}</span>}
        {summary && (
          <span className="status-capsule-job" aria-hidden>
            <LoaderCircle size={12} className="animate-spin motion-reduce:animate-none" />
            {summary.progress && <span className="mono hidden tabular-nums xl:inline">{summary.progress}</span>}
          </span>
        )}
      </button>
      {open && (
        <div role="dialog" aria-label="市场与数据状态" className="topbar-pop status-pop">
          <section className="status-pop-section">
            <div className="status-pop-head">
              <strong>{status ? `A 股${status.label}` : '市场状态读取中'}</strong>
              <span className="mono tabular-nums">{status ? `${status.tradingDay ? '交易日' : '休市日'} · 北京时间 ${beijingClock(serverNow)}` : ''}</span>
            </div>
          </section>
          {job && (
            <section className="status-pop-section" aria-label="后台任务进度" id="global-job-details">
              <JobDetails job={job} onNavigate={close} />
            </section>
          )}
          <section className="status-pop-section">
            <HealthProblems feed={feed} onNavigate={close} />
          </section>
        </div>
      )}
    </div>
  )
}
