// v4 P12：回测结论卡下的“收益从哪来”（规则拆解：按年收益、贡献最大的 3 次调仓）。纯函数，可在 Node 里直接测试。
// 数字由后端 backtest.Decompose 算好（/api/backtest 的 breakdown），这里只负责白话与配色。
import type { BtBreakdown, BtConfig, BtRebalance, BtYearReturn } from '../../../api/types'

function signed(value: number, digits = 1): string {
  const v = value * 100
  const s = Math.abs(v).toFixed(digits)
  if (Number(s) === 0) return `${(0).toFixed(digits)}%`
  return `${v > 0 ? '+' : '−'}${s}%`
}

function posText(x: number): string {
  return `${Math.round(x * 100)}%`
}

export type YearCell = { year: string; ret: string; bench: string; diff: string; tone: 'beat' | 'lag' | 'tie'; best: boolean; worst: boolean; partial: boolean }

/** 按年一列：策略、基准与差（百分点）；只在整年里标最好 / 最差的一年。 */
export function yearCells(years: BtYearReturn[]): YearCell[] {
  const full = years.filter((y) => !y.partial)
  const best = full.length ? full.reduce((a, b) => (b.ret > a.ret ? b : a)) : null
  const worst = full.length > 1 ? full.reduce((a, b) => (b.ret < a.ret ? b : a)) : null
  return years.map((y) => {
    const diff = y.bench == null ? null : y.ret - y.bench
    const tone = diff == null || Math.abs(diff) < 0.0005 ? 'tie' : diff > 0 ? 'beat' : 'lag'
    return {
      year: y.year,
      ret: signed(y.ret),
      bench: y.bench == null ? '—' : signed(y.bench),
      diff: diff == null ? '—' : `${diff >= 0 ? '+' : '−'}${Math.abs(diff * 100).toFixed(1)}`,
      tone,
      best: y === best,
      worst: y === worst && worst !== best,
      partial: y.partial,
    }
  })
}

/** 一句话：跑赢 / 跑输基准几年，最好与最差的一年。没有基准时只说最好与最差。 */
export function breakdownSummary(b: BtBreakdown): string {
  if (!b.years.length) return '区间太短，拆不出按年收益'
  const withBench = b.years.filter((y) => y.bench != null)
  const beat = withBench.filter((y) => y.ret > (y.bench as number)).length
  const lag = withBench.filter((y) => y.ret < (y.bench as number)).length
  const cells = yearCells(b.years)
  const best = cells.find((c) => c.best)
  const worst = cells.find((c) => c.worst)
  const parts: string[] = []
  if (withBench.length) parts.push(`${b.years.length} 个年度里跑赢${b.benchName ?? '基准'} ${beat} 年、跑输 ${lag} 年`)
  if (best) parts.push(`最好 ${best.year} 年 ${best.ret}`)
  if (worst) parts.push(`最差 ${worst.year} 年 ${worst.ret}`)
  return parts.join('；')
}

/** 一次调仓的白话：“2015-06-12 仓位 80% → 30%，持有到 2015-09-01：策略 +12.3%，同期基准 −20.1%”。 */
export function rebalanceText(r: BtRebalance, benchName = '基准'): string {
  const move = r.from === 0 ? `建仓到 ${posText(r.to)}` : r.to === 0 ? `从 ${posText(r.from)} 清仓` : `仓位 ${posText(r.from)} → ${posText(r.to)}`
  const bench = r.bench == null ? '' : `，同期${benchName} ${signed(r.bench)}`
  return `${r.date} ${move}，持有到 ${r.until}：策略 ${signed(r.ret)}${bench}`
}

/** 没有可列的调仓时的说明（全程满仓的买入持有、或区间里只建仓一次）。 */
export function noRebalanceText(b: BtBreakdown): string {
  if (b.rebalances <= 1) return '整段只建仓一次、没有再调仓，收益完全跟着指数走'
  return '区间里没有一次调仓之后是赚钱的'
}

/** 回测页默认设置（与信号战绩、AI 解释的事实包同一份回测）：起点 2014-01-01、样本外 2021-01-01、费率 5 bps、下一交易日收盘成交、空仓不计息、沪深300 价格指数、无风险利率固定 2%。 */
export const TRACK_CONFIG = { from: '2014-01-01', split: '2021-01-01', costBps: 5, execLag: 1, cashYield: 'none', benchmark: 'price', riskFree: 'fixed' } as const

/** 这次回测是不是“线上生效参数 + 默认设置”：是的话 AI 解释和页面数字出自同一份回测。 */
export function matchesTrackConfig(cfg: BtConfig | undefined, paramsIsActive: boolean): boolean {
  if (!cfg || !paramsIsActive) return false
  return cfg.from === TRACK_CONFIG.from && cfg.split === TRACK_CONFIG.split && (cfg.costBps ?? 0) === TRACK_CONFIG.costBps
    && (cfg.execLag ?? 1) === TRACK_CONFIG.execLag && (cfg.cashYield ?? 'none') === TRACK_CONFIG.cashYield
    && (cfg.benchmark ?? 'price') === TRACK_CONFIG.benchmark && (cfg.riskFree ?? 'fixed') === TRACK_CONFIG.riskFree && !cfg.to
}
