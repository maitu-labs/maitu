// V3 首次初始化进度的纯展示逻辑（无 React 依赖，供 node --test 直接导入）。
import type { InitPhase, InitPhaseState, InitStatus } from './api/types'

export const INIT_PHASE_STATE_TEXT: Record<InitPhaseState, string> = {
  pending: '等待中',
  running: '进行中',
  done: '已完成',
  partial: '部分完成，稍后自动重试',
  failed: '多次重试仍失败',
  skipped: '已跳过',
}

/** 初始化进行中或暂停时需要展示进度。 */
export function initVisible(status: InitStatus | null | undefined): boolean {
  return status?.state === 'running' || status?.state === 'paused'
}

/** 冷开时健康检查不能区分暂停与已完成，状态读取失败后降频重取。 */
export function initPollMs(query: { data?: InitStatus; error?: unknown }, initializing: boolean) {
  if (query.error) return 15_000
  return initializing || initVisible(query.data) ? 5_000 : null
}

/**
 * 各阶段“有结果”的状态签名：某个阶段结束（含部分完成），或部分完成的阶段重试后变成完成时签名会变，
 * 页面据此重新加载数据。只比较数量会漏掉“部分完成 → 完成”。
 */
export function initSettledSignature(status: InitStatus | null | undefined): string {
  return (status?.phases ?? [])
    .filter((phase) => phase.state === 'done' || phase.state === 'partial' || phase.state === 'skipped' || phase.state === 'failed')
    .map((phase) => `${phase.key}:${phase.state}`)
    .join(',')
}

export function formatDuration(seconds: number | undefined): string {
  const s = Math.round(seconds ?? 0)
  if (s <= 0) return ''
  if (s >= 3600) return `约 ${Math.floor(s / 3600)} 小时 ${Math.floor((s % 3600) / 60)} 分`
  if (s >= 60) return `约 ${Math.ceil(s / 60)} 分钟`
  return `约 ${s} 秒`
}

/** 完成比例（0–100）。向下取整：没做完时不会显示 100%。 */
export function percentOf(done: number, total: number): number {
  return Math.max(0, Math.min(100, Math.floor((done / total) * 100)))
}

/** 有进度条的阶段：全市场日线的两遍（只）与行业分类（个行业）。 */
export function initHasProgress(phase: InitPhase): boolean {
  return (phase.key === 'stocks' || phase.key === 'history' || phase.key === 'boards') && phase.state !== 'done' && phase.state !== 'skipped' && initPhasePercent(phase) !== null
}

/** 全市场日线、行业分类的完成比例（0–100）；没有清单时返回 null。 */
export function initPhasePercent(phase: InitPhase): number | null {
  if (!phase.total || phase.total <= 0) return null
  return percentOf(phase.done ?? 0, phase.total)
}

/** 一行结论：现在在做什么、做到哪了。 */
export function initHeadline(status: InitStatus): string {
  const total = status.phases.length
  const settled = status.phases.filter((phase) => phase.state === 'done' || phase.state === 'skipped').length
  const current = status.phases.find((phase) => phase.key === status.current) ?? status.phases.find((phase) => phase.state === 'running')
  switch (status.state) {
    case 'running':
      return current ? `正在初始化：${current.label}（已完成 ${settled}/${total} 个阶段）` : `初始化进行中（已完成 ${settled}/${total} 个阶段）`
    case 'paused':
      return `初始化已暂停（已完成 ${settled}/${total} 个阶段），已写入的数据保留`
    case 'done':
      return status.phases.some((phase) => phase.state === 'failed') ? '初始化结束，个别阶段未成功' : '初始化完成'
    default:
      return status.needed ? '还没有核心历史数据，需要先初始化' : '数据已就绪'
  }
}

const settled = (phase: InitPhase | undefined) => !phase || phase.state === 'done' || phase.state === 'skipped' || phase.state === 'failed'

/**
 * 长历史还没就绪（接口的 longHistoryPending，后端唯一的判断），并且第一遍（最近一年多）已经做完：选股、看盘能用，
 * 回测、因子、市场广度和多年分位还要等。返回“更早的历史日线”这个阶段（给进度用）；不在这个状态时返回 null。
 * 不从各阶段的状态去猜是否就绪：第二遍重试用尽、或初始化已结束而每日同步还在补时，阶段状态和实际不一致。
 */
export function initHistoryPending(status: InitStatus | null | undefined): InitPhase | null {
  if (!status?.longHistoryPending) return null
  const stocks = status.phases.find((p) => p.key === 'stocks')
  const history = status.phases.find((p) => p.key === 'history')
  if (!history || (stocks && !settled(stocks))) return null
  return history
}

/** 历史还在补时的一句话：现在能用什么、还要等什么、大约多久。 */
export function initHistoryNote(status: InitStatus | null | undefined): string {
  const history = initHistoryPending(status)
  if (!history || !status) return ''
  const eta = status.state === 'running' && !settled(history) ? formatDuration(status.etaSec) : ''
  const progress = history.total && !settled(history) ? `（已补全 ${history.done ?? 0} / ${history.total} 只）` : ''
  return `选股、看盘可以用了；更早的历史日线还在补${progress}，回测、因子、市场广度和多年估值分位${eta ? `${eta.replace('约 ', '约还要 ')}` : '要等它补完'}`
}

/** 进度带里补的一句：估值阶段先下载几十个财报文件，百分比看不出来，写明做到哪了；历史还在补时写明现在能用什么。 */
export function initNow(status: InitStatus): string {
  const phase = status.phases.find((p) => p.key === 'valuation' && p.state === 'running')
  if (status.state === 'running' && phase?.detail?.startsWith('正在')) return phase.detail
  return initHistoryNote(status)
}

/** 某个阶段的说明：进度、预计耗时或最近的结果。 */
export function initPhaseNote(phase: InitPhase, status: InitStatus): string {
  if (phase.key === 'stocks' && phase.total && phase.state !== 'done' && phase.state !== 'skipped') {
    const eta = formatDuration(status.etaSec)
    return `已有日线 ${phase.done ?? 0} / ${phase.total} 只（含场内基金）${eta ? ` · 预计还需${eta}` : ''}`
  }
  if (phase.key === 'history' && phase.total && phase.state !== 'done' && phase.state !== 'skipped') {
    // 剩余时间只在第二遍真的在做时才有：第一遍还没完时接口里的 etaSec 是第一遍的。
    const eta = settled(status.phases.find((p) => p.key === 'stocks')) ? formatDuration(status.etaSec) : ''
    return `历史已补全 ${phase.done ?? 0} / ${phase.total} 只（含场内基金）${eta ? ` · 预计还需${eta}` : ''}`
  }
  const expected = phase.estimate.startsWith('约') ? `预计${phase.estimate}` : `预计 ${phase.estimate}`
  if (phase.state === 'pending') return expected
  if (phase.state === 'running') return phase.detail || expected
  return phase.detail ?? ''
}
