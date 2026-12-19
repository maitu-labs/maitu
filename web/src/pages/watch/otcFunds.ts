// v5 W3：场外基金并入看盘左栏“基金”分类（方案 5.3）。取数与 Funds.tsx 相同（/api/funds、搜索、加删、同步净值任务），
// 只是换到看盘页里用；Funds.tsx 在 W11 加跳转之前照常可用。
import { useCallback, useEffect, useState } from 'react'
import { api, ApiError, type FundInfo, type WatchedFund } from '../../api'
import { useJobFinishedTransition, useSharedJob } from '../../hooks/jobStatus'

export type OtcFunds = {
  /** null：还在读。 */
  watched: WatchedFund[] | null
  /** 本地基金清单只数（0 表示还没下载清单）。 */
  infoCount: number
  /** 场外基金数据源插件是否已启用。 */
  configured: boolean
  error: string
  running: boolean
  add: (code: string) => Promise<boolean>
  remove: (code: string) => Promise<boolean>
  sync: () => void
  search: (q: string) => Promise<FundInfo[]>
  /** 重读清单（报价头的星标加删场外基金后调用）。 */
  reload: () => void
}

const message = (e: unknown) => (e instanceof ApiError || e instanceof Error ? e.message : String(e))

export function useOtcFunds(): OtcFunds {
  const [watched, setWatched] = useState<WatchedFund[] | null>(null)
  const [infoCount, setInfoCount] = useState(0)
  const [configured, setConfigured] = useState(true)
  const [error, setError] = useState('')
  const [job, setJob, rawJob] = useSharedJob()

  const load = useCallback(() => {
    api.funds().then((r) => {
      setWatched(r.watched)
      setInfoCount(r.infoCount)
      setConfigured(r.configured)
    }, (e: Error) => { setWatched((prev) => prev ?? []); setError(e.message) })
  }, [])
  useEffect(load, [load])
  // 同步净值任务结束后重读（净值日期、条数会变）。
  useJobFinishedTransition(rawJob, (j) => { if (j.kind === 'funds') load() })

  const add = useCallback(async (code: string) => {
    setError('')
    try { await api.watchFund(code); load(); return true } catch (e) { setError(message(e)); return false }
  }, [load])
  const remove = useCallback(async (code: string) => {
    setError('')
    try { await api.unwatchFund(code); load(); return true } catch (e) { setError(message(e)); return false }
  }, [load])
  const sync = useCallback(() => {
    setError('')
    api.startFunds().then(setJob, (e: unknown) => setError(message(e)))
  }, [setJob])
  const search = useCallback((q: string) => api.searchFunds(q), [])

  return { watched, infoCount, configured, error, running: job?.state === 'running', add, remove, sync, search, reload: load }
}
