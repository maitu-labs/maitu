// v6-W6（方案 6.2）：策略编辑页的纯函数：地址参数、对比栏的候选与本机记忆、改动判断。
// 本文件能被 node --test 直接导入（只用可擦除的类型语法）。
import type { ReactNode } from 'react'
import type { StrategyItem, StrategyKind } from '../../../api/types'

/**
 * 编辑页交给 4 个工作台的上下文（方案 6.2：统一页头套在原工作台外面，不改回测请求的参数和默认值）。
 * 工作台每次改动都通过 onSpec 报当前 spec，页头的“保存 / 另存为”按它提交；工作台自己不再有模板、已保存下拉和保存按钮。
 */
export type WorkbenchEdit<T> = {
  /** 打开的策略的 spec；新建时为 undefined（用工作台自己的默认值）。 */
  spec?: T
  /** 内置策略只读：参数区禁用，回测区间等回测设置照常可改。 */
  readOnly: boolean
  onSpec: (spec: T) => void
  /** 对比区（compare 接口），放在结论条下面。 */
  compare?: ReactNode
  /** 结论条和图例里的主语，例如“「200 日均线择时」”。 */
  subject: string
  /** 工作台的回测（成功或失败）回来以后调一次：对比放在它之后再算，不和工作台回测并行（省内存）。 */
  onSettled?: () => void
}

const KINDS: readonly StrategyKind[] = ['thermo', 'rule', 'rotation', 'multifactor']

export function isStrategyKind(value: string | null | undefined): value is StrategyKind {
  return KINDS.includes(value as StrategyKind)
}

/** 没有首页在用的温度计策略（或读不到列表）时打开的那条：内置的估值档持仓（新装默认）。 */
export const HOME_FALLBACK_KEY = 'builtin:thermo-valuation'

/**
 * v6-W7：旧书签 workbench=thermo 跳到 #/strategy/edit?key=home，编辑页用策略列表把它换成首页在用的那条。
 * 首页在用的是内置策略时落到 builtin:…（只读，主按钮“复制并修改”），是我的副本时落到 thermo:…；都没有标 home 时退回 HOME_FALLBACK_KEY。
 */
export function homeStrategyKey(items: readonly Pick<StrategyItem, 'key' | 'kind' | 'home'>[] | null | undefined): string {
  return items?.find((it) => it.kind === 'thermo' && it.home)?.key ?? HOME_FALLBACK_KEY
}

/** #/strategy/edit?key=… 打开已有策略；?kind=… 是新建（还没有 key，保存时再生成）。 */
export function parseEditQuery(search: string): { key: string; kind: StrategyKind | null } {
  const q = new URLSearchParams(search)
  const key = (q.get('key') ?? '').trim()
  const kind = q.get('kind')
  return { key, kind: !key && isStrategyKind(kind) ? kind : null }
}

/** compare 接口一次最多 6 条（含当前这条）。 */
export const COMPARE_MAX = 6
export const COMPARE_STORE_PREFIX = 'mt-strategy-compare:'

/** 对比栏的标的口径：同一只证券或指数（thermo 是沪深300），轮动按标的池整体比。 */
function targetOf(item: Pick<StrategyItem, 'target'>): string {
  const t = item.target
  if (!t) return ''
  if (t.code) return t.code
  if (t.codes?.length) return `pool:${[...t.codes].sort().join(',')}`
  return t.kind || ''
}

/**
 * “+ 加对比”的候选（方案 6.2）：未隐藏、不是自己；同标的的排在前面。thermo 的标的是沪深300，和沪深300 上的条件择时同组。
 * 只返回接口给的条目，不造线；基准（买入持有）不是策略，不在候选里。
 */
export function compareCandidates(self: Pick<StrategyItem, 'key' | 'target'> | null, items: readonly StrategyItem[]): StrategyItem[] {
  const own = self ? targetOf(self) : ''
  const pool = items.filter((it) => !it.hidden && it.key !== self?.key)
  const same = pool.filter((it) => own && targetOf(it) === own)
  const rest = pool.filter((it) => !(own && targetOf(it) === own))
  return [...same, ...rest]
}

/** 本机记住的对比选择 → 只留还在、没隐藏、不是自己的，去重，最多 COMPARE_MAX-1 条（接口遇到不存在的 key 会整单 400）。 */
export function pruneCompareKeys(stored: readonly string[], items: readonly StrategyItem[], selfKey: string): string[] {
  const ok = new Set(items.filter((it) => !it.hidden && it.key !== selfKey).map((it) => it.key))
  const out: string[] = []
  for (const key of stored) if (ok.has(key) && !out.includes(key)) out.push(key)
  return out.slice(0, COMPARE_MAX - 1)
}

/** 第一次打开、本机没有记忆时默认对比哪一条：同标的候选里的第一条（没有就空）。 */
export function defaultCompareKeys(self: Pick<StrategyItem, 'key' | 'target'> | null, items: readonly StrategyItem[]): string[] {
  const own = self ? targetOf(self) : ''
  const first = compareCandidates(self, items).find((it) => own && targetOf(it) === own)
  return first ? [first.key] : []
}

export function readStoredCompare(raw: string | null): string[] | null {
  if (raw == null) return null
  try {
    const v = JSON.parse(raw)
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : null
  } catch {
    return null
  }
}

/** 规范化后比较两份 spec 是否相同（键顺序不同不算改动）。 */
export function stableJSON(value: unknown): string {
  const norm = (v: unknown): unknown => {
    if (Array.isArray(v)) return v.map(norm)
    if (v && typeof v === 'object') {
      return Object.fromEntries(Object.keys(v as Record<string, unknown>).sort()
        .filter((k) => (v as Record<string, unknown>)[k] !== undefined)
        .map((k) => [k, norm((v as Record<string, unknown>)[k])]))
    }
    return v
  }
  return JSON.stringify(norm(value))
}

export function specChanged(baseline: unknown, current: unknown): boolean {
  if (baseline === undefined || current === undefined) return false
  return stableJSON(baseline) !== stableJSON(current)
}

export const SOURCE_TAG: Record<string, string> = { builtin: '内置 · 只读', user: '我的', ai: 'AI' }

/** 页头的版本号：specVersion 的前 7 位（用到大盘温度时后端会拼上首页参数版本，只显示前一段）。 */
export function shortVersion(specVersion: string | undefined): string {
  return (specVersion ?? '').split(/[+:@]/)[0].slice(0, 7)
}

/** 新建时的默认名称。 */
export const NEW_NAME: Record<StrategyKind, string> = { thermo: '我的大盘择时', rule: '我的条件择时', rotation: '我的轮动', multifactor: '我的多因子' }
