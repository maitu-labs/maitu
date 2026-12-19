// v5 W3：A 股看盘迁到三栏骨架（方案 6.2、5.5）后的纯函数口径——左栏分类、深链、● 标记、下方 8 个标签、指数成分涨跌榜。
// 不碰 DOM，便于 node --test 直接单测（只用可擦除的类型语法，运行时导入写 .ts 扩展名）。
// 原则 13：数字和标签一律取自接口；这里只做挑选、排序和拼接，不估算、不补数。
import type { CloudScopeKey, CloudScopeView, MarketCloud, MyDay } from '../../api/types'
import { decodeCloud } from '../cloud/cloudModel.ts'

// ---------- 左栏分类 ----------

export type WatchCat = 'watch' | 'hold' | 'recent' | 'index' | 'etf' | 'fund'

/** 左栏分类（方案 5.5）：自选 / 持仓 / 最近 / 指数 / ETF / 基金（场外）。 */
export const WATCH_CATS: { key: WatchCat; label: string }[] = [
  { key: 'watch', label: '自选' }, { key: 'hold', label: '持仓' }, { key: 'recent', label: '最近' },
  { key: 'index', label: '指数' }, { key: 'etf', label: 'ETF' }, { key: 'fund', label: '基金' },
]

/** 存储或地址里的分类名；旧版本存的“fund”是场内 ETF 列表，统一按新分类名读。 */
export function parseWatchCat(raw: string | null | undefined): WatchCat | null {
  const v = (raw ?? '').trim()
  return WATCH_CATS.some((c) => c.key === v) ? (v as WatchCat) : null
}

/** 深链 `#/watch?cat=fund&sub=otc`（方案 5.3：场外基金并入“基金”分类）。没有 cat 或不认识时返回 null。 */
export function catFromQuery(query: string): { cat: WatchCat; sub: string } | null {
  const params = new URLSearchParams(query)
  const cat = parseWatchCat(params.get('cat'))
  if (!cat) return null
  return { cat, sub: (params.get('sub') ?? '').trim() }
}

type Ref = { kind: string; code: string }

/**
 * 切换左栏分类后中间该打开谁（评审 2.3“左右对不上”）：当前标的已经在新分类里就不动；
 * 否则打开分类里的第一只；分类为空返回 null（中间保持原样，左栏给空状态）。
 */
export function firstToOpen<T extends Ref>(items: readonly T[], current: Ref | null | undefined): T | null {
  if (!items.length) return null
  if (current && items.some((it) => it.kind === current.kind && it.code === current.code)) return null
  return items[0]
}

/** 左栏行的唯一键：同一个 6 位代码可能既是指数又是股票（000001），按 kind:code 区分。 */
export const rowId = (it: Ref): string => `${it.kind}:${it.code}`

// ---------- ● 标记（方案 6.2：来自 /api/home/my-day 的同一份原因，不另算） ----------

export type RowFlag = { reason: string; tone: 'warn' | 'accent' }

/**
 * my-day 的“有情况”行 → 左栏 ● 标记（键为 kind:code）。原因按服务端给的严重程度从高到低取前 max 条，用“ · ”连起来；
 * 只用服务端字段（flagged、reasons），旧接口没有 flagged 时按“有原因”判断。
 */
export function myDayFlags(day: Pick<MyDay, 'rows'> | null | undefined, max = 3): Map<string, RowFlag> {
  const out = new Map<string, RowFlag>()
  for (const row of day?.rows ?? []) {
    const reasons = row.reasons ?? []
    const flagged = row.flagged ?? reasons.length > 0
    if (!flagged || !reasons.length) continue
    const top = [...reasons].sort((a, b) => b.sev - a.sev).slice(0, max)
    const reason = top.map((r) => r.text).filter(Boolean).join(' · ')
    if (!reason) continue
    const warn = top.some((r) => r.tone === 'bad' || r.tone === 'warn')
    out.set(`${row.kind}:${row.code}`, { reason, tone: warn ? 'warn' : 'accent' })
  }
  return out
}

// ---------- 下方 8 个标签（方案 2.2 第 5 条：合并而不丢内容） ----------

export type BottomKey = 'overview' | 'readbar' | 'finval' | 'flowchips' | 'newsev' | 'research' | 'notes' | 'track'

type BottomDef = { key: BottomKey; label: string; kinds: readonly string[] }

const ALL = ['stock', 'fund', 'ofund', 'index'] as const

/**
 * 概况 ｜ K 线读盘 ｜ 财务估值 ｜ 资金筹码 ｜ 资讯事件 ｜ 研报互动 ｜ 笔记 ｜ 战绩。
 * 指数没有财报，“财务估值”只剩估值，标签叫“估值”（方案 5.5 指数列：概况 / 估值 / 资讯事件 / 笔记 / 战绩）。
 */
export const BOTTOM_TABS: BottomDef[] = [
  { key: 'overview', label: '概况', kinds: ALL },
  { key: 'readbar', label: 'K 线读盘', kinds: ['stock', 'fund'] },
  { key: 'finval', label: '财务估值', kinds: ALL },
  { key: 'flowchips', label: '资金筹码', kinds: ['stock'] },
  { key: 'newsev', label: '资讯事件', kinds: ALL },
  { key: 'research', label: '研报互动', kinds: ['stock'] },
  { key: 'notes', label: '笔记', kinds: ALL },
  { key: 'track', label: '战绩', kinds: ALL },
]

/** 这类证券能看的标签；“财务估值”对没有财报的类别改叫“估值”。 */
export function bottomTabsFor(kind: string): { key: BottomKey; label: string }[] {
  return BOTTOM_TABS.filter((t) => t.kinds.includes(kind)).map((t) => ({ key: t.key, label: t.key === 'finval' && kind !== 'stock' ? '估值' : t.label }))
}

/** 旧版 11 个标签的键（地址参数、存储）映射到合并后的标签。 */
const LEGACY_BOTTOM: Record<string, BottomKey> = {
  finance: 'finval', valuation: 'finval', flow: 'flowchips', chips: 'flowchips', events: 'newsev', news: 'newsev',
}

export function parseBottomKey(raw: string | null | undefined): BottomKey | null {
  const v = (raw ?? '').trim()
  if (BOTTOM_TABS.some((t) => t.key === v)) return v as BottomKey
  return LEGACY_BOTTOM[v] ?? null
}

/** 当前类别下实际显示的标签：记住的标签这类证券没有时回到概况。 */
export function activeBottom(kind: string, wanted: BottomKey): BottomKey {
  return bottomTabsFor(kind).some((t) => t.key === wanted) ? wanted : 'overview'
}

// ---------- 指数右栏：成分涨跌榜（复用云图的范围数据） ----------

/**
 * 指数 → 云图范围的候选（与服务端 cloudScopes 的 IndexCode 同一张表）。只用来决定请求哪个范围；
 * 能不能用以接口返回的 scopes[].indexCode 与 available 为准（见 scopeForIndex）。
 */
export const INDEX_SCOPE: Record<string, CloudScopeKey> = {
  '000001': 'sh', '399001': 'sz', '000300': 'hs300', '000510': 'a500', '399006': 'cyb', '000688': 'kcb', '899050': 'bj',
}

/** 接口确认的范围：indexCode 对得上且可用才算；对不上返回 null（隐藏这张卡）。 */
export function scopeForIndex(code: string, scopes: readonly CloudScopeView[] | undefined): CloudScopeView | null {
  const key = INDEX_SCOPE[code]
  if (!key) return null
  const view = (scopes ?? []).find((s) => s.key === key)
  return view && view.indexCode === code && view.available ? view : null
}

export type MemberRow = { code: string; name: string; prefix: string; pct: number; price: number | null }
export type MemberBoard = {
  top: MemberRow[]
  bottom: MemberRow[]
  /** 有涨跌的只数（停牌和今天没成交的不排）。 */
  ranked: number
  breadth: { up: number; flat: number; down: number; halted: number; count: number } | null
}

/**
 * 范围内个股按涨跌排序，取前 n / 后 n（跌幅榜从跌得最多的开始）。只数不足 2n 时两张榜不重复。
 * 涨跌家数取接口的 summary（与云图左栏同一口径）；接口不可用或没有个股时返回 null。
 */
export function memberBoard(cloud: Pick<MarketCloud, 'available' | 'groups' | 'fields' | 'size' | 'plainNames' | 'summary'> | null | undefined, n = 5): MemberBoard | null {
  if (!cloud || !cloud.available) return null
  const data = decodeCloud(cloud)
  const rows: MemberRow[] = []
  for (const st of data.stocks.values()) {
    if (st.pct == null) continue
    rows.push({ code: st.code, name: st.name, prefix: st.prefix ?? '', pct: st.pct, price: st.price })
  }
  if (!rows.length) return null
  rows.sort((a, b) => b.pct - a.pct || a.code.localeCompare(b.code))
  const top = rows.slice(0, n)
  const rest = rows.slice(top.length)
  const bottom = rest.slice(-n).reverse()
  const s = cloud.summary
  const breadth = s ? { up: s.up, flat: s.flat, down: s.down, halted: s.halted, count: s.count } : null
  return { top, bottom, ranked: rows.length, breadth }
}

// ---------- 场外基金（复用 Funds.tsx 的取数口径） ----------

/** 场外基金净值的最大回撤（小数，≤0）；不足两个点返回 null。与 Funds.tsx 的口径相同（按累计净值）。 */
export function maxDrawdown(vals: readonly number[]): number | null {
  if (vals.length < 2) return null
  let peak = vals[0]
  let dd = 0
  for (const v of vals) {
    if (v > peak) peak = v
    if (peak > 0) {
      const cur = v / peak - 1
      if (cur < dd) dd = cur
    }
  }
  return dd
}
