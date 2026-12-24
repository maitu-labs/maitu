// v4 P2：AI 解读卡的纯函数（引用切分、事实原值格式化、标签文案、轮询判断）。单测见 aiInsightModel.test.mjs。
import type { AIInsight, AIInsightFact } from '../api/types'

export type InsightSegment = { type: 'text'; text: string } | { type: 'cite'; ids: string[] }

const CITE = /\[\s*(F\d+(?:\s*[,，、]\s*F\d+)*)\s*\]/g

/** 把“上涨 3,120 家[F1]、成交 1.71 万亿元[F2、F3]”切成文本段与引用段。 */
export function splitCites(text: string): InsightSegment[] {
  const out: InsightSegment[] = []
  const src = String(text ?? '')
  let last = 0
  for (const m of src.matchAll(CITE)) {
    const at = m.index ?? 0
    if (at > last) out.push({ type: 'text', text: src.slice(last, at) })
    out.push({ type: 'cite', ids: m[1].match(/F\d+/g) ?? [] })
    last = at + m[0].length
  }
  if (last < src.length) out.push({ type: 'text', text: src.slice(last) })
  return out
}

function trimFixed(v: number, digits: number): string {
  return String(Number(v.toFixed(digits)))
}

/** 千分位整数（“3,120”），负号用 U+2212。 */
export function formatCount(v: number): string {
  const n = Math.round(v)
  const s = Math.abs(n).toString().replace(/\B(?=(\d{3})+(?!\d))/g, ',')
  return n < 0 ? `−${s}` : s
}

/** 带符号的小数（“+2.09”“−3.30”），与后端 facts.Signed 一致。 */
export function formatSigned(v: number, digits = 2): string {
  const abs = Math.abs(v)
  if (abs < 0.5 * 10 ** -digits) return (0).toFixed(digits)
  return `${v > 0 ? '+' : '−'}${abs.toFixed(digits)}`
}

/** 金额（元）写成“1.71 万亿元”“461 亿元”“500 万元”，与后端 facts.Money 一致。 */
export function formatMoney(yuan: number): string {
  const abs = Math.abs(yuan)
  const sign = yuan < 0 ? '−' : ''
  if (abs >= 1e12) return `${sign}${trimFixed(abs / 1e12, 2)} 万亿元`
  if (abs >= 1e10) return `${sign}${trimFixed(abs / 1e8, 0)} 亿元`
  if (abs >= 1e8) return `${sign}${trimFixed(abs / 1e8, 2)} 亿元`
  if (abs >= 1e4) return `${sign}${formatCount(abs / 1e4)} 万元`
  return `${sign}${trimFixed(abs, 2)} 元`
}

/** 事实的原值（悬停与“依据”里显示），与后端 Fact.Display 一致。 */
export function factValue(f: AIInsightFact): string {
  if (f.text) return f.text
  switch (f.unit) {
    case '元': return formatMoney(f.value)
    case '万元': return formatMoney(f.value * 1e4)
    case '亿元': return formatMoney(f.value * 1e8)
    case '%': return `${formatSigned(f.value)}%`
    case '百分点': return `${formatSigned(f.value)} 个百分点`
    case '家': case '只': case '次': return `${formatCount(f.value)} ${f.unit}`
    case '': return trimFixed(f.value, 2)
    default: return `${trimFixed(f.value, 2)} ${f.unit}`
  }
}

/** “14:32”或“12-10 14:32”（不是今天时带日期）。 */
export function shortTime(iso: string | undefined, now: Date = new Date()): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  const fmt = (opts: Intl.DateTimeFormatOptions) => new Intl.DateTimeFormat('zh-CN', { timeZone: 'Asia/Shanghai', hour12: false, ...opts }).format(d)
  const day = (x: Date) => new Intl.DateTimeFormat('en-CA', { timeZone: 'Asia/Shanghai' }).format(x)
  const hm = fmt({ hour: '2-digit', minute: '2-digit' })
  if (day(d) === day(now)) return hm
  const md = new Intl.DateTimeFormat('en-CA', { timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit' }).format(d)
  return `${md} ${hm}`
}

/** 卡片右上角的标签：“规则摘要”或“AI 解读 · 模型 · 生成于 14:32”。 */
export function insightBadge(insight: Pick<AIInsight, 'mode' | 'model' | 'createdAt'>, now: Date = new Date()): string {
  if (insight.mode !== 'ai') return '规则摘要'
  const parts = ['AI 解读']
  if (insight.model) parts.push(insight.model)
  const t = shortTime(insight.createdAt, now)
  if (t) parts.push(`生成于 ${t}`)
  return parts.join(' · ')
}

/** 规则版下方的一句说明（为什么不是 AI 版）。 */
export function fallbackNote(insight: Pick<AIInsight, 'mode' | 'configured' | 'fallback' | 'pending'>): string {
  if (insight.mode === 'ai') return ''
  if (insight.pending) return 'AI 解读生成中，先显示规则摘要'
  if (!insight.configured) return ''
  return insight.fallback ?? ''
}

/** 后台还在生成 AI 版时继续轮询（最多 maxPolls 次）。 */
export function shouldPoll(insight: Pick<AIInsight, 'mode' | 'pending'> | null, polls: number, maxPolls = 20): boolean {
  return !!insight && insight.mode === 'rule' && insight.pending && polls < maxPolls
}

/** 卡片还写着“数据没准备好”，而页面数据在它上次取数之后变过：该重新取一次。已经有内容时不跟着刷新，免得盘中反复触发 AI 生成。 */
export function shouldReloadEmpty(insight: Pick<AIInsight, 'empty'> | null, loadedKey: string, dataKey: string): boolean {
  return insight?.empty === true && dataKey !== '' && dataKey !== loadedKey
}

/** 按编号查事实。 */
export function factMap(facts: AIInsightFact[]): Map<string, AIInsightFact> {
  return new Map((facts ?? []).map((f) => [f.id, f]))
}

/**
 * v4 P18（复评 P2-11）：解读卡标题。没配模型时卡片里是规则摘要，标题不写“AI”：用 ruleTitle（没给就用 title）。
 * 还没读到解读时也先用 ruleTitle，免得没配模型的人先看到“AI”再变回来。
 */
export function insightTitle(title: string, ruleTitle: string | undefined, insight: Pick<AIInsight, 'configured'> | null | undefined): string {
  return insight?.configured ? title : (ruleTitle ?? title)
}
