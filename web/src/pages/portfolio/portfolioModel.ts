// v6 W5（方案 6.5、D9）：持仓页分层的展示逻辑——页内分段、持仓来源、今日待办、持仓动态与调仓预览的“目标之外 / 不会动”两组持仓。
// 纯函数，node --test 见 portfolioModel.test.mjs。只读接口返回的数据，不改任何下单、撤单、风控的请求与校验。
import type { RebalanceScopeInfo, SimCheckStatus, SimHoldingOwners, SimLiveRow, SimOrder, SimPosition, SimProposal, SimRebalanceScopedBody } from '../../api'
import type { HoldingRow } from './simHoldings.ts'
import { quoteChange, type QuoteChange } from '../../quoteChange.ts'

// ---------- 页内分段：持仓 ｜ 策略跟踪 ｜ 复盘 ｜ 目标组合 ----------

// 历史项指定的账户失效时等待重新选择，不能把委托表单切到另一户。
export function portfolioAccount(accounts: readonly { id: number }[], state: { portfolioAccount?: number } | null, current = 0) {
  const id = state?.portfolioAccount ?? current
  if (accounts.some(a => a.id === id)) return id
  return state?.portfolioAccount === undefined ? accounts[0]?.id ?? 0 : 0
}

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
 * 每只持仓按来源拆分。名下数量直接用后端 GET /api/sim/accounts/{id} 返回的 owned（与调仓同一口径：sim.StrategyHoldings 回放、
 * 含送转折算与“压缩不回弹”），前端不再用委托自己重算；持仓数量减去各策略合计就是“手工”。
 * 几条策略名下合计超过持仓时按名下数量从大到小截到持仓数（只影响显示）。
 */
export function holdingSources(positions: SimPosition[] | null | undefined, owned: SimHoldingOwners | null | undefined): Map<string, SourcePart[]> {
  const out = new Map<string, SourcePart[]>()
  for (const p of positions ?? []) {
    let left = Math.max(0, p.qty)
    const parts: { key: string; label: string; qty: number }[] = []
    const owners = [...(owned?.[p.code] ?? [])].filter((o) => o.qty > 0).sort((a, b) => b.qty - a.qty || a.strategyKey.localeCompare(b.strategyKey))
    for (const o of owners) {
      const qty = Math.min(o.qty, left)
      if (qty <= 1e-9) continue
      parts.push({ key: `strategy:${o.strategyKey}`, label: o.strategyName?.trim() || o.strategyKey, qty })
      left -= qty
    }
    if (left > 1e-9 || parts.length === 0) parts.push({ key: 'manual', label: MANUAL_SOURCE, qty: Math.max(0, left) })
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

/** 分组只分摊金额。手工卖单是账户级操作，不能按来源限定。 */
export function sourceValuation(row: SimLiveRow | undefined, qty: number): SimLiveRow | undefined {
  if (!row || !(row.qty > 0) || qty > row.qty) return undefined
  const share = (amount: number | null) => amount == null ? null : amount * qty / row.qty
  return { ...row, qty, sellable: 0, value: share(row.value), dayPnL: share(row.dayPnL), pnl: share(row.pnl) }
}

export function orderReady(code: string, query: string, qty: number) {
  return !!code && !query && qty > 0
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
export type SourcedProposal = SimProposal & { strategyKey?: string; strategyName?: string; checkStatus?: SimCheckStatus }

export type TodayTodo = { proposals: SourcedProposal[]; pendingOrders: SimOrder[]; empty: boolean }

/** 两样都没有时卡片第一行写的话（不管下面有没有持仓动态）。 */
export const NOTHING_TODO = '今天没有要处理的事'

/**
 * 今日待办只算两样（v6 评审 #122 必须改第 1 条）：待审批提案（提案审批模式、状态待确认，最新的在前）与待成交委托（先提交的在前）。
 * 持仓动态不是待办，单独放在卡片第二段，不影响 empty。
 */
export function todayTodo(proposals: SourcedProposal[] | null | undefined, orders: SimOrder[] | null | undefined): TodayTodo {
  const pending = (proposals ?? []).filter((p) => p.mode === 'proposal' && p.status === 'pending').sort((a, b) => b.signalDate.localeCompare(a.signalDate) || b.id - a.id)
  const pendingOrders = (orders ?? []).filter((o) => o.status === 'pending').sort((a, b) => a.placedDate.localeCompare(b.placedDate) || a.id - b.id)
  return { proposals: pending, pendingOrders, empty: pending.length === 0 && pendingOrders.length === 0 }
}

export function proposalTitle(p: SourcedProposal, names: Record<number, string> = {}): string {
  const name = p.strategyName?.trim() || names[p.strategyId] || `策略 #${p.strategyId}`
  return `策略「${name}」`
}

/** 出这份提案时的体检情况：没过、没检、有疑点才写，只提醒，不拦人工批准。大盘择时不做体检、更早的提案没记，都不写。 */
export function proposalCheckNote(status: SimCheckStatus | undefined): string {
  switch (status) {
    case 'fail': return '出这份提案时，这条策略体检没通过。仍可批准，由你决定。'
    case 'caution': return '出这份提案时，这条策略体检有疑点。仍可批准，由你决定。'
    case 'none': return '出这份提案时，这条策略还没体检。仍可批准，由你决定。'
    case 'updating': return '出这份提案时，这条策略的体检还在重算。仍可批准，由你决定。'
    default: return ''
  }
}

// ---------- 持仓动态：事件 + 公告合并 ----------

export type FeedEvent = { id: string | number; date: string; dateLabel?: string; code: string; name?: string; kind?: string; tag: string; title: string; past: boolean }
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
  newsHref?: string
}

const bjDay = (ts: number) => new Intl.DateTimeFormat('en-CA', { timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit' }).format(new Date(ts))
const plainCode = (code: string) => code.replace(/^(sh|sz|bj)/i, '')

/**
 * “最近 n 个交易日”的起始日（北京时间 YYYY-MM-DD）：从今天往回数 n 个工作日（今天是工作日就算 1 个）。
 * 前端没有交易日历，节假日按工作日算，只会多放进一两天的旧闻，不会漏掉近期的。
 */
export function recentTradingStart(now: Date, n = 3): string {
  let day = new Date(Date.parse(`${bjDay(now.getTime())}T12:00:00+08:00`))
  let left = n
  for (let i = 0; i < 20; i++) {
    const dow = new Date(day.getTime() + 8 * 3600 * 1000).getUTCDay()
    if (dow !== 0 && dow !== 6 && --left === 0) break
    day = new Date(day.getTime() - 86400000)
  }
  return bjDay(day.getTime())
}

/**
 * v6.1 P2-4：资讯算不算这只 ETF 的：标题里有它的代码，或有它名称里“××ETF”这一段（“沪深300ETF华泰柏瑞”取“沪深300ETF”）；
 * 名称里没有 ETF 的基金（LOF 等）要有完整名称。只写指数名（“沪深300 收跌”）的大盘新闻不算。
 */
export function newsMentionsFund(title: string, code: string, name = ''): boolean {
  const t = title.toUpperCase().replace(/\s+/g, '')
  if (code && t.includes(code)) return true
  const n = name.toUpperCase().replace(/\s+/g, '')
  const at = n.indexOf('ETF')
  const stem = at > 0 ? n.slice(0, at + 3) : n
  return [...stem].length >= 4 && t.includes(stem)
}

/**
 * 持仓动态（卡片第二段，不算待办）：只放值得现在看的——今天及以后的事件（按日期从近到远），
 * 加最近 newsDays 个交易日内关联持仓的公告新闻（新的在前）；更早的不放。最多 limit 条，同一标题只留一条。
 * v6.1 P2-4：funds 是持仓里的场内基金（ETF 等）。基金只收它自己的事件和标题里带它名称或代码的资讯，挂在它上面的大盘新闻
 * （“A 股收盘……”“两市成交额……”）不进；一条资讯同时关联持有的股票和基金时记在股票上。
 */
export function holdingFeed(events: FeedEvent[], news: FeedNews[], held: Iterable<string>, names: Record<string, string> = {}, limit = 5, now: Date = new Date(), newsDays = 3, funds: Iterable<string> = [], accountId?: number): FeedItem[] {
  const today = bjDay(now.getTime())
  const newsFrom = recentTradingStart(now, newsDays)
  const heldSet = new Set(held)
  const fundSet = new Set(funds)
  const out: FeedItem[] = []
  const seen = new Set<string>()
  const push = (item: FeedItem) => {
    const key = item.title.trim()
    if (!key || seen.has(key) || out.length >= limit) return
    seen.add(key)
    out.push(item)
  }
  const upcoming = events.filter((e) => !e.past && e.date >= today).sort((a, b) => a.date.localeCompare(b.date) || a.code.localeCompare(b.code))
  for (const e of upcoming) {
    push({ id: `e:${e.id}`, type: 'event', date: (e.dateLabel || e.date).slice(5), code: e.code, name: e.name || names[e.code] || '', kind: e.kind, tag: e.tag, tone: e.past ? 'muted' : 'cold', title: e.title })
  }
  for (const n of [...news].filter((x) => bjDay(x.ts) >= newsFrom).sort((a, b) => b.ts - a.ts)) {
    const related = [...new Set(n.codes.map(plainCode))].filter((c) => heldSet.has(c))
    const fundName = (c: string) => names[c] || n.names?.[c] || n.names?.[n.codes.find((x) => plainCode(x) === c) ?? ''] || ''
    const code = related.find((c) => !fundSet.has(c)) ?? related.find((c) => newsMentionsFund(n.title, c, fundName(c))) ?? ''
    if (!code) continue
    push({
      id: `n:${n.id}`, type: 'news', date: bjDay(n.ts).slice(5), code, name: names[code] || n.names?.[code] || n.names?.[n.codes.find((c) => plainCode(c) === code) ?? ''] || '',
      tag: n.importance >= 3 ? '突发' : n.importance === 2 ? '重要' : '公告新闻', tone: n.importance >= 3 ? 'bad' : n.importance === 2 ? 'warn' : 'muted', title: n.title,
      newsHref: `#/news/${encodeURIComponent(n.id)}?fromCode=${encodeURIComponent(code)}${accountId === undefined ? '' : `&simAccount=${accountId}`}`,
    })
  }
  return out
}

// ---------- 调仓预览的范围信息 ----------

/**
 * 给 ui/RebalancePreview 的范围信息：/rebalance 响应把 strategyName、protected 等放在顶层（有策略时）或 plan 里（目标组合方式），
 * 提案只有 plan（plan_json）。顶层优先，其次 plan；都没有就是空（不在前端推算“不会动的持仓”）。
 */
export function planScopeInfo(resp: Partial<RebalanceScopeInfo> & { plan: object }): RebalanceScopeInfo {
  const inner = resp.plan as Partial<RebalanceScopeInfo>
  const pick = <K extends keyof RebalanceScopeInfo>(k: K): RebalanceScopeInfo[K] => (resp[k] ?? inner[k]) as RebalanceScopeInfo[K]
  const info: RebalanceScopeInfo = {}
  for (const k of ['scope', 'allocPct', 'budget', 'targetWeight', 'strategyKey', 'strategyName', 'buyOnly', 'protected', 'outOfTarget'] as const) {
    const v = pick(k)
    if (v != null) (info as Record<string, unknown>)[k] = v
  }
  return info
}

// ---- v6-W7（W5b 评审建议）：调仓抽屉的请求体、确认按钮的只数、提交前的前端防线 ----

/** 调仓抽屉的测算请求体：按首页建议只带承接 ETF；目标组合两种方式只有勾选“同时卖出”时才带 confirmSellOthers=true。 */
export function rebalanceRequest(mode: 'advice' | 'portfolio' | 'thermo_pf', opts: { proxy: string; portfolioId: number; sellOthers: boolean }): SimRebalanceScopedBody {
  if (mode === 'advice') return { followAdvice: true, strategyCode: opts.proxy }
  const body: SimRebalanceScopedBody = { portfolioId: opts.portfolioId, useThermometer: mode === 'thermo_pf' }
  if (opts.sellOthers) body.confirmSellOthers = true
  return body
}

/** 清单里真正要卖的“目标之外”的证券（按代码去重）：确认按钮写“含卖出 N 只”按它数，不按目标之外的持仓只数。 */
export function outsideSellCodes(orders: readonly { code: string; side: string }[], outside: readonly { code: string }[]): string[] {
  const out = new Set(outside.map((h) => h.code))
  return [...new Set(orders.filter((o) => o.side === 'sell' && out.has(o.code)).map((o) => o.code))]
}

/**
 * 提交前的前端防线：没勾选“同时卖出”时，清单里不该有目标之外的卖单（服务端不带 confirmSellOthers 时本来就不出）。
 * 真出现了（例如勾选后重新测算失败、清单还是上一次的）就不提交，返回这些代码；正常时返回空数组。
 */
export function unconfirmedOutsideSells(orders: readonly { code: string; side: string }[], outside: readonly { code: string }[], sellOthers: boolean): string[] {
  return sellOthers ? [] : outsideSellCodes(orders, outside)
}

// ---------- v7 W6（方案 5.1）：持仓页盘中 ----------
// 金额（市值、今日盈亏、浮动盈亏、总资产）一律取 GET /api/sim/accounts/{id}/live，这里只做格式化和“显示哪个价”的选择。

const WEEKDAYS = ['周日', '周一', '周二', '周三', '周四', '周五', '周六']

/** 成交日的短写法：“2026-12-22” → “12-22（周二）”；格式不对时返回 ''。 */
export function matchDateText(date: string | null | undefined): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(String(date ?? ''))
  if (!m) return ''
  const wd = new Date(Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3]))).getUTCDay()
  return `${m[2]}-${m[3]}（${WEEKDAYS[wd]}）`
}

/** 快捷下单右上角：“12-22（周二）收盘价成交”；还没取到日期时写“下一交易日收盘成交”（含义相同）。 */
export function matchSentence(date: string | null | undefined): string {
  const text = matchDateText(date)
  return text ? `${text}收盘价成交` : '下一交易日收盘成交'
}

/** 交易时段总资产的角标：“盘中估算 09:31”（时间取接口的 asOf，北京时间）。 */
export function estimatedBadge(asOf: string | null | undefined): string {
  const m = /T(\d{2}):(\d{2})/.exec(String(asOf ?? ''))
  return m ? `盘中估算 ${m[1]}:${m[2]}` : '盘中估算'
}

/** 价格列头：交易时段“成本 / 现价”，其余“成本 / 收盘价（12-18）”。 */
export function priceHeader(estimated: boolean, closeDate: string | null | undefined): string {
  if (estimated) return '成本 / 现价'
  const m = /^\d{4}-(\d{2})-(\d{2})/.exec(String(closeDate ?? ''))
  return m ? `成本 / 收盘价（${m[1]}-${m[2]}）` : '成本 / 收盘价'
}

export type LiveBasis = 'live' | 'close' | 'daily'
type BasisLike = { asOf: string; basis?: LiveBasis; day?: string }
const monthDay = (date: string | null | undefined) => /^\d{4}-(\d{2}-\d{2})/.exec(String(date ?? ''))?.[1] ?? ''

/** 金额口径的角标（v9 L13-A）：盘中“盘中估算 10:31”，收盘后“收盘 15:00”，当天日线入库后“收盘 12-22”。 */
export function basisBadge(live: BasisLike): string {
  if (live.basis === 'close') return '收盘 15:00'
  if (live.basis === 'daily') return `收盘 ${monthDay(live.day)}`.trim()
  return estimatedBadge(live.asOf)
}

/** 角标的悬停：这个数怎么来的，哪些格子还是上一个收盘日的。 */
export function basisTip(basis: LiveBasis | undefined): string {
  const rest = '净值曲线、回撤、超额和风控额度按上一个收盘价计算'
  if (basis === 'close') return `按今天 15:00 的收盘报价计算，当晚日线同步后以入库的收盘价为准；${rest}，次日更新`
  if (basis === 'daily') return `按今天已入库的收盘价计算；${rest}，次日更新`
  return `按实时价估算，结算以收盘为准；${rest}`
}

/**
 * /live 隔多久取一次（毫秒，null 不取）：交易时段 5 秒；收盘后到 15:06 仍 5 秒（收盘竞价的成交价可能晚几秒出来），
 * 之后每分钟一次。daily 只说明已报价的持仓都用了日线，还有持仓待报价就继续取。盘前、休市日不取。
 */
export function livePollMs(phase: string, live: { asOf: string; basis?: LiveBasis; waiting?: number } | null | undefined): number | null {
  if (ESTIMATED_PHASES.has(phase)) return 5000
  if (phase !== 'closed' || (live?.basis === 'daily' && (live.waiting ?? 0) === 0)) return null
  const hm = /T(\d{2}:\d{2})/.exec(live?.asOf ?? '')?.[1] ?? ''
  return hm !== '' && hm < '15:06' ? 5000 : 60_000
}

/** 没有可用实时价、按收盘价计的原因（GET /live 的 rows[].reason）。 */
export type AtCloseReason = 'stale' | 'missing' | 'suspect' | 'halted' | 'exrights'
export const AT_CLOSE_TEXT: Record<AtCloseReason, string> = { stale: '待报价', missing: '暂无报价', suspect: '报价待核', halted: '停牌', exrights: '今日除权' }
const AT_CLOSE_WHY: Record<AtCloseReason, string> = {
  stale: '这只证券的报价还没更新到本交易日',
  missing: '这一刻取不到实时报价（行情源失败）',
  suspect: '行情源的价格偏离本地收盘过大，暂不采用',
  halted: '停牌，今天没有成交',
  exrights: '今天除权除息：持股数在收盘同步后才折算，按除权后的价算市值会偏低',
}

/** 资产条与表头的角标：“2 只按收盘价计”；都有实时价时为空。 */
export function atCloseNote(count: number): string {
  return count > 0 ? `${count} 只按收盘价计` : ''
}

/** 角标的悬停：哪几只、为什么按收盘价计。rows 是 /live 的 rows。 */
export function atCloseTip(rows: readonly { code: string; name: string; reason?: string }[], closeDate: string): string {
  const parts = rows.filter((r) => r.reason).map((r) => `${r.name || r.code} ${AT_CLOSE_TEXT[r.reason as AtCloseReason] ?? r.reason}`)
  if (!parts.length) return ''
  const m = /^\d{4}-(\d{2}-\d{2})/.exec(closeDate)
  return `${parts.join('、')}：按上一个收盘价${m ? `（${m[1]}）` : ''}计入市值和总资产，今日盈亏不计`
}

/** 一行按收盘价计时价格格子的说明。 */
export function atCloseWhy(reason: string | undefined): string {
  return AT_CLOSE_WHY[reason as AtCloseReason] ? `${AT_CLOSE_WHY[reason as AtCloseReason]}；市值按上一个收盘价计，今日盈亏不计` : ''
}

export type LiveQuoteLike = { price: number; preClose: number; time: string; open?: number; volume?: number; suspect?: boolean; halted?: boolean }
export type LiveRowLike = { price: number | null; preClose: number | null; quoted: boolean; suspect?: boolean; reason?: string; quoteTime?: string; noTrade?: boolean }
export type ShownPrice = { price: number | null; preClose: number | null; time: string; from: 'push' | 'poll' | 'none'; suspect: boolean }

/**
 * 交易时段一只持仓显示哪个现价：推流正常时用推送的快照（与看盘页、今日页同一份）；推流中断或这只没订阅时，
 * 用 5 秒一次的 /live 接口里的价（服务端同一个行情引擎）。任何一边判为报价待核都不显示价格；
 * 服务端判为按收盘价计（停牌、今日除权、暂无报价）的行也不显示现价，免得现价和按收盘算的市值对不上。
 */
export function shownPrice(push: LiveQuoteLike | null | undefined, streamStalled: boolean, row: LiveRowLike | null | undefined): ShownPrice {
  if (row?.suspect || (!streamStalled && push?.suspect)) return { price: null, preClose: null, time: '', from: 'none', suspect: true }
  if (row && !row.quoted && row.reason) return { price: null, preClose: null, time: '', from: 'none', suspect: false }
  if (!streamStalled && push?.halted) return { price: null, preClose: null, time: '', from: 'none', suspect: false }
  if (push && !streamStalled && push.price > 0) return { price: push.price, preClose: push.preClose > 0 ? push.preClose : null, time: push.time, from: 'push', suspect: false }
  if (row?.quoted && row.price != null && row.price > 0) return { price: row.price, preClose: row.preClose, time: row.quoteTime ?? '', from: 'poll', suspect: false }
  return { price: null, preClose: null, time: '', from: 'none', suspect: false }
}

/** “今日涨跌”写什么：全站同一处判断（quoteChange）。推送的价看快照的开盘价和成交量，/live 的价看接口判好的 noTrade。没有现价时留空。 */
export function shownChange(kind: string, shown: ShownPrice, push: LiveQuoteLike | null | undefined, row: LiveRowLike | null | undefined): QuoteChange {
  if (shown.price == null) return { state: 'none' }
  const trade = shown.from === 'push' ? { open: push?.open, volume: push?.volume } : { noTrade: row?.noTrade }
  return quoteChange({ kind, price: shown.price, preClose: shown.preClose, time: shown.time, ...trade })
}

/**
 * 推流中断时表头的提示（方案附录 C：实时价列要有可见的“推送中断”标记）。
 * 推流断了但 /live 轮询还在更新：写“推送中断，改为每 5 秒刷新”；轮询也失败了：价格真的停住，写“推送中断，价格停在 hh:mm:ss”。
 */
export function feedNote(streamStalled: boolean, pollFailed: boolean, times: readonly (string | null | undefined)[]): string {
  if (!streamStalled && !pollFailed) return ''
  let latest = ''
  for (const t of times) if (t && t > latest) latest = t
  const at = /(\d{2}:\d{2}:\d{2})/.exec(latest)?.[1] ?? ''
  if (streamStalled && !pollFailed) return '推送中断，改为每 5 秒刷新'
  if (!streamStalled) return at ? `刷新失败，价格停在 ${at}` : '刷新失败，正在重试'
  return at ? `推送中断，价格停在 ${at}` : '推送中断，正在重连'
}

/** 交易时段的市场状态（与服务端 estimatedPhases 一致）：09:25 撮合后到收盘，含午间休市。 */
export const ESTIMATED_PHASES: ReadonlySet<string> = new Set(['preopen', 'open', 'lunch', 'closing'])
