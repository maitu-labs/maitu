// 各领域共用的基础类型：指标序列、可空数字、样本是否充足。

export type Coverage = {
  metric: string
  source: string
  first: string
  last: string
  count: number
  fetchedAt: string
}

export type SourceOption = {
  name: string
  label: string
}

export type Metric = {
  id: string
  market: string
  name: string
  unit: string
  lagDays: number
  note?: string
  derived?: boolean
  route: string[]
  routeLabels?: string[]
  availableSources?: SourceOption[]
  behindTradingDays?: number
  coverage: Coverage[] | null
  first: string
  last: string
  days: number
  sources: { source: string; label: string; first: string; last: string; days: number; priority?: number }[]
}

export type Point = { date: string; value: number }
export type Series = { metric: string; source: string; sourceLabel?: string; points: Point[] }

export type Num = number | null
/** 统计类接口的样本标志（方案 11.4）：后端明确返回 sufficient:false 时 reason 是白话原因（含当前与需要的数量）。 */
export type Sufficiency = { sufficient?: boolean; reason?: string }
