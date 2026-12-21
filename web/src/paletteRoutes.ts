import { pageHref } from './navigationModel.ts'

export type PaletteVisit = { href: string; title: string; detail: string }

const historyKey = 'mt-recent-routes'

/** v6-W7：旧“策略回测”页（及 v5 并进去的参数网格、母组合旧地址）的访问记录不再列出：页面已删，标题“策略回测”会误导。 */
const RETIRED = /^#\/(?:strategy\/)?backtest(?:[/?]|$)|^#\/research\/(?:temperature-lab|combo)(?:[/?]|$)/

export function isRetiredVisit(href: string): boolean {
  return RETIRED.test(href)
}

export function readPaletteVisits(): PaletteVisit[] {
  try {
    const records: unknown = JSON.parse(localStorage.getItem(historyKey) ?? '[]')
    return Array.isArray(records) ? records.filter((r): r is PaletteVisit =>
      r && typeof r.href === 'string' && r.href.startsWith('#/') && !isRetiredVisit(r.href) && typeof r.title === 'string' && typeof r.detail === 'string')
      .slice(0, 8).map((r) => ({ ...r, title: securityVisitTitle(r.href, r.title) })) : []
  } catch { return [] }
}

/**
 * v7-W2：⌘K 的证券改成“名称 代码”。v7 之前存下的证券访问记录标题是“600519 贵州茅台”：
 * 地址里的 code / symbol 正好是标题开头的那一段时，读出来换成“贵州茅台 600519”，其余原样。
 */
export function securityVisitTitle(href: string, title: string): string {
  const params = new URLSearchParams(href.split('?')[1] ?? '')
  const code = params.get('code') ?? params.get('symbol')
  // 已经是“名称 代码”的原样返回（名称以代码开头的，如“ARM Holdings ARM”，不能再翻一次）。
  if (!code || !title.startsWith(`${code} `) || title.endsWith(` ${code}`)) return title
  const name = title.slice(code.length + 1).trim()
  return name ? `${name} ${code}` : title
}

export function rememberPaletteVisit(visit: PaletteVisit) {
  try {
    const recent = [visit, ...readPaletteVisits().filter(item => item.href !== visit.href)].slice(0, 8)
    localStorage.setItem(historyKey, JSON.stringify(recent))
  } catch { /* Navigation is usable without local storage. */ }
}

export function cryptoHash(symbol: string) {
  return pageHref('crypto', { symbol })
}

/** 策略编辑页：key 是策略库的稳定 key（builtin:… / cs:… / mf:… / thermo:…）。 */
export function strategyHash(key: string) {
  return pageHref('strategy-edit', { key })
}
