// 温度计打分、估值雷达、市场广度。
import type { Num, Sufficiency } from './common.ts'
import type { CoreInput, DataBlocked } from './data.ts'

export type DayScore = {
  date: string
  close: Num
  erp: Num
  v: Num
  tier: '' | 'cheap' | 'fair' | 'expensive'
  heat: Num
  leverage: Num
  breadth: Num
  rsiD: Num
  rsiW: Num
  rMix: Num
  t: [Num, Num, Num, Num]
  tBase: Num
  tPct: Num
  tS: Num
  nLow: number
  nHigh: number
  degraded: boolean
}

export type ValuationMode = 'erp' | 'pe' | 'blend' | 'neutral'

export type Params = {
  cheapBelow: number
  expensiveAbove: number
  extreme: number
  weights: [number, number, number, number]
  valuationMode?: ValuationMode
  [k: string]: unknown
}

export type SignalEvent = {
  date: string
  type: 'ARMED_BOTTOM' | 'ARMED_TOP' | 'BUY_DIP' | 'SELL_PEAK' | 'DISARMED' | 'VALUATION_TIER_CHANGE' | 'DATA_DEGRADED' | string
  reason: string
  observe: boolean
  close: Num
  tS: Num
  v: Num
  tier: string
}

export type SignalsResp = { paramsVersion: string; events: SignalEvent[]; phase: string; phaseDate: string }

export type SignalParams = Record<string, number>
export type FullParams = Record<string, unknown> & { signal: SignalParams; weights: number[]; valuationMode?: ValuationMode }

export type ERPHistory = {
  code: string; name: string; dates: string[]; erp: Num[]; pe: Num[]; bondY10: Num[]; close: Num[]
  latestDate: string; latest: Num; mean: Num; plus1Std: Num; plus2Std: Num; minus1Std: Num; minus2Std: Num
  percentiles: Record<'3y' | '5y' | '10y' | 'all', Num>
}

export type ParamSet = { version: string; name: string; active: boolean; createdAt: string; params: FullParams }
export type ParamsResp = { sets: ParamSet[]; defaults: FullParams; defaultsVersion: string }
export type RadarRow = {
  code: string; name: string; style: string; isTR?: boolean; date: string; close: number
  pe: Num; peDate?: string; peDegraded?: boolean; erp: Num; pePct5Y: Num; pePct10Y: Num; ret20d: Num; ret60d: Num; ret250d: Num; ma200Dist: Num; tier: string; error?: string
}
export type RadarResp = Sufficiency & { asOf: string; /** 点位应到的交易日（日历查不到时没有）。 */ expected?: string; stale: boolean; bondY10: Num; bondDate?: string; trSpread1y?: Num; trSpread5y?: Num; items: RadarRow[] }

export type Overview = {
  market: string
  index: string
  paramsVersion: string
  paramsName?: string
  params: Params
  raw?: { pe?: number | null; peDate?: string; peDegraded?: boolean; bondY10?: number | null; bondDate?: string }
  /** 估值档未知时为 null（后端不再按“合理”档冒充 50%），原因见 positionBlocked。 */
  position?: { tier: string; base: number; overlay: number; weight: number; lastSignal?: string; rule?: '' | 'valuation'; ruleLabel?: string } | null
  positionBlocked?: DataBlocked
  /** 最新交易日温度为空时缺了什么（V3）。 */
  temperatureBlocked?: DataBlocked
  /** V3：打分输入完整性（收盘价、PE、国债、成交额、流通市值、两融、广度）。 */
  inputs?: CoreInput[]
  last?: DayScore
  prev?: DayScore
  recent?: { date: string; close: Num; tS: Num; v: Num; erp?: Num }[]
  phase?: string
  recentEvents?: SignalEvent[] | null
}
export type ModelHealth = { status: 'green' | 'yellow' | 'red' | 'insufficient'; message: string; generatedAt: string; sufficient?: boolean; reason?: string; periods: { key: string; label: string; from: string; to: string; thermometer: number; layered: number; valuation: number; hold: number; ma200: number; excessValuation: number; excessHold: number; excessMA200: number; maxDDDiff: number; sharpeDiff: number }[] }

export type ScoreSeries = {
  paramsVersion: string
  dates: string[]
  tiers: string[]
  series: Record<'close' | 'v' | 'tS' | 't1' | 't2' | 't3' | 't4', Num[]>
  thresholds: { cheap: number; expensive: number; extreme: number }
}

export type MarketBreadth = Sufficiency & {
  asOf: string; stockCount: number; comparedCount: number; listedCount?: number
  distribution: { key: string; count: number }[]
  movingAverage: { period: number; above: number; coverage: number }[]
  themes: { code: string; name: string; date: string; ret1d: Num; ret5d: Num; ret20d: Num; distMa20: Num }[]
}
export type StyleGroup = {
  stale: boolean; behindTradingDays: number
  id: string; title: string; left: { code: string; name: string }; right: { code: string; name: string }; etfPool: string[]
  asOf: string; momentum20: Num; momentum60: Num; percentile: number; samples: number; leader: string
  series: { date: string; value: number }[]
}

// ---- v7-W3：估值雷达条目的对应场内 ETF（GET /api/radar，后端 job.IndexETF 映射，没有映射时省略） ----
export type RadarRowETF = RadarRow & { etf?: string; etfName?: string; watchable?: boolean }
