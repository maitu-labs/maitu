// 预测市场（Polymarket）与预测模拟盘。
import type { SyncStatus } from './crypto.ts'

export type PMTickHealth = {
  symbol: string; samples: number; first: number; last: number
  p50Ms: number; p95Ms: number; p99Ms: number; maxGapMs: number; gapsOver10s: number; uptimeRatio: number
}

export type PMMarket = {
  conditionId: string; slug: string; question: string; groupTitle?: string
  outcomes: string[]; tokens: string[]; prices: number[]
  bestBid: number; bestAsk: number; lastPrice: number; volume: number; volume24h: number; liquidity: number
  start: string; end: string; closed: boolean; accepting: boolean; tickSize: number; minSize: number
  feeType?: string; winner: number; resolution?: string
  feeRate?: number; feeExp?: number // 吃单手续费 = 股数 × feeRate × (p(1−p))^feeExp
}
export type PMEvent = {
  id: string; slug: string; title: string; series?: string; tags: string[]; start: string; end: string
  closed: boolean; negRisk: boolean; volume: number; volume24h: number; liquidity: number; markets: PMMarket[]
  priceToBeat?: number // 短期涨跌盘起始价（结束后才公布；-1 为没有）
}
export type PMSeriesStats = { series: string; events: number; closed: number; first: number; last: number; withHistory: number; resolved: number; firstWins: number }
export type PMState =
  | PMSetupState
  | { configured: true; source: string; series: string[]; status: SyncStatus; proxy?: boolean; proxySet?: boolean; stats: PMSeriesStats[]; watched: PMEvent[]; book: PMBookState; shadow?: PMShadowStatus }
export type PMBookTarget = { series: string; slug: string; token: string; symbol?: string; start: string; end: string; conditionId: string; feeRate?: number }
export type PMBookState =
  | { configured: false }
  | { configured: true
      status: { running: boolean; every: string; targets: PMBookTarget[]; ticks: number; books: number; spots: number; lastRun?: string; errors: number; lastErr?: string; errAt?: string; wsEnabled?: boolean; wsSpotOk?: boolean; wsBookOk?: boolean }
      stats: { books: number; tokens: number; spots: number; first: number; last: number } }
export type BookSnap = { t: number; bids: BookLevel[]; asks: BookLevel[] }
export type PMEval = {
  target: PMBookTarget; ok: boolean; reason?: string; p: number; normalP?: number; z?: number; df?: number
  bidUp: number; askUp: number; askDn: number; feeUp?: number; feeDn?: number
  edgeUp: number; edgeDn: number; k: number; kSrc: string; kErrBp?: number; endErrBp?: number; spot: number; sdBp: number; tau: number; at: string
}
export type PMShadowStatus = {
  strategy: string; minEdge: number; df?: number; distribution?: string; volMode?: string
  evals: PMEval[] | null; signals: number; basis: Record<string, number>; basisN: Record<string, number>
  sigma: Record<string, number>; basisErr: Record<string, number>; ptbLag: number; lastTick?: string; lastErr?: string; errAt?: string
}
export type PMSignal = {
  id: number; t: number; strategy: string; slug: string; conditionId: string; outcome: number; p: number; ask: number; askSize: number
  feeRate: number; edge: number; k: number; kSrc: string; sdBp: number; tau: number; spot: number; basis: number; winner: number
}
export type PMBucketStat = {
  key: string; n: number; resolved: number; wins: number; winRate: number
  avgModelP: number; avgAsk: number; avgEdge: number; brier: number; theoreticalPnL: number
}
export type PMCalibBin = { label: string; n: number; meanP: number; actualRate: number; gap: number }
export type PMReplayTrade = {
  id: number; t: number; slug: string; series: string; outcome: number; kSrc: string; tau: number
  p: number; signalAsk: number; fillAvg: number; slippage: number; shares: number; gross: number; fee: number
  pnl: number; won: boolean; status: string; skipReason: string; bookSource: string
}
export type PMEvalConfig = {
  days?: number; minEdge: number; askMin?: number; askMax?: number; kSrc: string; series: string; firstPerMarket: boolean
  execMode: 'taker' | 'maker'; makerOffset?: number
  delayMs: number; heartbeatMs: number; clusterMin: number; initialCash: number
  sizing: 'fixed' | 'kelly'; orderUsd: number; kellyFrac: number; maxAssetUsd: number; useFairLimit: boolean
}
export type PMEvalReport = {
  config: PMEvalConfig; rawSignals: number; filteredSignals: number; uniqueMarkets: number; clusters: number
  overall: PMBucketStat; byKSrc: PMBucketStat[]; bySeries: PMBucketStat[]; byTau: PMBucketStat[]
  byEdge: PMBucketStat[]; byAsk: PMBucketStat[]
  calibration: PMCalibBin[]
  replay: {
    pending: number; pendingCost: number; executed: number; wins: number; losses: number; winRate: number
    skippedStale: number; skippedNoBook: number; skippedRisk: number; skippedNoFill: number
    initialCash: number; finalEquity: number; netPnl: number; totalGross: number; totalFees: number
    roiOnVolume: number; maxDD: number; avgSlippage: number; clusters: number; clusterWinRate: number; clusterSharpe: number
    curve: { t: number; equity: number; cumPnl: number; trades: number }[]
    trades: PMReplayTrade[]
  }
}

export type PricePoint = { t: number; p: number }
export type BookLevel = { price: number; size: number }
export type Book = { token: string; time: string; bids: BookLevel[]; asks: BookLevel[] }

// ---- 预测市场模拟盘 ----
export type PMSimParams = { maxOrderUsd: number; maxDailyUsd: number; maxMarketUsd: number; maxAssetUsd?: number; halted: boolean }
export type PMArbLeg = { conditionId: string; question: string; outcome: string; bestAsk: number; avgAsk: number; askSize: number; feeRate: number }
export type PMArbOpp = {
  kind: 'binary' | 'negrisk'; slug: string; title: string; series?: string; shares: number
  rawSumAsk: number; totalCost: number; payout: number; netProfit: number; netPerUnit: number; roi: number; legs: PMArbLeg[]
}
export type PMArbHit = {
  at: string; kind: 'binary' | 'negrisk'; slug: string; title: string; shares: number
  rawSumAsk: number; netPerUnit: number; netProfit: number
}
export type PMArbResp = {
  scannedEvents: number; scannedTokens: number; targetShares: number; discover?: boolean
  at: string; opportunities: PMArbOpp[]; positiveCount?: number; history?: PMArbHit[]
}
export type PMWhale = { address: string; label: string; note?: string; createdAt?: string }
export type PMTrade = {
  wallet: string; name?: string; whaleLabel?: string; side: string; tokenId: string; conditionId: string
  size: number; price: number; usdc: number; timestamp: number; title: string; slug: string; eventSlug: string; outcome: string; txHash?: string
}
export type PMExecConfig = {
  mode: 'shadow' | 'hitl' | 'auto_sim'; accountId: number; sizing: 'fixed' | 'kelly'; orderUsd: number
  kellyFrac: number; kSrc: string; minEdge: number; ttlSec: number; notify: boolean
}
export type PMProposal = {
  id: number; createdAt: number; expiresAt: number; strategy: string; slug: string; conditionId: string
  outcome: number; p: number; ask: number; edge: number; suggestedUsd: number; kSrc: string; tau: number
  status: 'pending' | 'approved' | 'rejected' | 'expired'; accountId: number; orderId?: number; reason?: string
}
export type PMFill = { shares: number; gross: number; fee: number; levels: BookLevel[] | null }
export type PMOrder = {
  id: number; account: number; time: string; slug: string; conditionId: string; token: string; outcome: number; outcomeName: string
  question: string; side: 'buy' | 'sell'; reqShares?: number; reqAmount?: number; limit?: number; source: string
  status: 'filled' | 'partial' | 'rejected'; reason?: string; fill: PMFill; bookTime?: string
}
export type PMPosition = {
  conditionId: string; slug: string; question: string; token: string; outcome: number; outcomeName: string
  shares: number; cost: number; end: string; settled: boolean; payout?: number; mark: number | null; markTime?: string
}
export type PMSimAccount = { id: number; name: string; cash: number; params: PMSimParams; note: string; createdAt: string }
export type PMAccountView = {
  account: PMSimAccount
  state: { cash: number; positions: PMPosition[] | null; realized: number; fees: number; volume: number; orders: number }
  equity: number | null; unrealized: number | null; orders: PMOrder[] | null; globalHalt: boolean
}
export type PMOrderReq = {
  account: number; slug: string; conditionId?: string; outcome: number; side: 'buy' | 'sell'
  shares?: number; amount?: number; limit?: number; dryRun?: boolean
}

// ---- v4 P15：Polymarket 未配置时 GET /api/pm 的说明（internal/web/polymarket_builtin.go）----
/**
 * reason：off = polymarket.source 为空，可一键启用；source = 配置的数据源名不存在，一键启用改回内置数据源；
 * proxy = 设为经海外出站代理访问而代理地址无效；pending = 配置刚写入、运行时还在重建。
 * 旧版后端只返回 { configured: false }，其余字段可能缺省。
 */
export type PMSetupState = {
  configured: false
  available?: boolean
  builtin?: string
  defaultSeries?: string[]
  source?: string
  proxy?: boolean
  proxySet?: boolean
  reason?: 'off' | 'source' | 'proxy' | 'pending'
}
