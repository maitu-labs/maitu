// v6 W5（方案 6.5、D9）：持仓页分层的展示逻辑——页内分段、持仓来源、今日待办、持仓动态与调仓预览的“目标之外 / 不会动”两组持仓。
// 纯函数，node --test 见 portfolioModel.test.mjs。只读接口返回的数据，不改任何下单、撤单、风控的请求与校验。
import type { SimOrder, SimPlan, SimPosition, SimProposal } from '../../api'
import type { HoldingRow } from '../../simHoldings.ts'

// ---------- 页内分段：持仓 ｜ 策略跟踪 ｜ 复盘 ｜ 目标组合 ----------

export type PortfolioTab = 'holdings' | 'follow' | 'review'
export type PortfolioSegment = PortfolioTab | 'plans'

const TAB_LABEL: Record<PortfolioSegment, string> = { holdings: '持仓', follow: '策略跟踪', review: '复盘', plans: '目标组合' }

/** 地址里的 ?tab=：follow / review，其余（含缺省）都是“持仓”。 */
export function parsePortfolioTab(query: string | null | undefined): PortfolioTab {
  const tab = new URLSearchParams(String(query ?? '').replace(/^\?/, '')).get('tab')
  return tab === 'follow' || tab === 'review' ? tab : 'holdings'
}

/** 分段对应的查询串：“持仓”不带参数（#/portfolio 就是它）。 */
export function portfolioTabQuery(tab: PortfolioTab): string {
  return tab === 'holdings' ? '' : `tab=${tab}`
}

/**
 * 持仓页分段（v6 D9）。模拟盘关掉时三个模拟盘分段都不出现；目标组合仍是“建了组合才出现”（v5 规则，正在看目标组合页时保留）。
 * 只剩一段时不渲染分段（只有一页的工作区不画二级导航）。
 */
export function portfolioSegments(input: { current: PortfolioSegment; portfolios: number; simOn: boolean; portfolioOn: boolean }): { key: PortfolioSegment; label: string }[] {
  const keys: PortfolioSegment[] = []
  if (input.simOn || input.current !== 'plans') keys.push('holdings', 'follow', 'review')
  if (input.portfolioOn && (input.portfolios > 0 || input.current === 'plans')) keys.push('plans')
  return keys.length > 1 ? keys.map((key) => ({ key, label: TAB_LABEL[key] })) : []
}

// ---------- 委托与持仓的来源 ----------

/** 方案 4.4：委托对象加 strategyKey、strategyName（W1a）。合入前这两个字段缺省。 */
export type SourcedOrder = SimOrder & { strategyKey?: string; strategyName?: string }

export const MANUAL_SOURCE = '手工'
const ORDER_SOURCE: Record<string, string> = { manual: '手工', rebalance: '调仓', strategy: '策略调仓' }

/** 交易记录的来源列：有策略名写策略名，否则按委托来源写“手工 / 调仓 / 策略调仓”。 */
export function orderSourceLabel(order: Pick<SourcedOrder, 'source' | 'strategyName'>): string {
  const name = order.strategyName?.trim()
  if (name) return name
  return ORDER_SOURCE[order.source] ?? order.source ?? ''
}

export type SourcePart = { key: string; label: string; qty: number; value: number; cost: number; pnl: number }

/**
 * 每只持仓按来源拆分（方案 4.5：归策略名下 = 带这个 strategyKey 的已成交买入减卖出，最多不超过当前持仓）。
 * 没有策略标记的部分都算“手工”。W1a 合入前委托没有 strategyKey，所以全部是“手工”。
 */
export function holdingSources(positions: SimPosition[] | null | undefined, orders: SourcedOrder[] | null | undefined): Map<string, SourcePart[]> {
  const net = new Map<string, Map<string, { label: string; qty: number }>>()
  for (const o of orders ?? []) {
    const key = o.strategyKey?.trim()
    if (!key || o.status !== 'filled') continue
    const byKey = net.get(o.code) ?? new Map<string, { label: string; qty: number }>()
    const cur = byKey.get(key) ?? { label: o.strategyName?.trim() || key, qty: 0 }
    cur.qty += o.side === 'buy' ? o.qty : -o.qty
    if (o.strategyName?.trim()) cur.label = o.strategyName.trim()
    byKey.set(key, cur)
    net.set(o.code, byKey)
  }
  const out = new Map<string, SourcePart[]>()
  for (const p of positions ?? []) {
    let left = Math.max(0, p.qty)
    const parts: { key: string; label: string; qty: number }[] = []
    const strategies = [...(net.get(p.code) ?? new Map()).entries()]
      .map(([key, v]) => ({ key, label: v.label, qty: Math.max(0, v.qty) }))
      .filter((s) => s.qty > 0)
      .sort((a, b) => b.qty - a.qty || a.key.localeCompare(b.key))
    for (const s of strategies) {
      const qty = Math.min(s.qty, left)
      if (qty <= 0) continue
      parts.push({ key: `strategy:${s.key}`, label: s.label, qty })
      left -= qty
    }
    if (left > 0 || parts.length === 0) parts.push({ key: 'manual', label: MANUAL_SOURCE, qty: left })
    const share = (qty: number) => (p.qty > 0 ? qty / p.qty : 1)
    out.set(p.code, parts.map((part) => ({ ...part, value: p.value * share(part.qty), cost: p.cost * share(part.qty), pnl: p.pnl * share(part.qty) })))
  }
  return out
}

/** 持仓表“来源”列：一只证券有多个来源时用“ + ”连起来，策略在前、手工在后。 */
export function sourceText(parts: SourcePart[] | undefined): string {
  if (!parts?.length) return MANUAL_SOURCE
  return parts.map((p) => p.label).join(' + ')
}

export type SourceGroup = { key: string; label: string; manual: boolean; rows: HoldingRow[]; value: number; pnl: number; weight: number | null }

/**
 * “按来源分组”：同一只证券手工 + 策略都有时拆成两行，数量、市值、成本和盈亏按数量比例分。
 * 策略组按市值从大到小在前，手工组在最后。
 */
export function groupHoldingsBySource(rows: HoldingRow[], sources: Map<string, SourcePart[]>, equity: number): SourceGroup[] {
  const groups = new Map<string, SourceGroup>()
  for (const row of rows) {
    for (const part of sources.get(row.code) ?? [{ key: 'manual', label: MANUAL_SOURCE, qty: row.qty, value: row.value, cost: row.cost, pnl: row.pnl }]) {
      const g = groups.get(part.key) ?? { key: part.key, label: part.label, manual: part.key === 'manual', rows: [], value: 0, pnl: 0, weight: null }
      g.rows.push({
        ...row, qty: part.qty, value: part.value, cost: part.cost, pnl: part.pnl,
        avgCost: part.qty > 0 ? part.cost / part.qty : null,
        pnlPct: part.cost > 0 ? part.pnl / part.cost : null,
        weight: equity > 0 ? part.value / equity : null,
      })
      g.value += part.value
      g.pnl += part.pnl
      groups.set(part.key, g)
    }
  }
  return [...groups.values()]
    .map((g) => ({ ...g, weight: equity > 0 ? g.value / equity : null }))
    .sort((a, b) => Number(a.manual) - Number(b.manual) || b.value - a.value || a.label.localeCompare(b.label))
}

// ---------- 今日待办 ----------

/** 方案 4.4：提案对象加 strategyKey、strategyName（W1a / W1b）。合入前缺省，用 strategyId 查名字。 */
export type SourcedProposal = SimProposal & { strategyKey?: string; strategyName?: string }

export type TodayTodo = { proposals: SourcedProposal[]; pendingOrders: SimOrder[]; empty: boolean }

/** 待审批提案（提案审批模式、状态待确认，最新的在前）与待成交委托（先提交的在前）。 */
export function todayTodo(proposals: SourcedProposal[] | null | undefined, orders: SimOrder[] | null | undefined): Omit<TodayTodo, 'empty'> {
  return {
    proposals: (proposals ?? []).filter((p) => p.mode === 'proposal' && p.status === 'pending').sort((a, b) => b.signalDate.localeCompare(a.signalDate) || b.id - a.id),
    pendingOrders: (orders ?? []).filter((o) => o.status === 'pending').sort((a, b) => a.placedDate.localeCompare(b.placedDate) || a.id - b.id),
  }
}

export function proposalTitle(p: SourcedProposal, names: Record<number, string> = {}): string {
  const name = p.strategyName?.trim() || names[p.strategyId] || `策略 #${p.strategyId}`
  return `策略「${name}」`
}

// ---------- 持仓动态：事件 + 公告合并 ----------

export type FeedEvent = { id: string | number; date: string; code: string; name?: string; kind?: string; tag: string; title: string; past: boolean }
export type FeedNews = { id: string; ts: number; title: string; codes: string[]; importance: number; url?: string; names?: Record<string, string> }
export type FeedItem = {
  id: string
  type: 'event' | 'news'
  /** 列表左侧的日期 mm-dd。 */
  date: string
  code: string
  name: string
  kind?: string
  tag: string
  tone: 'cold' | 'muted' | 'warn' | 'bad'
  title: string
  url?: string
}

const bjDay = (ts: number) => new Intl.DateTimeFormat('en-CA', { timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit' }).format(new Date(ts))
const plainCode = (code: string) => code.replace(/^(sh|sz|bj)/i, '')

/**
 * 持仓动态（v6 删“持仓事件”“持仓关键新闻 / 公告”两整块，合成右栏一张卡）：事件优先（未来的在前），其次公告新闻（新的在前），
 * 最多 limit 条，同一标题只留一条。新闻只取关联到持仓的。
 */
export function holdingFeed(events: FeedEvent[], news: FeedNews[], held: Iterable<string>, names: Record<string, string> = {}, limit = 5): FeedItem[] {
  const heldSet = new Set(held)
  const out: FeedItem[] = []
  const seen = new Set<string>()
  const push = (item: FeedItem) => {
    const key = item.title.trim()
    if (!key || seen.has(key) || out.length >= limit) return
    seen.add(key)
    out.push(item)
  }
  for (const e of events) {
    push({ id: `e:${e.id}`, type: 'event', date: e.date.slice(5), code: e.code, name: e.name || names[e.code] || '', kind: e.kind, tag: e.tag, tone: e.past ? 'muted' : 'cold', title: e.title })
  }
  for (const n of [...news].sort((a, b) => b.ts - a.ts)) {
    const code = [...new Set(n.codes.map(plainCode))].find((c) => heldSet.has(c)) ?? ''
    if (!code) continue
    push({
      id: `n:${n.id}`, type: 'news', date: bjDay(n.ts).slice(5), code, name: names[code] || n.names?.[code] || n.names?.[n.codes.find((c) => plainCode(c) === code) ?? ''] || '',
      tag: n.importance >= 3 ? '突发' : n.importance === 2 ? '重要' : '公告新闻', tone: n.importance >= 3 ? 'bad' : n.importance === 2 ? 'warn' : 'muted', title: n.title, url: n.url,
    })
  }
  return out
}

// ---------- 调仓预览：目标之外的持仓、不会动的持仓 ----------

/** 方案 4.4：目标组合两种方式的返回加 outOfTarget（W1a）。 */
export type HoldingBrief = { code: string; name?: string; qty: number; value: number }
export type ScopedPlan = SimPlan & { outOfTarget?: HoldingBrief[] | null; protected?: HoldingBrief[] | null; strategyName?: string; allocPct?: number }

export type OutOfTarget = {
  items: HoldingBrief[]
  value: number
  /**
   * legacy：后端还没有 outOfTarget 字段（W1a 合入前），目标之外的卖单已经在清单里——只能整批确认，不能剔除；
   * 预览里照样单独列出，并要求勾选“同时卖出”才能提交。
   */
  legacy: boolean
}

/** 目标组合方式下“目标之外的持仓”。没有时 items 为空。 */
export function outOfTargetHoldings(plan: ScopedPlan | null | undefined, positions: SimPosition[] | null | undefined, names: Record<string, string> = {}): OutOfTarget {
  if (!plan) return { items: [], value: 0, legacy: false }
  if (Array.isArray(plan.outOfTarget)) {
    const items = plan.outOfTarget.map((h) => ({ ...h, name: h.name || names[h.code] || plan.names?.[h.code] || '' }))
    return { items, value: items.reduce((s, h) => s + (h.value || 0), 0), legacy: false }
  }
  const targets = new Set((plan.plan.targets ?? []).map((t) => t.Code))
  const sells = new Set((plan.plan.orders ?? []).filter((o) => o.side === 'sell' && !targets.has(o.code)).map((o) => o.code))
  const items = (positions ?? []).filter((p) => sells.has(p.code)).map((p) => ({ code: p.code, name: names[p.code] || plan.names?.[p.code] || '', qty: p.qty, value: p.value }))
  return { items, value: items.reduce((s, h) => s + h.value, 0), legacy: items.length > 0 }
}

/** 清单之外、这次调仓不会动的持仓（已单列在“目标之外”里的不重复列），按市值从大到小。 */
export function untouchedHoldings(orders: { code: string }[] | null | undefined, positions: SimPosition[] | null | undefined, names: Record<string, string> = {}, exclude: Iterable<string> = []): HoldingBrief[] {
  const touched = new Set([...(orders ?? []).map((o) => o.code), ...exclude])
  return (positions ?? [])
    .filter((p) => p.qty > 0 && !touched.has(p.code))
    .sort((a, b) => b.value - a.value || a.code.localeCompare(b.code))
    .map((p) => ({ code: p.code, name: names[p.code] || '', qty: p.qty, value: p.value }))
}

/** “不会动的持仓：美的集团 000333、格力电器 000651、五粮液 000858 等 4 只”。 */
export function untouchedText(items: HoldingBrief[], head = 3): string {
  if (!items.length) return ''
  const label = (h: HoldingBrief) => (h.name ? `${h.name} ${h.code}` : h.code)
  const shown = items.slice(0, head).map(label).join('、')
  return items.length > head ? `${shown} 等 ${items.length} 只` : shown
}

/** 确认按钮文字：带“模拟”；包含目标之外的卖单时写明“含卖出 N 只目标之外的持仓”。 */
export function confirmRebalanceText(count: number, outside: number): string {
  return outside > 0 ? `确认模拟调仓（含卖出 ${outside} 只目标之外的持仓）` : `确认提交 ${count} 笔模拟委托`
}
