// v8-G3：美股财报日（方案 v8 4.2 节）。报价头那一格（14 天以内“N 天后财报 · 预估”，取不到时“财报日暂时取不到 · 上次取到…”）
// 与风险地图下面的一行提示（7 天以内）。数据与文案都来自 GET /api/us/earnings/{code}，前端只决定显示与颜色。
// 指数、ETF、没装插件、插件 0.1.1、近期没有财报：那一格不出现，不写“—”。
import { useState } from 'react'
import { usEarningsApi } from '../../api/endpoints'
import type { USEarnings } from '../../api/types'
import { useQuery } from '../../hooks/useQuery'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { HoverTip } from '../../ui/Term'
import { EARNINGS_POLL_MS, earningsBadgeTone, earningsShouldPoll } from './usEarningsModel'

/** 一只美股的财报日（报价头与风险地图共用一份缓存，10 分钟内不重复请求）。 */
export function useUSEarnings(code: string, enabled = true): USEarnings | null {
  const q = useQuery<USEarnings>(enabled && code ? `us-earnings:${code}` : null, () => usEarningsApi.get(code), { staleMs: 10 * 60_000 })
  const [polls, setPolls] = useState({ code, n: 0 })
  const n = polls.code === code ? polls.n : 0
  const data = q.data && q.data.code === code ? q.data : null
  useVisibilityPoll(() => { setPolls({ code, n: n + 1 }); return q.refetch() }, enabled && earningsShouldPoll(data, n) ? EARNINGS_POLL_MS : null)
  return data
}

/** 报价头那一格；没有标签时不渲染任何东西。 */
export function USEarningsBadge({ code, enabled = true }: { code: string; enabled?: boolean }) {
  const v = useUSEarnings(code, enabled)
  const tone = earningsBadgeTone(v)
  if (!v?.badge || !tone) return null
  return (
    <HoverTip tip={v.tip || v.badge} className={`tag tag-${tone}`} data-flag={v.failed ? 'us-earnings-failed' : 'us-earnings'}>
      {v.badge}
    </HoverTip>
  )
}

/** 风险地图下面的一行提示（只是提示，不改止损与仓位的计算）；7 天以外不渲染。 */
export function USEarningsRiskNote({ code }: { code: string }) {
  const v = useUSEarnings(code)
  if (!v?.riskNote) return null
  return <p className="us-pad us-earn-risk text-xs text-[var(--warn)]" role="note" data-ux-block="us-earnings-risk">{v.riskNote}</p>
}
