// v8-G2（方案 4.5）：美股报价头的估值一条（市值、PE(TTM)、PB、股息率，腾讯口径）。
// 单独一个接口，不拖报价头首帧；选中一只停留 500 毫秒才问（↑↓ 快速扫自选时不让每一只都排进插件队列），之后每 10 分钟刷新一次（宿主也缓存 10 分钟）。
// 返回的几格直接接在报价头现有字段后面（usValuationStats），没有的项不出现，指数和插件没开时整条不出现。
import { useEffect, useState } from 'react'
import type { USValuation } from '../../api/types'
import { globalOverviewApi } from '../../api/endpoints'
import { bjDateTime } from '../../fmt'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { usValuationStats, type USValuationStat } from './usValuationModel'

const DWELL_MS = 500
const REFRESH_MS = 10 * 60_000

/** 报价头的估值几格；skip（指数）时不发请求。换代码时立刻清掉上一只的，不显示错位的数。 */
export function useUSValuation(code: string, skip = false): USValuationStat[] {
  const [state, setState] = useState<{ code: string; v: USValuation | null } | null>(null)
  useEffect(() => {
    if (skip) return
    const ctrl = new AbortController()
    const timer = window.setTimeout(() => {
      globalOverviewApi.usValuation(code, ctrl.signal).then((v) => setState({ code, v }), () => { if (!ctrl.signal.aborted) setState({ code, v: null }) })
    }, DWELL_MS)
    return () => { window.clearTimeout(timer); ctrl.abort() }
  }, [code, skip])
  useVisibilityPoll(() => {
    if (skip) return
    return globalOverviewApi.usValuation(code).then((v) => setState({ code, v }), () => {})
  }, REFRESH_MS, { key: code })
  if (skip || !state || state.code !== code) return []
  return usValuationStats(state.v, (ms) => bjDateTime(ms, { year: false, seconds: false }) + ' 北京')
}
