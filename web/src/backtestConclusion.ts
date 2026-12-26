// 回测结果第一行的白话结论（V14，方案第 4 节“结论先行”）：纯函数，可在 Node 里直接测试。
// 例：“「分层持仓」近 13 年（2014–2026）年化 +3.6%，比只看估值少 2.6 个百分点，最大回撤 −23.8%。”
// 数据不足（后端 sufficient:false）时不给结论，交给“数据不足”提示，不能让一句话把失真的数字说成结论。

import { annualExcess, TIE } from './strategyVerdict.ts'

export type ConclusionBase = { label: string; cagr: number | null | undefined }

export type ConclusionInput = {
  /** 主语，例如“「分层持仓」”；缺省为“这个策略”。 */
  subject?: string
  from: string | undefined
  to: string | undefined
  cagr: number | null | undefined
  maxDD: number | null | undefined
  /** 对照基准；缺省或年化算不出时只说收益与回撤。 */
  base?: ConclusionBase | null
  /** 后端判定样本不足时为 true。 */
  insufficient?: boolean
  /** 选股原方案沿用卡片口径，正负 0.1 个百分点也算持平。 */
  inclusiveTie?: boolean
}

export type Conclusion = { text: string; tone: 'beat' | 'lag' | 'neutral' }

const DAY_MS = 24 * 60 * 60 * 1000

function finite(x: number | null | undefined): x is number {
  return x != null && Number.isFinite(x)
}

function signed(value: number, digits = 1): string {
  const v = value * 100
  const s = Math.abs(v).toFixed(digits)
  if (Number(s) === 0) return `${(0).toFixed(digits)}%`
  return `${v > 0 ? '+' : '−'}${s}%`
}

/** 回测区间的白话长度：一年半以上按整年，否则按月。日期不可解析时返回空串。 */
export function spanText(from: string | undefined, to: string | undefined): string {
  if (!from || !to) return ''
  const a = Date.parse(`${from.slice(0, 10)}T00:00:00Z`)
  const b = Date.parse(`${to.slice(0, 10)}T00:00:00Z`)
  if (!Number.isFinite(a) || !Number.isFinite(b) || b < a) return ''
  const years = (b - a) / DAY_MS / 365.25
  const length = years >= 1.5 ? `${Math.round(years)} 年` : `${Math.max(1, Math.round(years * 12))} 个月`
  const y1 = from.slice(0, 4)
  const y2 = to.slice(0, 4)
  return `${length}（${y1 === y2 ? y1 : `${y1}–${y2}`}）`
}

export function backtestConclusion(input: ConclusionInput): Conclusion | null {
  if (input.insufficient || !finite(input.cagr)) return null
  const span = spanText(input.from, input.to)
  const head = `${input.subject ?? '这个策略'}${span ? ` ${span}` : ''}年化 ${signed(input.cagr)}`
  const dd = finite(input.maxDD) ? `，最大回撤 ${signed(input.maxDD)}` : ''
  const base = input.base
  if (!base || !finite(base.cagr)) return { text: `${head}${dd}。`, tone: 'neutral' }
  const diff = input.inclusiveTie ? annualExcess(input.cagr, base.cagr) : input.cagr - base.cagr
  if (input.inclusiveTie ? Math.abs(diff) <= TIE : Math.abs(diff) < TIE) return { text: `${head}，和${base.label}差不多${dd}。`, tone: 'neutral' }
  const points = `${Math.abs(diff * 100).toFixed(1)} 个百分点`
  return diff > 0
    ? { text: `${head}，比${base.label}多 ${points}${dd}。`, tone: 'beat' }
    : { text: `${head}，比${base.label}少 ${points}${dd}。`, tone: 'lag' }
}

/** 温度计回测：选中的策略对照哪条基线。只看估值对照买入持有，买入持有没有对照，其余都对照只看估值。 */
export function thermoBaseline(focus: string): { name: string; label: string } | null {
  if (focus === 'hold') return null
  if (focus === 'valuation') return { name: 'hold', label: '买入持有' }
  return { name: 'valuation', label: '只看估值' }
}
