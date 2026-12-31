// 信号战绩条（TrackRecordChip）的文案逻辑：纯函数，可在 Node 里直接测试。
// 规则（方案第 10 节）：回测与上线分开写；跑输基线要直接说；样本不足只写累计次数，不用 0 或“—”冒充比率。
import type { MultiFactorSpec, TrackRecord } from '../api/types'
import { TIE, VERDICT_LABEL } from '../strategyVerdict.ts'
import { replayPrefill } from '../multiFactor.ts'

export type TrackTone = 'warn' | 'ok' | 'muted'

export type TrackRecordView = {
  tone: TrackTone
  backtest: string
  live: string
  title: string
  /** 选股方案：在多因子回测页用同一方案复算的预填（没有原样方案时为空；链接用 multiFactorHref 生成） */
  replay?: Partial<MultiFactorSpec>
}

const DAY_MS = 24 * 60 * 60 * 1000

function signedPct(value: number, digits = 1): string {
  const v = value * 100
  const s = Math.abs(v).toFixed(digits)
  if (Number(s) === 0) return `${(0).toFixed(digits)}%`
  return `${v > 0 ? '+' : '−'}${s}%`
}

function points(value: number): string {
  return `${Math.abs(value * 100).toFixed(1)} 个百分点`
}

function yearSpan(from: string, to: string): string {
  const a = from.slice(0, 4)
  const b = to.slice(0, 4)
  return a === b ? a : `${a}–${b}`
}

/** 上线天数（自然日，含当天）；日期不可解析时返回 null。 */
export function liveDays(since: string | undefined, now: Date): number | null {
  if (!since) return null
  const t = Date.parse(`${since}T00:00:00+08:00`)
  if (!Number.isFinite(t)) return null
  return Math.max(1, Math.floor((now.getTime() - t) / DAY_MS) + 1)
}

export function backtestText(data: TrackRecord): string {
  const bt = data.backtest
  if (!bt) return data.reason ? `回测：${data.reason}` : '回测：无历史回放'
  const span = bt.updating ? `截至 ${bt.to}，正在更新` : yearSpan(bt.from, bt.to)
  const beat = bt.excess >= 0
  switch (bt.kind) {
    case 'position': {
      const cagr = bt.strategy ? `年化 ${signedPct(bt.strategy.cagr)}` : ''
      // V14b 起默认规则可能就是“只看估值”，这时对照的是买入持有。
      const base = bt.baseline?.name === 'hold' ? '买入持有' : '估值基线'
      return `回测 ${span} ${cagr} · ${beat ? '跑赢' : '跑输'}${base} ${points(bt.excess)}`
    }
    case 'timing': {
      const hit = bt.hitRate != null ? ` · ${bt.horizon ?? data.horizon} 日方向命中 ${Math.round(bt.hitRate * 100)}%` : ''
      return `回测 ${span} 共 ${bt.signals ?? 0} 次信号${hit} · 比任意一天买入${beat ? '多' : '少'} ${points(bt.excess)}`
    }
    default: {
      const cagr = bt.strategy ? `年化 ${signedPct(bt.strategy.cagr)}` : ''
      const tied = Math.abs(Math.round(bt.excess * 1e9) / 1e9) <= TIE
      const base = '沪深300 全收益（含分红）'
      return tied ? `回测 ${span} ${cagr} · 与${base}持平` : `回测 ${span} ${cagr} · ${beat ? '跑赢' : '跑输'}${base} ${points(bt.excess)}`
    }
  }
}

export function liveText(data: TrackRecord, now: Date): string {
  const live = data.live
  if (live.note) return live.note
  const event = data.kind === 'unusual' || data.kind === 'alert' || data.kind === 'news'
  if (event && !live.n) return live.count ? `上线记录积累中 · 已记录 ${live.count} 次` : '上线记录积累中'
  if (live.count === 0) return '上线跟踪：收盘后开始自动记录'
  const days = liveDays(live.since, now)
  const head = event || days == null ? '上线' : `上线 ${days} 天`
  // v5（方案 4.6）：“样本不足”统一显示为进度（已到期 / 需要），不用 0 或“—”冒充比率。
  // v5 W11：进度按到期样本 live.n 算（live.count 是记录次数，没到期的不算样本：“自选异动”记录 563 次、一次都没到期时不能写 563/30）。
  if (!data.sufficient) return data.minSamples > 0 ? `${head} · 到期样本 ${live.n}/${data.minSamples}（已记录 ${live.count} 次，满了才算比率）` : `${head} · 样本不足（已累计 ${live.count} 次）`
  const parts = [event ? `到期 ${live.n} 次` : `${head} · ${live.n} 次`]
  if (live.avgExcess != null) parts.push(`${live.horizon} 日平均超额 ${signedPct(live.avgExcess)}`)
  else if (live.avgRet != null) parts.push(`${live.horizon} 日平均收益 ${signedPct(live.avgRet)}`)
  if (live.hitRate != null) parts.push(`命中 ${Math.round(live.hitRate * 100)}%`)
  return parts.join(' · ')
}

export function trackRecordView(data: TrackRecord, now: Date): TrackRecordView {
  const tone: TrackTone = data.verdict === 'lags_baseline' ? 'warn' : data.verdict === 'beats_baseline' ? 'ok' : 'muted'
  const bt = data.backtest
  const lines: string[] = []
  if (bt?.strategy && bt.baseline) {
    lines.push(`回测区间 ${bt.from} ~ ${bt.to}`)
    lines.push(`${bt.strategy.label}：年化 ${signedPct(bt.strategy.cagr)}，最大回撤 ${signedPct(bt.strategy.maxDD)}`)
    lines.push(`${bt.baseline.label}：年化 ${signedPct(bt.baseline.cagr)}${bt.baseline.maxDD ? `，最大回撤 ${signedPct(bt.baseline.maxDD)}` : ''}`)
    if (bt.hold) lines.push(`买入持有：年化 ${signedPct(bt.hold.cagr)}`)
  }
  if (bt?.periods) lines.push(`${bt.periods} 次调仓，其中 ${bt.picked ?? 0} 次选出股票（其余期空仓，按现金计）`)
  if (bt?.note) lines.push(bt.note)
  if (bt?.warnings) lines.push(...bt.warnings)
  if (data.live.note) lines.push(data.live.note)
  if (data.live.since) lines.push(`上线记录自 ${data.live.since} 起；满 ${data.minSamples} 次到期样本后给出命中率与平均收益`)
  const replay = bt?.kind === 'screener' && !bt.updating ? replayPrefill(bt.spec) : undefined
  return { tone, backtest: backtestText(data), live: liveText(data, now), title: lines.join('\n'), replay }
}

/**
 * 首页仓位卡上说明当前仓位规则（V14b）。只看估值规则下返回一句话；分层持仓（历史规则）不额外说明，返回空串。
 * 依据见 docs/thermometer-calibration.md：走步校准后温度计加减仓样本外仍跑输只看估值，按决策 D1 改为默认。
 */
export function positionRuleNote(rule: string | undefined): string {
  if (rule !== 'valuation') return ''
  return '仓位按「只看估值」给出：便宜满仓、昂贵空仓、合理维持上一档。温度计加减仓经走步校准仍跑输它，已不再参与仓位，温度只作参考。'
}

export type TrackCompactView = {
  tone: TrackTone
  /** 一行：“回测超额 +10.5% · 上线 7/30”；样本够了是“回测超额 +10.5% · 上线 +0.4%”（“回测”“上线”各一次，悬停看完整说法）。 */
  text: string
  /** 样本还没攒够时的进度（已累计 / 需要），用来画进度条；够了或不适用时为 null。 */
  progress: { count: number; min: number } | null
  /** 悬停看的完整战绩（回测 ｜ 上线 + 明细）。 */
  title: string
}

/**
 * v5 战绩徽章的紧凑形态（方案 4.6）：回测超额 + 上线情况，一行写完，完整战绩放进悬停。
 * 上线样本不足时写成进度“上线 7/30”（到期样本 live.n / 需要）；够了写上线后的平均超额（没有就写命中率或次数）。
 * v5 W11：上线超额只写“上线 +0.4%”，“上线 20 日平均超额”在悬停里。
 * v6-W3（方案 4.6 第 5 条、6.4）：回测的数字前加“回测”二字（没有到期样本时隐藏上线进度），回测和上线各写一次，不会把回测超额看成上线战绩。
 */
export function compactTrackView(data: TrackRecord, now: Date): TrackCompactView {
  const view = trackRecordView(data, now)
  const parts: string[] = []
  if (data.backtest) parts.push(`回测超额 ${signedPct(data.backtest.excess)}`)
  const live = data.live
  const { text, progress } = compactLiveView(data)
  if (text) parts.push(text)
  if (!parts.length) parts.push(VERDICT_LABEL.none)
  const title = [view.backtest, live.n ? view.live : '', view.title].filter(Boolean).join('\n')
  return { tone: view.tone, text: parts.join(' · '), progress, title }
}

/** 预设和其他紧凑徽章共用。未到期的记录不占上线样本进度。 */
export function compactLiveView(data: TrackRecord): Pick<TrackCompactView, 'text' | 'progress'> {
  const { live, minSamples } = data
  if (live.note) return { text: live.note, progress: null }
  if (!live.n) return { text: '', progress: null }
  if (!data.sufficient && minSamples > 0) {
    return { text: `上线 ${live.n}/${minSamples}`, progress: { count: Math.min(live.n, minSamples), min: minSamples } }
  }
  if (data.sufficient && live.avgExcess != null) return { text: `上线 ${signedPct(live.avgExcess)}`, progress: null }
  if (data.sufficient && live.hitRate != null) return { text: `上线命中 ${Math.round(live.hitRate * 100)}%`, progress: null }
  return { text: `上线 ${live.n} 次`, progress: null }
}
