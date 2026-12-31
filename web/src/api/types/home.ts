// 首页今日。
import type { AIInsight } from './ai.ts'
import type { MarketCloud } from './cloud.ts'
import type { DataHealth, MarketStatus } from './data.ts'
import type { NewsItem } from './news.ts'
import type { TdxUnusualResp } from './stock.ts'
import type { StrategyItem } from './strategy.ts'
import type { Overview } from './valuation.ts'

// V8 首页“今日”（方案第 7 节）。金额单位元，涨跌幅为小数。sufficient=false 时 reason 写清缺什么，不用 0 冒充。
export type HomeIndexQuote = { code: string; name: string; price: number; preClose: number; pct: number; amount: number; time: string; spark: number[] }
export type HomeBreadth = {
  total: number; up: number; flat: number; down: number; halted: number
  limitUp: number; limitDown: number; broken: number; amountSH: number; amountSZ: number; amountBJ: number
}
export type HomeRanks = Record<'rise' | 'fall', { code: string; name: string; price: number; value: number }[]>
export type HomeAmount = { today: number; sh: number; sz: number; bj: number; comparable: boolean; prevSame?: number; prevTotal?: number; prevDay?: string; /** 成交额所属的交易日（盘前、休市日是上一交易日）。 */ dataDay?: string }
export type HomeMarket = {
  phase: MarketStatus
  indices: HomeIndexQuote[]; indicesAsOf: string; indicesError: string
  sufficient: boolean; reason?: string; detail?: string; scanning?: boolean; stale?: boolean; staleReason?: string
  restored?: boolean; scanFailed?: boolean; snapshotLabel?: string; ranks?: HomeRanks
  /** 开盘前：下面是上一交易日收盘的数据。 */
  note?: string
  breadth?: HomeBreadth; amount?: HomeAmount; asOf?: string; day?: string; pages?: number
}
export type HomeBreadthEvent = { breadth: HomeBreadth; amount: HomeAmount; ranks: HomeRanks; asOf: string; day: string; pages: number }
export type HomeIndicesEvent = { indices: HomeIndexQuote[]; asOf: string; error: string }
export type HeatStock = { code: string; name: string; pct: number; price: number; amount: number; mine: boolean }
export type HeatGroup = { code: string; name: string; pct: number; amount: number; count: number; mine: number; estimated: boolean; stocks: HeatStock[] }
export type IndustryHeat = {
  available: boolean; reason?: string; fix?: string; mineOnly: boolean; scanning?: boolean
  groups: HeatGroup[]; asOf?: string; day?: string; boardsLive?: boolean
}
export type MyDayReasonKind = 'move' | 'alert' | 'unusual' | 'news' | 'ma' | 'volume' | 'event'
export type MyDayReason = { kind: MyDayReasonKind; tone: '' | 'up' | 'down' | 'warn' | 'bad' | 'info'; text: string; detail?: string; sev: number; time?: string; href?: string }
export type MyDayRow = {
  kind: 'stock' | 'fund'; code: string; name: string; group: 'hold' | 'watch'
  price: number | null; preClose: number | null; pct: number | null; quoteTime?: string
  /** v7 H1：报价待核等说明；有说明时 price 为空，持仓市值按本地收盘估。 */
  quoteNote?: string
  daily?: boolean; waiting?: boolean
  /** 报价那一天没有成交：price 是前一次收盘，涨跌写“无成交”。 */
  noTrade?: boolean
  qty?: number; value?: number | null; dayPnL?: number | null; sev: number; reasons: MyDayReason[]
  /** 今天“有情况”（零星大单异动不算）；旧接口没有该字段时按“有原因”判断。 */
  flagged?: boolean
}
export type MyDayHoldings = {
  available: boolean; count: number; accounts: number; pending?: boolean; waiting?: number; cash?: number | null
  value: number | null; dayPnL: number | null; dayPnLPct: number | null; equity: number | null; stockWeight: number | null; note?: string
}
/** 等主人处理的调仓提案（全部模拟账户，最新的在前）；清单点开预览时再取。 */
export type MyDayProposal = { id: number; accountId: number; accountName: string; strategy: string; signalDate: string; orders: number }
export type MyDay = {
  asOf: string; counts: Partial<Record<'mine' | 'hold' | 'watch' | 'flagged', number>>
  rows: MyDayRow[]; holdings: MyDayHoldings
  sources: Partial<Record<'unusual' | 'quotes' | 'proposals', { available: boolean; reason?: string }>>
  proposals?: MyDayProposal[]
}
export type MyDaySpeed = { at: string; from: string; five?: number; thirty?: number }
export type MyDayQuote = { kind: string; code: string; price: number; preClose: number; pct?: number; time: string; noTrade?: boolean; quoteNote?: string; close?: number; daily?: boolean; waiting?: boolean; speed?: MyDaySpeed }
export type WatchworthyItem = {
  code: string; name: string; price: number | null; pct: number | null; preset: string; presetLabel: string; newEntry: boolean; rank: number; tradeDate: string
  track: { excessCAGR: number; cagr: number; maxDD: number; from: string; to: string; updating?: boolean; rebalances: number; liveAvailable?: boolean; liveNote?: string; liveN: number; liveExcess: number | null }
}
export type Watchworthy = { sufficient: boolean; updating?: boolean; reason?: string; items: WatchworthyItem[]; skipped: { preset: string; label: string; reason: string }[]; minSamples: number }

// ---- v4 P8：首页（GET /api/home/bundle 首屏一次取齐；市场带成交额兜底与“我的今天”每行一句原因）----
/** 成交额：prevSource=daily 表示上一交易日全天来自本地日线（还没有分钟曲线）；final 表示这一轮扫描在收盘之后。 */
/** prevFilling（v9 L13-C）：上一交易日的全市场日线还没补齐，不给上一交易日成交额，也不写放量缩量。 */
export type HomeAmountV4 = HomeAmount & { prevSource?: 'daily'; final?: boolean; prevFilling?: boolean }
/** summary：规则合成的一句原因（最要紧的原因 + 同行业涨跌 + 其余原因），没有情况时为空。 */
export type MyDayRowV4 = MyDayRow & { summary?: string }
type OvernightMove = { change: number; source: string; last: number }
export type OvernightRow = {
  kind: 'stock' | 'fund'; code: string; name: string; count: number; test: number; start?: string; end?: string
  status: 'stable' | 'unstable' | 'few'; gap: number; normal: number; day: number; baseMae: number; groupMae: number
  missingBar: number; missingOpen: number
  recent?: { date: string; prev: number; open: number; mult: number; gap: number; day: number }[]
}
export type OvernightComparison = { group: 'hold' | 'watch'; hold: number; watch: number; page: number; rows?: OvernightRow[] }
export type OvernightContext = {
  from: string; cutoff: string; open: string; base?: string; sessions?: string[]
  ndx?: OvernightMove; mismatch?: string; vix?: OvernightMove; us10y?: OvernightMove
  news?: { id: string; ts: number; title: string }[]
}

/** 与单独接口同一路径；失败时只有 error 与 status，前端对这一项回落单独请求。 */
export type HomeBundleItem<T> = { path?: string; data?: T; error?: string; status?: number }
export type HomeBundle = {
  at: string
  items: Partial<{
    status: HomeBundleItem<MarketStatus>
    market: HomeBundleItem<HomeMarket>
    myday: HomeBundleItem<MyDay>
    overview: HomeBundleItem<Overview>
    strategy: HomeBundleItem<StrategyItem>
    health: HomeBundleItem<DataHealth>
    cloud: HomeBundleItem<MarketCloud>
    brief: HomeBundleItem<AIInsight>
    // ?part=lower：第三行
    unusual: HomeBundleItem<TdxUnusualResp>
    watchworthy: HomeBundleItem<Watchworthy>
    news: HomeBundleItem<NewsItem[]>
    situations: HomeBundleItem<Situations>
  }>
}

// ---- T2：专题数据集（涨停池、异动原因；首个提供方是同花顺金融数据插件）----
/**
 * GET /api/home/situations：今天哪些股票有情况。available=false 时其余字段缺省，首页照旧显示“盘中异动”卡片。
 * reason（涨停原因）、anomaly（异动原因）、boardText（几天几板）是第三方文本，只能纯文本渲染。
 * attribution 是署名，由后端给出；摘要里缺省的项表示没有这类数据（未授权或没同步），不是 0。
 */
export type SituationTag = { kind: 'up' | 'break' | 'down' | 'unusual'; text: string; time?: string }
export type SituationItem = {
  code: string
  name: string
  mine?: boolean
  kind: SituationTag['kind']
  tags: SituationTag[]
  boardText?: string
  boardCount?: number
  sealAmount?: number
  /** 封单峰值（元），数据源给了才有。 */
  maxSealAmount?: number
  /** ST、未开板新股：只在为真时给出。 */
  st?: boolean
  isNew?: boolean
  changePct?: number
  reason?: string
  anomaly?: string
  unusual?: string
  dir?: number
}
export type Situations = {
  available: boolean
  /** 有专题数据插件、但还没同步过：稍后再取一次（这时什么都不显示）。 */
  pending?: boolean
  day?: string
  today?: boolean
  asOf?: string
  summary?: {
    limitUp?: number; limitBreak?: number; limitDown?: number; maxBoard?: number; unusual?: number
    /** 封板率与各档晋级率（0–1），缺的项表示数据源没给，不是 0。 */
    sealRate?: number; promotion2?: number; promotion3?: number; promotion4?: number; promotion5Plus?: number
  }
  mineCount?: number
  total?: number
  items: SituationItem[]
  attribution?: string
  /** 最近一次更新没取到：显示的是数据时间那一刻的结果 */
  lagging?: boolean
}
/** GET /api/securities/stock/{code}/situations：个股近 30 天上过的池子与异动原因（第三方文本）。 */
export type StockSituations = {
  available: boolean
  code?: string
  pools: { date: string; kind: 'up' | 'break' | 'down'; text: string; boardText?: string; sealAmount?: number; reason?: string }[]
  anomalies: { date: string; code: string; time?: string; tag?: string; name?: string; reason: string }[]
  attribution?: string
  /** 后台正在补取近 30 天的异动原因：过几秒再取一次 */
  pending?: boolean
}

// v8-G6：首页“我的”里有情况的美股自选和加密关注（只读，见 internal/web/home_global.go）。
export type HomeGlobalReason = { market?: 'spot'; venue?: string; kind: 'alert' | 'earnings' | 'signal' | 'move'; tone: string; text: string; detail?: string; sev: number }
export type HomeGlobalRow = {
  kind: 'us' | 'crypto'
  code: string
  name?: string
  /** 美股证券类型：index 的点数前不写 $。 */
  type?: string
  /** 拿不到价格时没有这两项；pct 是百分数（−6.2 表示 −6.2%）。 */
  price?: number
  pct?: number
  /** 价格的口径：“盘中”“美东 12-21 收盘”“24 小时”。 */
  priceLabel?: string
  priceTip?: string
  /** 加密信号来自哪个交易所。 */
  venue?: string
  /** 已按“告警 > 财报 > 过热或冰点 > 大涨跌”排好。 */
  reasons: HomeGlobalReason[]
}
export type HomeGlobal = {
  asOf: string
  us: HomeGlobalRow[]
  crypto: HomeGlobalRow[]
}
