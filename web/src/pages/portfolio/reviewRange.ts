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
  // 上期末本身可能缺失，此时 baseDate 会退到更早一天。末尾也可能缺失，不能只查到曲线末日。
  const since = first < 0 ? start : baseDate
  const gaps = view.replayMissingDays?.filter(d => d >= since && d < view.cutoff)
  const calendarIssue = view.replayCalendarUnavailable ? '暂时无法核对交易日历。'
    : gaps?.length ? `回放缺少 ${gaps.join('、')} 的沪深300 收盘点位。` : ''
  const split = calendarIssue ? { reason: calendarIssue } : splitExcess(view, curve, bench, base, ret, benchRet)
  return { range, base, baseDate, from, curve, bench, ret, benchRet, excess, split, empty: first < 0, calendarIssue }
}

type Split = { reason: string } | { weighted: number; position: number; other: number }

// 与上方收益共用同一段回放。上期末在 curve[0]，只有开户以来或区间内开户才可能没有这个起点。
function splitExcess(view: SimView, curve: NonNullable<SimView['state']['curve']>, bench: number[],
  base: number, ret: number | null, benchRet: number | null): Split {
  if (curve.length < 2) return { reason: '至少需要两个收盘日才能按前一天的仓位计算。' }
  if (benchRet == null || !Number.isFinite(benchRet) || bench.some(b => !Number.isFinite(b) || b <= 0)) {
    return { reason: '区间内缺少对应交易日的沪深300 收盘点位。' }
  }
  const last = curve[curve.length - 1]
  if (!view.replayVersion || last.date !== view.state.asOf || Math.abs(last.equity - view.state.equity) >= .005 ||
      ret == null || !Number.isFinite(ret) || curve.some((p, i) => !Number.isFinite(p.equity) || p.equity <= 0 ||
        !p.date || (i > 0 && p.date <= curve[i - 1].date))) {
    return { reason: '账户净资产或回放日期不完整，无法核对区间收益。' }
  }
  if (curve[0].equity !== base) return { reason: '开户首日收盘净资产与开户资金不同，缺少共同起点。' }
  let value = 1
  for (let i = 1; i < curve.length; i++) {
    const { cash, equity } = curve[i - 1]
    if (!Number.isFinite(cash) || cash < 0 || cash > equity) {
      return { reason: `${curve[i - 1].date} 的现金或仓位异常，无法计算同仓位收益。` }
    }
    value *= 1 + (1 - cash / equity) * (bench[i] / bench[i - 1] - 1)
  }
  if (!Number.isFinite(value)) return { reason: '沪深300 收盘点位异常，无法计算同仓位收益。' }
  const weighted = value - 1
  return { weighted, position: weighted - benchRet, other: ret - weighted }
}

// 与页面金额的显示精度一致，先逐只四舍五入到分，保留未分摊的差额。
const amount = new Intl.NumberFormat('en-US', { useGrouping: false, maximumFractionDigits: 2 })
const cents = (value: number) => Math.round(Number(amount.format(value)) * 100)
export function attributionDifference(items: SimAttribution['items'], pnl: number) {
  return (cents(pnl) - items.reduce((sum, row) => sum + cents(row.realized + row.unrealized), 0)) / 100
}
