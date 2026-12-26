// V15 组合与模拟盘：持仓表、调仓预览与下单反馈的展示逻辑（纯函数，node --test 见 simHoldings.test.mjs）。
import type { CalendarEvent, SimPlan, SimPosition } from '../../api'
import { matchSentence } from './portfolioModel.ts'

export type HoldingRow = SimPosition & {
  name: string
  /** 每股（份）成本，含买入费用；数量为 0 时为 null。 */
  avgCost: number | null
  /** 浮动盈亏占成本的比例；成本为 0 时为 null。 */
  pnlPct: number | null
  /** 市值占账户总资产的比例（0–1）；总资产为 0 时为 null。 */
  weight: number | null
}

/** 持仓表的行：按市值从大到小，补上名称、每股成本、盈亏比例与占比。 */
export function holdingRows(positions: SimPosition[] | null | undefined, equity: number, names: Record<string, string> = {}): HoldingRow[] {
  return [...(positions ?? [])]
    .sort((a, b) => b.value - a.value || a.code.localeCompare(b.code))
    .map((p) => ({
      ...p,
      name: names[p.code] ?? '',
      avgCost: p.qty > 0 ? p.cost / p.qty : null,
      pnlPct: p.cost > 0 ? p.pnl / p.cost : null,
      weight: equity > 0 ? p.value / equity : null,
    }))
}

export type HoldingsSummary = { count: number; value: number; pnl: number; pnlPct: number | null; positionPct: number | null; cashPct: number | null }

/** 持仓合计：市值、浮动盈亏、股票仓位与现金占比。 */
export function holdingsSummary(rows: HoldingRow[], equity: number, cash: number): HoldingsSummary {
  const value = rows.reduce((sum, r) => sum + r.value, 0)
  const cost = rows.reduce((sum, r) => sum + r.cost, 0)
  const pnl = rows.reduce((sum, r) => sum + r.pnl, 0)
  return {
    count: rows.length,
    value,
    pnl,
    pnlPct: cost > 0 ? pnl / cost : null,
    positionPct: equity > 0 ? value / equity : null,
    cashPct: equity > 0 ? cash / equity : null,
  }
}

/** 调仓预览里预检不通过的委托（下标与原因）；全部通过时为空数组。 */
export function planRejections(plan: Pick<SimPlan, 'checks'> | null | undefined): { index: number; reason: string }[] {
  return (plan?.checks ?? []).flatMap((reason, index) => (reason ? [{ index, reason }] : []))
}

export type RebalanceProblem = { kind: 'pending' | 'valuation' | 'nodata' | 'risk' | 'other'; title: string; detail: string }

/**
 * 把调仓预览 / 提交失败的后端原因翻译成“发生了什么 + 怎么办”。原文保留在 detail 里，不吞掉信息。
 */
export function rebalanceProblem(message: string): RebalanceProblem {
  const text = String(message ?? '').trim()
  // 风控拒绝放在最前：资金不足的原因里也带“待成交买单”字样（risk.go），不能被当成“还有委托在排队”。
  if (text.includes('未通过风控')) {
    return { kind: 'risk', title: '被核心风控拦下，整批没有提交', detail: text.replace(/^模拟委托未通过风控：?/, '') }
  }
  if (text.includes('还有待成交')) {
    return { kind: 'pending', title: '还有委托在排队，暂时不能按建议调仓', detail: '委托在下一个交易日收盘成交；等它们成交，或在下方“委托”里撤单后再调仓。' }
  }
  if (text.includes('估值档未知') || text.includes('还没有得分数据')) {
    return { kind: 'valuation', title: '今天的仓位建议还算不出来', detail: `${text}。补齐核心指标后首页会给出建议，再回来调仓。` }
  }
  if (text.includes('本地没有')) {
    return { kind: 'nodata', title: '缺少日线，无法估算调仓数量', detail: `${text}。在数据健康中心补齐后再试。` }
  }
  return { kind: 'other', title: '调仓没有完成', detail: text }
}

/** 调仓整批提交成功后的反馈文案。matchDate 是服务端给的成交日（v7 W6），没有时写“下一交易日收盘成交”。 */
export function rebalancePlacedMessage(ids: number[] | null | undefined, count: number, matchDate?: string): string {
  const list = ids ?? []
  const head = list.length ? `已提交 ${list.length} 笔调仓委托（#${list.join('、#')}）` : `已提交 ${count} 笔调仓委托`
  return `${head}，全部通过核心风控 · 状态：待撮合，${matchSentence(matchDate)}`
}

export type HoldingEventRow = CalendarEvent & { past: boolean }

const shanghaiDay = (now: Date) => new Intl.DateTimeFormat('en-CA', { timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit' }).format(now)

/**
 * 持仓事件列表：未来的事件按日期从近到远排在前（最多 limit 条），后面跟最近 7 天内已发生的（最多 2 条，置灰）；没有未来事件时列最近发生的 3 件。
 * 只看带证券代码的公司事件，日期按北京时间比较。
 */
export function holdingEventsView(items: CalendarEvent[] | null | undefined, now: Date, limit = 8): { rows: HoldingEventRow[]; upcoming: HoldingEventRow[] } {
  const today = shanghaiDay(now)
  const weekAgo = shanghaiDay(new Date(now.getTime() - 7 * 86400000))
  const dated = (items ?? []).filter((item) => item.code && item.date).map((item) => ({ ...item, past: item.type === 'report_published' || String(item.date) < today }))
  const upcoming = dated.filter((item) => !item.past).sort((a, b) => String(a.date).localeCompare(String(b.date)) || String(a.code).localeCompare(String(b.code)))
  // 没有未来事件时，退而列出时间窗内（最近 30 天）最近发生的 3 件，而不是说“近期没有事件”。
  const recent = dated.filter((item) => item.past && (upcoming.length === 0 || String(item.date) >= weekAgo)).sort((a, b) => String(b.date).localeCompare(String(a.date)))
  return { rows: [...upcoming.slice(0, limit), ...recent.slice(0, upcoming.length ? 2 : 3)], upcoming }
}

/**
 * v5 W10（方案 4.4）：持仓收益归因图纵轴的“名称 + 代码”两行标签（ECharts rich 文本，代码用淡色小字）。
 * 没有名称时只写代码（不在前端补名字）；名称里的花括号与竖线会被 ECharts 当成富文本语法，先去掉。
 */
export function attributionAxisLabel(code: string, name?: string | null): string {
  const clean = (name ?? '').replace(/[{}|]/g, '').trim()
  return clean ? `${clean}\n{code|${code}}` : code
}
