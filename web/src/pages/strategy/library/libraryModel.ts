// v6-W6（方案 6.1、附录 C）：策略库的纯函数：筛选、排序、折叠、卡片上每一格的文字。
// 数字全部来自 GET /api/strategies，这里只排版、不估算；每条策略的结论（可以跟 / 只供参考 / 不建议）由 web/src/strategyVerdict.ts 给，这里只拿它排序和折叠。
// 本文件能被 node --test 直接导入（只用可擦除的类型语法）。
import type { StrategyBacktestSummary, StrategyCheckSummary, StrategyItem, StrategyLiveSummary, StrategyPendingInfo } from '../../../api/types'
import { isStrategyUpdating, STRATEGY_UPDATING } from '../../../strategyStatus.ts'
import { liveSamples, strategyComparison } from '../../../strategyLive.ts'
import { strategyVerdict, VERDICT_RANK } from '../../../strategyVerdict.ts'

/** 还没有结论时（新装、正在算）只摊开这 4 条核心内置，其余模板类内置折叠；有结论后按结论折叠，见 splitFolded。 */
export const CORE_BUILTIN_KEYS: readonly string[] = ['builtin:thermo-valuation', 'builtin:thermo-layered', 'builtin:thermo-signal', 'builtin:ma200']

export type LibraryFilter = 'all' | 'user' | 'ai' | 'builtin'
export type LibrarySort = 'default' | 'oos' | 'maxdd'

export const FILTER_LABEL: Record<LibraryFilter, string> = { all: '全部', user: '我的', ai: 'AI', builtin: '内置' }
export const SORT_LABEL: Record<LibrarySort, string> = { default: '按结论', oos: '按样本外年化', maxdd: '按最大回撤' }
export const SOURCE_LABEL: Record<string, string> = { builtin: '内置', user: '我的', ai: 'AI' }

export function isTemplateBuiltin(item: Pick<StrategyItem, 'key' | 'source'>): boolean {
  return item.source === 'builtin' && !CORE_BUILTIN_KEYS.includes(item.key)
}

export function filterCounts(items: readonly StrategyItem[]): Record<LibraryFilter, number> {
  const out: Record<LibraryFilter, number> = { all: items.length, user: 0, ai: 0, builtin: 0 }
  for (const it of items) if (it.source in out) out[it.source as LibraryFilter] += 1
  return out
}

export function filterItems(items: readonly StrategyItem[], filter: LibraryFilter): StrategyItem[] {
  return filter === 'all' ? [...items] : items.filter((it) => it.source === filter)
}

/** 同一档结论里的顺序（方案 6.1）：首页在用 → 有模拟盘绑定的 → 我的 → AI → 内置（内置保持接口给的固定顺序）。 */
export function defaultRank(item: StrategyItem): number {
  if (item.home) return 0
  if (item.bindings?.length) return 1
  if (item.source === 'user') return 2
  if (item.source === 'ai') return 3
  return 4
}

function nullsLast(a: number | null | undefined, b: number | null | undefined): number | null {
  const na = a == null || !Number.isFinite(a)
  const nb = b == null || !Number.isFinite(b)
  if (na && nb) return 0
  if (na) return 1
  if (nb) return -1
  return null
}

/** 排序：稳定排序；默认先按结论（可以跟 → 只供参考 → 暂无结论 → 不建议）；样本外年化从高到低，最大回撤从浅到深（回撤是负数），没有数字的沉底。 */
export function sortItems(items: readonly StrategyItem[], sort: LibrarySort): StrategyItem[] {
  const indexed = items.map((it, i) => ({ it, i, rank: sort === 'default' ? VERDICT_RANK[strategyVerdict(it).level] : 0 }))
  indexed.sort((x, y) => {
    let d = 0
    if (sort === 'default') d = x.rank - y.rank || defaultRank(x.it) - defaultRank(y.it)
    else {
      const a = sort === 'oos' ? x.it.backtest?.oosCagr : x.it.backtest?.maxDD
      const b = sort === 'oos' ? y.it.backtest?.oosCagr : y.it.backtest?.maxDD
      const n = nullsLast(a, b)
      d = n ?? (b as number) - (a as number)
    }
    return d || x.i - y.i
  })
  return indexed.map((x) => x.it)
}

/** 这条要不要折叠：只折内置的。“不建议”的折；还没有结论的只折模板类。首页在用、绑在模拟盘上的始终摊开。 */
export function isFoldable(item: StrategyItem): boolean {
  if (item.source !== 'builtin' || item.home || item.bindings?.length) return false
  const level = strategyVerdict(item).level
  return level === 'avoid' || (level === 'none' && isTemplateBuiltin(item))
}

/** “全部”“内置”两个视图里把该折的内置收成一行（expanded 后摊开）；你自己的和 AI 生成的不折叠，结论再差也看得到。 */
export function splitFolded(items: readonly StrategyItem[], filter: LibraryFilter, expanded: boolean): { shown: StrategyItem[]; folded: StrategyItem[] } {
  if (expanded || (filter !== 'all' && filter !== 'builtin')) return { shown: [...items], folded: [] }
  const shown: StrategyItem[] = []
  const folded: StrategyItem[] = []
  for (const it of items) (isFoldable(it) ? folded : shown).push(it)
  return { shown, folded }
}

/** 小数比率 → “+3.2%”；null 返回空串（调用方写原因，不写 0）。 */
export function pctText(x: number | null | undefined, digits = 1): string {
  if (x == null || !Number.isFinite(x)) return ''
  const v = x * 100
  const s = Math.abs(v).toFixed(digits)
  if (Number(s) === 0) return `${(0).toFixed(digits)}%`
  return `${v > 0 ? '+' : '−'}${s}%`
}

export function toneOf(x: number | null | undefined): 'up' | 'down' | '' {
  if (x == null || !Number.isFinite(x) || Math.abs(x) < 0.0005) return ''
  return x > 0 ? 'up' : 'down'
}

/** 卡片“回测”一行的抬头：回测 2014–2026。区间不全时只写“回测”。 */
export function backtestSpan(bt: Pick<StrategyBacktestSummary, 'from' | 'to'> | null | undefined): string {
  const y1 = bt?.from?.slice(0, 4)
  const y2 = bt?.to?.slice(0, 4)
  if (!y1 || !y2) return '回测'
  return y1 === y2 ? `回测 ${y1}` : `回测 ${y1}–${y2}`
}

/**
 * v7-W5：数据更新后卡片先显示上一个数据日期的摘要，旁边写“数据截至 12-17 · 正在更新”（服务端 pending=true，
 * 摘要里的 dataTo 是它的数据日期）。不在更新中、或没有摘要时返回空串。
 */
export function staleSummaryText(item: Pick<StrategyItem, 'backtest' | 'pending'> & StrategyPendingInfo): string {
  const to = item.backtest?.dataTo ?? ''
  if (!item.pending || !item.backtest || !/^\d{4}-\d{2}-\d{2}$/.test(to)) return ''
  return `数据截至 ${to.slice(5)} · ${item.pendingNote || '正在更新'}`
}

/** v7-W5（方案 2.1）：卡片在“正在后台计算”或“正在更新”停了这么久，就给“立即计算”。 */
export const STAT_NOW_AFTER_MS = 30_000

/** 这张卡要不要显示“立即计算”：还在排队，且整页的排队已经超过 STAT_NOW_AFTER_MS（或轮询已停）。 */
export function showStatNow(item: Pick<StrategyItem, 'pending'>, pendingForMs: number, pollGaveUp: boolean): boolean {
  return !!item.pending && (pollGaveUp || pendingForMs >= STAT_NOW_AFTER_MS)
}

/** 交易画像：调仓 n 次 · 年换手 x 倍。两样都没有时返回空串。 */
export function tradeProfile(bt: Pick<StrategyBacktestSummary, 'trades' | 'turnover'> | null | undefined): string {
  if (!bt) return ''
  const parts: string[] = []
  if (bt.trades != null && Number.isFinite(bt.trades)) parts.push(`调仓 ${bt.trades} 次`)
  if (bt.turnover != null && Number.isFinite(bt.turnover)) parts.push(`年换手 ${bt.turnover.toFixed(1)} 倍`)
  return parts.join(' · ')
}

const CHECK_TEXT: Record<string, string> = { pass: '通过', caution: '谨慎', fail: '未通过', unsupported: '不适用', none: '未体检' }

/**
 * 体检一格：通过 / 谨慎 / 未通过；没体检过写“未体检”。未通过、谨慎时带服务端给的一句原因：
 * 先用总评的 headline，没有就用第一条同档项目的 reason（都是服务端写好的白话，前端不拼）。
 */
export function checkText(check: StrategyCheckSummary): { text: string; status: string; reason: string; tip: string } {
  const status = check?.status ?? 'none'
  let reason = ''
  if (status === 'fail' || status === 'caution') {
    reason = (check?.headline ?? '').trim()
      || (check?.items?.find((it) => it.status === status && it.reason)?.reason ?? '').trim()
  }
  // “不适用”的原因（顶层 reason，只在 unsupported 时有）放在悬停里。
  const tip = status === 'unsupported' ? (check?.reason ?? '').trim() : ''
  return { text: CHECK_TEXT[status] ?? '未体检', status, reason, tip }
}

/**
 * v7-W5b：多因子的体检随卡片摘要在后台算（要跑两次全市场回测）。还在排队、当前版本没有体检结果时，体检一格写这句，
 * 不写“未体检”（Fable 评审 #149 建议）。其余情况返回空串，照常用 checkText。
 */
export function pendingCheckText(item: Pick<StrategyItem, 'kind' | 'pending' | 'check'> & StrategyPendingInfo): string {
  if (isStrategyUpdating(item)) return STRATEGY_UPDATING
  const status = item.check?.status ?? 'none'
  return item.kind === 'multifactor' && item.pending && status === 'none' ? '体检计算中，约几分钟' : ''
}

/** 上线一格（方案 2.2 第 11 条）：未跟踪 / 积累中 n/30 / 跑赢 / 跑输。 */
export function liveText(live: StrategyLiveSummary, kind?: string): string {
  if (live?.note) return live.note
  if (!live || !live.tracking) return '未跟踪'
  const { split, progress, matured, need } = liveSamples(live)
  const result = strategyComparison(live, kind)
  if (split) return result ? `${progress} · ${result}` : progress
  return result || (live.verdict === 'unknown' ? '暂无可比超额' : `积累中 ${matured}/${need}`)
}

export const USES_THERMO_TIP = '它读的是首页在用的那套温度计参数；换了那套参数，这条策略的结果会跟着变'

/** 卡片上的标的：名称 + 代码；轮动写标的池只数，多因子写“全市场”。 */
export function targetLabel(item: Pick<StrategyItem, 'target' | 'kind'>): { name: string; code: string } | null {
  const t = item.target
  if (!t) return null
  if (t.code) return { name: t.name || t.code, code: t.code }
  return null
}

/**
 * v6-W7：服务端白话以“名称 代码：”开头（例如“沪深300 000300：收盘价站上 200 日均线时买入；…”）。卡片上标的已经用名称 + 代码单独写了，
 * 去掉白话开头重复的那一段；开头不是这个标的时原样返回。
 */
export function summaryBody(summary: string, target: { name: string; code: string } | null): string {
  if (!target) return summary
  for (const head of [`${target.name} ${target.code}`, target.name, target.code]) {
    if (head && summary.startsWith(head)) {
      const rest = summary.slice(head.length)
      if (/^\s*[：:]/.test(rest) || !rest.trim()) return rest.replace(/^\s*[：:]?\s*/, '')
      // v7-W5：内置策略的白话是“沪深300 收盘价高于 200 日均线满仓”这种“名称 + 空格”开头的写法，
      // 标签已经写了“沪深300 000300”，正文去掉开头的名称（只认后面跟空格的，“沪深300ETF”这种前缀相同的不动）。
      if (/^\s+\S/.test(rest)) return rest.trimStart()
    }
  }
  return summary
}

/** 折叠行的文字：都是“不建议”的就直说，混着没算完的只写条数。 */
export function foldText(folded: readonly StrategyItem[]): string {
  const names = folded.slice(0, 3).map((it) => it.name).join('、')
  const head = folded.every((it) => strategyVerdict(it).level === 'avoid') ? `另有 ${folded.length} 条内置策略不建议` : `另有 ${folded.length} 条内置策略`
  return `${head}（${names}${folded.length > 3 ? ' 等' : ''}）`
}

/** 卡片上要不要给“开始跟踪”：已经在记录的不给；只作参照的内置策略（温度计信号持仓）上不了模拟盘，也不给。 */
export function canStartTracking(item: Pick<StrategyItem, 'live' | 'kind' | 'source' | 'copyable'>): boolean {
  return !item.live?.tracking && !(item.source === 'builtin' && item.kind === 'thermo' && !item.copyable)
}

/** “已隐藏 n 条”入口要不要出现。 */
export function hiddenLabel(count: number): string {
  return count > 0 ? `已隐藏 ${count} 条` : ''
}
