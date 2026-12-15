// v4 P9：看盘页两处 AI 解读的纯函数（诊断小节拆分与数据日期、刷新节奏）。单测见 stockAIModel.test.mjs。
// 注意：本文件需能被 node --test 直接导入（只用可擦除的类型语法）。
import type { AIInsight, AIInsightFact } from '../../api/types'

/** 诊断的 6 个小节（与后端 insight_stock.go 的 stockDiagSections 一致；结论单独显示）。 */
export const DIAG_SECTIONS = ['估值位置', '财报与分红', '资金与筹码', 'K 线与结构', '近期事件', '风险'] as const

export type DiagSection = { title: string; text: string | null; asOf: string }

const SECTION_SEP = '｜'

/** 小节的数据日期：事实标签以“小节｜”开头的事实里最新的日期（只取到日）。 */
export function sectionAsOf(facts: AIInsightFact[], title: string): string {
  let latest = ''
  for (const f of facts ?? []) {
    if (!f.label.startsWith(title + SECTION_SEP) || !f.asOf) continue
    const day = f.asOf.slice(0, 10)
    if (/^\d{4}-\d{2}-\d{2}$/.test(day) && day > latest) latest = day
  }
  return latest
}

/**
 * 把诊断要点拆成 6 个小节：按“估值位置：”等前缀归位（兼容半角冒号与模型多写的空格）；
 * 模型漏写的小节 text 为 null（界面写“这一节没有写出来”），对不上任何小节的要点放进 extra。
 */
export function diagSections(insight: Pick<AIInsight, 'points' | 'facts'>): { sections: DiagSection[]; extra: string[] } {
  const used = new Set<number>()
  const sections = DIAG_SECTIONS.map((title) => {
    const re = new RegExp(`^\\s*${title}\\s*[：:]\\s*`)
    const at = (insight.points ?? []).findIndex((p, i) => !used.has(i) && re.test(p))
    let text: string | null = null
    if (at >= 0) {
      used.add(at)
      text = insight.points[at].replace(re, '').trim() || null
    }
    return { title, text, asOf: sectionAsOf(insight.facts, title) }
  })
  const extra = (insight.points ?? []).filter((_, i) => !used.has(i))
  return { sections, extra }
}

/** 事实标签去掉“小节｜”前缀（依据表里看着更短）。 */
export function factShortLabel(label: string): string {
  const at = label.indexOf(SECTION_SEP)
  return at >= 0 ? label.slice(at + 1) : label
}

/** 北京时间是否在 A 股连续竞价时段（周一至周五 9:30–11:30、13:00–15:00；节假日不判断）。 */
export function inCNSession(now: number): boolean {
  const d = new Date(now + 8 * 3600_000)
  const day = d.getUTCDay()
  if (day === 0 || day === 6) return false
  const m = d.getUTCHours() * 60 + d.getUTCMinutes()
  return (m >= 570 && m < 690) || (m >= 780 && m < 900)
}

/** “今天发生了什么”的刷新间隔：后台还在生成 AI 版时 4 秒轮询；交易时段每 5 分钟刷新（与后端节流一致）；休市不刷新。 */
export function todayRefreshMs(insight: Pick<AIInsight, 'mode' | 'pending'> | null, polls: number, now: number, maxPolls = 20): number | null {
  if (insight && insight.mode === 'rule' && insight.pending && polls < maxPolls) return 4000
  return inCNSession(now) ? 5 * 60_000 : null
}
