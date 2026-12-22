// v8-G3：美股财报日的展示判断（纯函数，行为测试见 usEarningsModel.test.mjs）。文案由服务端算，这里只决定显不显示、什么颜色、要不要再取一次。
import type { USEarnings } from '../../api/types'

/** 报价头那一格的色调：取不到、7 天以内用提醒色，8–14 天用中性色；没有标签时为 null（那一格不出现）。 */
export function earningsBadgeTone(v: USEarnings | null | undefined): 'warn' | 'muted' | null {
  if (!v?.badge) return null
  if (v.failed) return 'warn'
  return v.next && v.next.daysUntil <= 7 ? 'warn' : 'muted'
}

/** 最多再取几次（服务端在后台补取、或插件还在排队取时）。 */
export const EARNINGS_MAX_POLLS = 6
/** 再取的间隔（毫秒）：插件对新方法先答缓存，排队的一只约 6–10 秒取到；宿主第一次重试在 30 秒后，之后每分钟检查一次，6 次覆盖约 90 秒。 */
export const EARNINGS_POLL_MS = 15_000

/** 是否需要过一会儿再取一次：服务端刚发起补取（ensuring），或插件还在排队（pending）且库里还没有日期。 */
export function earningsShouldPoll(v: USEarnings | null | undefined, polls: number): boolean {
  if (!v || polls >= EARNINGS_MAX_POLLS) return false
  return Boolean(v.ensuring) || (v.status === 'pending' && !v.next)
}
