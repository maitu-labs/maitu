import type { FactorResearchFreshness } from '../../api/types'

/**
 * v7-W5：因子研究页顶部那一行。数据日期写成 mm-dd：
 * - 当前数据已经算过：“基于 12-18 的数据”
 * - 上次的结果、后台正在算：“基于 12-17 的数据 · 正在更新最新一期”
 * - 后台没算出来：“基于 12-17 的数据 · 最新一期没有算出来，稍后再试”
 * - 轮询到上限仍没算完：“基于 12-17 的数据 · 最新一期还在计算，稍后点刷新”
 */
export function factorAsOfText(r: { asOf?: string } & FactorResearchFreshness, pollGaveUp = false): string {
  const date = r.asOf && /^\d{4}-\d{2}-\d{2}$/.test(r.asOf) ? r.asOf.slice(5) : ''
  if (!date) return ''
  const head = `基于 ${date} 的数据`
  if (!r.stale) return head
  if (r.updateError) return `${head} · ${r.updateError}`
  if (r.updating) return pollGaveUp ? `${head} · 最新一期还在计算，稍后点刷新` : `${head} · 正在更新最新一期`
  return head
}
