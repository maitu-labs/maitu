// 多因子截面回测前端纯函数（node --test 见 c4Batch.test.mjs）。
import { beijingDate } from './tdxView.ts'
import type { MultiFactorSpec, MultiFactorSummary } from './api'
import { SCREENER_INIT, type ScreenerFilter } from './screenerFilters.ts'
import { findPreset } from './screenerPresets.ts'
import { cleanScreen, screenConditionCount, screenFromScreenerFilter } from './multiFactorScreen.ts'
import { pageHref } from './navigationModel.ts'

export const MF_FACTORS: [string, string][] = [
  ['value', '估值（PE+PB）'], ['pb', '低市净率'], ['quality', '质量（ROE / 低负债）'], ['dividend', '股息率'],
  ['growth', '盈利增长'], ['lowVol', '低波动'], ['momentum', '动量（近 20/60 日涨幅，A 股多为反转）'],
]

/** 旧年份还在补齐时，已覆盖的回测区间仍可运行。 */
export function benchmarkMessage(progress: { from?: string; to?: string; fullDay?: string; gaps?: [string, string][]; message?: string } | undefined, spec: Pick<MultiFactorSpec, 'from' | 'to'>) {
  if (!progress?.message || !progress.to || progress.to < spec.from) return ''
  const end = progress.fullDay && (!spec.to || progress.fullDay < spec.to) ? progress.fullDay : spec.to
  if (end && (end < spec.from || (progress.from && progress.from > end))) return ''
  if (!progress.gaps?.length) return progress.message
  const gap = progress.gaps.find(([from, to]) => to >= spec.from && (!end || from <= end))
  if (!gap) return ''
  return `${spec.from > gap[0] ? spec.from : gap[0]} 起${progress.message}`
}

function yearsAgo(n: number, now = new Date()) {
  const d = new Date(beijingDate(now.getTime()))
  const month = d.getUTCMonth()
  d.setUTCFullYear(d.getUTCFullYear() - n)
  if (d.getUTCMonth() !== month) d.setUTCDate(0) // 闰日落在非闰年，取二月末
  return d.toISOString().slice(0, 10)
}

export function defaultMultiFactorSpec(now = new Date()): MultiFactorSpec {
  return {
    from: yearsAgo(3, now), to: '',
    weights: { value: 30, quality: 30, momentum: 20, lowVol: 20 },
    rebalance: 'monthly', topN: 10, weighting: 'equal',
    excludeST: true, minAvgAmount: 3000, maxPerIndustry: 3, costBps: 10, stampDutyBps: 5,
  }
}

// 只保留支持的因子与 0–100 的有限权重。
export function cleanWeights(weights: Record<string, number> | undefined): Record<string, number> {
  const out: Record<string, number> = {}
  for (const [key] of MF_FACTORS) {
    const v = Number(weights?.[key])
    if (Number.isFinite(v) && v > 0) out[key] = Math.min(100, v)
  }
  return out
}

// 选股器 → 多因子方案（WP-8 U12 / WP-8b）：综合打分权重（键名一致，无权重时用默认值）、成交额下限（万元，按近 20 日日均）、
// TopN（夹到 3–50），以及其余筛选条件（spec.screen，后端每个决策日按当日截面过滤股票池）。
export function prefillFromScreener(
  filter: (Partial<Omit<ScreenerFilter, 'factorWeights'>> & { factorWeights?: Record<string, number> }) | undefined,
  topN?: number,
): Partial<MultiFactorSpec> {
  const spec: Partial<MultiFactorSpec> = {}
  const w = cleanWeights(filter?.factorWeights ?? {})
  if (Object.keys(w).length) spec.weights = w
  const amt = Number(filter?.amtMin)
  if (Number.isFinite(amt) && amt > 0) spec.minAvgAmount = amt
  const n = Math.trunc(Number(topN))
  if (Number.isFinite(n) && n > 0) spec.topN = Math.min(50, Math.max(3, n))
  const screen = screenFromScreenerFilter(filter)
  if (screen) spec.screen = screen
  return spec
}

/** 预填里实际带入了哪些参数（回测页据此说明，不夸大）。 */
export function carriedFromScreener(prefill: Partial<MultiFactorSpec> | undefined): string[] {
  if (!prefill) return []
  return [
    prefill.weights ? '综合打分权重' : '',
    prefill.minAvgAmount != null ? '成交额下限' : '',
    prefill.topN != null ? `持股数量 ${prefill.topN}` : '',
    prefill.screen ? `选股条件 ${screenConditionCount(prefill.screen)} 项` : '',
    prefill.from ? `回测区间 ${prefill.from} 起` : '',
  ].filter(Boolean)
}

/** v6-W7：去策略编辑页新建一条多因子策略（旧的“策略回测”页已删）；预填放在 mf 参数里，编辑页按 parsePrefill 同一套校验读出。 */
export function multiFactorHref(prefill?: Partial<MultiFactorSpec>): string {
  const q: Record<string, string> = { kind: 'multifactor' }
  if (prefill && Object.keys(prefill).length) q.mf = JSON.stringify(prefill)
  return pageHref('strategy-edit', q)
}

/** 选股方案战绩的复算预填：后台回测的原样方案经 parsePrefill 同一套校验，交给 multiFactorHref 生成站内链接。 */
export function replayPrefill(spec: Partial<MultiFactorSpec> | undefined): Partial<MultiFactorSpec> | undefined {
  const prefill = spec ? parsePrefill(JSON.stringify(spec)) : undefined
  return prefill?.weights ? prefill : undefined
}

// 内置卡片来自 PresetBacktestSpec。原始 weights 序列化为 null，校验后是 {}。
// 只有显式 presetId 才走这条路，旧方案即使条件相同也继续按自己的权重打分。
function originalPreset(obj: Record<string, unknown>): MultiFactorSpec | undefined {
  const preset = typeof obj.presetId === 'string' && findPreset(obj.presetId)
  if (!preset || preset.noBacktest) return
  const { from, to, weights, screen } = obj
  const date = (d: unknown): d is string => typeof d === 'string' && /^\d{4}-\d{2}-\d{2}$/.test(d) &&
    Number.isFinite(Date.parse(d)) && new Date(d).toISOString().slice(0, 10) === d
  if (!date(from) || !date(to) || from > to || obj.rebalance !== 'monthly' || obj.topN !== 10 ||
      obj.weighting !== 'equal' || obj.excludeST !== false || obj.minAvgAmount !== 0 || obj.maxPerIndustry !== 0 ||
      obj.costBps !== 10 || obj.stampDutyBps !== 5) return
  if (weights !== null && (typeof weights !== 'object' || Array.isArray(weights) || Object.keys(weights).length)) return
  const expected = { kind: 'stock' as const, ...screenFromScreenerFilter({ ...SCREENER_INIT, ...preset.patch }) }
  if (!screen || typeof screen !== 'object' || Object.keys(screen).length !== Object.keys(expected).length ||
      Object.entries(expected).some(([k, v]) => (screen as Record<string, unknown>)[k] !== v)) return
  return {
    presetId: preset.id, screen: expected, weights: {}, from, to, rebalance: obj.rebalance, topN: obj.topN,
    weighting: obj.weighting, excludeST: obj.excludeST, minAvgAmount: obj.minAvgAmount,
    maxPerIndustry: obj.maxPerIndustry, costBps: obj.costBps, stampDutyBps: obj.stampDutyBps,
  }
}

// 解析 URL 中的预填参数：只接受已知字段与合法取值，其余丢弃。
export function parsePrefill(raw: string | null | undefined): Partial<MultiFactorSpec> | undefined {
  if (!raw) return undefined
  let obj: Record<string, unknown> | null
  try { obj = JSON.parse(raw) } catch { return undefined }
  if (!obj || typeof obj !== 'object') return undefined
  if ('presetId' in obj) return originalPreset(obj)
  const out: Record<string, unknown> = {}
  if (obj.weights) {
    const w = cleanWeights(obj.weights as Record<string, number>)
    if (Object.keys(w).length) out.weights = w
  }
  const num = (k: string, lo: number, hi: number) => { const v = Number(obj[k]); if (Number.isFinite(v) && v >= lo && v <= hi) out[k] = v }
  num('minAvgAmount', 0, 1e7)
  num('topN', 3, 50)
  num('maxPerIndustry', 0, 50)
  // 选股方案战绩的“复算”链接会带上完整方案（区间、调仓、加权、成本），让回测页与卡片上的数字同口径
  num('costBps', 0, 200)
  num('stampDutyBps', 0, 100)
  for (const k of ['from', 'to'] as const) if (typeof obj[k] === 'string' && /^\d{4}-\d{2}-\d{2}$/.test(obj[k])) out[k] = obj[k]
  if (obj.rebalance === 'monthly' || obj.rebalance === 'biweekly' || obj.rebalance === 'weekly') out.rebalance = obj.rebalance
  if (obj.weighting === 'equal' || obj.weighting === 'inv_vol') out.weighting = obj.weighting
  if (typeof obj.excludeST === 'boolean') out.excludeST = obj.excludeST
  const screen = cleanScreen(obj.screen)
  if (screen) out.screen = screen
  return Object.keys(out).length ? out as Partial<MultiFactorSpec> : undefined
}

export function totalWeight(weights: Record<string, number> | undefined): number {
  return Object.values(weights ?? {}).reduce((s, v) => s + (Number(v) || 0), 0)
}

// 结果摘要卡片（百分比字段为小数）。
export function summaryTiles(s: MultiFactorSummary | undefined): [string, string][] {
  if (!s) return []
  const pct = (x: number | null | undefined) => (x == null || !Number.isFinite(x) ? '—' : `${(x * 100).toFixed(2)}%`)
  const num = (x: number | null | undefined) => (x == null || !Number.isFinite(x) ? '—' : x.toFixed(2))
  return [
    ['年化收益', pct(s.cagr)], ['沪深300 全收益（含分红）年化', pct(s.benchCAGR)], ['年化超额', pct(s.excessCAGR)],
    ['年化波动', pct(s.vol)], ['最大回撤', pct(s.maxDD)], ['夏普', num(s.sharpe)], ['信息比率', num(s.infoRatio)],
    ['年化单边换手', `${num(s.annualTurnover)} 倍`], ['累计交易成本', pct(s.totalCost)],
  ]
}

/**
 * v5 W8（方案 6.6、评审 2.3）：权重表单只列非 0 的因子（加上主人刚加、还没填数的），其余收进“+ 加因子”，不再一排 0。
 * 只影响显示：请求里的权重照旧经 cleanWeights 去掉 0。顺序与 MF_FACTORS 一致。
 */
export function visibleFactorKeys(weights: Record<string, number> | undefined, extra: readonly string[] = []): string[] {
  return MF_FACTORS.map(([key]) => key).filter((key) => Number(weights?.[key]) > 0 || extra.includes(key))
}
