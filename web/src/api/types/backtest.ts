// 大盘择时回测与稳健性检验。
import type { Num, Sufficiency } from './common.ts'
import type { FullParams, SignalEvent } from './valuation.ts'

export type HStat = { n: number; median: Num; mean: Num; winRate: Num }
export type BtGroup = { source: string; side: number; period: 'all' | 'in' | 'out'; n: number; horizons: HStat[]; maeMedian: Num }
export type BtSignal = SignalEvent & { source: string; side: number; rets: Num[]; mae: Num }
export type BtStrategy = {
  name: string; label: string; totalRet: number; cagr: number; maxDD: number; exposure: number; switches: number; equity: number[]; position?: number[]
  sharpe?: Num; sortino?: Num; calmar?: Num; informationRatio?: Num; turnover?: Num
}
export type RiskFreeMode = 'fixed' | 'bond10y'
export type BtConfig = { from: string; to: string; split: string; horizons: number[]; maeWindow: number; costBps?: number; execLag?: number; riskFree?: RiskFreeMode; cashYield?: 'none' | 'fixed' | 'bond10y'; cashRate?: number; benchmark?: 'price' | 'total_return' }
export type AblationPeriod = {
  thermoRet: number; thermoDD: number; layeredRet: number; layeredDD: number; valRet: number; holdRet: number; buys: number; sells: number
}
export type AblationRow = { key: string; label: string; desc: string; params: FullParams; all: AblationPeriod; in: AblationPeriod; out: AblationPeriod }
export type AblationResp = { from: string; split: string; costBps: number; execLag?: number; rows: AblationRow[]; elapsedMs: number }
export type BtResult = {
  config: BtConfig
  from: string
  to: string
  days: number
  signals: BtSignal[] | null
  groups: BtGroup[] | null
  baseRate: HStat[]
  strategies: BtStrategy[]
  dates: string[]
  close: number[]
  benchmark?: number[]
  benchmarkName?: string
  corrNames: string[] | null
  corr: Num[][] | null
  events: SignalEvent[] | null
}
export type RobustOutcome = {
  buySignals: number; sellSignals: number; few: boolean; error?: string
  strategies: { name: string; totalRet: number; cagr: number; maxDD: number }[]
}
export type RobustResp = {
  paramsVersion: string; ratio: number; from: string; elapsedMs: number
  base: RobustOutcome
  rows: { group: string; label: string; level: number; values: string; skip?: string; outcome?: RobustOutcome }[]
  years: { from: string; to: string; label: string; outcome: RobustOutcome }[]
}
export type BacktestResp = Sufficiency & { paramsVersion: string; activeVersion: string; params: FullParams; elapsedMs: number; result: BtResult }
export type TemperatureLabCandidate = { params: FullParams; version: string; trainSharpe: number; trainReturn: number; outSharpe: number; outReturn: number; outDrawdown: number; stabilityPenalty: number; score: number; windows?: number; equivalentCount?: number; equivalentParams?: FullParams[]; equivalentVersions?: string[] }
export type TemperatureLabResp = { activeVersion: string; activeOutSharpe?: number; activeOutReturn?: number; activeOutDrawdown?: number; count: number; windows?: number; trainMonths?: number; testMonths?: number; stepMonths?: number; lastCompleteTestTo?: string; cancelable: boolean; inertDims?: string[]; candidates: TemperatureLabCandidate[]; heatmap?: { x: number; y: number; value: number; version: string }[]; oosCurve?: { dates: string[]; equity: (number | null)[]; benchmark: (number | null)[]; breaks?: number[] } }

// ---- v4 P12：回测收益拆解（POST /api/backtest 的 breakdown，按策略名）----
export type BtYearReturn = { year: string; ret: number; bench: number | null; days: number; partial: boolean }
export type BtRebalance = { date: string; until: string; from: number; to: number; ret: number; bench: number | null }
export type BtBreakdown = { benchName?: string; years: BtYearReturn[]; rebalances: number; top: BtRebalance[]; worst: BtRebalance | null }
export type BacktestRespWithBreakdown = BacktestResp & { breakdown?: Record<string, BtBreakdown> }
