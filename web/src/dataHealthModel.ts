// V4 数据健康中心的纯逻辑（可被 node --test 直接导入）：状态文字与色调、问题排序与分组、顶栏状态点、一行摘要。
import type { DataHealth, DataHealthDomain, DataHealthStatus, JobStatus } from './api/types'

export const HEALTH_STATUS_TEXT: Record<DataHealthStatus, string> = {
  ok: '正常', stale: '已过期', missing: '缺失', partial: '不完整', suspect: '可疑', disabled: '未启用', idle: '暂无样本',
}

const SEVERITY: Record<DataHealthStatus, number> = { missing: 4, stale: 3, partial: 2, suspect: 1, ok: 0, disabled: 0, idle: 0 }
// 分组优先级：温度与仓位建议直接依赖的核心指标排最前，其次证券与日线、资讯与行情、数值一致性（v5-D：两个来源对比、
// 休市时段不该变的数、K 线量为 0、分时根数）、其他。
const GROUP_RANK: Record<string, number> = { 核心指标: 0, 证券与日线: 1, 资讯与行情: 2, 数值一致性: 3, 其他: 4 }
const groupRank = (group: string) => GROUP_RANK[group] ?? 5

export function isProblem(status: DataHealthStatus): boolean {
  return SEVERITY[status] > 0
}

/** 标签色调：缺失为红，过期、不完整、可疑为黄，未启用与暂无样本为灰。 */
export function healthTone(status: DataHealthStatus): 'ok' | 'warn' | 'bad' | 'muted' {
  if (status === 'ok') return 'ok'
  if (status === 'missing') return 'bad'
  if (status === 'disabled' || status === 'idle') return 'muted'
  return 'warn'
}

export type HealthGroups = {
  /** 需要处理的问题（核心指标在前；同组按严重程度从高到低，可修复的在前）。 */
  problems: DataHealthDomain[]
  /** 正在由后台任务补齐的问题：显示进度，不给修复按钮。 */
  syncing: DataHealthDomain[]
  /** 影响很小的问题：不触发横幅或顶栏警示，展开后再显示数量。 */
  minor: DataHealthDomain[]
  /** 正常、未启用或暂无样本：默认折叠。 */
  healthy: DataHealthDomain[]
}

export function groupDomains(domains: DataHealthDomain[] | null | undefined): HealthGroups {
  const out: HealthGroups = { problems: [], syncing: [], minor: [], healthy: [] }
  for (const domain of domains ?? []) {
    if (!isProblem(domain.status)) out.healthy.push(domain)
    else if (domain.syncing) out.syncing.push(domain)
    else if (domain.minor) out.minor.push(domain)
    else out.problems.push(domain)
  }
  out.problems.sort((a, b) => groupRank(a.group) - groupRank(b.group) || SEVERITY[b.status] - SEVERITY[a.status] || Number(!!b.fix) - Number(!!a.fix))
  return out
}

/** 退避期间页面也要发现自动重试的结果。只读健康缓存，不向中证发请求。 */
export function totalReturnPollMs(domains?: DataHealthDomain[]) {
  const tr = domains?.find((d) => d.domain === 'core.hs300_tr')
  if (!tr || !isProblem(tr.status)) return null
  return tr.syncing ? 10_000 : tr.recover ? 60_000 : null
}

/** 同步期间该项不在异常表中。保留可用的中证实值覆盖率和补齐说明入口。 */
export function totalReturnProgress(syncing: DataHealthDomain[]) {
  const tr = syncing.find((d) => d.domain === 'core.hs300_tr')
  if (!tr?.detail) return null
  const coverage = coverageText(tr.coverage)
  return { text: ['沪深300 全收益', '中证实值' + (coverage ? ' ' + coverage : ''), tr.note].filter(Boolean).join(' · '), detail: tr.detail }
}

/** 未完成的工作单列进度，不进入异常表，也不提前报全部正常。 */
export function healthProgress(health: DataHealth | null | undefined, job?: JobStatus | null): string {
  if (health?.initPaused) return '初始化已暂停'
  const history = job?.state === 'running' && (job.phase === 'derived' || job.kind === 'derived' || job.kind === 'init-derived')
  if (history) return health?.initializing ? '初始化中，正在重算历史数据' : '正在重算历史数据'
  if (health?.initializing) return health.initPhase ? `首次初始化中 · ${health.initPhase}` : '首次初始化中'
  const n = health?.domains.filter((d) => d.syncing && isProblem(d.status)).length
  return n ? `${n} 项正在后台补齐` : ''
}

/** 首页与数据健康页顶部的一行摘要。 */
export function healthSummary(health: DataHealth | null | undefined): string {
  if (!health) return ''
  const { problems, syncing, minor } = groupDomains(health.domains)
  if (problems.length === 0) {
    if (health.initPaused) return '初始化已暂停，到数据健康页继续初始化'
    if (health.initializing) return `首次初始化中${health.initPhase ? `（${health.initPhase}）` : ''}，完成的部分会自动解锁`
    if (syncing.length > 0) return `${syncing.map((d) => d.label).join('、')} 正在后台补齐`
    if (minor.length) return `${minor.length} 项轻微异常 · 截至 ${health.expected}`
    return `数据完整 · 截至 ${health.expected}`
  }
  const first = problems[0]
  const reason = first.lastError?.plain || first.detail
  const lead = `${first.label}${HEALTH_STATUS_TEXT[first.status]}${reason ? `（${reason}）` : ''}`
  return problems.length === 1 ? `1 项数据有问题：${lead}` : `${problems.length} 项数据有问题：${lead} 等`
}

/** 覆盖率文字；不适用时返回空串（不显示“—”或 0）。 */
export function coverageText(coverage: number | null | undefined): string {
  if (coverage == null || !Number.isFinite(coverage)) return ''
  const pct = coverage * 100
  return `${pct >= 99.95 || pct === 0 ? pct.toFixed(0) : pct.toFixed(1)}%`
}

/** 卡片里的一句话原因：优先最近错误的白话说明，其次后端给的说明。 */
export function domainReason(domain: DataHealthDomain): string {
  if (domain.lastError?.plain && domain.detail && !domain.detail.includes(domain.lastError.plain)) return `${domain.detail}；${domain.lastError.plain}`
  return domain.lastError?.plain || domain.detail || ''
}
