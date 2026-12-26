// 选股器筛选条件的类型、默认值与会话保存（WP-8 U10）。
// 条件存进 sessionStorage：同一标签页里切到别的页面再回来、或刷新，条件都还在；关掉标签页后回到默认。
import type { FactorWeights } from './api'
import { readStorageJSON, removeStorage, writeStorageJSON, type StorageArea, type StorageLike } from './safeStorage.ts'

export type ScreenerFilter = {
  kind: 'stock' | 'fund' | 'all'
  q: string
  asOf: string
  roeMin: string
  divYieldMin: string
  profitYoYMin: string
  debtRatioMax: string
  vol20Max: string
  peMin: string
  peMax: string
  pbMin: string
  pbMax: string
  pePctMax: string
  pbPctMax: string
  priceMin: string
  priceMax: string
  chgMin: string
  chgMax: string
  turnoverMin: string
  turnoverMax: string
  prefix: string
  market: string
  mvMin: string
  mvMax: string
  amtMin: string
  amtMax: string
  aboveMa200: '' | '1' | '0'
  watched: boolean
  ret20Min: string
  ret20Max: string
  industry: string
  board: string
  /** 要去掉的行业 / 概念代码，逗号分隔。 */
  exclude: string
  industryPePctMax: string
  sort: string
  desc: '1' | '0'
  limit: number
  factorWeights?: FactorWeights
}

export const SCREENER_INIT: ScreenerFilter = {
  kind: 'stock',
  q: '',
  asOf: '',
  roeMin: '', divYieldMin: '', profitYoYMin: '', debtRatioMax: '', vol20Max: '',
  peMin: '',
  peMax: '',
  pbMin: '',
  pbMax: '',
  pePctMax: '',
  pbPctMax: '',
  priceMin: '', priceMax: '', chgMin: '', chgMax: '', turnoverMin: '', turnoverMax: '', prefix: '', market: '',
  mvMin: '50',
  mvMax: '',
  amtMin: '',
  amtMax: '',
  aboveMa200: '',
  watched: false,
  ret20Min: '',
  ret20Max: '',
  industry: '',
  board: '',
  exclude: '',
  industryPePctMax: '',
  sort: 'mv',
  desc: '1',
  limit: 200,
}

/** 选股请求的查询参数：只带填了的条件。选股页与首屏早取（earlyRequests.ts）共用。 */
export function screenerQuery(st: ScreenerFilter): Record<string, string> {
  const params: Record<string, string> = { kind: st.kind, sort: st.sort, desc: st.desc, limit: String(st.limit) }
  if (st.factorWeights) params.factorWeights = JSON.stringify(st.factorWeights)
  if (st.q.trim()) params.q = st.q.trim()
  if (st.asOf) params.asOf = st.asOf
  for (const key of ['roeMin', 'divYieldMin', 'profitYoYMin', 'debtRatioMax', 'vol20Max'] as const) {
    if (st[key]) params[key] = st[key]
  }
  if (st.peMin) params.peMin = st.peMin
  if (st.peMax) params.peMax = st.peMax
  if (st.pbMin) params.pbMin = st.pbMin
  if (st.pbMax) params.pbMax = st.pbMax
  if (st.pePctMax) params.pePctMax = st.pePctMax
  if (st.pbPctMax) params.pbPctMax = st.pbPctMax
  if (st.mvMin) params.mvMin = st.mvMin
  if (st.mvMax) params.mvMax = st.mvMax
  if (st.amtMin) params.amtMin = st.amtMin
  for (const key of ['amtMax', 'priceMin', 'priceMax', 'chgMin', 'chgMax', 'turnoverMin', 'turnoverMax', 'prefix', 'market'] as const) {
    if (st[key].trim()) params[key] = st[key].trim()
  }
  if (st.aboveMa200) params.aboveMa200 = st.aboveMa200
  if (st.watched) params.watched = '1'
  if (st.ret20Min) params.ret20Min = st.ret20Min
  if (st.ret20Max) params.ret20Max = st.ret20Max
  if (st.industry) params.industry = st.industry
  if (st.board) params.board = st.board
  if (st.exclude) params.exclude = st.exclude
  if (st.industryPePctMax) params.industryPePctMax = st.industryPePctMax
  return params
}

export const SCREENER_DEFAULT_TOP_N = 20

export type ScreenerSession = { filter: ScreenerFilter; preset: string; topN: number }

export const SCREENER_SESSION_KEY = 'mt-screener-session-v1'

const FACTOR_KEYS = ['value', 'quality', 'dividend', 'growth', 'momentum', 'lowVol'] as const

function cleanFactorWeights(raw: unknown): FactorWeights | undefined {
  if (!raw || typeof raw !== 'object') return undefined
  const src = raw as Record<string, unknown>
  const out = {} as FactorWeights
  for (const key of FACTOR_KEYS) {
    const v = Number(src[key] ?? 0)
    out[key] = Number.isFinite(v) ? Math.min(100, Math.max(0, v)) : 0
  }
  return out
}

/** 只接受已知字段且类型与默认值一致的取值，其余回落默认；枚举字段校验取值范围。 */
export function cleanScreenerFilter(raw: unknown): ScreenerFilter {
  const src = raw && typeof raw === 'object' ? (raw as Record<string, unknown>) : {}
  const out: Record<string, unknown> = { ...SCREENER_INIT }
  for (const [key, def] of Object.entries(SCREENER_INIT)) {
    const v = src[key]
    if (typeof v === typeof def) out[key] = v
  }
  if (!['stock', 'fund', 'all'].includes(out.kind as string)) out.kind = SCREENER_INIT.kind
  if (!['', '1', '0'].includes(out.aboveMa200 as string)) out.aboveMa200 = SCREENER_INIT.aboveMa200
  if (out.desc !== '1' && out.desc !== '0') out.desc = SCREENER_INIT.desc
  const limit = out.limit as number
  if (!Number.isSafeInteger(limit) || limit < 1 || limit > 500) out.limit = SCREENER_INIT.limit
  const weights = cleanFactorWeights(src.factorWeights)
  if (weights) out.factorWeights = weights
  return out as ScreenerFilter
}

export function clampTopN(n: unknown): number {
  const v = Math.trunc(Number(n))
  return Number.isFinite(v) && v >= 1 ? Math.min(100, v) : SCREENER_DEFAULT_TOP_N
}

export function readScreenerSession(storage: StorageArea | StorageLike = 'session'): ScreenerSession {
  const raw = readStorageJSON(SCREENER_SESSION_KEY, storage)
  const obj = raw && typeof raw === 'object' ? (raw as Record<string, unknown>) : {}
  return {
    filter: cleanScreenerFilter(obj.filter),
    preset: typeof obj.preset === 'string' ? obj.preset.slice(0, 64) : '',
    topN: clampTopN(obj.topN ?? SCREENER_DEFAULT_TOP_N),
  }
}

export function writeScreenerSession(session: ScreenerSession, storage: StorageArea | StorageLike = 'session'): void {
  writeStorageJSON(SCREENER_SESSION_KEY, session, storage)
}

export function clearScreenerSession(storage: StorageArea | StorageLike = 'session'): void {
  removeStorage(SCREENER_SESSION_KEY, storage)
}

/** 条件是否与默认值不同（用于提示“已恢复上次的筛选条件”）。 */
export function isDefaultScreenerFilter(filter: ScreenerFilter): boolean {
  return JSON.stringify(cleanScreenerFilter(filter)) === JSON.stringify(SCREENER_INIT)
}

/** 不算“条件”的字段：排序、条数只决定怎么排，不决定选出谁。 */
const NON_CONDITION_KEYS = new Set<keyof ScreenerFilter>(['sort', 'desc', 'limit', 'factorWeights'])

/** 与默认值不同的筛选条件个数（V13“自定义条件（已设 N 项）”）；综合打分模式算 1 项。 */
export function customConditionCount(filter: ScreenerFilter): number {
  let n = filter.factorWeights ? 1 : 0
  for (const [key, def] of Object.entries(SCREENER_INIT) as [keyof ScreenerFilter, unknown][]) {
    if (NON_CONDITION_KEYS.has(key)) continue
    const v = filter[key]
    if (v !== def && !(typeof v === 'string' && v.trim() === '' && def === '')) n++
  }
  return n
}
