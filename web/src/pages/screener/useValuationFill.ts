import { useCallback, useState } from 'react'
import { api, ApiError } from '../../api'
import { resumeInit, useInitStatus } from '../../hooks/useInitStatus'
import { initFill } from '../../insufficientCopy'
import { VALUATION_FILL } from '../../screenerPresets'
import type { StateAction } from '../../ui/StateViews'
import { plainError } from '../../ui/stateViewsModel'

type Phase = 'idle' | 'starting' | 'started' | 'busy' | 'error'

/**
 * “缺个股估值”里的一键操作：用当前配置的估值数据源在后台回填个股估值（与数据页“回填扩展字段”同一个任务）。
 * 已有任务在跑（409）时不报错，改为提示去看进度。首次初始化正在补这份数据时，按钮换成进度，不用再点（insufficientCopy.initFill）。
 */
export function useValuationFill(): { action: StateAction; notice: string; remedy: string; eta: string } {
  const [phase, setPhase] = useState<Phase>('idle')
  const [error, setError] = useState('')
  const init = initFill(useInitStatus(), 'valuation')
  const start = useCallback(async () => {
    setPhase('starting')
    setError('')
    try {
      await api.startExtBackfill()
      setPhase('started')
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) setPhase('busy')
      else {
        setPhase('error')
        setError(plainError(e).message)
      }
    }
  }, [])
  const label = phase === 'starting' ? '正在启动…' : phase === 'started' ? '已开始回填' : phase === 'busy' ? '已有同步任务在运行' : phase === 'error' ? '重试回填' : '开始回填个股估值'
  const notice = phase === 'started' ? '已在后台开始回填个股估值，进度见「数据健康」页。'
    : phase === 'busy' ? '已有同步任务在运行，进度见「数据健康」页，完成后再回来看。'
      : phase === 'error' ? `没能启动回填：${error}` : ''
  if (init) {
    const resume = () => { resumeInit().catch((e) => { setPhase('error'); setError(plainError(e).message) }) }
    return { remedy: init.remedy, eta: init.eta, notice: phase === 'error' ? `没能继续：${error}` : '', action: { label: init.label, onClick: resume, disabled: !init.paused } }
  }
  return { remedy: VALUATION_FILL.remedy, eta: VALUATION_FILL.eta, action: { label, onClick: () => { void start() }, disabled: phase === 'starting' || phase === 'started' || phase === 'busy' }, notice }
}
