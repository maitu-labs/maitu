// 美股；MarketOverview 由美股和加密共用。

/** GET /api/securities/us/{code}：美股（方案 M1 / U2）。没装插件时 state 为 plugin_missing、available 为 false，不含任何价格字段；
 * 装了插件时 state 为 ready，带名称、报价（取不到时为 quoteError，不给 0）与数据角标。 */
export type USSecurityStatus = {
  kind: 'us'; code: string; market: string; state: 'plugin_missing' | 'ready' | string; available: boolean; title?: string; message?: string
  rules: { name: string; currency: string; symbol?: string; tz: string; session: string; lotSize: number; priceLimit: boolean; sameDaySell: boolean; notes?: string[] }
  today: USSessionToday
  /** 下一个休市日或提前收盘日（普通周末不算）。 */
  nextSpecialDay?: USSessionToday
  /** 今天不开市时：下一个开市日。 */
  nextOpenDay?: USSessionToday
  source?: string; security?: USSecurityInfo; watched?: boolean; quote?: USQuote; quoteError?: string; pollHintSec?: number; badge?: USBadge
  /** 插件自己的数据授权说明、最近一次同步的问题、插件规则与宿主不一致之处（页面“数据”一栏显示）。 */
  dataLicense?: string; syncError?: string; metaDiffs?: string[]
}
export type USSessionToday = { date: string; open: boolean; earlyClose?: string; reason?: string; openAt?: string; closeAt?: string; trading?: boolean }
export type USSecurityInfo = { code: string; name: string; nameEn: string; type?: string; exchange?: string }
/** 美股报价（推流事件 us_quote 与接口共用）：ts 为成交时间 Unix 毫秒，date 为美东日期；session=closed 时是最近一次常规时段的价格。 */
export type USQuote = {
  symbol: string; price: number; prevClose?: number; change: number; pct: number; open?: number; high?: number; low?: number; volume?: number
  ts: number; date: string; delayed: boolean; delaySec?: number; session?: string; source?: string
}
export type USBadge = { kind: 'license' | 'delayed'; text: string; title: string }
/** GET /api/us/status：installed=false 时前端隐藏全部美股入口。 */
export type USStatus = { installed: boolean; source?: string; dataLicense?: string; lastSync?: string; syncError?: string; metaDiffs?: string[]; today?: USSessionToday; nextSpecialDay?: USSessionToday; nextOpenDay?: USSessionToday }
/** 美股日 K：日期为美东当地日期，价格按拆股前复权。 */
export type USDaily = { code: string; dates: string[]; open: number[]; high: number[]; low: number[]; close: number[]; volume: number[]; adjusted: string; splits?: { date: string; ratio: number; estimated?: boolean }[]; note?: string }
export type USIntradayBar = { t: number; o: number; h: number; l: number; c: number; v: number }
export type USIntraday = { code: string; period: string; bars: USIntradayBar[]; sessions: { open: number; close: number }[]; trading: boolean; /** 本地额度排队，按此间隔重试。 */ retryAfterSec?: number; /** 刚收盘（15 分钟内），最后一分钟可能还没补齐。 */ settling?: boolean; date: string }
export type USHit = USSecurityInfo & { kind: 'us' }
export type USWatchItem = { kind: 'us'; code: string; name: string; nameEn: string; type?: string; addedAt: string }
export type USOvernightItem = { code: string; name: string; type?: string; close: number; prevClose: number; pct: number; date: string }
export type USOvernight = { show: boolean; installed: boolean; date?: string; closeAt?: string; dataLicense?: string; dataNote?: string; error?: string; groups?: { key: string; label: string; items: USOvernightItem[] }[] }

// ---- v8-G2：美股估值快照、美股与加密“概况” ----

/** GET /api/securities/us/{code}/valuation。available=false 时报价头整条不出现；缺的字段为 null。 */
export interface USValuation {
  code: string
  available: boolean
  /** 金额单位见 currency */
  marketCap?: number | null
  /** 市值币种（清单里这只证券的币种，us-market 都是 USD） */
  currency?: string
  /** 正数；亏损时为 null 且 loss=true */
  peTtm?: number | null
  loss?: boolean
  pb?: number | null
  /** 百分数（0.33 表示 0.33%），不再乘 100 */
  dividendYieldPct?: number | null
  /** 插件给的数据日期（美东） */
  asOf?: string
  source?: string
  /** 宿主取数时间（Unix 毫秒） */
  fetchedAt?: number
  /** 插件这次取不到，返回的是上次取到的 */
  stale?: boolean
}

/** GET …/overview：百分数与报价的 pct 同口径（3.2 表示 3.2%）；算不出的为 null。日期是交易所口径（美股美东、加密 UTC）。 */
export interface MarketOverview {
  bars: number
  firstDate: string
  asOf: string
  last: number | null
  chg5: number | null
  chg20: number | null
  chg60: number | null
  yearFrom?: string
  chg1y: number | null
  high52: number | null
  high52Date?: string
  low52: number | null
  low52Date?: string
  rangePos: number | null
  fromHigh: number | null
  maxDrawdown: number | null
  maxDrawdownFrom?: string
  maxDrawdownTo?: string
  note?: string
  venue?: string
}

// v8-G3：美股财报日（GET /api/us/earnings/{code}，文案由服务端算，见 internal/web/us_earnings.go）。
export type USEarningsDay = {
  /** 美东日期 */
  date: string
  dateEnd?: string
  timing: 'bmo' | 'amc' | ''
  /** null：插件没说，按“日期待确认” */
  estimated: boolean | null
  /** 距美东今天的日历日（预估区间已开始时为 0） */
  daysUntil: number
  /** 预估区间已开始、还没结束：财报随时可能出 */
  inWindow?: boolean
  etLabel: string
  bjLabel?: string
  source?: string
  fetchedAt?: string
}
export type USEarnings = {
  code: string
  /** ok | none（ETF、指数，本来就没有）| pending | failed | unsupported（插件不再提供，下面是以前取到的）| ''（从没同步过） */
  status: '' | 'ok' | 'none' | 'pending' | 'failed' | 'unsupported'
  next?: USEarningsDay
  /** 报价头那一格（14 天以内，或取不到时的一行）；没有时那一格不出现 */
  badge?: string
  tip?: string
  failed?: boolean
  /** 风险地图下面的一行提示（7 天以内） */
  riskNote?: string
  /** 从没同步过，服务端已在后台补取 */
  ensuring?: boolean
  /** 上次成功（ok 或 none）的时间，RFC3339 UTC */
  lastOkAt?: string
  /** 这一轮连续失败从什么时候开始，RFC3339 UTC */
  failedSince?: string
  /** 失败原因（白话） */
  reason?: string
}

// v8-G3b：美股个股资讯（腾讯按名称匹配、宿主过滤）与季度财务（东财，第一行是 Yahoo 一致预期），见 internal/web/us_research.go。
export type USNewsItem = { id: string; title: string; url?: string; source?: string; publishedAt: number; lead?: boolean }
export type USNewsResp = {
  code: string
  /** false：资讯页签不出现（没装插件、插件 0.1.1、指数或 ETF、没有中文名、过滤后一条不剩、取不到）。 */
  available: boolean
  items: USNewsItem[]
  /** 按名称过滤掉的条数。 */
  dropped?: number
  /** 匹配用的中文简称。 */
  name?: string
  source?: string
  fetchedAt?: number
  /** 插件上游慢（已在后台继续取）：几秒后再问一次。 */
  retryAfterSec?: number
}
export type USFetchState = { status: 'ok' | 'none' | 'pending' | 'failed' | 'unsupported'; reason?: string; failedSince?: string; lastOkAt?: string; checkedAt?: string }
export type USEstimate = {
  period?: string
  epsEstimate: number | null
  revenueEstimate: number | null
  /** EPS 与营收预期的币种（BABA 是 CNY）。 */
  currency?: string
  ratings?: { strongBuy: number | null; buy: number | null; hold: number | null; sell: number | null; strongSell: number | null } | null
  targetMean: number | null
  targetHigh: number | null
  targetLow: number | null
  /** 目标价的币种（BABA 是 USD，与 currency 不同）。 */
  targetCurrency?: string
  asOf?: string
  source?: string
  fetchedAt?: string
}
/** 一个单季。金额是金额本身（按 currency）；同比、ROE、毛利率是百分数（11.7 表示 11.7%），单季 ROE 不年化。 */
export type USFinQuarter = {
  periodEnd: string
  revenue: number | null
  revenueYoY: number | null
  netIncome: number | null
  netIncomeYoY: number | null
  eps: number | null
  roe: number | null
  grossMargin: number | null
  currency?: string
}
export type USFinancialsResp = {
  code: string
  /** false：财务页签不出现（没有一致预期，单季也不足 2 期）。 */
  available: boolean
  estimate?: USEstimate | null
  quarters: USFinQuarter[]
  /** 各期币种一致时给出。 */
  currency?: string
  source?: string
  /** 这批数据的取数时间（RFC3339 UTC）。 */
  fetchedAt?: string
  /** 最近一次取失败时给出（页面写原因，照常显示上一次的数据）。 */
  state?: USFetchState
  /** 一致预期按每份 ADS（清单类型是 adr）。 */
  estimateAds?: boolean
  /** 季度表不列 EPS 的原因：adr（东财按普通股，预期按每份 ADS）| currency（财报币种不是 USD）。 */
  epsHidden?: 'adr' | 'currency'
  /** 一致预期确实同步失败（failed）时给出；没有分析师覆盖、没同步过、还在取时不给。 */
  estimateState?: { kind: 'failed' | 'unsupported'; since?: string; lastOk?: string; reason?: string }
  /** 季度财务或一致预期还没有结果、正在取。 */
  pending?: boolean
  /** 季度财务该取了：停留后带 ensure=1 再问，服务端在后台取。 */
  needsFetch?: boolean
}
