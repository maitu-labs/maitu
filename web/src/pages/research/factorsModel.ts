import type { FactorResearchFreshness } from '../../api/types'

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
  const waited = sec >= 60 ? `已等 ${Math.floor(sec / 60)} 分 ${sec % 60} 秒` : sec >= 5 ? `已等 ${sec} 秒` : ''
  if (r.queuedBehind) return `前面还有一份${r.queuedBehind}在算，这一份在排队${waited && `，${waited}`}`
  return waited
}
