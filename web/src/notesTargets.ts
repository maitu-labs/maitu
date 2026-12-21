// 研究笔记的绑定对象（target）→ 分类与站内链接。纯函数，供 node --test 直接导入。
// V16：链接改为新路由；组合笔记带上组合 id，直达“目标组合与定投”里的对应组合（V15 起 #/portfolio/plans?id=…）。
import { pageHref } from './navigationModel.ts'

export type NoteCategory = 'all' | 'security' | 'pm' | 'portfolio' | 'general'

export function targetCategory(target: string): Exclude<NoteCategory, 'all'> {
  // v5 W11：美股页（#/us）下方面板写的笔记绑定 us:<代码>，和 A 股一样算“证券”。
  if (target.startsWith('stock:') || target.startsWith('fund:') || target.startsWith('ofund:') || target.startsWith('us:')) return 'security'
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
