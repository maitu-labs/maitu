// 首页“数据不足”呈现的纯逻辑（方案 11.4 / V5），可在 Node 里直接测试。
// 原则：缺数据时说清缺什么 → 怎么补，不用 0、“—” 或按“合理”档的 50% 冒充结论。
import type { CoreInput, RadarRow } from '../../api'

/** 打分输入里算“缺”的状态：完全没有、只有零星几天、落后于应有日期。disabled（没配数据源）不算缺。 */
const LACKING = new Set(['missing', 'short', 'stale'])

/** 四维体检各维度依赖的打分输入（role 与后端 market.Role 一致）。 */
export const DIM_INPUT_ROLES: Record<string, readonly string[]> = {
  热度: ['amount', 'float_mv'],
  杠杆: ['amount', 'margin_buy'],
  广度: ['breadth'],
  动量: ['index_close'],
}

/** 估值水位（V）与股债利差依赖的输入。 */
export const VALUATION_INPUT_ROLES = ['pe_ttm', 'bond_y10'] as const

/** 给定 role 里缺了哪些输入（返回中文名，按 inputs 原顺序）。 */
export function lackingInputs(inputs: readonly CoreInput[] | undefined, roles: readonly string[]): string[] {
  if (!inputs) return []
  return inputs.filter((item) => roles.includes(item.role) && LACKING.has(item.status)).map((item) => item.label)
}

/** 把缺失的输入写成一句白话；没有明细时用兜底句。 */
export function lackingSentence(labels: readonly string[], fallback: string): string {
  return labels.length ? `缺${labels.join('、')}` : fallback
}

/** 估值雷达：有 PE 的行照常显示，没有 PE 的行（含取数失败）合并成一句，不再逐行显示“暂不可用 / —”。 */
export function splitRadarRows(items: readonly RadarRow[]): { ready: RadarRow[]; missing: RadarRow[] } {
  const ready: RadarRow[] = []
  const missing: RadarRow[] = []
  for (const item of items) (item.error || item.pe == null ? missing : ready).push(item)
  return { ready, missing }
}

/**
 * 点位旁要写的日期：这一行比应到的交易日旧（重启后先读到本地缓存、中证官网还没更新）时写“12-22”，最新的不写。
 * 没有应到日期时和表里最新的一行比。
 */
export function radarLagDate(row: RadarRow, items: readonly RadarRow[], expected?: string): string {
  if (!row.date) return ''
  const newest = expected || items.reduce((max, item) => (!item.error && item.date > max ? item.date : max), '')
  return row.date < newest ? row.date.slice(5) : ''
}

/** “另有 N 个指数暂无估值数据：A、B（原因：…）”。原因取第一条非空 error，去重后最多列 2 条。 */
export function radarMissingSentence(missing: readonly RadarRow[]): string {
  if (missing.length === 0) return ''
  const reasons = [...new Set(missing.map((item) => item.error?.trim()).filter((text): text is string => Boolean(text)))].slice(0, 2)
  return `另有 ${missing.length} 个指数暂无估值数据：${missing.map((item) => item.name).join('、')}${reasons.length ? `（${reasons.join('；')}）` : ''}`
}
