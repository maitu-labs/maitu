// X3：加密页交易所/市场切换纯逻辑——URL 与本地设置优先级、永续退回、主题拼接、
// 实时事件按 venue/market 过滤、回退提示文案与回填参数。UI 组件只消费这些结果。
import type { CryptoKlineMeta, CryptoTick, Kline, KlineCoverage } from '../../api'

export type { CryptoKlineMeta }
export type StoredVenueMarket = { venue: string | null; market: string | null }

export const VENUE_LABEL: Record<string, string> = { auto: '自动', okx: 'OKX', binance: '币安' }

const VENUES: unknown[] = ['auto', 'okx', 'binance']
const MARKETS: unknown[] = ['spot', 'perp']
const STORE_KEY = 'mt.cryptoVenueMarket'

export function venueLabel(v: string): string { return VENUE_LABEL[v] ?? v }

// 交易所分段按钮选项：自动 + 元数据 venues 里实际存在的交易所。
export function venueOptions(venues: string[] | undefined | null): string[] {
  const list = Array.isArray(venues) ? venues.filter(v => v === 'okx' || v === 'binance') : []
  return ['auto', ...list]
}

// parseVenueParams 从 hash 查询串解析 venue/market；非法或缺失返回 null。
export function parseVenueParams(hash: string | undefined | null): StoredVenueMarket {
  const q = new URLSearchParams(String(hash ?? '').split('?')[1] ?? '')
  const venue = q.get('venue')
  const market = q.get('market')
  return {
    venue: VENUES.includes(venue) ? venue : null,
    market: MARKETS.includes(market) ? market : null,
  }
}

export function readStoredVenueMarket(storage: Pick<Storage, 'getItem'>): StoredVenueMarket {
  try {
    const raw = JSON.parse(storage.getItem(STORE_KEY) ?? 'null')
    if (!raw || typeof raw !== 'object') return { venue: null, market: null }
    return {
      venue: VENUES.includes(raw.venue) ? raw.venue : null,
      market: MARKETS.includes(raw.market) ? raw.market : null,
    }
  } catch { return { venue: null, market: null } }
}

// writeStoredVenueMarket 只在用户于页面点选时调用；URL 跳转不写回本地设置（RP3 设计意图，见 docs/handoff.md）。
export function writeStoredVenueMarket(storage: Pick<Storage, 'setItem'>, venue: string, market: string): void {
  try { storage.setItem(STORE_KEY, JSON.stringify({ venue, market })) } catch { /* 无 localStorage 也可用 */ }
}

// applyVenueMarket：在当前选择上应用一次 venue/market 变更（纯函数，RP2）。
// 同一事件循环里连续两次点选各自基于最新结果应用，第一次选择不会丢失。
export function applyVenueMarket(current: { venue: string; market: string }, change: { venue?: string; market?: string }): { venue: string; market: string } {
  return {
    venue: change.venue !== undefined ? change.venue : current.venue,
    market: change.market !== undefined ? change.market : current.market,
  }
}

// perpSupported：永续已启用且品种在配置列表里。
export function perpSupported(symbol: string | undefined, perpEnabled: boolean | undefined, perpSymbols: string[] | undefined | null): boolean {
  return !!perpEnabled && !!symbol && Array.isArray(perpSymbols) && perpSymbols.includes(symbol)
}

// resolveVenueMarket：URL 优先于本地设置，缺省 auto/spot。
// URL 指定永续但品种不支持时退回现货并给出一行提示；本地设置的永续不支持时静默退回。
export function resolveVenueMarket({ hash, stored, symbol, perpEnabled, perpSymbols }: {
  hash?: string | null
  stored?: StoredVenueMarket | null
  symbol?: string
  perpEnabled?: boolean
  perpSymbols?: string[] | null
}): { venue: string; market: string; notice: string } {
  const url = parseVenueParams(hash)
  const venue = url.venue ?? stored?.venue ?? 'auto'
  let market = url.market ?? stored?.market ?? 'spot'
  let notice = ''
  if (market === 'perp' && !perpSupported(symbol, perpEnabled, perpSymbols)) {
    if (url.market === 'perp') {
      notice = '未启用永续或该品种未配置（右上角“交易所与代理”可开启），已退回现货'
    }
    market = 'spot'
  }
  return { venue, market, notice }
}

// hashVenueMarketChange：URL 跳转（hashchange）解析 venue/market（RQ3）。
// URL 指定的 venue/market 优先，缺失字段保留当前选择；复用 resolveVenueMarket 的永续退回规则。
// 不写回本地设置（RP3 口径）。changed 表示与当前选择是否有差异，供「不同才更新状态」。
export function hashVenueMarketChange(current: { venue: string; market: string }, { hash, symbol, perpEnabled, perpSymbols }: {
  hash?: string | null
  symbol?: string
  perpEnabled?: boolean
  perpSymbols?: string[] | null
}): { venue: string; market: string; notice: string; changed: boolean } {
  const url = parseVenueParams(hash)
  const venue = url.venue ?? current.venue
  let market = url.market ?? current.market
  let notice = ''
  if (market === 'perp' && !perpSupported(symbol, perpEnabled, perpSymbols)) {
    if (url.market === 'perp') notice = '未启用永续或该品种未配置（右上角“交易所与代理”可开启），已退回现货'
    market = 'spot'
  }
  return { venue, market, notice, changed: venue !== current.venue || market !== current.market }
}

// 订阅与事件过滤共用主图来源。新一轮 K 线未到时先退订旧主题。
export function cryptoTopic(meta: CryptoKlineMeta | null, market: string, symbol: string): string {
  const venue = effectiveVenue(meta)
  return venue && symbol ? `crypto:${venue}:${market}:${symbol}` : ''
}

// 与后端回退条件一致：所选交易所在这个市场、币种和周期下已有本地 K 线。
export function venueRecovered(coverage: KlineCoverage[], venue: string, market: string, symbol: string, interval: string): boolean {
  return coverage.some(c => (venue === 'auto' || c.venue === venue) && c.market === market && c.symbol === symbol && c.interval === interval && c.count > 0)
}

// effectiveVenue：图表实际数据来源。venue=auto（含回退）时取返回里的 source；无数据为空。
export function effectiveVenue(meta: CryptoKlineMeta | null | undefined): string {
  if (!meta) return ''
  if (meta.venue && meta.venue !== 'auto') return meta.venue
  return meta.source ?? ''
}

// fallbackNotice：fallback=true 时的明确提示，不悄悄替换来源。
export function fallbackNotice(requestedVenue: string, meta: CryptoKlineMeta | null | undefined): string {
  const actual = meta?.venue && meta.venue !== 'auto'
    ? venueLabel(meta.venue)
    : (meta?.source ? venueLabel(meta.source) : '自动（多源合并）')
  return `所选交易所（${venueLabel(requestedVenue)}）暂无该周期数据，已回退至 ${actual}`
}

// matchesChartSource：实时 bar/tick 与 crypto_unavailable 共用——
// 事件的 venue 必须等于图表当前实际数据来源，market/symbol 也须一致，避免混入两家交易所。
export function matchesChartSource(
  event: { venue?: string; market?: string; symbol?: string } | null | undefined,
  meta: CryptoKlineMeta | null | undefined,
  market: string,
  symbol: string,
): boolean {
  const eff = effectiveVenue(meta)
  return !!eff && !!event && event.venue === eff && event.market === market && event.symbol === symbol
}

export function acceptChartTick(
  tick: CryptoTick, prev: CryptoTick | null, meta: CryptoKlineMeta | null, market: string, symbol: string,
): boolean {
  return Number.isFinite(Date.parse(tick.time)) && Number.isFinite(tick.price) && tick.price > 0 &&
    matchesChartSource(tick, meta, market, symbol) &&
    (!prev || !matchesChartSource(prev, meta, market, symbol) || Date.parse(tick.time) >= Date.parse(prev.time))
}

// 报价头只使用当前图表的数据。同一笔报价没有 24h 涨跌时留空，不能从现货目录补。
export function chartQuote({ symbol, market, meta, tick, bar, current, now }: {
  symbol: string; market: string; meta: CryptoKlineMeta | null; tick: CryptoTick | null; bar?: Kline; current?: Kline; now: number
}) {
  const venue = effectiveVenue(meta)
  const matched = tick !== null && acceptChartTick(tick, null, meta, market, symbol)
  const stale = matched && now - Date.parse(tick.time) >= 30_000
  if (matched && !stale) {
    return { price: tick.price, pct24h: tick.pct24h, tickTime: tick.time, source: venueLabel(venue),
      change: current && current.o > 0 ? tick.price / current.o - 1 : null }
  }
  if (venue && bar) return { price: bar.c, lastT: bar.t, source: `${venueLabel(venue)} K 线收盘`, stale,
    status: '仅有收盘价', change: bar.o > 0 ? bar.c / bar.o - 1 : null }
  return { price: null, source: '', stale, status: '等待报价', change: null }
}

// BACKFILL_DAYS：各周期「回填更早历史」默认天数；不支持的周期（如 4h）返回 null，隐藏入口。
export const BACKFILL_DAYS: Record<string, number> = { '1m': 3, '5m': 14, '15m': 30, '1h': 90, '1d': 365 }
export function backfillDays(interval: string): number | null { return BACKFILL_DAYS[interval] ?? null }

// backfillVenue：POST 必须用实际 venue（不能传 auto）；为空时隐藏回填入口。
export function backfillVenue(meta: CryptoKlineMeta | null | undefined): string {
  const eff = effectiveVenue(meta)
  return eff === 'okx' || eff === 'binance' ? eff : ''
}