import type { FactorResearchFreshness } from '../../api/types'
import { queueWaitText, waitedText } from '../../computeWait.ts'

/**
 * v7-W5：因子研究页顶部那一行。数据日期写成 mm-dd：
 * - 当前数据已经算过：“基于 12-18 的数据”
 * - 上次的结果、后台正在算：“基于 12-17 的数据 · 正在更新最新一期”
 * - 上次的结果、后台还在排队：“基于 12-17 的数据 · 最新一期在排队，等前面的多因子回测算完”
 * - 后台没算出来：“基于 12-17 的数据 · 最新一期没有算出来，稍后再试”
 * - 轮询到上限仍没算完：“基于 12-17 的数据 · 最新一期还在计算，稍后点刷新”
 */
export function factorAsOfText(r: { asOf?: string } & FactorResearchFreshness, pollGaveUp = false): string {
  const date = r.asOf && /^\d{4}-\d{2}-\d{2}$/.test(r.asOf) ? r.asOf.slice(5) : ''
  if (!date) return ''
  const head = `基于 ${date} 的数据`
  if (!r.stale) return head
  if (r.updateError) return `${head} · ${r.updateError}`
  if (r.updating && pollGaveUp) return `${head} · 最新一期还在计算，稍后点刷新`
  if (r.updating && r.queuedBehind) return `${head} · 最新一期在排队，等前面的${r.queuedBehind}算完`
  if (r.updating) return `${head} · 正在更新最新一期`
  return head
}

/** 一次都没算过、正在等结果时补在加载提示后面的一句：排队时说明在等什么，等久了写已经等了多久。 */
export function factorWaitText(r: FactorResearchFreshness | null): string {
  if (!r?.pending) return ''
  const sec = r.waitedSec ?? 0
  return queueWaitText(r.queuedBehind, sec) || waitedText(sec)
}

// 旧结果在更新时最多再取约 5 分钟（首次全量约 1–2 分钟，ARM 小机器更慢）。
export const POLL_MAX = 60
// 一次都没算过时要等到有结果为止，前面可能还有别的计算在排：最多约 30 分钟。
export const PENDING_POLL_MAX = 360

/** 已经接着问了几次。两种等待分开计：等第一份结果等久了，不能占掉之后等最新一期的次数。 */
export type FactorPolls = { pending: number; stale: number }

/** 取到 r 之后还要不要过几秒再问，以及新的计数。 */
export function nextFactorPoll(r: FactorResearchFreshness, polls: FactorPolls): { again: boolean; polls: FactorPolls } {
  if (r.pending) {
    return polls.pending < PENDING_POLL_MAX ? { again: true, polls: { ...polls, pending: polls.pending + 1 } } : { again: false, polls }
  }
  if (r.stale && r.updating && polls.stale < POLL_MAX) return { again: true, polls: { ...polls, stale: polls.stale + 1 } }
  return { again: false, polls }
}
