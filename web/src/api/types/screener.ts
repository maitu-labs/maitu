// 选股、因子研究。
import type { Num, Sufficiency } from './common.ts'
import type { BoardInfo } from './stock.ts'
import type { MultiFactorSpec } from './strategy.ts'

export type FactorResearchResp = Sufficiency & { asOf: string; from: string; to: string; samples: number; stocks?: number; eligibleMonths?: number; factors: { key: string; label: string; months: number; rankIc: number; ir: number; hitRate?: number; turnover: number; quintiles: number[]; decay: number[]; sampleCount: number }[] }

export type FactorWeights = Record<'value' | 'quality' | 'dividend' | 'growth' | 'momentum' | 'lowVol', number>

export type ScreenerRow = {
  code: string; kind: 'stock' | 'fund'; name: string; date: string; close: number
  ret20: number | null; ret60: number | null; aboveMa200: boolean | null; distMa200: number | null
  peTtm: number | null; pb: number | null; pePct5Y: number | null; pbPct5Y: number | null
  totalMv: number | null; amount: number | null; watched?: boolean
  ret20Fwd?: number | null; ret60Fwd?: number | null; ret120Fwd?: number | null
  roe: Num; divYieldTtm: Num; profitYoY: Num; debtRatio: Num; vol20: Num
  industry?: string; industryCode?: string; industryPePct?: number | null; industryPbPct?: number | null
  compositeScore?: number; factorScores?: FactorWeights
  /** 当日涨跌幅（小数）与换手率（%）；price 是筛选用的不复权价，priceAt 是它的时间，noTrade 表示停牌或当天没有成交。 */
  ret1?: Num; turnover?: Num; price?: number; priceAt?: string; noTrade?: boolean
}
export type ScreenerHorizonStat = {
  days: number; sample: number; avgRet: Num; medianRet: Num; winRate: Num; benchRet: Num; alpha: Num
}
export type ScreenerBacktestSummary = {
  asOf: string; horizons: ScreenerHorizonStat[]
}
export type ScreenerPreset = {
  id: number; name: string; filtersJson: string; createdAt: string
}
export type SectorETFRow = {
  code: string; name: string; category: string; date: string; close: number
  ret5d: Num; ret20d: Num; ret60d: Num; ret250d: Num; distMa200: Num
  temp: number; status: 'cold' | 'cool' | 'warm' | 'hot'
}
export type ScreenerResp = {
  calendarRevision: number
  backtestVersion: string
  backtestWait?: string
  asOf: string; universe: number; total: number; watched?: number; elapsedMs: number; items: ScreenerRow[]
  backtest?: ScreenerBacktestSummary | null
  factorWeights?: FactorWeights
  neutralFactors?: (keyof FactorWeights)[]
  /** 选了但本地一只都没有的上市板块名称。 */
  noDataMarkets?: string[]
  /** 价格条件用的是哪一刻的价：live 实时价（at 为行情时间）、close 收盘价（at 为收盘日）；section 是其余指标的截面日。 */
  pricing?: { basis: 'live' | 'close'; at: string; section: string; noTrade: number }
  fundamentalCoverage: { covered: number; total: number }
  /** V13：估值（市值 / PE / PB）与股息率的覆盖；valuationSource 为当前是否配置了估值数据源。 */
  valuationCoverage?: { covered: number; total: number }
  dividendCoverage?: { covered: number; total: number }
  valuationSource?: boolean
  /** 预备截面：新装时全市场日线还没取完，股票行是先用每只股票最近一年多的日线算的（近 5 年分位、股息率为空）。 */
  prep?: boolean
  /** 预备截面期间，条件、排序或综合排名用到了留空的列时的原因；这时不给名单，不代表没有符合条件的。 */
  historyLacking?: string
  industryCoverage?: number; boardNote?: string
  industry?: BoardInfo; board?: BoardInfo
  /** 按条件去掉的行业 / 概念；noIndustry 是命中的股票里没有行业信息、因此保留的只数。 */
  excluded?: BoardInfo[]; noIndustry?: number
}
// ---- v4 P11：一句话选股与“这组条件过去 3 年回测” ----
/** 一句话选股里出现的行业 / 板块（kind：industry 二级行业、industry_l1 一级、industry_l3 三级、concept 概念）。 */
export type ScreenerNLBoard = { code: string; name: string; kind: string; members: number }
/** POST /api/screener/nl：只生成条件，不执行筛选。filters 的键与选股页查询参数一致（watched 为 "1"）。 */
export type ScreenerNLResp = {
  text: string
  filters: Record<string, string>
  /** 每个条件来自规则还是模型。 */
  sources: Record<string, 'rule' | 'ai'>
  /** 每个条件对应的原话片段（模型给的片段在原话里找不到时为空）。 */
  phrases: Record<string, string>
  /** 模糊说法的取值口径（例如“没怎么跌”按跌幅不超过 5% 理解）。 */
  notes: Record<string, string>
  boards: Record<string, ScreenerNLBoard>
  /** 行业有多个候选时的其他选项（条件片里可以切换）。 */
  alternatives?: ScreenerNLBoard[]
  understood: string
  ignored: { text: string; reason: string }[]
  mode: 'rule' | 'ai'
  model?: string
  /** 有没解析的说法却没交给模型的原因。 */
  fallback?: string
  configured: boolean
}
export type ScreenerConditionBacktest = {
  from: string; to: string; cagr: number; benchCAGR: number; excessCAGR: number; maxDD: number
  rebalances: number; picked: number; eligible: number
  usable: boolean; reason?: string; ranking: string; note: string; warnings?: string[]
  spec: MultiFactorSpec
}
export type ScreenerBacktestJob = {
  completedAt?: string
  id: string
  state: 'queued' | 'running' | 'done' | 'failed'
  /** 排队时前面还有几个任务（含正在跑的）。 */
  position: number
  elapsedMs: number
  estimateSec: number
  /** state=running 时非空：已经轮到这个任务，但还在等别的计算算完，写的是前面在算什么。 */
  queuedBehind?: string
  error?: string
  result?: ScreenerConditionBacktest
}
export type ScreenerBacktestRequest = { filters: Record<string, string>; sort: string; desc: '1' | '0'; factorWeights?: Record<string, number>; replaces?: string; force?: boolean }

// v7-W5 ----
/**
 * 因子研究接口的附加字段：stale 表示这是上一次算好的结果（数据日期 asOf），updating 表示后台正在算最新一期。
 * pending 表示还没有任何结果可给（其余字段没有意义），隔几秒再取；queuedBehind 非空时还在排队，写的是前面在算什么。
 */
export type FactorResearchFreshness = {
  stale?: boolean; updating?: boolean; updateError?: string; computedAt?: string
  pending?: boolean; queuedBehind?: string; waitedSec?: number
}
