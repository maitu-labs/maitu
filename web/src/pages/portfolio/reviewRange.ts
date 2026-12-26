import type { SimAttribution, SimView } from '../../api/types/sim.ts'

export const REVIEW_RANGES = { week: '本周', month: '本月', all: '开户以来' }
export type ReviewRange = keyof typeof REVIEW_RANGES

// cutoff 是服务器按北京时间给出的撮合截止日（不含）。周一尚无本周收盘时不借用上周收益。
function rangeStart(today: string, range: ReviewRange) {
  if (range === 'all') return ''
  if (range === 'month') return today.slice(0, 8) + '01'
  const date = new Date(today + 'T00:00:00Z')
  date.setUTCDate(date.getUTCDate() - (date.getUTCDay() + 6) % 7)
  return date.toISOString().slice(0, 10)
}

export function reviewPeriod(view: SimView, range: ReviewRange) {
  const start = rangeStart(view.cutoff, range)
  const history = view.state.curve ?? []
  const first = history.findIndex(p => p.date >= start)
  const i = first < 0 ? history.length : Math.max(0, first - 1)
  const curve = history.slice(i)
  const bench = (view.bench ?? []).slice(i)
  const base = first > 0 ? history[i].equity : view.account.cash
  const baseDate = first > 0 ? history[i].date : ''
  const from = start && first >= 0 ? history[first].date : ''
  const ret = curve.length && base > 0 ? view.state.equity / base - 1 : null
  const last = bench[bench.length - 1]
  const benchRet = curve.length > 1 && curve.length === bench.length && bench[0] > 0 && last > 0 ? last / bench[0] - 1 : null
  const excess = ret != null && benchRet != null ? ret - benchRet : null
  return { range, base, baseDate, from, curve, bench, ret, benchRet, excess, empty: first < 0 }
}

// 与页面金额的显示精度一致，先逐只四舍五入到分，保留未分摊的差额。
const amount = new Intl.NumberFormat('en-US', { useGrouping: false, maximumFractionDigits: 2 })
const cents = (value: number) => Math.round(Number(amount.format(value)) * 100)
export function attributionDifference(items: SimAttribution['items'], pnl: number) {
  return (cents(pnl) - items.reduce((sum, row) => sum + cents(row.realized + row.unrealized), 0)) / 100
}
