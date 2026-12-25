// 内置选股方案（V13）：白话名字、一句说明与筛选条件。纯数据与纯函数，可在 Node 里直接测试。
// id 与后端 internal/screen/presets.go 一致（信号战绩按 id 记账，卡片按 id 取战绩），由 presets_test.go 锁定。
import type { ScreenerFilter } from './screenerFilters.ts'

export type ScreenerPresetDef = {
  id: string
  /** 白话名字（卡片标题），与后端 screen.Presets[].Label 一致。 */
  name: string
  /** 一句说明：选什么、怎么排、适合谁。 */
  desc: string
  /** 多因子截面回测不支持（ETF），没有回测战绩。 */
  noBacktest?: boolean
  patch: Partial<ScreenerFilter>
}

export const PRESETS: ScreenerPresetDef[] = [
  { id: 'dividend-low-vol', name: '高股息、走势稳', desc: '股息率 ≥3%、近 20 日波动不大，按股息率从高到低，适合想稳稳收分红的人', patch: { divYieldMin: '3', vol20Max: '25', sort: 'divYieldTtm', desc: '1' } },
  { id: 'garp', name: '赚钱多、增长快、还不贵', desc: 'ROE ≥10%、净利润增长 ≥10%、市盈率 25 倍以内、负债率 ≤65%，按利润增速排序', patch: { roeMin: '10', profitYoYMin: '10', peMin: '0', peMax: '25', debtRatioMax: '65', sort: 'profitYoY', desc: '1' } },
  { id: 'big-value', name: '便宜的大公司', desc: '市值 200 亿以上、盈利且市盈率 ≤15 倍，按市盈率从低到高', patch: { kind: 'stock', mvMin: '200', peMin: '0', peMax: '15', pePctMax: '', pbMax: '', aboveMa200: '', sort: 'pe', desc: '0' } },
  { id: 'low-pct', name: '估值在自己 5 年低位', desc: '市值 100 亿以上、市盈率低于自己过去 5 年 80% 的时间，按估值分位从低到高', patch: { kind: 'stock', mvMin: '100', peMin: '0', peMax: '', pePctMax: '20', pbMax: '', aboveMa200: '', sort: 'pePct', desc: '0' } },
  { id: 'ma200-up', name: '大盘股走强', desc: '市值 100 亿以上、股价站上 200 日均线，按近 20 日涨幅从高到低，跟随趋势', patch: { kind: 'stock', mvMin: '100', peMin: '', peMax: '', pePctMax: '', pbMax: '', aboveMa200: '1', sort: 'ret20', desc: '1' } },
  { id: 'deep-pb', name: '股价低于净资产', desc: '市净率 ≤0.8 且盈利、市值 50 亿以上，按市净率从低到高（常见于银行、地产等）', patch: { kind: 'stock', mvMin: '50', peMin: '0', peMax: '', pePctMax: '', pbMin: '0', pbMax: '0.8', aboveMa200: '', sort: 'pb', desc: '0' } },
  { id: 'etf-mom', name: '近期最强的 ETF', desc: '场内 ETF 按近 20 日涨幅从高到低，看资金在追哪些方向', noBacktest: true, patch: { kind: 'fund', mvMin: '', peMin: '', peMax: '', pePctMax: '', pbMin: '', pbMax: '', aboveMa200: '', sort: 'ret20', desc: '1' } },
]

export function findPreset(id: string): ScreenerPresetDef | undefined {
  return PRESETS.find((p) => p.id === id)
}

/** 某类数据的覆盖情况（选股接口的 valuationCoverage / fundamentalCoverage / dividendCoverage）。 */
export type Coverage = { covered: number; total: number }

/** 选股条件依赖的三类个股数据。 */
export type DataNeed = 'valuation' | 'fundamentals' | 'dividends'

/** 一类数据的缺口：missing 一只都没有（结果必然为空），partial 只覆盖一部分（结果只在这些股票里筛）。 */
export type DataGap = { need: DataNeed; kind: 'missing' | 'partial'; covered: number; total: number }

/** 覆盖率达到这个比例就不再提示范围。 */
const FULL_COVERAGE = 0.9

type NeedFields = Pick<ScreenerFilter, 'kind' | 'mvMin' | 'mvMax' | 'peMin' | 'peMax' | 'pbMin' | 'pbMax' | 'pePctMax' | 'pbPctMax' | 'industryPePctMax' | 'roeMin' | 'profitYoYMin' | 'debtRatioMax' | 'divYieldMin'>

/**
 * 条件用到了哪些个股数据（只看筛选条件；只按某列排序不会让结果变空，不算）。按缺失时的严重程度排列：
 * 估值（市值、PE、PB 及分位，默认条件“市值 ≥50 亿”就要用）→ 财报（ROE、净利润同比、负债率）→ 股息率。只看场内基金时都不需要。
 */
export function dataNeeds(f: NeedFields): DataNeed[] {
  if (f.kind === 'fund') return []
  const out: DataNeed[] = []
  if (f.mvMin || f.mvMax || f.peMin || f.peMax || f.pbMin || f.pbMax || f.pePctMax || f.pbPctMax || f.industryPePctMax) out.push('valuation')
  if (f.roeMin || f.profitYoYMin || f.debtRatioMax) out.push('fundamentals')
  if (f.divYieldMin) out.push('dividends')
  return out
}

/** 条件依赖的数据里，哪些没有或只覆盖一部分（顺序同 dataNeeds）。没有覆盖信息的类别不判。 */
export function dataGaps(f: NeedFields, coverage: Partial<Record<DataNeed, Coverage | undefined>>): DataGap[] {
  const gaps: DataGap[] = []
  for (const need of dataNeeds(f)) {
    const c = coverage[need]
    if (!c || c.total <= 0 || c.covered >= c.total * FULL_COVERAGE) continue
    gaps.push({ need, kind: c.covered <= 0 ? 'missing' : 'partial', covered: c.covered, total: c.total })
  }
  return gaps
}

/** 全市场更早的历史日线还在补（选股接口的 historyPending）：done 只已补全，total 只有日线。 */
export type HistoryPending = { done: number; total: number }

/** 条件里有没有要用多年历史的字段：近 5 年 PE / PB 分位。只看场内基金时没有。 */
export function needsLongHistory(f: Pick<ScreenerFilter, 'kind' | 'pePctMax' | 'pbPctMax'>): boolean {
  return f.kind !== 'fund' && !!(f.pePctMax || f.pbPctMax)
}

/** 历史还在补时的说明（“历史不足”的缺什么一栏、分位列的悬浮提示共用）。 */
export function historyPendingText(h: HistoryPending): string {
  return `全市场更早的历史日线还在补（已补全 ${h.done.toLocaleString()} / ${h.total.toLocaleString()} 只），近 5 年估值分位要等它补完`
}

/** 缺口的白话说明：缺什么、条件里哪些字段用到它。 */
export const DATA_NEED_TEXT: Record<DataNeed, { label: string; fields: string }> = {
  valuation: { label: '个股估值（市值、市盈率、市净率）', fields: '市值、市盈率、市净率或估值分位' },
  fundamentals: { label: '财报', fields: 'ROE、净利润增长或负债率' },
  dividends: { label: '分红（股息率）', fields: '股息率' },
}

/** 财报同步（“数据不足”里的怎么补 · 预计多久）：后台任务只补市值前 300 只与自选、持仓。预计时间与数据健康页一致。 */
export const FUNDAMENTALS_SYNC = {
  remedy: '同步财报与分红（后台运行，覆盖市值前 300 只与自选、持仓；之后每周自动更新）',
  eta: '约 10–30 分钟（后台进行）',
} as const

/** 估值回填：有估值数据源时一键回填；没有时说明要先接入估值数据源（不写死具体来源）。 */
export const VALUATION_FILL = {
  remedy: '回填个股估值（后台运行，可以离开本页；完成后回到这里自动用新数据筛选）',
  eta: '全市场约几分钟',
  noSource: '需要一个能提供个股估值的数据源；接入后每日同步会自动补齐，本页随之可用',
} as const
