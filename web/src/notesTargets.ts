// 研究笔记的绑定对象（target）→ 分类与站内链接。纯函数，供 node --test 直接导入。
// V16：链接改为新路由；组合笔记带上组合 id，直达“目标组合与定投”里的对应组合（V15 起 #/portfolio/plans?id=…）。
import { pageHref } from './navigationModel.ts'
import { pairLabel } from './cryptoListModel.ts'

export type NoteCategory = 'all' | 'security' | 'pm' | 'portfolio' | 'general'

export function targetCategory(target: string): Exclude<NoteCategory, 'all'> {
  // v5 W11：美股页（#/us）下方面板写的笔记绑定 us:<代码>，和 A 股一样算“证券”。
  // v8-G2：加密页下方“笔记”绑定 crypto:<交易对>（不带交易所：币安、OKX 之间切换是同一份笔记），也算“证券”。
  if (target.startsWith('stock:') || target.startsWith('fund:') || target.startsWith('ofund:') || target.startsWith('us:') || target.startsWith('crypto:')) return 'security'
  if (target.startsWith('pm:')) return 'pm'
  if (target.startsWith('portfolio:')) return 'portfolio'
  return 'general'
}

const SECURITY_PREFIX: [string, string][] = [['stock:', '个股'], ['fund:', '基金'], ['ofund:', '场外基金']]

export function targetLink(target: string): { href: string; label: string } | null {
  for (const [prefix, label] of SECURITY_PREFIX) {
    if (!target.startsWith(prefix)) continue
    const code = target.slice(prefix.length)
    if (!code) return null
    return { href: pageHref('quote', { kind: prefix.slice(0, -1), code }), label: `${label} ${code}` }
  }
  if (target.startsWith('us:')) {
    const code = target.slice(3)
    if (!code) return null
    return { href: pageHref('us', { code }), label: `美股 ${code}` }
  }
  if (target.startsWith('crypto:')) {
    const symbol = target.slice(7)
    if (!symbol) return null
    return { href: pageHref('crypto', { symbol }), label: `加密 ${pairLabel(symbol)}` }
  }
  if (target.startsWith('pm:')) {
    const slug = target.slice(3)
    if (!slug) return null
    return { href: `${pageHref('predict')}/${encodeURIComponent(slug)}`, label: `PM · ${slug}` }
  }
  if (target.startsWith('portfolio:')) {
    const id = target.slice(10)
    if (!/^\d+$/.test(id)) return { href: pageHref('portfolio'), label: '组合' }
    return { href: pageHref('portfolio', { id }), label: `组合 #${id}` }
  }
  return null
}

/**
 * v5 W9（方案 2.2 第 14 条）：研究笔记空状态的“用模板写”。模板只是三个小标题，内容由主人自己填，不预填任何行情数字。
 */
export const NOTE_TEMPLATE = {
  title: '',
  target: 'general',
  tags: '复盘',
  content: '买入理由：\n\n要盯的指标：\n\n卖出条件（证伪就走）：\n',
} as const

/**
 * v8-G2：笔记页绑定下拉里的加密交易对。从加密页配置的交易对（/api/crypto 的 symbols）里按输入挑：
 * 代码或“BTC/USDT”写法包含输入（不分大小写、可带斜杠）都算，前缀命中排前面，最多 limit 个。没开加密时 symbols 为空，下拉里就没有。
 */
export function cryptoNoteHits(q: string, symbols: readonly string[], limit = 4): string[] {
  const kw = q.trim().toUpperCase().replace(/[/\s-]/g, '')
  if (!kw) return []
  const hit = symbols.filter((s) => s.toUpperCase().includes(kw))
  const head = hit.filter((s) => s.toUpperCase().startsWith(kw))
  return [...head, ...hit.filter((s) => !head.includes(s))].slice(0, limit)
}
