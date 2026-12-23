// 选股条件 → 多因子回测 spec.screen（WP-8b）：后端在每个决策日按当日截面逐期过滤股票池，
// 与选股页「历史截面」同口径、同一份过滤实现。这里只做类型转换、URL 解析与展示文案（纯函数，node --test 见 multiFactorScreen.test.mjs）。
import type { MultiFactorScreen } from './api'
import type { ScreenerFilter } from './screenerFilters'
import { marketLabel, splitList } from './screener/nlModel.ts'

/** 数值条件（与选股页查询参数同名）。 */
export const SCREEN_NUMBER_KEYS = [
  'priceMin', 'priceMax', 'chgMin', 'chgMax', 'turnoverMin', 'turnoverMax', 'amtMax',
  'peMin', 'peMax', 'pbMin', 'pbMax', 'pePctMax', 'pbPctMax', 'mvMin', 'mvMax', 'ret20Min', 'ret20Max',
  'roeMin', 'divYieldMin', 'profitYoYMin', 'debtRatioMax', 'vol20Max', 'industryPePctMax',
] as const satisfies readonly (keyof MultiFactorScreen)[]

const SCREEN_TEXT_KEYS = ['q', 'industry', 'board', 'exclude', 'prefix', 'market'] as const satisfies readonly (keyof MultiFactorScreen)[]
const TEXT_LIMITS: Record<(typeof SCREEN_TEXT_KEYS)[number], number> = { q: 40, industry: 64, board: 64, exclude: 640, prefix: 40, market: 40 }

function num(v: unknown): number | undefined {
  if (typeof v === 'string' && v.trim() === '') return undefined
  const n = typeof v === 'number' ? v : typeof v === 'string' ? Number(v) : NaN
  return Number.isFinite(n) ? n : undefined
}

/** 只保留已知条件与合法取值；没有任何条件时返回 undefined（回测与不带条件完全一致）。 */
export function cleanScreen(raw: unknown): MultiFactorScreen | undefined {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return undefined
  const src = raw as Record<string, unknown>
  const out: MultiFactorScreen = {}
  for (const key of SCREEN_NUMBER_KEYS) {
    const v = num(src[key])
    if (v !== undefined) out[key] = v
  }
  for (const key of SCREEN_TEXT_KEYS) {
    const raw = src[key]
    const v = typeof raw === 'string' ? raw.trim() : ''
    if (v && [...v].length <= TEXT_LIMITS[key]) out[key] = v
  }
  if (src.aboveMa200 === '1' || src.aboveMa200 === '0') out.aboveMa200 = src.aboveMa200
  if (src.watched === true) out.watched = true
  return Object.keys(out).length ? out : undefined
}

/**
 * 选股页条件 → spec.screen。成交额下限已作为 minAvgAmount（近 20 日日均）带入，不再按单日成交额重复过滤；
 * 证券类别、历史截面日期、排序与条数不是股票池条件，不带入。
 */
export function screenFromScreenerFilter(filter: Partial<Record<keyof ScreenerFilter, unknown>> | undefined): MultiFactorScreen | undefined {
  if (!filter) return undefined
  const rest: Record<string, unknown> = { ...filter }
  for (const key of ['amtMin', 'kind', 'asOf']) delete rest[key]
  return cleanScreen(rest)
}

/** 条件个数（区间算一项）。 */
export function screenConditionCount(screen: MultiFactorScreen | undefined): number {
  return describeScreen(screen).length
}

export type ScreenChip = { label: string; keys: (keyof MultiFactorScreen)[] }

function range(label: string, lo: number | undefined, hi: number | undefined, unit = ''): string {
  if (lo !== undefined && hi !== undefined) return `${label} ${lo}–${hi}${unit}`
  if (lo !== undefined) return `${label} ≥ ${lo}${unit}`
  if (hi !== undefined) return `${label} ≤ ${hi}${unit}`
  return ''
}

/** 逐项展示文案；keys 是去掉这一项时要删除的字段。names 把行业 / 板块代码换成名称。 */
export function describeScreen(screen: MultiFactorScreen | undefined, names: Record<string, string> = {}): ScreenChip[] {
  const s = cleanScreen(screen)
  if (!s) return []
  const chips: ScreenChip[] = [
    { label: s.q ? `代码 / 名称含「${s.q}」` : '', keys: ['q'] },
    { label: s.prefix ? `代码 ${s.prefix} 开头` : '', keys: ['prefix'] },
    { label: s.market ? marketLabel(s.market) : '', keys: ['market'] },
    { label: range('价格', s.priceMin, s.priceMax, ' 元'), keys: ['priceMin', 'priceMax'] },
    { label: range('当日涨跌', s.chgMin, s.chgMax, '%'), keys: ['chgMin', 'chgMax'] },
    { label: range('换手率', s.turnoverMin, s.turnoverMax, '%'), keys: ['turnoverMin', 'turnoverMax'] },
    { label: range('成交额', undefined, s.amtMax, ' 万'), keys: ['amtMax'] },
    { label: range('ROE', s.roeMin, undefined, '%'), keys: ['roeMin'] },
    { label: range('股息率', s.divYieldMin, undefined, '%'), keys: ['divYieldMin'] },
    { label: range('净利润同比', s.profitYoYMin, undefined, '%'), keys: ['profitYoYMin'] },
    { label: range('负债率', undefined, s.debtRatioMax, '%'), keys: ['debtRatioMax'] },
    { label: range('20日年化波动', undefined, s.vol20Max, '%'), keys: ['vol20Max'] },
    { label: range('PE(TTM)', s.peMin, s.peMax), keys: ['peMin', 'peMax'] },
    { label: range('PB', s.pbMin, s.pbMax), keys: ['pbMin', 'pbMax'] },
    { label: range('5年PE分位', undefined, s.pePctMax, '%'), keys: ['pePctMax'] },
    { label: range('5年PB分位', undefined, s.pbPctMax, '%'), keys: ['pbPctMax'] },
    { label: range('总市值', s.mvMin, s.mvMax, ' 亿'), keys: ['mvMin', 'mvMax'] },
    { label: s.aboveMa200 === '1' ? '站上 MA200' : s.aboveMa200 === '0' ? '位于 MA200 下方' : '', keys: ['aboveMa200'] },
    { label: s.watched ? '仅看自选（当前清单）' : '', keys: ['watched'] },
    { label: range('前20日涨跌', s.ret20Min, s.ret20Max, '%'), keys: ['ret20Min', 'ret20Max'] },
    { label: s.industry ? `行业 ${names[s.industry] ?? s.industry}` : '', keys: ['industry'] },
    { label: s.board ? `板块 ${names[s.board] ?? s.board}` : '', keys: ['board'] },
    { label: s.exclude ? `不含 ${splitList(s.exclude).map((c) => names[c] ?? c).join('、')}` : '', keys: ['exclude'] },
    { label: range('行内PE分位', undefined, s.industryPePctMax, '%'), keys: ['industryPePctMax'] },
  ]
  return chips.filter((c) => c.label)
}

/** 去掉一项条件；全部去掉后返回 undefined。 */
export function withoutScreenKeys(screen: MultiFactorScreen | undefined, keys: (keyof MultiFactorScreen)[]): MultiFactorScreen | undefined {
  if (!screen) return undefined
  const next: Record<string, unknown> = { ...screen }
  for (const key of keys) delete next[key]
  return cleanScreen(next)
}

/** 条件里是否有只能按当前值筛选的项（行业 / 板块成分、自选、名称关键字），回测页据此提示后视偏差。 */
export function screenUsesCurrentState(screen: MultiFactorScreen | undefined): boolean {
  return Boolean(screen && (screen.q || screen.watched || screen.industry || screen.board || screen.exclude || screen.industryPePctMax !== undefined))
}
