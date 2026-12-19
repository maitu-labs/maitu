// v4 P10 资讯 AI 摘要的纯逻辑（可被 node --test 直接导入）：规则摘要、摘要位视图、方向与战绩文案。
// 资讯原文与模型输出一律当纯文本，这里只截取与拼接字符串，不生成 HTML。
import { newsHeadline } from '../../newsLogic.ts'
import { categoryLabel } from '../../notifyRules.ts'
import type { NewsAIDigest, NewsAIStatus, NewsAITarget, NewsAITrack } from '../../api/types'

/** 规则摘要的长度（字）：原文前 60 字。 */
export const RULE_SUMMARY_CHARS = 60

/** 规则摘要：正文（没有正文时取标题）前 60 字 + 规则分类；不给方向。 */
export function ruleDigest(item: { title?: string; content?: string; category?: string }): { summary: string; category: string } {
  const text = newsHeadline(item)
  const source = (text.body || text.headline).replace(/\s+/g, ' ').trim()
  const chars = Array.from(source)
  const summary = chars.length > RULE_SUMMARY_CHARS ? `${chars.slice(0, RULE_SUMMARY_CHARS).join('')}…` : source
  return { summary, category: categoryLabel(item.category) }
}

export type DigestView =
  | { mode: 'ai'; summary: string; direction: NewsAIDigest['direction']; directional: boolean; targets: NewsAITarget[]; evidence: string; at: number }
  | { mode: 'rule'; summary: string; category: string; note: string }

export const NOT_DIGESTED_NOTE = '这条资讯没有做 AI 摘要：只对紧急、以及与你自选或持仓有关的重要资讯做。'

/**
 * 摘要位显示什么：AI 生效且这条有摘要时显示 AI 摘要（含方向与依据句）；否则显示规则摘要，并说明为什么不是 AI 版。
 * AI 没生效时即使拿到了摘要字段也不显示方向（接口本来就不返回，这里再兜一层）。
 */
export function digestView(item: { title?: string; content?: string; category?: string; ai?: NewsAIDigest }, status: NewsAIStatus | null): DigestView {
  const ai = item.ai
  if (ai && status?.enabled !== false && ai.summary) {
    return { mode: 'ai', summary: ai.summary, direction: ai.direction, directional: isDirectional(ai.direction), targets: ai.targets ?? [], evidence: ai.evidence, at: ai.at }
  }
  const rule = ruleDigest(item)
  const note = status && !status.enabled ? (status.reason ?? '资讯 AI 摘要没有生效') : status ? NOT_DIGESTED_NOTE : ''
  return { mode: 'rule', summary: rule.summary, category: rule.category, note }
}

export function isDirectional(direction: string | undefined): boolean {
  return direction === '利好' || direction === '利空'
}

/** 方向旁的战绩短语（决策 D4：样本不足写“尚无战绩”，不配色、不加粗）。 */
export function trackShort(track: NewsAITrack | null | undefined): string {
  if (!track) return '战绩读取中'
  const head = track.horizons.find(h => h.horizon === track.horizon)
  if (!track.sufficient || !head || head.hitRate == null) return `尚无战绩（已累计 ${track.count} 次）`
  return `过去 ${head.n} 次方向对了 ${Math.round(head.hitRate * 100)}%`
}

/** 战绩明细的一行：1 / 5 / 20 日。 */
export function horizonLine(h: { horizon: number; n: number; hitRate: number | null; avgExcess: number | null }, minSamples: number): string {
  if (h.hitRate == null) return `${h.horizon} 日：已到期 ${h.n} 次，满 ${minSamples} 次后给出比率`
  const excess = h.avgExcess == null ? '' : `，平均超额 ${h.avgExcess >= 0 ? '+' : '−'}${Math.abs(h.avgExcess * 100).toFixed(2)}%`
  return `${h.horizon} 日：${h.n} 次，方向对了 ${Math.round(h.hitRate * 100)}%${excess}`
}

/** “3 件事”每行的一句话：有 AI 摘要用摘要，没有就用规则摘要。 */
export function todayTopLine(item: { title?: string; content?: string; category?: string; ai?: NewsAIDigest }, status: NewsAIStatus | null): { text: string; mode: 'ai' | 'rule' } {
  const view = digestView(item, status)
  if (view.mode === 'ai') return { text: view.summary, mode: 'ai' }
  const headline = newsHeadline(item).headline.replace(/\s+/g, ' ').trim()
  const chars = Array.from(headline)
  return { text: chars.length > RULE_SUMMARY_CHARS ? `${chars.slice(0, RULE_SUMMARY_CHARS).join('')}…` : headline || view.summary, mode: 'rule' }
}

/**
 * v5 W7（方案 6.5）：AI 没生效时的原因不再写成一行小字，改成规则摘要块上的一个小标签（悬停看原因，详细说明在 ⓘ）。
 * 生效时返回 null。href 为空表示没有可直接去的设置项。
 */
export function aiStatusTag(status: NewsAIStatus | null | undefined): { label: string; title: string; href: string } | null {
  if (!status || status.enabled) return null
  const title = status.reason ?? '资讯 AI 摘要没有生效'
  if (!status.configured) return { label: '未配置 AI', title, href: '#/system/settings?tab=ai' }
  if (!status.llmTags) return { label: 'AI 摘要未开', title, href: '#/system/settings?tab=ai&item=news.llmTags' }
  return { label: 'AI 未生效', title, href: '' }
}
