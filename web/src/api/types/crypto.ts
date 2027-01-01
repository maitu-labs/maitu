// 加密现货与永续。
import type { Num } from './common.ts'

// X2 永续合约行情与同步配置（crypto.perp），默认关闭。
export type CryptoPerpConfig = {
  enabled: boolean
  venues: string[] | null // okx / binance
  symbols: string[] | null // 统一写法，如 BTCUSDT
  history?: Record<string, number> | null
  fundingDays?: number
  oiPeriod?: string
  oiDays?: number
}

export type Kline = { t: number; o: number; h: number; l: number; c: number; v: number; q: number } // t 为 UTC 毫秒
export type SyncStatus = { running: boolean; lastRun?: string; errors: number; log: string[]; every: string }
export type KlineCoverage = { venue?: string; market?: string; symbol: string; interval: string; first: number; last: number; count: number; source: string }
export type CryptoVenueMeta = { venues?: string[]; perpEnabled?: boolean; perpSymbols?: string[]; perpVenues?: string[]; primary?: string }
export type CryptoState =
  | ({ configured: false } & CryptoVenueMeta)
  | ({ configured: true; symbols: string[]; intervals: string[]; status: SyncStatus; coverage: KlineCoverage[] } & CryptoVenueMeta)
export type CryptoTick = { symbol: string; price: number; source: string; time: string; pct24h?: number; venue?: string; market?: string }
export type CryptoKlineMeta = { venue?: string; source?: string; requestedVenue?: string; fallback?: boolean; lastT?: number }
export type CryptoKlinesResponse = { klines: Kline[]; more: boolean } & CryptoKlineMeta
export type CryptoBackfillStatus = {
  state: 'idle' | 'running' | 'done' | 'failed' | 'cancelled'
  venue?: string; market?: string; symbol?: string; interval?: string; days?: number
  rows: number; pages: number; error?: string; startedAt?: number; finishedAt?: number
}
export type CryptoUnavailable = { purpose?: 'quote' | 'bar' | 'liquidation'; venue: string; market: string; symbol: string; reason: string }
export type CryptoTickerSnapshot = { symbol: string; points: { t: number; price: number }[]; tick: CryptoTick | null }
export type CryptoDirection = 'up' | 'down' | 'flat' | 'unavailable'
export type DerivativesSignal = { kind: 'overheat' | 'freeze'; status: 'triggered' | 'insufficient'; venue: string; reasons: string[]; asOf: number }
export type CryptoResonance = { periods: { interval: string; trend: CryptoDirection; rsi: Num; macd: CryptoDirection; asOf: number }[]; up: number; down: number; ready: number; derivatives?: { signals: DerivativesSignal[] } | null }
export type CryptoFunding = { source: string; rate: number; annual: Num; hours: number }
export type DerivativesFundingPoint = { t: number; rate: number; annualized: Num }
export type DerivativesOIPoint = { t: number; oi: Num; oiUsd: number; price: Num }
export type DerivativesBasisPoint = { t: number; perp: number; spot: number; basis: number; basisPct: number }
export type DerivativesLSRPoint = { t: number; ratio: number; longPct: Num; shortPct: Num }
export type CryptoDerivatives = {
  symbol: string; venue: string; days: number
  funding: DerivativesFundingPoint[]; oi: DerivativesOIPoint[]; basis: DerivativesBasisPoint[]; lsr: DerivativesLSRPoint[]
  settled: DerivativesFundingPoint | null
  signals: DerivativesSignal[]; asOf: { funding: number; oi: number; basis: number; lsr: number }
}
export type CryptoLiquidation = { venue: string; symbol: string; side: 'long' | 'short'; price: number; qty: Num; qtyUsd: Num; time: number }
export type CryptoLiqSummary = { venue: string; symbol: string; count: number; qtyUsd: number; qtyUsdMissing: number; from: number; to: number }

// ---- v5-W5：加密交易所现货交易对清单（GET /api/crypto/symbols）----
/** 查询参数：venue 默认 auto；q 模糊搜索；quote 为计价币（USDT）或 other；symbols 精确取（忽略 q、limit）。 */
export type CryptoSymbolsQuery = { venue?: string; q?: string; quote?: string; symbols?: string[]; limit?: number }
/** 一个交易对与交易所给的滚动 24h 行情；缺失的数值为 null（不用 0 冒充）。pct24h 为百分数（1.2 表示 +1.2%）。 */
export type CryptoSymbolItem = {
  symbol: string; base: string; quote: string
  last: number | null; open24h: number | null; high24h: number | null; low24h: number | null; quoteVolume24h: number | null
  pct24h: number | null; followed: boolean
}
/** symbolsAt / tickersAt 为 UTC 毫秒（tickersAt 为 0 表示 24h 行情没取到）；stale 表示刷新失败、用的是旧缓存。 */
export type CryptoSymbolsResp = { venue: string; total: number; symbolsAt: number; tickersAt: number; stale: boolean; items: CryptoSymbolItem[] }

// v8-G5：合约指标里的主动买卖比、大户持仓多空比（/api/crypto/perp/{symbol}/derivatives 新增字段）。
// 服务端只在最新一点不超过 6 小时（日粒度 3 个桶）时返回序列，否则为空数组、asOf 为 0；某个交易所不提供时也是空数组。
export type DerivativesTakerPoint = { t: number; ratio: number; buyVol: Num; sellVol: Num }
export type CryptoDerivativesFlow = {
  taker?: DerivativesTakerPoint[]
  topPosition?: DerivativesLSRPoint[]
  asOf: { taker?: number; topPosition?: number }
}
