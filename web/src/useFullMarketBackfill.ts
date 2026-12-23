import { useCallback, useState } from 'react'
import { api, ApiError } from './api'
import { resumeInit, useInitStatus } from './hooks/useInitStatus'
import { FULL_MARKET_BACKFILL, initFill } from './insufficientCopy'
import type { StateAction } from './ui/StateViews'
import { plainError } from './ui/stateViewsModel'

type Phase = 'idle' | 'starting' | 'started' | 'busy' | 'error'

/**
 * “数据不足”里的一键操作：在后台开始回填全市场个股日线（与数据同步页“回填全市场日线”同一个任务）。
 * 已有任务在跑（409）时不报错，改为提示去看进度。首次初始化正在补这份数据时，按钮换成进度，不用再点（insufficientCopy.initFill）。
 */
export function useFullMarketBackfill(): { action: StateAction; notice: string; remedy: string; eta: string } {
  const [phase, setPhase] = useState<Phase>('idle')
  const [error, setError] = useState('')
  const init = initFill(useInitStatus(), 'stocks')
  const start = useCallback(async () => {
    setPhase('starting')
    setError('')
    try {
      await api.startBreadth(true)
      setPhase('started')
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) setPhase('busy')
      else {
        setPhase('error')
        setError(plainError(e).message)
      }
    }
  }, [])
  const label = phase === 'starting' ? '正在启动…' : phase === 'started' ? '已开始回填' : phase === 'busy' ? '已有同步任务在运行' : phase === 'error' ? '重试回填' : '开始回填全市场日线'
  const notice = phase === 'started' ? '已在后台开始回填，进度见「数据同步」页。'
    : phase === 'busy' ? '已有同步任务在运行，进度见「数据同步」页，完成后再回来看。'
      : phase === 'error' ? `没能启动回填：${error}` : ''
  if (init) {
    const resume = () => { resumeInit().catch((e) => { setPhase('error'); setError(plainError(e).message) }) }
    return { remedy: init.remedy, eta: init.eta, notice: phase === 'error' ? `没能继续：${error}` : '', action: { label: init.label, onClick: resume, disabled: !init.paused } }
  }
  return { remedy: FULL_MARKET_BACKFILL.remedy, eta: FULL_MARKET_BACKFILL.eta, action: { label, onClick: () => { void start() }, disabled: phase === 'starting' || phase === 'started' || phase === 'busy' }, notice }
}
