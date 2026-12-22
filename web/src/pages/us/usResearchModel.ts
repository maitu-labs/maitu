// v8-G3b（方案 4.3、4.4）：美股“财务”“资讯”两个下方页签的纯函数（格式化、页签出现与锁定）。测试见 usResearchModel.test.mjs。
// 数字全由服务端给，这里只格式化；没有的不占位（不写 0、不写“—”）。
import type { USEstimate, USFinancialsResp, USFinQuarter, USNewsResp } from '../../api/types'
import { currencyName } from './currencyNames.ts'

// ---- 币种与金额 ----

/**
 * 金额的单位词：USD → 美元、TWD → 新台币（currencyNames.ts）；不认识的币种原样写代码（不默认美元）。
 * 人民币写全称：美股页左栏写着“价格单位：美元”，只写“元”“亿元”容易和美元混（BABA 的预期是人民币、目标价是美元）。
 */
export function currencyUnit(cur: string | undefined): string {
  if (!cur) return ''
  return currencyName(cur) || ` ${cur}`
}

function group(n: number, digits: number): string {
  return n.toLocaleString('en-US', { minimumFractionDigits: digits, maximumFractionDigits: digits })
}

/** 金额本身 → “1,144.77 亿美元”（不足 1 亿写“万”）。cur 为空时不带单位（表头已写单位）。 */
export function fmtBigMoney(v: number | null | undefined, cur?: string): string {
  if (v == null || !Number.isFinite(v)) return ''
  const unit = cur ? currencyUnit(cur) : ''
  const abs = Math.abs(v)
  if (abs >= 1e8) return `${group(v / 1e8, 2)} 亿${unit}`
  return `${group(v / 1e4, 0)} 万${unit}`
}

/** 金额本身 → 以“亿”为单位的数字（表头已写“金额单位：亿美元”）。 */
export function fmtYi(v: number | null | undefined): string {
  if (v == null || !Number.isFinite(v)) return ''
  return group(v / 1e8, 2)
}

/** 每股或价格：USD → “$2.35”；CNY → “15.01 元”；币种不明 → 只写数字（不默认美元）。 */
export function fmtPerShare(v: number | null | undefined, cur?: string): string {
  if (v == null || !Number.isFinite(v)) return ''
  if (cur === 'USD') return `${v < 0 ? '-' : ''}$${group(Math.abs(v), 2)}`
  const u = currencyUnit(cur).trim()
  return u ? `${group(v, 2)} ${u}` : group(v, 2)
}

/** 百分数（服务端已是百分数，11.7 表示 11.7%）；signed 时正数带 +。 */
export function fmtPctPoint(v: number | null | undefined, signed = false): string {
  if (v == null || !Number.isFinite(v)) return ''
  const s = v.toFixed(1)
  return `${signed && v > 0 ? '+' : ''}${s}%`
}

/** RFC3339 / 毫秒 → 北京日期 “12-21”。 */
export function bjShortDate(t: string | number | undefined): string {
  if (t == null || t === '') return ''
  const ms = typeof t === 'number' ? t : Date.parse(t)
  if (!Number.isFinite(ms)) return ''
  const d = new Date(ms + 8 * 3600_000)
  return `${String(d.getUTCMonth() + 1).padStart(2, '0')}-${String(d.getUTCDate()).padStart(2, '0')}`
}

/** 毫秒 → 北京时间 “12-21 20:58”。 */
export function bjShortTime(ms: number | undefined): string {
  if (ms == null || !Number.isFinite(ms) || ms <= 0) return ''
  const d = new Date(ms + 8 * 3600_000)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getUTCMonth() + 1)}-${p(d.getUTCDate())} ${p(d.getUTCHours())}:${p(d.getUTCMinutes())}`
}

// ---- 一致预期（“财务”页签第一行） ----

/**
 * “一致预期（Yahoo，12-20）：本季 EPS 预期（分析师口径）$2.35 · 营收 1,380.00 亿美元 · 评级 买入 26 / 持有 12 / 卖出 6 · 目标均价 $310.00”。
 * ads（清单类型是 adr）时 EPS 写“本季 EPS 预期（每份 ADS，分析师口径）”。口径的长说明放悬停（estimateTitle），页面文字保持短。
 * 哪一段没有就不写哪一段；全没有返回空串（这一行不出现）。
 */
export function estimateLine(e: USEstimate | null | undefined, ads = false): string {
  if (!e) return ''
  const parts: string[] = []
  const eps = fmtPerShare(e.epsEstimate, e.currency)
  if (eps) parts.push(`本季 EPS 预期（${ads ? '每份 ADS，' : ''}分析师口径）${eps}`)
  const rev = fmtBigMoney(e.revenueEstimate, e.currency)
  if (rev) parts.push(`营收 ${rev}`)
  const r = e.ratings
  if (r) {
    const n = (x: number | null | undefined) => (x != null && Number.isFinite(x) ? x : 0)
    const buy = n(r.strongBuy) + n(r.buy), hold = n(r.hold), sell = n(r.sell) + n(r.strongSell)
    if (buy + hold + sell > 0) parts.push(`评级 买入 ${buy} / 持有 ${hold} / 卖出 ${sell}`)
  }
  const target = fmtPerShare(e.targetMean, e.targetCurrency)
  if (target) parts.push(`目标均价 ${target}`)
  if (parts.length === 0) return ''
  const src = e.source === 'yahoo' || !e.source ? 'Yahoo' : e.source
  const day = bjShortDate(e.asOf || e.fetchedAt)
  return `一致预期（${src}${day ? '，' + day : ''}）：${parts.join(' · ')}`
}

/** 一致预期那一行的悬停说明（口径）。 */
export function estimateTitle(e: USEstimate | null | undefined, ads = false): string {
  if (!e) return ''
  const parts = ['Yahoo 汇总的分析师一致预期', 'EPS 多为经调整口径（不含一次性损益等），和财报里的 GAAP EPS 不同']
  if (ads) parts.push('EPS 按每份 ADS 计（一份 ADS 对应若干股普通股）')
  if (e.period) parts.push(`对应财季结束于 ${e.period}`)
  return parts.join('；')
}

/**
 * 一致预期的同步状况（只在需要说的时候有一行）：
 *   - failed：确实同步失败 →“一致预期暂时取不到（12-23 起）· 上次取到：12-22”（没有上次的数据就只写前半句）；悬停写原因；
 *   - unsupported：插件不再提供（例如回滚到 0.1.1），上面那行是旧数据 →“一致预期不再更新 · 上次取到：12-22”。
 */
export function estimateStatusLine(st: USFinancialsResp['estimateState']): { text: string; title: string; warn: boolean } | null {
  if (!st) return null
  const last = bjShortDate(st.lastOk)
  if (st.kind === 'unsupported') return { text: `一致预期不再更新${last ? ` · 上次取到：${last}` : ''}`, title: st.reason || '', warn: true }
  if (st.kind !== 'failed') return null
  const since = bjShortDate(st.since)
  return {
    text: `一致预期暂时取不到${since ? `（${since} 起）` : ''}${last ? `${since ? '' : ' '}· 上次取到：${last}` : ''}`,
    title: st.reason || '',
    warn: true,
  }
}

/** 季度表不列 EPS 时，表下的一句话。 */
export function epsHiddenNote(hidden: USFinancialsResp['epsHidden']): string {
  if (hidden === 'adr') return 'EPS 按普通股计，与每份 ADS 的预期不可比，未列出'
  if (hidden === 'currency') return '财报币种与股价不同，EPS 未列出'
  return ''
}

// ---- 季度财务表 ----

export type FinColumn = { key: keyof USFinQuarter; label: string; kind: 'money' | 'pct' | 'signedPct' | 'eps'; title?: string }

const FIN_COLUMNS: FinColumn[] = [
  { key: 'revenue', label: '营收', kind: 'money' },
  { key: 'revenueYoY', label: '营收同比', kind: 'signedPct' },
  { key: 'netIncome', label: '净利润', kind: 'money' },
  { key: 'netIncomeYoY', label: '净利同比', kind: 'signedPct' },
  { key: 'eps', label: 'EPS（GAAP）', kind: 'eps', title: '东财口径的基本每股收益（GAAP，按普通股计）；和上面一致预期的经调整 EPS 口径不同' },
  { key: 'roe', label: 'ROE（单季）', kind: 'pct' },
  { key: 'grossMargin', label: '毛利率', kind: 'pct' },
]

/** 要显示的列：某一列整列为空就不显示（不能和一致预期并排时服务端已把 EPS 清空，这一列随之不出现）。 */
export function finColumns(quarters: USFinQuarter[]): FinColumn[] {
  return FIN_COLUMNS.filter((c) => quarters.some((q) => {
    const v = q[c.key]
    return typeof v === 'number' && Number.isFinite(v)
  }))
}

/** 一格的文字。各期币种一致时金额只写“亿”为单位的数字（表头写单位），不一致时每格带单位。 */
export function finCell(q: USFinQuarter, c: FinColumn, sameCurrency: boolean): string {
  const v = q[c.key] as number | null | undefined
  switch (c.kind) {
    case 'money': return sameCurrency ? fmtYi(v) : fmtBigMoney(v, q.currency)
    case 'pct': return fmtPctPoint(v)
    case 'signedPct': return fmtPctPoint(v, true)
    case 'eps': return fmtPerShare(v, q.currency) // 只在财报币种是 USD 时列出：$2.11
  }
}

/** 表头上方的单位与来源：“金额单位：亿美元 · 东财 · 12-21 取”。 */
export function finCaption(r: USFinancialsResp): string {
  const parts: string[] = []
  if (r.currency) parts.push(`金额单位：亿${currencyUnit(r.currency)}`)
  parts.push(r.source === 'eastmoney' || !r.source ? '东财' : r.source)
  const day = bjShortDate(r.fetchedAt)
  if (day) parts.push(`${day} 取`)
  return parts.join(' · ')
}

/** 最近一次没取到时的一行：“最近一次没取到（12-28 起）：东财 F10 暂时不可用；下面是 12-21 取到的数据”。 */
export function finStaleLine(r: USFinancialsResp): string {
  if (!r.state || r.quarters.length === 0) return ''
  const got = bjShortDate(r.fetchedAt)
  if (r.state.status === 'unsupported') return `季度财务不再更新${got ? ` · 上次取到：${got}` : ''}`
  if (r.state.status !== 'failed') return ''
  const since = bjShortDate(r.state.failedSince)
  return `最近一次没取到${since ? `（${since} 起）` : ''}：${r.state.reason || '原因不明'}${got ? `；下面是 ${got} 取到的数据` : ''}`
}

/**
 * 没有季度表时写一行说明（v8 G7 P2-2：不要只有一致预期一行、也不说为什么）。
 * waiting：还在等后台取；为 false 而接口仍说 pending，就是等够了还没取到。
 */
export function finEmptyLine(r: USFinancialsResp, waiting: boolean): string {
  if (r.quarters.length > 0) return ''
  if (r.pending) return waiting ? '正在取季度财务…' : '季度财务这次没取到，稍后再打开会重新取'
  if (r.state?.status === 'failed') return `季度财务暂时取不到：${r.state.reason || '原因不明'}`
  return r.estimate ? '没有查到这只股票的季度财务' : '没有查到这只股票的季度财务和一致预期'
}

/** 选中一只后停留多久才让服务端去取（↑↓ 快速扫列表时不触发），以及取的过程中隔多久再问、最多问几次。 */
export const FIN_DWELL_MS = 800
export const FIN_POLL_MS = 4_000
export const FIN_MAX_POLLS = 20

/** 收到一次结果后，下一次什么时候问、带不带 ensure；不用再问时为 null。asked：这只已经让服务端取过。 */
export function finNextAsk(r: USFinancialsResp, polls: number, asked: boolean): { delay: number; ensure: boolean } | null {
  if (r.needsFetch && !asked) return { delay: FIN_DWELL_MS, ensure: true }
  if (r.pending && polls < FIN_MAX_POLLS) return { delay: FIN_POLL_MS, ensure: !!r.needsFetch }
  return null
}

// ---- 资讯 ----

/** 资讯页签旁的常驻小字：“按名称“苹果”匹配，可能含顺带提及 · 来源腾讯 · 已滤掉 6 条”。 */
export function newsFootnote(r: USNewsResp | null | undefined): string {
  if (!r || !r.available) return ''
  const name = r.name ? `“${r.name}”` : ''
  const parts = [`按名称${name}匹配，可能含顺带提及`, '来源腾讯']
  if (r.dropped && r.dropped > 0) parts.push(`已滤掉 ${r.dropped} 条`)
  return parts.join(' · ')
}

// ---- 页签 ----

export type USResearchKey = 'financials' | 'news'
export type TabLike<K extends string> = { key: K; label: string }

/** 在现有页签里插入“财务”“资讯”（笔记之前；没有笔记就放最后）。顺序：概况、K 线读盘、财务、资讯、笔记。 */
export function withUSResearchTabs<K extends string>(tabs: TabLike<K>[], avail: { financials: boolean; news: boolean }): TabLike<K | USResearchKey>[] {
  const extra: TabLike<USResearchKey>[] = []
  if (avail.financials) extra.push({ key: 'financials', label: '财务' })
  if (avail.news) extra.push({ key: 'news', label: '资讯' })
  const out: TabLike<K | USResearchKey>[] = [...tabs]
  const at = out.findIndex((t) => t.key === 'notes')
  out.splice(at < 0 ? out.length : at, 0, ...extra)
  return out
}

export type SettledTab<K extends string> = { code: string; tab: K }

/**
 * 这只股票现在选哪个页签（晚到的页签不抢走选中）：
 *   - 这只已经落定过、落定的页签还在：用它（资讯 800 毫秒后才到，加上时不跳）；
 *   - 用户记住的页签还在“取数中”（pending，见 pendingTabs：财务读库、3 秒以内的资讯）：先显示第一个，不落定，取到后回到用户记住的；
 *   - 否则：用户记住的还在就用它，不在退到第一个，并落定。
 * 返回 settle=true 时调用方把 {code, tab} 记下来；用户点页签时直接记成点的那个。
 */
export function stickyTab<K extends string>(
  settled: SettledTab<K> | null, code: string, chosen: K | null, tabs: readonly TabLike<K>[], pending: readonly K[] = [],
): { tab: K | null; settle: boolean } {
  const has = (k: K | null | undefined) => !!k && tabs.some((t) => t.key === k)
  if (settled && settled.code === code && has(settled.tab)) return { tab: settled.tab, settle: false }
  const first = tabs[0]?.key ?? null
  if (chosen && pending.includes(chosen) && !has(chosen)) return { tab: first, settle: false }
  const tab = has(chosen) ? chosen : first
  return { tab, settle: tab != null }
}

/** 记住的页签是“资讯”时，最多等它多久再落到第一个页签（资讯要停留 800 毫秒后才问；插件慢时重试可能拖一分钟，不能一直不落定）。 */
export const NEWS_WAIT_MS = 3_000

/** 还在取、先不落定的页签：财务读库很快；资讯只在限定时间内算。undefined 表示还没有结果。 */
export function pendingTabs(financials: unknown, news: unknown, newsWaiting: boolean): USResearchKey[] {
  const out: USResearchKey[] = []
  if (financials === undefined) out.push('financials')
  if (news === undefined && newsWaiting) out.push('news')
  return out
}

export const parseUSResearchKey = (v: string | null | undefined): USResearchKey | null => (v === 'financials' || v === 'news' ? v : null)

/** 指数、ETF 没有财务和个股资讯：不发请求，页签不出现。 */
export const usResearchSkip = (secType: string | undefined): boolean => secType === 'index' || secType === 'etf'
