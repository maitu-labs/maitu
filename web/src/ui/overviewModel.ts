// v8-G2（方案 4.6）：美股与加密“概况”标签的纯函数。数字全由服务端算（/api/securities/us/{code}/overview、/api/crypto/overview），
// 这里只决定“出不出”和怎么写；node --test 见 overviewModel.test.mjs。
import type { MarketOverview } from '../api/types.ts'

/** 美股按交易日写“近 20 日”，加密天天交易写“近 20 天”。 */
export type OverviewUnit = '日' | '天'

const num = (v: number | null | undefined): v is number => v != null && Number.isFinite(v)

/** 带符号的百分数（服务端给的已是百分数：3.2 表示 3.2%）。 */
export function fmtOvPct(v: number, digits = 2): string {
  return `${v > 0 ? '+' : ''}${v.toFixed(digits)}%`
}

/** 价格：大于等于 1000 千分位两位小数；小于 1 保留 4 位有效小数（加密小币）。 */
export function fmtOvPrice(v: number): string {
  if (v >= 1000) return v.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
  if (v >= 1) return v.toFixed(2)
  return v.toPrecision(4)
}

/** mm-dd */
export const ovShortDate = (d: string | undefined): string => (d && d.length === 10 ? d.slice(5) : d ?? '')

/**
 * 概况标签出不出：本地不到 5 根已定稿日线，或者一个数都算不出时不出（0.4 节三态：本来就没有 → 整块不出现）。
 * data 为 undefined 表示还在取：先按“有”处理，避免标签出现再消失时选中的标签跳走（取回来真没有再退到第一个）。
 */
export function overviewAvailable(data: MarketOverview | null | undefined): boolean {
  if (data === undefined) return true
  if (!data || data.bars < 5) return false
  return [data.chg5, data.chg20, data.chg60, data.chg1y, data.high52, data.maxDrawdown].some(num)
}

export interface OvCell { key: string; label: string; value: number }

/** 一行四个涨跌幅：近 5、20、60 根与近 1 年；算不出的那格不占位。 */
export function overviewCells(data: MarketOverview, unit: OverviewUnit): OvCell[] {
  const cells: OvCell[] = []
  const push = (key: string, label: string, v: number | null) => { if (num(v)) cells.push({ key, label, value: v }) }
  push('chg5', `近 5 ${unit}`, data.chg5)
  push('chg20', `近 20 ${unit}`, data.chg20)
  push('chg60', `近 60 ${unit}`, data.chg60)
  push('chg1y', '近 1 年', data.chg1y)
  return cells
}

export interface OvRange {
  low: number; lowDate: string
  high: number; highDate: string
  /** 0–100 */
  pos: number
  /** 距 52 周高点（≤ 0），算不出为 null */
  fromHigh: number | null
}

/** 52 周区间位置条：高低价与位置都有才出。 */
export function overviewRange(data: MarketOverview): OvRange | null {
  if (!num(data.high52) || !num(data.low52) || !num(data.rangePos)) return null
  return {
    low: data.low52, lowDate: ovShortDate(data.low52Date),
    high: data.high52, highDate: ovShortDate(data.high52Date),
    pos: Math.max(0, Math.min(100, data.rangePos)),
    fromHigh: num(data.fromHigh) ? data.fromHigh : null,
  }
}

/** 近 1 年最大回撤一行：“近 1 年最大回撤 −28.4%（03-11 → 04-08）”；没有回撤或算不出时不出。 */
export function overviewDrawdown(data: MarketOverview): { value: number; text: string } | null {
  if (!num(data.maxDrawdown) || data.maxDrawdown >= 0) return null
  const span = data.maxDrawdownFrom && data.maxDrawdownTo ? `（${ovShortDate(data.maxDrawdownFrom)} → ${ovShortDate(data.maxDrawdownTo)}）` : ''
  return { value: data.maxDrawdown, text: span }
}

/** 数据口径：美股“截至美东 12-18 收盘”，加密“截至 UTC 12-20”。 */
export function overviewAsOf(data: MarketOverview, market: 'us' | 'crypto'): string {
  if (!data.asOf) return ''
  return market === 'us' ? `截至美东 ${ovShortDate(data.asOf)} 收盘` : `截至 UTC ${ovShortDate(data.asOf)}`
}
