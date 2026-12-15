// K 线读盘页签的纯函数（形态与状态中文名、最近 5 根的表格行）。单测见 readbarModel.test.mjs。
// 注意：本文件需能被 node --test 直接导入（只用可擦除的类型语法）。
// 枚举与中文名和后端 internal/indicator/readbar/labels.go 一致；规则参照 GPT-6.3 Astra 指标规格（MIT）。
import type { ReadbarCandle, ReadbarReading, SecurityReadbar } from '../../api/types'

const PATTERN: Record<string, string> = {
  FLAT: '一字线', BULLISH_ENGULFING: '阳包阴', BEARISH_ENGULFING: '阴包阳', DOJI: '十字星', HAMMER: '锤头线',
  SHOOTING_STAR: '射击之星', BULLISH_MARUBOZU: '光头光脚阳线', BEARISH_MARUBOZU: '光头光脚阴线', INSIDE_BAR: '内包线',
  OUTSIDE_BAR: '外包线', WIDE_RANGE_BULL: '大振幅阳线', WIDE_RANGE_BEAR: '大振幅阴线', NONE: '',
}

const REGIME: Record<string, string> = { HIGH_VOLATILITY: '高波动', TREND_UP: '上升趋势', TREND_DOWN: '下降趋势', RANGE: '震荡' }

/** 形态中文名；无典型形态或判断不了时为空串。 */
export const patternLabel = (p?: string): string => (p ? PATTERN[p] ?? '' : '')

/** 行情状态中文名；暖机不足为空串。 */
export const regimeLabel = (r?: string): string => (r ? REGIME[r] ?? '' : '')

const DIR: Record<string, string> = { bull: '阳', bear: '阴', flat: '平' }

const signedPct = (v: number | null | undefined, digits = 2): string =>
  v == null || !Number.isFinite(v) ? '' : `${v > 0 ? '+' : v < 0 ? '−' : ''}${Math.abs(v).toFixed(digits)}%`

export type RecentRow = { date: string; dir: string; tone: 'up' | 'down' | ''; change: string; pattern: string; closePos: string; relVol: string; note: string }

/** 最近几根 K 的表格行（从新到旧）。缺数据的格子留空，不写 0。 */
export function recentRows(candles: ReadbarCandle[] | null | undefined): RecentRow[] {
  return [...(candles ?? [])].reverse().map((c) => {
    const notes: string[] = []
    if (c.limitUp) notes.push(c.oneWord ? '一字涨停' : '涨停')
    if (c.limitDown) notes.push(c.oneWord ? '一字跌停' : '跌停')
    if (!c.direction) notes.push('缺开高低')
    if (c.closedAbovePrevHigh) notes.push('收破前高')
    if (c.closedBelowPrevLow) notes.push('收破前低')
    return {
      date: c.date.slice(5),
      dir: c.direction ? DIR[c.direction] ?? '' : '',
      tone: c.direction === 'bull' ? 'up' : c.direction === 'bear' ? 'down' : '',
      change: signedPct(c.changePct),
      pattern: patternLabel(c.pattern),
      closePos: c.closePosPct == null ? '' : `${Math.round(c.closePosPct)}%`,
      relVol: c.relVol == null ? '' : `${c.relVol.toFixed(2)} 倍`,
      note: notes.join('、'),
    }
  })
}

export type ScoreChip = { key: string; name: string; score: number; max: number; tone: 'high' | 'mid' | 'low'; tip: string; missing: boolean }

/** 五因子评分的小格（悬停看每项得分与原因）。 */
export function scoreChips(score: ReadbarReading['score'] | null | undefined): ScoreChip[] {
  return (score?.factors ?? []).map((f) => ({
    key: f.key, name: f.name, score: f.score, max: f.max, missing: !!f.missing,
    tone: f.score >= 14 ? 'high' : f.score >= 8 ? 'mid' : 'low',
    tip: `${f.name} ${f.score}/${f.max}：${(f.reasons ?? []).join('；')}${f.missing ? '（有输入缺失）' : ''}`,
  }))
}

/** 读盘页签头部的说明：读的是哪一天、今天盘中是否未收盘、数据是否陈旧。 */
export function readbarAsOfText(r: Pick<SecurityReadbar, 'asOf' | 'pending' | 'stale'>): string {
  if (!r.asOf) return ''
  const parts = [`${r.asOf} 收盘`]
  if (r.pending) parts.push('今天盘中这根还没收盘，不参与')
  if (r.stale) parts.push('之后停牌或本地日线未同步')
  return parts.join('；')
}
