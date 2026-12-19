// v5 W5：加密页三栏（方案 5.5、6.4）的纯函数——左栏交易对列表（已关注 / USDT / 其他计价、搜索、★、拖动排序、
// 成交额前 8 快捷加入）与右栏“24h 关键位”的取值和格式。数据全部来自接口（/api/crypto/symbols、/api/crypto/tickers
// 与实时推流），这里只做挑选、合并与格式化，不估算行情。node --test 见 cryptoListModel.test.mjs。
import type { CryptoSymbolItem, CryptoTick, CryptoTickerSnapshot, KlineCoverage } from './api'
import { moveId } from './ui/terminalModel.ts'

/** 可以加入关注的计价币（与后端 ds.CryptoSymbolQuotes、okx.InstID 一致，按后缀匹配顺序）。 */
export const CRYPTO_QUOTES: readonly string[] = ['USDT', 'USDC', 'USD', 'BTC', 'ETH']

/** 拆交易对：BTCUSDT → { base: BTC, quote: USDT }；拆不出时返回 null。 */
export function splitPair(symbol: string): { base: string; quote: string } | null {
  for (const quote of CRYPTO_QUOTES) {
    if (symbol.endsWith(quote) && symbol.length > quote.length) return { base: symbol.slice(0, -quote.length), quote }
  }
  return null
}

/** 交易对的显示写法：BTC/USDT；拆不出时原样。 */
export function pairLabel(symbol: string): string {
  const p = splitPair(symbol)
  return p ? `${p.base}/${p.quote}` : symbol
}

/** 计价币是不是美元类（价格前加 $）。 */
const usdQuote = (quote: string | undefined) => quote === 'USDT' || quote === 'USDC' || quote === 'USD'

/**
 * 价格小数位（v5 F2，复评 P2-2）：报价头、左栏列表、24h 关键位、K 线坐标与 OHLC 读数都用这一个函数，小数位一致。
 * ≥100 两位，≥1 四位；<1 按量级保留 5 位有效数字（0.5 → 0.50000，0.05123 → 0.051230，0.00001234 → 0.000012340），最多 10 位。
 * 低价币（DOGE、SHIB 等）因此能看出最后几位的跳动，不会被写成“$0.05”。
 */
export function priceDigits(price: number): number {
  if (!Number.isFinite(price) || price <= 0) return 2
  if (price >= 100) return 2
  if (price >= 1) return 4
  // 第一位有效数字在小数点后第几位：0.5 → 1，0.05 → 2，0.00001234 → 5（减一个极小量，避免 0.1 这类整数量级被算多一位）。
  const lead = Math.ceil(-Math.log10(price) - 1e-9)
  return Math.min(10, lead + 4)
}

/** 价格文字：美元类计价加 $，其他计价后缀计价币；小数位见 priceDigits；缺失为空串（调用方显示带原因的“—”）。 */
export function fmtPairPrice(price: number | null | undefined, quote?: string): string {
  if (price == null || !Number.isFinite(price) || price <= 0) return ''
  // 小数位固定（不去掉末尾的 0）：同一个交易对的价格位数不随跳价变化，列表、报价头和 OHLC 对得上。
  const digits = priceDigits(price)
  const text = price.toLocaleString('en-US', { minimumFractionDigits: digits, maximumFractionDigits: digits })
  return usdQuote(quote) || !quote ? `$${text}` : `${text} ${quote}`
}

/** 成交额：亿 / 万 + 计价币（例如“12.35 亿 USDT”）；缺失为空串。 */
export function fmtTurnover(value: number | null | undefined, quote = ''): string {
  if (value == null || !Number.isFinite(value) || value <= 0) return ''
  const unit = quote ? ` ${quote}` : ''
  if (value >= 1e8) return `${(value / 1e8).toFixed(2)} 亿${unit}`
  if (value >= 1e4) return `${(value / 1e4).toFixed(2)} 万${unit}`
  return `${value.toFixed(2)}${unit}`
}

// ---- 关注列表（写回 crypto.symbols）----

/**
 * v5 W11：⌘K“加入关注并打开”写完关注列表后记下这个交易对（sessionStorage），加密页打开后请求一轮同步开始回填
 * （和左栏 ★ 加入走同一个同步队列），然后清掉。只是一个“该同步了”的提示，不写任何配置。
 */
export const CRYPTO_BACKFILL_KEY = 'mt-crypto-backfill'

export function markCryptoBackfill(symbol: string): void {
  try { globalThis.sessionStorage?.setItem(CRYPTO_BACKFILL_KEY, symbol) } catch { /* 隐私模式下忽略：加密页照常打开，只是不主动同步 */ }
}

/** 取走待回填的交易对：只有它已经在关注列表里时才取（读完即删），否则留着等关注列表刷新；没有时返回空串。 */
export function takeCryptoBackfill(followed: readonly string[]): string {
  try {
    const symbol = globalThis.sessionStorage?.getItem(CRYPTO_BACKFILL_KEY) ?? ''
    if (!symbol || !followed.includes(symbol)) return ''
    globalThis.sessionStorage?.removeItem(CRYPTO_BACKFILL_KEY)
    return symbol
  } catch {
    return ''
  }
}

/** 加入关注：已在列表里时原样返回（不重复）。 */
export function followAdd(list: readonly string[], symbol: string): string[] {
  return list.includes(symbol) ? [...list] : [...list, symbol]
}

/** 取消关注：至少保留一个（后台同步要有品种），只剩它时返回 null。 */
export function followRemove(list: readonly string[], symbol: string): string[] | null {
  if (!list.includes(symbol)) return [...list]
  const next = list.filter((s) => s !== symbol)
  return next.length > 0 ? next : null
}

/** 拖动排序：把 id 挪到 target 的位置。 */
export function followMove(list: readonly string[], id: string, target: string): string[] {
  return moveId(list, id, target)
}

/** 撤销“加入 / 取消关注 / 排序”时按当时的最新列表只撤这一步（5 秒内连加两个再撤第一个，只去掉第一个）。 */
export function undoFollow(latest: readonly string[], change: { kind: 'add' | 'remove'; symbol: string; index?: number }): string[] {
  if (change.kind === 'add') {
    const next = latest.filter((s) => s !== change.symbol)
    return next.length > 0 ? next : [...latest]
  }
  if (latest.includes(change.symbol)) return [...latest]
  const out = [...latest]
  out.splice(Math.min(Math.max(change.index ?? out.length, 0), out.length), 0, change.symbol)
  return out
}

/**
 * 锚定美元的稳定币对（USDC/USDT 这类）：计价是美元类、且交易所给的 24h 最高最低都在 0.98–1.02 之间。
 * 它们成交额常年靠前，但不是要看行情的币，快捷加入里跳过（搜索里照常能找到）。只看接口给的高低价，不写死币种名单。
 */
export function isPeggedStable(it: CryptoSymbolItem): boolean {
  if (it.quote !== 'USDT' && it.quote !== 'USDC' && it.quote !== 'USD') return false
  const { high24h: hi, low24h: lo } = it
  return hi != null && lo != null && hi <= 1.02 && lo >= 0.98
}

/** 成交额前 n 的快捷加入：从接口给的清单里去掉已关注的和锚定美元的稳定币对，按 24h 成交额从高到低。 */
export function quickAddCandidates(items: readonly CryptoSymbolItem[], followed: readonly string[], n = 8): CryptoSymbolItem[] {
  return items
    .filter((it) => !followed.includes(it.symbol) && it.quoteVolume24h != null && it.quoteVolume24h > 0 && !isPeggedStable(it))
    .sort((a, b) => (b.quoteVolume24h ?? 0) - (a.quoteVolume24h ?? 0))
    .slice(0, n)
}

// ---- 行情合并 ----

export type PairQuote = {
  price: number | null
  /** 24h 涨跌（百分数，1.2 表示 +1.2%）。 */
  change: number | null
  /** 价格来自哪里：live 实时推流、exchange 交易所 24h 行情（缓存约 2 分钟）、local 本地 1h K 线收盘。 */
  source: 'live' | 'exchange' | 'local' | null
}

/**
 * 一行的现价与 24h 涨跌：实时推流 > 交易所 24h 行情 > 本地 1h K 线收盘（推流没到、交易所列表取不到时兜底）。
 * 涨跌只取同一来源给的值，不拿 A 来源的价和 B 来源的开盘价现算。
 */
export function pairQuote(live?: CryptoTick | null, item?: CryptoSymbolItem | null, snapshot?: CryptoTickerSnapshot | null): PairQuote {
  if (live && Number.isFinite(live.price) && live.price > 0) return { price: live.price, change: live.pct24h ?? item?.pct24h ?? null, source: 'live' }
  if (item?.last != null && item.last > 0) return { price: item.last, change: item.pct24h, source: 'exchange' }
  const tick = snapshot?.tick
  if (tick && tick.price > 0) return { price: tick.price, change: tick.pct24h ?? null, source: 'local' }
  return { price: null, change: null, source: null }
}

/** 24h 关键位（右栏）：只列交易所给出的值，缺的项不画格子。 */
export function keyLevels(item: CryptoSymbolItem | null | undefined): { key: string; label: string; value: string; tone?: 'up' | 'down' }[] {
  if (!item) return []
  const out: { key: string; label: string; value: string; tone?: 'up' | 'down' }[] = []
  const high = fmtPairPrice(item.high24h, item.quote)
  const low = fmtPairPrice(item.low24h, item.quote)
  const open = fmtPairPrice(item.open24h, item.quote)
  const turnover = fmtTurnover(item.quoteVolume24h, item.quote)
  if (high) out.push({ key: 'high', label: '24h 最高', value: high, tone: 'up' })
  if (low) out.push({ key: 'low', label: '24h 最低', value: low, tone: 'down' })
  if (open) out.push({ key: 'open', label: '24h 前价格', value: open })
  if (turnover) out.push({ key: 'turnover', label: '24h 成交额', value: turnover })
  return out
}

// ---- 回填状态 ----

/**
 * 图表区的状态：有 K 线 ready；没有 K 线时，本地完全没有这个交易对的归档且后台正在同步（或刚加入、同步排队中）
 * 显示“正在回填”，否则 empty（提示去同步）。
 */
export function chartState(bars: number, symbol: string, coverage: readonly KlineCoverage[] | undefined, syncing: boolean): 'ready' | 'backfilling' | 'empty' {
  if (bars > 0) return 'ready'
  const archived = (coverage ?? []).some((c) => c.symbol === symbol && c.count > 0)
  return !archived && syncing ? 'backfilling' : 'empty'
}

// ---- 搜索 ----

/** 搜索框里的词规范成接口用的写法（大写，去掉 - / _ 与空白）。 */
export function normalizeQuery(q: string): string {
  return q.toUpperCase().replace(/[-/_\s]/g, '')
}

/** 回车时要加入并打开的交易对：交易对完全一致的优先，否则第一条结果；没有结果返回 null。 */
export function submitTarget(items: readonly CryptoSymbolItem[], q: string): CryptoSymbolItem | null {
  const code = normalizeQuery(q)
  if (!code) return null
  return items.find((it) => it.symbol === code) ?? items.find((it) => it.base === code && it.quote === 'USDT') ?? items[0] ?? null
}
