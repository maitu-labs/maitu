import { isRotation, MAX_VERSIONS, type DraftVersion } from './draftModel.ts'

type Period = { from: string; to: string; current: number; original: number; benchmark: number }
type Comparison = { reason: string } | { summary: string; periods: Period[] }

function assumptions(v: DraftVersion, base: DraftVersion): string | undefined {
  const a = v.spec, b = base.spec
  if (v.kind !== base.kind || isRotation(a) !== isRotation(b)) return '策略类型不同'
  if (isRotation(a) && isRotation(b)) {
    if (a.universe.join(',') !== b.universe.join(',') || a.safeAsset !== b.safeAsset) return '换了标的池或避险标的'
  } else if (!isRotation(a) && !isRotation(b)) {
    const x = a.target, y = b.target
    if (x.kind !== y.kind || x.code !== y.code || x.venue !== y.venue || x.market !== y.market) return '换了标的'
    if ((a.benchmark || '') !== (b.benchmark || '')) return '换了基准'
    if ((a.execLag ?? 0) !== (b.execLag ?? 0)) return '成交时点不同'
    if (a.initialCash !== b.initialCash || !!a.roundLots !== !!b.roundLots || a.riskFree !== b.riskFree) return '资金、整手或利率假设不同'
  }
  if (a.costBps !== b.costBps) return '交易费用不同'
  if (a.from !== b.from || (a.to || '') !== (b.to || '') || a.split !== b.split) return '回测区间或样本分界不同'
  if ((v.dataTo || '') !== (base.dataTo || '')) return '数据截止日不同'
}

// 全部周年日都从原终点倒推，避免休市日和闰日使之后的分界逐年偏移。
function anniversary(end: string, years: number) {
  const [year, month, day] = end.split('-').map(Number)
  const date = new Date(Date.UTC(year - years, month - 1, day))
  if (date.getUTCMonth() !== month - 1) date.setUTCDate(0)
  return date.toISOString().slice(0, 10)
}

function delta(value: number, more: string, less: string) {
  if (value === 0) return '持平'
  const pp = (Math.abs(value) * 100).toFixed(1)
  return `${value > 0 ? more : less} ${pp === '0.0' ? '不足 0.1' : pp} 个百分点`
}

export function compareDraft(v: DraftVersion, versions: DraftVersion[]): Comparison | null {
  if (v.baseId == null) return null
  const base = versions.find(b => b.id === v.baseId)
  if (!base) return { reason: `只保留最近 ${MAX_VERSIONS} 版，原版已移出` }
  const reason = assumptions(v, base)
  if (reason) return { reason }
  const a = v.curve, b = base.curve
  const x = v.check?.backtest, y = base.check?.backtest
  if (!a || !b || !x || !y) return { reason: '有一版尚无完整回测和体检' }
  const { dates } = a
  const n = dates.length
  if (n < 2 || n !== b.dates.length || dates.some((d, i) => !Number.isFinite(Date.parse(d)) || d !== b.dates[i] || (i > 0 && d <= dates[i - 1]))
    || [x, y].some(bt => bt.from !== dates[0] || bt.to !== dates[n - 1] || bt.split !== x.split)) return { reason: '回测日期未逐日对齐' }
  const valid = (values: number[]) => values?.length === n && values.every(p => Number.isFinite(p) && p > 0)
  if (!valid(a.equity) || !valid(b.equity)) return { reason: '策略净值有缺口' }
  if (!valid(a.benchEquity) || !valid(b.benchEquity) || a.benchEquity.some((p, i) => p !== b.benchEquity[i])) return { reason: '基准净值不同或有缺口' }
  if (x.benchCagr == null || y.benchCagr == null || x.benchCagr !== y.benchCagr || x.benchMaxDD !== y.benchMaxDD) return { reason: '基准摘要不同或不完整' }
  if (x.cagr == null || y.cagr == null || ![x.cagr, y.cagr, x.maxDD, y.maxDD].every(Number.isFinite)) return { reason: '缺少年化或回撤数据' }
  const periods: Period[] = []
  let hi = n - 1
  for (let year = 1; year <= 3; year++) {
    const boundary = anniversary(dates[n - 1], year)
    let lo = hi - 1
    while (lo >= 0 && dates[lo] > boundary) lo--
    if (lo < 0) break
    const ret = (values: number[]) => values[hi] / values[lo] - 1
    periods.push({ from: dates[lo], to: dates[hi], current: ret(a.equity), original: ret(b.equity), benchmark: ret(a.benchEquity) })
    hi = lo
  }
  if (!periods.length) return { reason: '历史不足 12 个月' }
  const annual = delta(x.cagr - y.cagr, '多', '少')
  const dd = delta(Math.abs(x.maxDD) - Math.abs(y.maxDD), '加深', '收窄')
  return { summary: `全期年化${annual}，最大回撤${dd}`, periods }
}

export function periodText(p: Period) {
  const pct = (x: number) => `${x > 0 ? '+' : ''}${(x * 100).toFixed(1)}%`
  return `新版 ${pct(p.current)}  原版 ${pct(p.original)}  基准 ${pct(p.benchmark)}`
}
