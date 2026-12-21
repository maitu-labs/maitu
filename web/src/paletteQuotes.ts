// v7-W2（方案 5.3）：⌘K 证券行带现价与今日涨跌。纯函数，node --test 见 paletteQuotes.test.mjs。
// 取价走看盘页同一条链路：CommandPalette 用 useQuoteFeed 订阅、每行用 useQuoteSnap 读（hooks/quoteStore，只调用不改）；
// 代码换算照看盘页 liveModel.engineCode（指数带市场前缀，sh000001 与平安银行 000001 分开），只读引用。
// 只给证券组里前 PALETTE_QUOTE_LIMIT 只 A 股股票、场内 ETF、指数订阅；美股、加密、场外基金本轮不带价。
// 输入停 PALETTE_QUOTE_DELAY 毫秒再订阅，换词换订阅，面板关了（组件卸载）退订；取不到就不显示，不写“—”。
import { engineCode, hasRealtime } from './pages/watch/liveModel.ts'

export const PALETTE_QUOTE_LIMIT = 6
export const PALETTE_QUOTE_DELAY = 300

type Sec = { kind: string; code: string }

/** 证券组里前 limit 只能从行情引擎拿实时价的证券 → 订阅项（引擎代码）；同一只只订一次，保持顺序。 */
export function paletteFeedItems(entries: readonly { section: string; sec?: Sec }[], limit = PALETTE_QUOTE_LIMIT): Sec[] {
  const out: Sec[] = []
  for (const entry of entries) {
    if (out.length >= limit) break
    if (entry.section !== '证券' || !entry.sec || !hasRealtime(entry.sec.kind, entry.sec.code)) continue
    const item = { kind: entry.sec.kind, code: engineCode(entry.sec.kind, entry.sec.code) }
    if (!out.some((x) => x.kind === item.kind && x.code === item.code)) out.push(item)
  }
  return out
}

/** 订阅项的键：同一组证券（顺序也一样）得到同一个键，用来判断要不要换订阅。 */
export const paletteFeedKey = (items: readonly Sec[]) => items.map((it) => `${it.kind}:${it.code}`).join(',')

/** 键 → 订阅项（paletteFeedKey 的逆）。 */
export function parsePaletteFeedKey(key: string): Sec[] {
  return key ? key.split(',').map((part) => { const at = part.indexOf(':'); return { kind: part.slice(0, at), code: part.slice(at + 1) } }) : []
}

/**
 * 行内文字：价格（场内 ETF 3 位、股票和指数 2 位，千分位）与今日涨跌（按现价 / 昨收算，和看盘页左栏同一口径）。
 * 没有价格返回 null（不显示）；没有昨收时只写价格。
 */
export function paletteQuoteText(kind: string, snap: { price: number; preClose: number } | undefined | null): { price: string; pct: string; dir: 'up' | 'down' | 'flat' } | null {
  if (!snap || !(snap.price > 0)) return null
  const digits = kind === 'fund' ? 3 : 2
  const price = snap.price.toLocaleString('en-US', { minimumFractionDigits: digits, maximumFractionDigits: digits })
  if (!(snap.preClose > 0)) return { price, pct: '', dir: 'flat' }
  const chg = (snap.price / snap.preClose - 1) * 100
  const abs = Math.abs(chg).toFixed(2)
  if (Number(abs) === 0) return { price, pct: '0.00%', dir: 'flat' }
  return { price, pct: `${chg > 0 ? '+' : '−'}${abs}%`, dir: chg > 0 ? 'up' : 'down' }
}
