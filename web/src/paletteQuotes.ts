// v7-W2（方案 0.4 W2）：⌘K 证券行带现价与今日涨跌。纯函数，node --test 见 paletteQuotes.test.mjs。
// 取数（都在 CommandPalette 里）：
//   - A 股股票、场内 ETF：GET /api/news/quotes（腾讯快照一次请求，最多 50 只；服务端按代码段猜股票 / 基金）。
//     指数、场外基金不走它：000001 会被认成平安银行，场外基金没有盘中价。
//   - 已关注的加密交易对：GET /api/crypto/tickers（本地实时快照，一次请求）。
//   - 美股不取：美股插件串行处理请求，逐只问报价会挤占盘中推流（internal/web/us_api.go 的说明）。
// 只取证券组前 PALETTE_QUOTE_LIMIT 条；取不到时那一行不写价，不显示“—”占位。
import { fmtPairPrice, splitPair } from './cryptoListModel.ts'
import { pctText } from './ui/terminalModel.ts'

export const PALETTE_QUOTE_LIMIT = 6

/** 一只证券的现价与涨跌幅（百分数，3.22 表示 +3.22%；加密是 24 小时涨跌）。 */
export type PaletteQuote = { price: number; pct: number | null }

export const paletteQuoteKey = (kind: string, code: string) => `${kind}:${code}`

type Sec = { kind: string; code: string }

/** 证券组前几条里要取报价的证券：A 股（股票、场内 ETF）一组，已关注的加密交易对一组；同一个代码只取一次、保持顺序。 */
export function paletteQuoteRequest(
  entries: readonly { section: string; sec?: Sec }[],
  limit = PALETTE_QUOTE_LIMIT,
): { a: Sec[]; crypto: string[] } {
  const a: Sec[] = []
  const crypto: string[] = []
  for (const entry of entries.filter((e) => e.section === '证券' && e.sec).slice(0, limit)) {
    const { kind, code } = entry.sec!
    if ((kind === 'stock' || kind === 'fund') && /^\d{6}$/.test(code) && !a.some((s) => s.code === code)) a.push({ kind, code })
    else if (kind === 'crypto' && !crypto.includes(code)) crypto.push(code)
  }
  return { a, crypto }
}

/** A 股报价接口的结果 → 以“类别:代码”为键（同一个代码按请求时的类别记，不串到指数上）。 */
export function aShareQuotes(
  kinds: readonly Sec[],
  raw: Record<string, { price: number; changePct: number } | undefined>,
): Record<string, PaletteQuote> {
  const out: Record<string, PaletteQuote> = {}
  for (const { kind, code } of kinds) {
    const q = raw[code]
    if (q && Number.isFinite(q.price) && q.price > 0) out[paletteQuoteKey(kind, code)] = { price: q.price, pct: Number.isFinite(q.changePct) ? q.changePct : null }
  }
  return out
}

/** 加密快照 → 只留请求的交易对。 */
export function cryptoQuotes(
  symbols: readonly string[],
  items: readonly { symbol: string; tick: { price: number; pct24h?: number } | null }[],
): Record<string, PaletteQuote> {
  const out: Record<string, PaletteQuote> = {}
  for (const item of items) {
    const tick = item.tick
    if (!symbols.includes(item.symbol) || !tick || !Number.isFinite(tick.price) || tick.price <= 0) continue
    out[paletteQuoteKey('crypto', item.symbol)] = { price: tick.price, pct: tick.pct24h != null && Number.isFinite(tick.pct24h) ? tick.pct24h : null }
  }
  return out
}

/** 行内文字：价格（股票 2 位、场内 ETF 3 位、加密按交易对的小数位）与涨跌（加密注明 24h）；dir 决定红绿。 */
export function paletteQuoteText(kind: string, code: string, q: PaletteQuote): { price: string; pct: string; dir: 'up' | 'down' | 'flat' } {
  const price = kind === 'crypto' ? fmtPairPrice(q.price, splitPair(code)?.quote) : q.price.toFixed(kind === 'fund' ? 3 : 2)
  const pct = pctText(q.pct)
  const dir = q.pct == null || Number(Math.abs(q.pct).toFixed(2)) === 0 ? 'flat' : q.pct > 0 ? 'up' : 'down'
  return { price, pct: pct && kind === 'crypto' ? `${pct} · 24h` : pct, dir }
}
