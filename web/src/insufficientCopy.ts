import type { InitStatus, JobStatus } from './api/types'
import { formatDuration, initPhasePercent, initVisible } from './initModel.ts'

// 查询本身没有耗时预报。只给正在处理日线或广度的后台任务标注其剩余时间。
export function marketWait(view: 'screener' | 'breadth', job?: JobStatus | null): string {
  const what = view === 'screener' ? '选股指标' : '涨跌家数和均线'
  const reason = `正在汇总${what}。首次打开或收盘后日线更新时，需要重新计算`
  if (job?.state !== 'running' || job.cancelRequested || !job.etaSec || job.etaSec <= 0) return reason
  const task = job.phase === 'stocks' ? '日线同步' : job.phase === 'derived' && view === 'breadth' ? '广度重算' : ''
  return task ? `${reason}。后台${task}还需${formatDuration(job.etaSec)}` : reason
}

// “数据不足”状态（方案 11.4）里各面板共用的白话文案与纯函数，可在 Node 里直接测试。
// 规范：缺什么用后端返回的 reason；这里只写“影响什么 · 怎么补 · 预计多久”。

/** 全市场个股日线回填：因子研究、市场广度、选股样本池都依赖它。 */
export const FULL_MARKET_BACKFILL = {
  remedy: '回填全市场个股日线（后台运行，可以离开本页；完成后回到这里自动用新数据计算）',
  eta: '首次要几十分钟到几小时，看网络快慢（全市场约 5000 只个股逐只拉取），之后每天收盘后增量更新几分钟',
} as const

/** 首次初始化期间“怎么补、预计多久、按钮”换成的说法。 */
export type InitFill = { remedy: string; eta: string; label: string; paused: boolean }

/**
 * 首次初始化还没补完某一阶段时，不再叫人点“开始回填”：后台已经在做，写进度和剩余时间（与顶栏、首页清单同一个来源，/api/init）。
 * 初始化没在进行、这一阶段已经结束（含多次重试仍失败）时返回 null，照旧给按钮。
 */
export function initFill(status: InitStatus | null | undefined, key: 'stocks' | 'valuation'): InitFill | null {
  if (!status || !initVisible(status)) return null
  const phase = status.phases.find((item) => item.key === key)
  if (!phase || phase.state === 'done' || phase.state === 'skipped' || phase.state === 'failed') return null
  const what = key === 'stocks' ? '全市场日线' : '个股估值'
  const percent = initPhasePercent(phase)
  const done = percent === null || (key === 'valuation' && phase.state === 'pending') ? '' : `，已完成 ${percent}%`
  if (status.state === 'paused') {
    return { remedy: `首次初始化已暂停，继续之后会接着补${what}`, eta: '已经补好的保留，不会从头再来', label: '继续初始化', paused: true }
  }
  const left = key === 'stocks' ? formatDuration(status.etaSec) : ''
  return {
    remedy: `不用点：后台正在做首次初始化，${key === 'stocks' ? `会补齐${what}` : `全市场日线补完后接着算${what}`}，可以离开本页`,
    eta: left ? `还要${left}` : key === 'stocks' ? '剩余时间还在估算' : phase.estimate,
    label: `正在后台同步${done}`,
    paused: false,
  }
}

/**
 * 核心主题 ETF 的日线由“同步今日数据”顺带更新（只给几秒预算，首次常常补不全），
 * 全市场日线回填会一并拉取场内 ETF，所以一键操作仍是回填。
 */
export const THEME_ETF_REMEDY = '回填全市场日线时会一并补齐这些 ETF；「同步今日数据」也会顺带更新，但每次只有几秒，首次常常补不全'

export const FACTOR_RESEARCH_IMPACT = '看不到哪个因子在 A 股真正有效（Rank IC、五分位收益与有效期都需要足够多的股票和月份）'
export const BREADTH_IMPACT = '涨跌家数、站上均线比例只反映少数几只股票，不能代表全市场；温度计的“广度”维度也会缺失'

/**
 * 把列表拆成“有数据”与“没数据”两组：没数据的行不再逐行显示“—”，而是合并成一句“另有 N 只暂无数据”。
 * 保持原有顺序。
 */
export function splitByData<T>(rows: readonly T[], hasData: (row: T) => boolean): { ready: T[]; missing: T[] } {
  const ready: T[] = []
  const missing: T[] = []
  for (const row of rows) (hasData(row) ? ready : missing).push(row)
  return { ready, missing }
}

/** “另有 N 只暂无数据：A、B、C 等”这样的一行汇总；最多列出 limit 个名称。 */
export function missingSummary(names: readonly string[], unit = '只', limit = 4): string {
  if (names.length === 0) return ''
  const shown = names.slice(0, limit).join('、')
  return `另有 ${names.length} ${unit}暂无本地数据：${shown}${names.length > limit ? ' 等' : ''}`
}
