import type { PresetTrack, ScreenerResp } from '../../api/types'
import { pct } from '../../fmt.ts'
import { historyView } from '../../relativeHistory.ts'
import { PRESETS, type ScreenerPresetDef } from '../../screenerPresets.ts'
import { annualExcess, judgeBacktest, TIE, VERDICT_LABEL } from '../../strategyVerdict.ts'
import { compactLiveView, trackRecordView } from '../../ui/trackRecordModel.ts'

const factors: Record<string, string[]> = {
  'dividend-low-vol': ['dividend', 'lowVol'], garp: ['growth', 'quality'], 'big-value': ['value'],
  'low-pct': ['value'], 'ma200-up': ['momentum'], 'deep-pb': ['pb'], 'etf-mom': ['momentum'],
}
export const factorNames: Record<string, string> = {
  dividend: '红利', lowVol: '低波', growth: '成长', quality: '质量', value: '价值', momentum: '动量', pb: '低市净率',
}

const reasons = { mismatch: '口径不同', pending: '等待回测', insufficient: '样本不足', unsupported: '口径不同，仅回测股票', error: '暂无回测结果' }

function presetView(p: ScreenerPresetDef, record: PresetTrack | undefined, now: Date) {
  const bt = record?.backtest
  const from = bt?.from ?? record?.from
  const to = bt?.to ?? record?.to
  const period = from && to ? `${from.slice(0, 4)}–${to.slice(0, 4)}` : ''
  const base = { p, period, factors: factors[p.id], replay: undefined, history: undefined, update: '' }
  const live = record?.live
  const liveText = record && live ? compactLiveView(record).text : ''
  const suffix = liveText ? ` · ${liveText}` : ''
  if (record?.status !== 'matched' || !bt?.strategy || !bt.baseline || !period || bt.spec?.presetId !== p.id ||
    !Number.isFinite(bt.strategy.cagr) || !Number.isFinite(bt.baseline.cagr)) {
    const reason = !record ? '读取失败' : record.status === 'matched' ? '口径不同'
      : record.reason?.includes('缺少') && record.reason.includes('中证实值') ? '缺沪深300 全收益实值'
      : record.reason?.includes('规则更新') ? '规则更新，正在重算' : reasons[record.status]
    return { ...base, excess: null, detail: undefined, label: VERDICT_LABEL.none, result: reason + suffix,
      tip: [p.desc, from && to && `${from} 至 ${to}，对照沪深300 全收益（含分红）`, record?.reason].filter(Boolean).join('\n') }
  }
  const excess = annualExcess(bt.strategy.cagr, bt.baseline.cagr)
  const avg = live?.avgExcess
  const verdict = judgeBacktest({
    cagr: bt.strategy.cagr, benchCagr: bt.baseline.cagr, bench: '沪深300 全收益（含分红）', inclusiveTie: true, from, to, trades: bt.periods,
    maxDD: bt.strategy.maxDD, benchMaxDD: bt.baseline.maxDD || undefined, kindLabel: '选股方案',
    live: { matured: live?.n, minSamples: record.minSamples, verdict: !avg ? undefined : avg > 0 ? 'win' : 'lose' },
  })
  const comparison = Math.abs(excess) <= TIE ? '与沪深300 全收益持平'
    : `${excess > 0 ? '跑赢' : '跑输'} ${Math.abs(excess * 100).toFixed(1)} 个百分点`
  const view = trackRecordView(record, now)
  const { topN, weighting, rebalance } = bt.spec
  const rule = rebalance === 'monthly' && topN && weighting === 'equal' ? `每月选前 ${topN} 只等权，` : ''
  const detail = [
    `年化 ${pct(bt.strategy.cagr)} · 最大回撤 ${pct(Math.abs(bt.strategy.maxDD))}`,
    `沪深300 年化 ${pct(bt.baseline.cagr)}（含分红）`,
    `${rule}${bt.from.slice(0, 7)} 至 ${bt.to.slice(0, 7)}`,
  ].join('\n')
  const update = bt.updating ? `截至 ${bt.to}，正在更新` : ''
  return { ...base, update, history: historyView(record.history), replay: view.replay, excess, detail, label: verdict.label, result: `回测年化${comparison}${suffix}`,
    tip: [p.desc, verdict.text, view.title].join('\n') }
}

export function presetVersion(result: Pick<ScreenerResp, 'backtestVersion' | 'calendarRevision'> | null) {
  return JSON.stringify([result?.backtestVersion, result?.calendarRevision])
}

export function rankPresets(records: Record<string, PresetTrack>, now = new Date(), historyPolls = 0) {
  const views = PRESETS.map((p) => presetView(p, records[p.id], now))
  const winners = views.filter((v) => v.excess != null && v.excess > TIE).sort((a, b) => b.excess! - a.excess!)
  const more = views.filter((v) => v.excess == null || v.excess <= TIE)
  const rows = Object.values(records)
  const benchmark = rows.find((r) => r.benchmark)?.benchmark
  const pending = !!benchmark || rows.some((r) => r.status === 'pending')
  // 三年卡片可用后只等后台追加的长历史。最多等 120 次，覆盖多轮断点续算。
  const historyPending = historyPolls < 120 && rows.some(r => r.status === 'matched' && r.historyStatus === 'pending')
  const interval = rows.some(r => r.backtest?.updating) ? 60_000 : pending ? 10_000 : historyPending ? 30_000 : null
  const empty = benchmark || (views.some((v) => v.excess != null) ? '已完成的同口径回测中，暂无方案跑赢沪深300 全收益（含分红）' : '暂无可与沪深300 全收益（含分红）比较的回测结果')
  return { winners, more, empty, refresh: interval != null, interval }
}
