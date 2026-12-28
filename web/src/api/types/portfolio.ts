// 组合与基金。
import type { Num } from './common.ts'

export type FundComparison = {
  code: string
  name?: string
  date?: string
  firstSeen?: string
  recheckAt?: number
  nav?: number
  close?: number
  gap?: number
}
export type FundInfo = { code: string; name: string; type: string }
export type WatchedFund = FundInfo & { first: string; last: string; count: number; nav: number; accNav: number; addedAt: string }
export type IndustryAttribution = { asOf: string; benchmark: number; benchmarkLabel?: string; portfolio?: number; warning?: string; items: { category: string; portfolioWeight: number; benchmarkWeight: number; portfolioReturn: number; benchmarkReturn: number; benchmarkReturnSource?: string; allocationEffect: number; selectionEffect: number; interactionEffect: number; activeContribution: number }[]; holdings?: { code: string; kind: string; name?: string; weight: number; industry: string; industrySource: string }[] }
export type PortfolioItem = { kind: string; code: string; weight: number; name?: string }
export type PortfolioData = { id: number; name: string; note: string; start: string; items: PortfolioItem[]; updatedAt: string }
export type PfStats = { totalRet: number; cagr: number; vol: number; maxDD: number; sharpe: number | null }
export type PortfolioAnalysis = {
  portfolio: PortfolioData
  elapsedMs: number
  result: {
    from: string; to: string; dates: string[]; nav: number[]; benchNav: number[]; benchGap?: string; drawdown: number[]
    stats: PfStats; bench: PfStats | null; beta: number | null; benchCorr: number | null
    assets: (PfStats & { key: string; label: string; weight: number; endWeight: number; first: string; last: string; stale: boolean; contribution: number })[]
    corrKeys: string[]; corr: (number | null)[][]
    years: { year: string; ret: number; bench: Num; excess: Num }[]
    missing: string[]; note?: string
    rebalance?: string; rebalances?: number; costBps?: number; totalCost?: number; warnings?: string[]
    dca?: { monthly: number; months: number; invested: number; finalValue: number; totalRet: number; benchValue: Num; benchRet: Num } | null
  }
}
export type FrontierPoint = { vol: number; ret: number; sharpe: Num }
export type PortfolioAllocation = FrontierPoint & { method: string; weights: Record<string, number>; riskContribution: Record<string, number> }
export type PortfolioStress = { return: number; maxDrawdown: number; recoveryDays: Num }
export type PortfolioAdvanced = {
  allocation: { from?: string; to?: string; samples: number; assets: { key: string; label: string; weight: number }[]; missing: string[];
    corr: Num[][] | null; allocations: PortfolioAllocation[] | null; cloud: FrontierPoint[] | null; frontier: FrontierPoint[] | null; note?: string }
  stress: { name: string; from: string; to: string; dataFrom?: string; dataTo?: string;
    portfolio: PortfolioStress | null; equal: PortfolioStress | null; benchmark: PortfolioStress | null }[]
}
