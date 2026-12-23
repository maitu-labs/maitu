// 因子研究的一句话结论与图表数据（V13，方案 2.6）：纯函数，可在 Node 里直接测试。
// 口径：quintiles 是各五分位组合的月均收益（持有 20 个交易日），decay[m] 是因子与之后 (m+1)×20 个交易日累计收益的 Rank IC，
// hitRate 是月度 Rank IC 为正的月份占比（后端 v6 起才有）。
import type { FactorResearchResp } from '../../api'

type Factor = FactorResearchResp['factors'][number]

/** Rank IC 达到这个值才算“有点用”（A 股常用经验门槛）。 */
export const IC_USEFUL = 0.03
/** Rank IC 达到这个值算“较强”。 */
export const IC_STRONG = 0.05

export type FactorTier = 'strong' | 'useful' | 'weak' | 'reverse'

export type FactorSummary = {
  key: string
  label: string
  months: number
  rankIc: number
  ir: number
  /** 前 20% 比后 20% 每年多赚多少（月均差 × 12，近似值）。 */
  spreadAnnual: number
  /** 月度 IC 为正的月份数；后端没给 hitRate 时为 null。 */
  hitMonths: number | null
  /** 效果能持续几个月：从第 1 个月起 IC 连续保持在门槛一半以上的月数（0–12）。 */
  persistMonths: number
  tier: FactorTier
}

export type FactorConclusion = {
  /** 结论标题（一句话）。 */
  headline: string
  /** 补充说明（其他有效因子、反向因子），可能为空。 */
  detail: string
  /** 最有效的因子；没有明显有效的因子时为 null。 */
  best: FactorSummary | null
  /** 按年化多空差从高到低排列，用于图表。 */
  bars: FactorSummary[]
}

const TIER_TEXT: Record<FactorTier, string> = { strong: '较强', useful: '有效', weak: '较弱', reverse: '反向' }

export function tierText(tier: FactorTier): string {
  return TIER_TEXT[tier]
}

function tierOf(rankIc: number, spreadAnnual: number): FactorTier {
  if (rankIc <= -IC_USEFUL && spreadAnnual < 0) return 'reverse'
  if (rankIc >= IC_STRONG && spreadAnnual > 0) return 'strong'
  if (rankIc >= IC_USEFUL && spreadAnnual > 0) return 'useful'
  return 'weak'
}

/** 从第 1 个月起，|IC| 按因子方向连续保持在门槛一半以上的月数。 */
export function persistMonths(decay: readonly number[], sign: 1 | -1 = 1): number {
  let n = 0
  for (const ic of decay) {
    if (sign * ic >= IC_USEFUL / 2) n++
    else break
  }
  return n
}

export function summarizeFactor(f: Factor): FactorSummary {
  const q = f.quintiles
  const spreadAnnual = q.length >= 5 ? (q[4] - q[0]) * 12 : 0
  const tier = tierOf(f.rankIc, spreadAnnual)
  const hitMonths = typeof f.hitRate === 'number' && f.months > 0 ? Math.round(f.hitRate * f.months) : null
  return {
    key: f.key, label: f.label, months: f.months, rankIc: f.rankIc, ir: f.ir, spreadAnnual, hitMonths,
    persistMonths: persistMonths(f.decay, tier === 'reverse' ? -1 : 1), tier,
  }
}

function pct(v: number): string {
  return `${Math.abs(v * 100).toFixed(1)}%`
}

/** 研究区间写成“过去 N 年”或“过去 N 个月”。 */
export function spanText(months: number): string {
  if (months >= 24) return `过去 ${Math.round(months / 12)} 年`
  return `过去 ${months} 个月`
}

function persistText(s: FactorSummary): string {
  if (s.persistMonths >= 12) return '选出后一年内都还在起作用'
  if (s.persistMonths >= 2) return `选出后约 ${s.persistMonths} 个月内还在起作用`
  return '效果主要在选出后的第 1 个月，需要每月换仓'
}

/**
 * 一句话结论：哪个因子最有效、强度（前 20% 比后 20% 每年多赚多少）、持续性（多少个月有效、能持续多久）。
 * 没有因子达到门槛时直接说“没有哪个因子明显有效”，不硬选一个。只用有数据（months>0）的因子。
 */
export function factorConclusion(factors: readonly Factor[]): FactorConclusion {
  const ready = factors.filter((f) => f.months > 0).map(summarizeFactor)
  const bars = [...ready].sort((a, b) => b.spreadAnnual - a.spreadAnnual)
  if (ready.length === 0) return { headline: '', detail: '', best: null, bars }
  const span = spanText(Math.max(...ready.map((f) => f.months)))
  const effective = ready.filter((f) => f.tier === 'strong' || f.tier === 'useful').sort((a, b) => b.rankIc - a.rankIc || b.ir - a.ir)
  const reverse = ready.filter((f) => f.tier === 'reverse').sort((a, b) => a.rankIc - b.rankIc)
  const reverseText = reverse.length
    ? `${reverse.map((f) => f.label).join('、')}要反着看：得分高的股票之后反而跑输（前 20% 每年比后 20% 少赚约 ${pct(Math.min(...reverse.map((f) => f.spreadAnnual)))}）。`
    : ''
  const best = effective[0]
  if (!best) {
    return {
      headline: `${span}没有哪个因子明显有效：按单个因子挑股票，挑出来的和没挑上的差别不大。`,
      detail: reverseText || '可以多因子组合使用，或者等数据更长后再看。',
      best: null,
      bars,
    }
  }
  const hits = best.hitMonths != null ? `，${best.months} 个月里有 ${best.hitMonths} 个月有效` : ''
  const headline = `${span}「${best.label}」因子最管用：得分前 20% 的股票每年比后 20% 多赚约 ${pct(best.spreadAnnual)}${hits}，${persistText(best)}。`
  const others = effective.slice(1).map((f) => `${f.label}（${tierText(f.tier)}，每年多赚约 ${pct(f.spreadAnnual)}）`)
  // “较弱”只说真算出来、效果不明显的因子；没有数据的因子由面板底部的“缺什么”说明，不能混成“较弱”。
  const weak = ready.filter((f) => f.tier === 'weak').map((f) => f.label)
  const detail = [others.length ? `另外有效的：${others.join('、')}。` : '', weak.length ? `${weak.join('、')}效果较弱。` : '', reverseText].filter(Boolean).join('')
  return { headline, detail, best, bars }
}
