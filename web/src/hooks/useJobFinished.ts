import { useEffect, useRef } from 'react'
import { JOB_FINISHED_EVENT, jobFinishShouldReload, type JobFinishedDetail } from '../jobEvents'

/** WP-5 U3：后台任务结束（非失败）时重新加载本页数据；JobStatusPill 的 useRunningJob 负责广播 mt-job-finished。 */
export function useJobFinished(reload: (detail: JobFinishedDetail) => void) {
  const latest = useRef(reload)
  useEffect(() => { latest.current = reload })
  useEffect(() => {
    const onFinished = (event: Event) => {
      const detail = (event as CustomEvent<JobFinishedDetail>).detail
      if (jobFinishShouldReload(detail)) latest.current(detail)
    }
    window.addEventListener(JOB_FINISHED_EVENT, onFinished)
    return () => window.removeEventListener(JOB_FINISHED_EVENT, onFinished)
  }, [])
}
