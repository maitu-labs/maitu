// A 股看盘：证券、行情、分时、读盘、板块、资金流。
import type { AIInsightFact } from './ai.ts'
import type { Num } from './common.ts'

export type SecurityHit = { held?: boolean; watched?: boolean; code: string; kind: 'stock' | 'fund' | 'ofund'; name: string; type?: string; hasData: boolean; delisted?: boolean }
export type BoardInfo = { code: string; name: string; kind: 'industry' | 'concept'; updatedAt: number }
export type BoardWithCount = BoardInfo & { members: number }

type ValuationBand = { from: string; last: number; pct: number; p20: number; p50: number; p80: number }
export type SecuritySeries = {
  valuation?: Partial<Record<'3y' | '5y' | 'all', { to: string; pe?: ValuationBand; pb?: ValuationBand }>> | null
  kind: string; code: string; name: string; dates: string[]; close: number[]; adjusted: number[]
  nextSession?: string; hasMore?: boolean; needsRefresh?: boolean
  /** 本地交易日历。仅在最近 20 个完整交易日逐根对齐时返回 dates。 */
  sessionWindow?: { asOf: string; tradingDay: boolean; lastComplete: string; dates?: string[] }
  // 扩展字段（只有股票、且回填过时才有），与 dates 对齐
  open?: (number | null)[]; high?: (number | null)[]; low?: (number | null)[]; volume?: (number | null)[]
  peTtm?: (number | null)[]; pb?: (number | null)[]; totalMv?: (number | null)[]; floatMv?: (number | null)[]; extFrom?: string
  /** 成交额（元），与 dates 对齐，没有的日子为 null（v7 K1：K 线悬停信息框用）。 */
  amount?: (number | null)[]
}

export type QuoteLevel = { price: number; vol: number }
export type LiveQuote = {
  kind: string; code: string; name: string
  price: number; preClose: number; open: number; high: number; low: number
  change: number; changePct: number; volume: number; amount: number
  date: string; time: string; exchangeTime?: boolean; trading: boolean; source: string
  bids?: QuoteLevel[]; asks?: QuoteLevel[]
  /** V9b 行情引擎字段：服务端收到快照的 Unix 毫秒、供数状态（live/backup/slow/closed）、序号。旧链路没有。 */
  recvAt?: number; feed?: string; seq?: number
  /** 停牌 */
  halted?: boolean
}
/** V9b /minute：当日分时全量（第 i 个交易分钟，t 为该分钟结束时刻 Unix 秒；vol 为股）。 */
export type MinuteResp = {
  generation?: string
  kind: string; code: string; date: string; preClose: number; seq: number; synthetic: boolean; trading: boolean
  points: { i: number; t: number; label: string; price: number; avg: number; vol: number }[]
}

/** 日 K 双击弹出的历史某一天分时（GET /api/securities/{kind}/{code}/minute-day、/api/crypto/minute-day）。 */
export type MinuteDayResp = {
  market: 'cn' | 'crypto' | 'us'
  kind?: string
  code: string
  /** YYYY-MM-DD：A 股为北京时间交易日，加密为 UTC 日期，美股为美东日期 */
  date: string
  available: boolean
  /** available 为 false 时的白话原因（停牌、非交易日、超出可回溯范围等） */
  reason?: string
  suspended?: boolean
  /** 当天（A 股走“分时”页的实时分时；加密现取不缓存） */
  live?: boolean
  cached?: boolean
  source?: string
  /** cn：A 股 240 个分钟槽；utc24：加密 UTC 日 1440 个分钟槽；us：美股常规时段（见 sessionOpen、slots、tzOffset） */
  session: 'cn' | 'utc24' | 'us'
  /** 美股：常规时段开盘时刻（Unix 秒）、分钟槽数（390，提前收盘日 210）、美东相对 UTC 的偏移（秒） */
  sessionOpen?: number
  slots?: number
  tzOffset?: number
  /** 美股：试了几台扩展行情主站（取到时即命中第几台）；retryable 为 true 时“没取到”可能是暂时的，卡片给“重试”。 */
  attempts?: number
  retryable?: boolean
  /** 价格口径提示（美股这一天之后发生过拆股时） */
  priceNote?: string
  preClose: number
  preCloseNote?: string
  open: number; high: number; low: number; close: number
  change: number; changePct: number; amplitude: number
  ohlcNote?: string
  volume: number
  amount: number
  /** 均价线是否有意义（指数为 false） */
  hasAvg: boolean
  /** shares 股；amount 成交额（元，指数）；base 基础币数量（加密） */
  volKind: 'shares' | 'amount' | 'base'
  points: { i: number; t: number; label: string; price: number; avg: number; vol: number }[]
}
/** V9b /ticks：逐笔成交（lots 为手；id 当日单调递增；focus=false 时 id 只在本次响应内有效）。 */
export type TicksResp = {
  date?: string; generation?: string
  kind: string; code: string; available: boolean; reason?: string; focus?: boolean; last?: number; truncated?: boolean
  ticks: { id: number; time: string; price: number; lots: number; num: number; side: string }[]
}
/** V10 /fundamentals：最近几期财报（百分数口径）与现金分红。 */
export type StockFundamentals = {
  code: string
  reports: { reportDate: string; published: string; roe: Num; profitYoY: Num; revenueYoY: Num; divYieldTtm: Num; debtRatio: Num }[]
  dividends: { exDate: string; cashPerShare: number }[]
}
export type IntradayBar = { t: number; label: string; o: number; h: number; l: number; c: number; v: number }
export type IntradayResp = {
  kind: string; code: string; interval: string; source: string
  offset: number; nextOffset: number; hasMore: boolean; trading: boolean
  bars: IntradayBar[]
}

// T2：通达信资金流（金额单位元；available=false 时只有 reason）。
export type TdxCapitalFlow = {
  available: boolean
  reason?: string
  code: string
  flow?: {
    todayMainIn: number; todayMainOut: number; todayMainNetIn: number
    todayRetailIn: number; todayRetailOut: number; todayRetailNetIn: number
    fiveDayMainBuy: number; fiveDayMainSell: number; fiveDayMainNetIn: number
    fiveDaySuperNet: number; fiveDayLargeNet: number; fiveDayMediumNet: number; fiveDaySmallNet: number
  }
  source: string
  asOf: number
  cached: boolean
}

// T2：通达信盘中异动 / 涨跌排行（desc/value 纯文本；金额价格单位元）。
// V2：异动来自后台采集器的内存缓冲。text 为白话描述，desc/value 为协议原文（悬停显示）；dir 1 偏多 / -1 偏空 / 0 中性；
// mine=与自选或持仓相关。warming=今日列表还在后台定位（elapsedSec 已用秒数）；stale=最近一轮采集失败、数据停在 asOf。
export type TdxUnusualItem = { code: string; name: string; market?: string; time: string; desc: string; value: string; type: number; text?: string; dir?: number; mine?: boolean }
export type TdxUnusualResp = {
  available: boolean; reason?: string; items: TdxUnusualItem[]; source: string; asOf: number; cached: boolean
  warming?: boolean; elapsedSec?: number; stale?: boolean; day?: string; total?: number; mineCount?: number
}
export type TdxTopBoardItem = { code: string; name: string; market: string; price: number; value: number }
export type TdxTopBoardResp = { available: boolean; reason?: string; type: string; items: TdxTopBoardItem[]; source: string; asOf: number; cached: boolean }

// T1：个股板块归属（主行业 + 概念；无数据 industry=null、concepts=[]）。
export type StockBoards = { code: string; industry: { code: string; name: string } | null; concepts: { code: string; name: string }[]; updatedAt: number }

/** K 线读盘（GET /api/securities/{kind}/{code}/readbar）：只用已收盘日 K、前复权；缺数据的字段为 null。 */
export type ReadbarCandle = {
  date: string; open: number | null; high: number | null; low: number | null; close: number; volume: number | null
  direction?: 'bull' | 'bear' | 'flat'
  bodyPct: number | null; upperWickPct: number | null; lowerWickPct: number | null; closePosPct: number | null
  rangeAtr: number | null; rangePct: number | null; changePct: number | null; gapPct: number | null
  prevHigh: number | null; prevLow: number | null; closedAbovePrevHigh: boolean | null; closedBelowPrevLow: boolean | null
  pattern?: string; relVol: number | null; limitUp?: boolean; limitDown?: boolean; oneWord?: boolean
}
export type ReadbarLevel = { price: number; date: string }
export type ReadbarFactor = { key: string; name: string; score: number; max: number; reasons: string[]; missing?: boolean }
export type ReadbarReading = {
  candle: ReadbarCandle
  indicators: {
    emaFast: number | null; emaMid: number | null; emaSlow: number | null; stack?: string; slowSlope?: string
    rsi: number | null; macdHist: number | null; macdHistRising: boolean | null
    diPlus: number | null; diMinus: number | null; adx: number | null; atr: number | null; atrPct: number | null
    htfBias: string; htfClose: number | null; htfEma: number | null; htfWeek?: string
  }
  structure: { bias?: string; event: string; swingHigh: ReadbarLevel | null; swingLow: ReadbarLevel | null; prevSwingHigh: ReadbarLevel | null; prevSwingLow: ReadbarLevel | null }
  regime?: string
  score: { total: number; factors: ReadbarFactor[]; complete: boolean }
  setup: boolean
  recent: { candles: ReadbarCandle[]; bull: number; bear: number; flat: number; unknown: number; changePct: number | null }
  bars: number
}
/** 风险地图参数（设置页可调）。 */
export type RiskSettings = { account: number; riskPct: number; atrMult: number; target1R: number; target2R: number
  /** 美股账户规模（美元）：美股风险地图按它算仓位，与人民币账户分开。 */
  accountUsd: number }
/** 风险地图（只做多；价格为不复权价）。 */
export type RiskMap = {
  entry: number; atr: number; stop: number; risk: number; target1: number; target2: number
  shares: number; riskAmount: number; positionValue: number; positionPct: number; cappedByCash: boolean
  limitUp: number; limitDown: number; stopBelowLimit: boolean; target1AboveLimit: boolean; target2AboveLimit: boolean
  settings: RiskSettings
}
/** 规则结论：可买 / 观望 / 放弃；评分没通过回测时最多观望。 */
export type PlanDecision = { decision: 'LONG' | 'WAIT' | 'SKIP'; label: string; blocks: string[]; missing: string[] }
export type SecurityReadbar = {
  code: string; kind: string; name: string; asOf: string
  /** 市场（CN / US）与价格币种（CNY / USD）。 */
  market?: string; currency?: string
  /** false：不能直接买卖（美股指数），不给风险地图。 */
  tradable?: boolean
  risk: RiskMap | null
  plan: PlanDecision
  /** pending：评分尚未经回测验证；failed：未通过；passed：通过（才会出“可买”）。 */
  scoreStatus: 'pending' | 'failed' | 'passed'
  scoreStatusText: string
  /** 交易时段：今天这根还没收盘，读的是上一交易日。 */
  pending: boolean
  /** 最近一根日 K 明显早于最新交易日（停牌或本地未同步）。 */
  stale: boolean
  reading: ReadbarReading | null
  facts: AIInsightFact[]; notes: string[]
  /** 规则摘要，每个数字带 [F#]。 */
  lines: string[]
}
