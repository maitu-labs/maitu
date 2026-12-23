// v7-W2（方案 5.3）：⌘K 证券行带现价与今日涨跌。纯函数，node --test 见 paletteQuotes.test.mjs。
// 取价走看盘页同一条链路：CommandPalette 用 useQuoteFeed 订阅、每行用 useQuoteSnap 读（hooks/quoteStore，只调用不改）；
// 代码换算照看盘页 liveModel.engineCode（指数带市场前缀，sh000001 与平安银行 000001 分开），只读引用。
// 只给证券组里前 PALETTE_QUOTE_LIMIT 只 A 股股票、场内 ETF、指数订阅；美股、加密、场外基金本轮不带价。
// 输入停 PALETTE_QUOTE_DELAY 毫秒再订阅，换词换订阅，面板关了（组件卸载）退订；取不到就不显示，不写“—”。
import { isPreOpenQuote } from './preOpenQuote.ts'
import { engineCode, hasRealtime } from './pages/watch/liveModel.ts'
import { bjClock, price as fmtPrice, signedPct } from './fmt.ts'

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
 * 跨包约定（v7，Fable 评审 W4 时定）：推流断开（重连中、离线）时实时价变灰，并写“推送中断，价格停在 时:分:秒”。
 * 时间取快照的行情时间（“YYYY-MM-DD HH:MM:SS”里的时分秒），没有时用浏览器收到它的时间；推流正常或没有快照时返回空串。
 */
export function paletteQuoteStale(stream: string, snap: { time?: string; arrivedAt?: number } | null | undefined): string {
  if (!snap || (stream !== 'reconnecting' && stream !== 'offline')) return ''
  const at = /\d{2}:\d{2}:\d{2}/.exec(snap.time ?? '')?.[0] || (snap.arrivedAt ? bjClock(snap.arrivedAt) : '')
  return at && at !== '—' ? `推送中断，价格停在 ${at}` : '推送中断'
}

/**
 * 行内文字：价格（场内 ETF 3 位、股票和指数 2 位）与今日涨跌（按现价 / 昨收算，和看盘页左栏同一口径）。
 * 写法用全站 fmt 的 price / signedPct（不加千分位，和看盘报价头一致；Fable 评审 #145 第 4 条）。
 * 没有价格、或报价待核（H1：各源都偏离本地收盘过大，suspect）时返回 null（不显示）；没有昨收时只写价格。
 */
export function paletteQuoteText(kind: string, snap: { price: number; preClose: number; time?: string; suspect?: boolean; halted?: boolean } | undefined | null): { price: string; pct: string; dir: 'up' | 'down' | 'flat' } | null {
  if (!snap || snap.suspect || !(snap.price > 0)) return null
  const digits = kind === 'fund' ? 3 : 2
  const price = fmtPrice(snap.price, digits)
  if (snap.halted) return { price, pct: '停牌', dir: 'flat' }
  if (!(snap.preClose > 0) || isPreOpenQuote(snap.time)) return { price, pct: '', dir: 'flat' }
  const chg = snap.price / snap.preClose - 1
  // 四舍五入到 0.00% 的按平盘写（不出现“-0.00%”）
  if (Math.abs(chg) < 0.00005) return { price, pct: signedPct(0, 2), dir: 'flat' }
  return { price, pct: signedPct(chg, 2), dir: chg > 0 ? 'up' : 'down' }
}
