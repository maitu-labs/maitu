import type { CustomSignalMark } from '../../../api/types'

export function customMark(m: CustomSignalMark, buy: string, sell: string, neutral: string) {
  const style = {
    buy: { label: '买', symbol: 'triangle', color: buy, offset: 11 },
    sell: { label: '卖', symbol: 'path://M0,0 L10,0 L5,10 Z', color: sell, offset: -11 },
    cancel: { label: '撤单', symbol: 'circle', color: neutral, offset: -11 },
  }[m.side]
  return {
    coord: [m.date, m.price],
    symbol: style.symbol,
    symbolSize: 10,
    symbolOffset: [0, style.offset],
    itemStyle: { color: style.color },
    name: `${m.date}${m.signalDate && m.signalDate !== m.date ? `（信号 ${m.signalDate}）` : ''} ${style.label} · ${m.reason}`,
  }
}

type Value = number | null | undefined

export type MonthlyReturn = { year: string; months: (number | null)[]; total: number | null }
export type TradeObservation = { holdDays: number; ret: number; open?: boolean }

function nonnegative(value: Value): value is number {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0
}

export function returnBetween(start: Value, end: Value) {
  return nonnegative(start) && start > 0 && nonnegative(end) ? end / start - 1 : null
}

export function monthlyReturns(dates: readonly string[], equity: readonly Value[]): MonthlyReturn[] {
  const rows: MonthlyReturn[] = []
  let prior: Value
  let yearBase: Value
  let monthBase: Value
  let activeMonth = ''
  let row: MonthlyReturn | undefined
  for (const [i, date] of dates.entries()) {
    const value = equity[i]
    if (!nonnegative(value)) continue
    const year = date.slice(0, 4)
    const month = date.slice(0, 7)
    const column = Number(date.slice(5, 7)) - 1
    if (!(column >= 0 && column < 12)) continue
    if (row?.year !== year) {
      row = { year, months: Array<number | null>(12).fill(null), total: null }
      rows.push(row)
      yearBase = prior ?? value
    }
    if (activeMonth !== month) {
      activeMonth = month
      monthBase = prior ?? value
    }
    row.months[column] = returnBetween(monthBase, value)
    row.total = returnBetween(yearBase, value)
    prior = value
  }
  return rows.reverse()
}

export function rollingReturns(equity: readonly Value[], benchmark: readonly Value[], sessions = 250) {
  return equity.map((value, i) => {
    const strategy = returnBetween(equity[i - sessions], value)
    const base = returnBetween(benchmark[i - sessions], benchmark[i])
    return { strategy, base, excess: strategy === null || base === null ? null : strategy - base }
  })
}

export function relativeEquity(equity: readonly Value[], benchmark: readonly Value[]) {
  return equity.map((value, i) => {
    const ret = returnBetween(benchmark[i], value)
    return ret === null ? null : ret + 1
  })
}

export function drawdownSeries(equity: readonly Value[]) {
  let peak = 0
  return equity.map((value) => {
    if (!nonnegative(value)) return null
    peak = Math.max(peak, value)
    return returnBetween(peak, value)
  })
}

const thresholds = [-20, -10, -5, 0, 5, 10, 20]
const bucketLabels = ['< -20%', '-20%～-10%', '-10%～-5%', '-5%～0%', '0%～5%', '5%～10%', '10%～20%', '≥ 20%']

export function tradeDistribution(trades: readonly TradeObservation[]) {
  const buckets = bucketLabels.map((label, i) => ({ label, count: 0, negative: i < 4 }))
  const points: [number, number][] = []
  for (const trade of trades) {
    if (trade.open || !Number.isFinite(trade.ret) || !nonnegative(trade.holdDays)) continue
    const percent = trade.ret * 100
    const firstHigher = thresholds.findIndex(threshold => percent < threshold)
    buckets[firstHigher < 0 ? thresholds.length : firstHigher].count++
    points.push([trade.holdDays, percent])
  }
  return { buckets, points }
}
