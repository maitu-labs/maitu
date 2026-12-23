import { useState } from 'react'
import { api, type JobStatus } from './api'
import { JOB_TEXT, jobETA, jobLogView, jobPhaseLabel, jobProgress } from './jobLabels'
import { JOB_FINISHED_EVENT, jobFinishedDetail, jobFinishQuiet, jobFinishToast } from './jobEvents'
import { JOBS_KEY, useJobFinishedTransition, useJobStatusFeed } from './hooks/jobStatus'
import { queryCache } from './hooks/useQuery'
import { pageHref } from './navigationModel'
import { useToast } from './ui/Feedback'
import { ErrorState } from './ui/StateViews'

/**
 * 当前后台任务（运行中时返回任务，否则 null）。
 * v4 P18（复评 P2-6）：任务状态来自共享缓存 + 推送（hooks/jobStatus.ts），不再每秒轮询 /api/jobs/current。
 * WP-5 U3：任务从运行变为结束时提示，并广播 mt-job-finished 让各页面重新加载。
 * 结束提示与广播只能有一个挂载方（v5 W2 起是顶栏的状态胶囊）；还没读到时是 undefined：第一次读到的已结束任务属于历史任务，不提示。
 */
export function useRunningJob(): JobStatus | null {
  const toast = useToast()
  const feed = useJobStatusFeed()
  useJobFinishedTransition(feed, (finished) => {
    const detail = jobFinishedDetail(finished)
    if (!detail) return
    if (!jobFinishQuiet(finished)) {
      const notice = jobFinishToast(finished, JOB_TEXT[finished.kind] ?? '后台任务')
      toast[notice.kind](notice.message)
    }
    window.dispatchEvent(new CustomEvent(JOB_FINISHED_EVENT, { detail }))
  })
  const job = feed ?? null
  return job?.state === 'running' ? job : null
}

/** 任务的阶段、进度（a/b）与预计剩余时间。 */
export function jobSummary(job: JobStatus): { phase: string; progress: string; eta: string } {
  return { phase: jobPhaseLabel(job), progress: jobProgress(job), eta: jobETA(job) }
}

/** 运行中任务的详情：阶段、进度条、最近日志、取消。 */
export function JobDetails({ job, onNavigate }: { job: JobStatus; onNavigate: () => void }) {
  const [canceling, setCanceling] = useState(false)
  const [error, setError] = useState('')
  const { phase, progress, eta } = jobSummary(job)
  const cancel = async () => {
    setCanceling(true)
    setError('')
    try {
      await api.cancelJob(job.id)
      const current = queryCache.get<JobStatus | null>(JOBS_KEY).data
      if (current?.id === job.id && current.state === 'running') queryCache.set(JOBS_KEY, { ...current, cancelRequested: true, cancelable: false })
    }
    catch (e) { setError(e instanceof Error ? e.message : String(e)) }
    finally { setCanceling(false) }
  }
  return <>
    <div className="flex flex-wrap items-baseline justify-between gap-2 text-xs"><strong>{JOB_TEXT[job.kind] ?? phase}</strong><span className="muted tabular-nums">{phase} {progress}</span></div>
    {(eta || job.cancelRequested) && <p className="muted mb-0 text-xs" role="status">{job.cancelRequested ? '正在取消，等待当前操作退出…' : `本阶段剩余 ${eta}`}</p>}
    {job.total > 0 && <progress aria-label={phase} className="mt-2 block h-1.5 w-full accent-[var(--accent)]" max={job.total} value={Math.min(job.total, job.done)} />}
    {job.current && job.current !== 'stocks' && <p className="muted mb-0 text-xs">{job.current === 'score' ? '重算市场温度与信号' : job.current}</p>}
    {job.log?.length ? <pre className="mt-2 max-h-44 overflow-auto rounded-lg bg-[var(--bg-subtle)] p-2 text-xs whitespace-pre-wrap" aria-label="同步日志">{jobLogView(job.log.slice(-18)).lines.join('\n')}</pre> : <p className="muted mt-2 mb-0 text-xs">等待任务日志…</p>}
    {error && <ErrorState error={error} className="mt-2" />}
    <div className="mt-2 flex justify-end gap-2">
      <a className="btn btn-ghost" href={pageHref('data')} onClick={onNavigate}>数据同步</a>
      {job.cancelable && <button type="button" className="btn" disabled={canceling} onClick={cancel}>{canceling ? '正在取消…' : '取消任务'}</button>}
    </div>
  </>
}
