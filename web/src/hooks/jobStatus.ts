import { useCallback, useEffect, useRef } from 'react'
import { api, type JobStatus } from '../api'
import { streamHub, useStreamStatus } from './streamHub'
import { queryCache, useQuery } from './useQuery'
import { jobFinishTransition } from '../jobEvents'
import { jobPollMs } from './jobStatusCore'

/**
 * v4 P18（复评 P2-6）：后台任务状态全站只有一份（共享缓存 JOBS_KEY）。
 * - 外壳（JobStatusPill 的 useRunningJob）挂 useJobStatusFeed：订阅推送的 jobs 主题，状态一变服务端就推过来；推送断开时才退回轮询；
 * - 页面（数据同步、基金、组合）用 useCurrentJob 读同一份，不再各自每秒请求 /api/jobs/current。
 * 首次的值来自外壳 bootstrap 预置（不发请求）。
 */
export const JOBS_KEY = 'jobs-current'

const fetchJob = (): Promise<JobStatus | null> => api.currentJob()

/** 外壳挂一次：订阅推送，推送没连上时按 jobPollMs 轮询。返回当前任务（还没读到为 undefined）。 */
export function useJobStatusFeed(): JobStatus | null | undefined {
  const live = useStreamStatus() === 'connected'
  const running = queryCache.get<JobStatus | null>(JOBS_KEY).data?.state === 'running'
  const q = useQuery<JobStatus | null>(JOBS_KEY, fetchJob, { staleMs: Infinity, intervalMs: jobPollMs(live, running) })
  useEffect(() => streamHub.subscribe({
    topics: 'jobs',
    handlers: { job_status: (data) => queryCache.set<JobStatus | null>(JOBS_KEY, (data ?? null) as JobStatus | null) },
    // 断线重连后补一次（断线期间的变化不会再推）。
    onReconnect: ({ first }) => { if (!first) void queryCache.fetch(JOBS_KEY, fetchJob, { force: true }).catch(() => {}) },
    onResume: ({ connected }) => { if (connected) void queryCache.fetch(JOBS_KEY, fetchJob, { force: true }).catch(() => {}) },
  }), [])
  return q.data
}

/** 页面读当前任务：只读共享缓存（外壳在更新它）；缓存里还没有时才请求一次。 */
export function useCurrentJob(): JobStatus | null | undefined {
  return useQuery<JobStatus | null>(JOBS_KEY, fetchJob, { staleMs: Infinity, refetchOnVisible: false }).data
}

/** 刚发起一个任务后让大家马上看到（不等下一次推送）。 */
export function refreshCurrentJob(): void {
  void queryCache.fetch(JOBS_KEY, fetchJob, { force: true }).catch(() => {})
}

/** 任务从“运行中”变为结束（或换了一个已结束的任务）时调用 onFinished；第一次读到的已结束任务属于历史，不算。 */
export function useJobFinishedTransition(job: JobStatus | null | undefined, onFinished: (job: JobStatus) => void) {
  const prev = useRef<JobStatus | null | undefined>(undefined)
  const latest = useRef(onFinished)
  useEffect(() => { latest.current = onFinished })
  useEffect(() => {
    if (job === undefined) return
    const finished = jobFinishTransition(prev.current, job)
    prev.current = job
    if (finished) latest.current(finished)
  }, [job])
}

type JobUpdate = JobStatus | null | ((current: JobStatus | null) => JobStatus | null)

/**
 * 页面用：[当前任务, 写入共享缓存的 setter, 原始值（还没读到为 undefined）]。发起任务后把接口返回的状态写进来，
 * 顶栏与其他页面立即看到，之后由推送更新。
 */
export function useSharedJob(): [JobStatus | null, (next: JobUpdate) => void, JobStatus | null | undefined] {
  const raw = useCurrentJob()
  const set = useCallback((next: JobUpdate) => {
    const current = queryCache.get<JobStatus | null>(JOBS_KEY).data ?? null
    queryCache.set<JobStatus | null>(JOBS_KEY, typeof next === 'function' ? next(current) : next)
  }, [])
  return [raw ?? null, set, raw]
}
