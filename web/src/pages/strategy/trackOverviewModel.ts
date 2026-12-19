// 信号战绩总览（V14，“策略与战绩”第一屏）的文案逻辑：纯函数，可在 Node 里直接测试。
// 规则（方案第 4、10 节）：回测与上线分开写；跑输基线直接说；样本不足写“已累计 N 次”，不用 0 或“—”冒充比率。
import type { TrackOverview, TrackOverviewRow, TrackRecord, TrackTier } from '../../api/types'

export const TIER_META: Record<TrackTier, { label: string; tone: 'ok' | 'warn' | 'muted'; hint: string }> = {
  trust: { label: '值得信', tone: 'ok', hint: '回测（如有）和上线以来的真实跟踪都跑赢，且上线样本已经够多' },
  watch: { label: '待观察', tone: 'muted', hint: '没有跑输的证据，但上线样本还不够，先别重仓依赖' },
  avoid: { label: '不建议参考', tone: 'warn', hint: '回测或上线战绩跑输基线，照着做大概率不如简单办法' },
}

export const TIER_ORDER: TrackTier[] = ['trust', 'watch', 'avoid']

function pct(value: number, digits = 1, signed = true): string {
  const v = value * 100
  const s = Math.abs(v).toFixed(digits)
  if (Number(s) === 0) return `${(0).toFixed(digits)}%`
  return `${signed ? (v > 0 ? '+' : '−') : v < 0 ? '−' : ''}${s}%`
}

function group(n: number): string {
  return n.toLocaleString('zh-CN')
}

export type OverviewCell = { text: string; sub?: string; tone?: 'up' | 'down' | 'warn' | 'muted' }

function unavailable(side: 'backtest' | 'live', liveCount: number): OverviewCell {
  if (side === 'backtest') return { text: '无回测', tone: 'muted' }
  return { text: liveCount === 0 ? '未开始' : '样本不足', tone: 'muted' }
}

/** 样本数格子：回测写区间单位，上线写已到期 / 已累计。 */
export function samplesCell(row: TrackOverviewRow, side: 'backtest' | 'live', minSamples = 30): OverviewCell {
  const stats = row[side]
  if (side === 'live') {
    if (row.liveCount === 0) return { text: '未开始', sub: '收盘后开始自动记录', tone: 'muted' }
    return { text: `已累计 ${group(row.liveCount)} 次`, sub: stats.available ? `${group(stats.samples)} 次已到期` : `满 ${minSamples} 次到期后给出比率` }
  }
  if (!stats.available) return { text: '无回测', sub: stats.note, tone: 'muted' }
  const span = stats.from && stats.to ? `${stats.from.slice(0, 4)}–${stats.to.slice(0, 4)}` : ''
  return { text: `${group(stats.samples)} ${stats.sampleOf}`, sub: span }
}

export function hitCell(row: TrackOverviewRow, side: 'backtest' | 'live'): OverviewCell {
  const stats = row[side]
  if (!stats.available) return unavailable(side, row.liveCount)
  if (stats.hitRate == null) return { text: '不适用', sub: '这类信号没有方向', tone: 'muted' }
  return { text: pct(stats.hitRate, 0, false), tone: stats.hitRate < 0.5 ? 'warn' : undefined }
}

export function excessCell(row: TrackOverviewRow, side: 'backtest' | 'live'): OverviewCell {
  const stats = row[side]
  if (!stats.available) return unavailable(side, row.liveCount)
  if (stats.excess == null) return { text: '算不出', sub: stats.excessOf, tone: 'muted' }
  return { text: pct(stats.excess), sub: stats.excessOf, tone: stats.excess < 0 ? 'down' : 'up' }
}

export function maxDDCell(row: TrackOverviewRow, side: 'backtest' | 'live'): OverviewCell {
  const stats = row[side]
  if (!stats.available) return unavailable(side, row.liveCount)
  if (stats.maxDD == null) return { text: '算不出', sub: stats.maxDDOf, tone: 'muted' }
  return { text: pct(stats.maxDD), sub: stats.maxDDOf }
}

/** 回测和上线都还没有数据时，整行合成一句话说明（不重复四列“无回测 / 未开始”）。不是这种情况返回空串。 */
export function emptyRowText(row: TrackOverviewRow): string {
  if (row.backtest.available || row.live.available) return ''
  // v4 P10 / 决策 D4：AI 方向判断样本不足时明说“尚无战绩”，不给 0 或空的比率。
  if (row.kind === 'news_ai') return row.liveCount === 0 ? '方向判断，尚无战绩（收盘后开始自动记录）。' : `方向判断，尚无战绩（已累计 ${group(row.liveCount)} 次，样本不足）。`
  const live = row.liveCount === 0 ? '收盘后开始自动记录' : `已累计 ${row.liveCount} 次，样本不足`
  return `回测：${row.backtest.note ?? '暂无'}。上线：${live}。`
}

/** 页首一句话结论：先说分档分布，再点名最要紧的一条（首页仓位建议跑输基线时直接说）。 */
export function overviewHeadline(data: TrackOverview): string {
  const total = data.rows.length
  if (total === 0) return '还没有可统计的信号'
  const parts = TIER_ORDER.filter((tier) => data.counts[tier] > 0).map((tier) => `${data.counts[tier]} 类${TIER_META[tier].label}`)
  return `${total} 类信号里：${parts.join('、')}（看 ${data.horizon} 个交易日后的表现）`
}

/** 仓位建议这一行的白话结论（首页的仓位建议能不能信）。 */
export function positionVerdictText(data: TrackOverview): string {
  const row = data.rows.find((item) => item.kind === 'position')
  if (!row) return ''
  const bt = row.backtest
  if (!bt.available || bt.excess == null) return `首页仓位建议：${bt.note ?? '暂时没有回测'}`
  const base = bt.excessOf.replace(/^年化，对/, '')
  const span = bt.from && bt.to ? `${bt.from.slice(0, 4)}–${bt.to.slice(0, 4)} ` : ''
  const points = `${Math.abs(bt.excess * 100).toFixed(1)} 个百分点`
  return bt.excess < 0
    ? `首页仓位建议的规则 ${span}回测年化跑输「${base}」${points}，不建议照着加减仓`
    : `首页仓位建议的规则 ${span}回测年化跑赢「${base}」${points}`
}

/** 选股方案的行按分档再按回测超额排序；其他组保持后端顺序（仓位、择时在最前）。 */
export function sortRows(rows: TrackOverviewRow[]): TrackOverviewRow[] {
  const rank = (row: TrackOverviewRow) => TIER_ORDER.indexOf(row.tier)
  const groups: TrackOverviewRow['group'][] = ['market', 'screener', 'event']
  return groups.flatMap((key) => {
    const items = rows.filter((row) => row.group === key)
    if (key !== 'screener') return items
    return [...items].sort((a, b) => rank(a) - rank(b) || (b.backtest.excess ?? -Infinity) - (a.backtest.excess ?? -Infinity))
  })
}

export const GROUP_LABEL: Record<TrackOverviewRow['group'], string> = { market: '大盘', screener: '选股方案', event: '个股事件' }

/** 正式信号为 0 时的白话原因。 */
export function zeroSignalReason(degradedDays: number): string {
  if (degradedDays > 0) {
    return `一次正式信号都没有，主要因为有 ${degradedDays.toLocaleString('zh-CN')} 个交易日缺数据（例如市场广度未回填）：缺数据的日子状态机不武装、不触发。补齐数据后会自动重算。`
  }
  return '历史上还没有触发过正式信号：这套规则设计上每年只有 1–3 次，冷清的年份可能一次都没有。'
}


/**
 * v4 P12：每行“为什么这样分档”的展开说明（来自后端 trackTier 的固定规则，不是 AI）。
 * 返回两句：第一句是这一行的证据（回测超额、上线样本），第二句是命中的那条规则。
 */
export function tierExplain(row: TrackOverviewRow, minSamples = 30): [string, string] {
  const bt = row.backtest
  const btEx = bt.available && bt.excess != null ? bt.excess : null
  const liveEx = row.sufficient && row.live.available && row.live.excess != null ? row.live.excess : null
  const evidence: string[] = []
  evidence.push(btEx == null ? `回测：${bt.note ?? '没有回测'}` : `回测超额 ${pct(btEx)}（${bt.excessOf}）`)
  if (row.liveCount === 0) evidence.push('上线：还没有记录')
  else if (!row.sufficient) evidence.push(`上线：已累计 ${group(row.liveCount)} 次，满 ${minSamples} 次到期才算数`)
  else evidence.push(liveEx == null ? `上线：${group(row.live.samples)} 次已到期` : `上线：${group(row.live.samples)} 次已到期，${row.live.excessOf} ${pct(liveEx)}`)

  let rule: string
  if (row.tier === 'avoid') {
    rule = btEx != null && btEx < 0
      ? '命中规则：回测跑输基线 → 不建议参考（回测或上线任何一份充足的证据跑输，就不建议照着做）'
      : `命中规则：上线满 ${minSamples} 次到期后平均跑输 → 不建议参考`
  } else if (row.tier === 'trust') {
    rule = `命中规则：上线满 ${minSamples} 次到期且平均跑赢${btEx != null ? '、回测也跑赢' : ''} → 值得信`
  } else if (btEx != null && btEx > 0) {
    rule = `命中规则：只有回测跑赢、上线不满 ${minSamples} 次时最多“待观察”——回测是过去，上线战绩才说明它现在还管用`
  } else {
    rule = '命中规则：没有跑输的证据，也还没有足够样本证明它管用 → 待观察'
  }
  return [`${evidence.join('；')}。`, rule]
}

// ---- v5 W8（方案 6.6、U7）：战绩表一格一个值 + 每行一个紧凑战绩徽章 ----

type CellFn = (row: TrackOverviewRow, side: 'backtest' | 'live', minSamples?: number) => OverviewCell

/** 战绩表的四个指标列（顺序即列顺序）。 */
export const METRIC_COLUMNS: { key: 'samples' | 'hit' | 'excess' | 'maxDD'; label: string; term: 'sampleSize' | 'hitRate' | 'excess' | 'maxDD'; fn: CellFn }[] = [
  { key: 'samples', label: '样本数', term: 'sampleSize', fn: samplesCell },
  { key: 'hit', label: '命中率', term: 'hitRate', fn: hitCell },
  { key: 'excess', label: '平均超额', term: 'excess', fn: excessCell },
  { key: 'maxDD', label: '最大回撤', term: 'maxDD', fn: maxDDCell },
]

/** 这一行的格子取哪边的数：有回测取回测；没有回测、上线样本已够取上线；都没有返回 null（整行合成一句）。 */
export function valueSide(row: TrackOverviewRow): 'backtest' | 'live' | null {
  if (row.backtest.available) return 'backtest'
  if (row.live.available) return 'live'
  return null
}

export type OneValueCell = OverviewCell & { side: 'backtest' | 'live'; title: string }

/**
 * 一格一个值（不再“回测 / 上线”两行）：值来自 valueSide 选的那一边，口径、区间写进悬停；
 * 取的是回测而上线样本也已够时，上线的数一并写进悬停，不丢信息。整行都没数时返回 null。
 */
export function oneValueCell(row: TrackOverviewRow, fn: CellFn, minSamples = 30): OneValueCell | null {
  const side = valueSide(row)
  if (!side) return null
  const cell = fn(row, side, minSamples)
  const lines = [`${side === 'backtest' ? '回测' : '上线跟踪'}${cell.sub ? `：${cell.sub}` : ''}`]
  if (side === 'backtest' && row.live.available) {
    const live = fn(row, 'live', minSamples)
    lines.push(`上线跟踪：${live.text}${live.sub ? `（${live.sub}）` : ''}`)
  }
  return { text: cell.text, tone: cell.tone, side, title: lines.join('\n') }
}

/** 整行都还没有可比的数字时，四个指标格合成的一句（详细原因进悬停，进度看本行的战绩徽章）。 */
export function pendingRowText(row: TrackOverviewRow): string {
  return row.kind === 'news_ai' ? '方向判断，尚无战绩' : '尚无战绩'
}

/**
 * 把总览表的一行转成 TrackRecord，交给共享的紧凑战绩徽章（TrackRecordChipView compact）显示“超额 +10.5% · 上线 7/30”。
 * 只做字段搬运，不另算数：回测超额、上线次数与比率都取自 /api/track-record/overview。
 * 上线的 excess 可能是“平均收益”（excessOf 写明），这时放进 avgRet 而不是 avgExcess，徽章不会把收益写成“超额”。
 */
export function rowTrackRecord(row: TrackOverviewRow, horizon: number, minSamples: number): TrackRecord {
  const bt = row.backtest
  const live = row.live
  let backtest: TrackRecord['backtest'] = null
  if (bt.available && bt.excess != null) {
    backtest = { kind: row.kind, from: bt.from ?? '', to: bt.to ?? '', excess: bt.excess }
    if (row.kind === 'position') {
      const label = bt.excessOf.replace(/^年化，对/, '')
      backtest.baseline = { name: /买入持有/.test(label) ? 'hold' : 'valuation', label, cagr: 0, totalRet: 0, maxDD: 0 }
    } else if (row.kind === 'timing') {
      backtest.signals = bt.samples
      backtest.hitRate = bt.hitRate
      backtest.horizon = horizon
    }
  }
  const liveExcess = live.available && live.excess != null && /超额/.test(live.excessOf) ? live.excess : null
  const liveRet = live.available && live.excess != null && liveExcess == null ? live.excess : null
  return {
    kind: row.kind, subject: row.subject, horizon, backtest,
    live: {
      count: row.liveCount, n: live.samples, since: row.since, horizon,
      hitRate: live.available ? live.hitRate : null, avgRet: liveRet, avgExcess: liveExcess, maxDD: live.available ? live.maxDD : null,
    },
    sufficient: row.sufficient, verdict: row.verdict, minSamples,
  }
}
