// WP-5 U3：后台任务结束检测与 mt-job-finished 广播的纯逻辑（无 React 依赖，供 node --test 直接导入）。

export const JOB_FINISHED_EVENT = 'mt-job-finished'

export type JobState = 'running' | 'done' | 'failed' | 'partial' | 'canceled'

export type JobLike = { id: number; kind: string; state: JobState }

export type JobFinishedDetail = { id: number; kind: string; state: Exclude<JobState, 'running'> }

/**
 * 比较前后两次轮询结果，返回“刚刚结束”的任务；否则返回 null。
 * prev 为 undefined 表示尚未完成首次轮询：此时看到的已结束任务是历史任务，不提示。
 * prev 为 null 表示上次轮询时服务端还没有任何任务：此时出现的已结束任务是两次轮询之间新启动且已结束的任务。
 */
export function jobFinishTransition<T extends JobLike>(prev: T | null | undefined, next: T | null): T | null {
  // 后台估值订正按片运行，结束时不通知页面重新拉取数据。
  if (prev === undefined || !next || next.state === 'running' || next.kind === 'valuation-history') return null
  if (prev === null) return next
  if (prev.id === next.id) return prev.state === 'running' ? next : null
  return next.id > prev.id ? next : null
}

export function jobFinishedDetail(job: JobLike): JobFinishedDetail | null {
  if (job.state === 'running') return null
  return { id: job.id, kind: job.kind, state: job.state }
}

export type JobFinishToast = { kind: 'success' | 'warn' | 'error' | 'info'; message: string }

export function jobFinishToast(job: JobLike, label: string): JobFinishToast {
  switch (job.state) {
    case 'done': return { kind: 'success', message: `${label}已完成` }
    case 'partial': return { kind: 'warn', message: `${label}部分完成，部分数据未能更新，可在数据同步页查看任务日志` }
    case 'canceled': return { kind: 'info', message: `${label}已取消` }
    case 'failed': return { kind: 'error', message: `${label}失败，请在数据同步页查看任务日志` }
    default: return { kind: 'info', message: `${label}进行中` }
  }
}

/** 任务失败时通常没有写入新数据，其余结束状态都需要页面重新加载。 */
export function jobFinishShouldReload(detail: Pick<JobFinishedDetail, 'state'> | null | undefined): boolean {
  return !!detail && detail.state !== 'failed'
}

/** V3：全市场回填按片执行，每片结束都会产生一次“任务结束”；这些中间片不弹提示（仍广播刷新）。 */
export function jobFinishQuiet(job: Pick<JobLike, 'kind' | 'state'>): boolean {
  return (job.kind === 'init-stocks' || job.kind === 'init-history') && job.state === 'done'
}
