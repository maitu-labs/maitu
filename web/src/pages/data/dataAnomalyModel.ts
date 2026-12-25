// v5 W10（方案 6.8、设计稿 06）：数据健康页“异常表”的展示逻辑。只把 /api/data/health 的字段排成一行一行，
// 不改判定口径（口径在 dataHealthModel.ts 与后端，含 D 包的“数值一致性”组）。纯函数，node --test 直接导入。
import type { DataHealthDomain } from '../../api/types'
import { HEALTH_STATUS_TEXT, coverageText, domainReason, healthTone } from '../../dataHealthModel.ts'

export type AnomalyRow = {
  key: string
  label: string
  /** 口径说明：只放在数据项名称的 L1 悬停里。 */
  note?: string
  group: string
  /** 状态列：补齐中 / 已过期 / 缺失 / 不完整 / 可疑。 */
  status: string
  tone: 'ok' | 'warn' | 'bad' | 'muted'
  syncing: boolean
  /** 缺口：“停在 12-16（应有 12-18）· 覆盖 87.5%”；接口没有日期时为空串。 */
  gap: string
  /** 原因（白话）：最近错误的白话说明或后端给的说明。 */
  reason: string
  /** 原始错误串与时间：只放在 L1 悬停里。 */
  raw?: string
  rawAt?: string
  /** 影响哪些页面或结论。 */
  affects: string
  fix?: { label: string; estimate?: string }
  /** 什么时候自动恢复（后端给的白话）：没有一键修复时必有；有按钮时（例如今日例行同步）写在按钮下面。 */
  recover?: string
}

/** 同一年的日期只写月-日（表格里更紧凑）；跨年或不是 YYYY-MM-DD 时原样。 */
export function shortDate(date: string | undefined, ref?: string): string {
  if (!date) return ''
  const m = /^(\d{4})-(\d{2}-\d{2})$/.exec(date)
  if (!m) return date
  const year = /^(\d{4})-/.exec(ref ?? '')?.[1]
  return !ref || year === m[1] ? m[2] : date
}

/** 缺口一句：最新日期落后时写“停在 X（应有 Y）”，覆盖率不满时加“覆盖 N%”。 */
export function anomalyGap(domain: Pick<DataHealthDomain, 'latest' | 'expected' | 'coverage'>): string {
  const parts: string[] = []
  const { latest, expected } = domain
  if (latest && expected && latest !== expected) parts.push(`停在 ${shortDate(latest, expected)}（应有 ${shortDate(expected, expected)}）`)
  else if (latest) parts.push(`最新 ${shortDate(latest, expected)}`)
  const coverage = domain.coverage
  if (coverage != null && Number.isFinite(coverage) && coverage < 0.9995) parts.push(`覆盖 ${coverageText(coverage)}`)
  return parts.join(' · ')
}

/**
 * 原因：缺口一列已经写了“停在 X（应有 Y）”时，去掉原因里重复说日期的那一段（后端说明常以“最新数据停在 …”开头），
 * 只留为什么（例如“东方财富：长时间无响应（超时）”）。去完为空时保留原文，不让原因列空着。
 */
export function anomalyReason(domain: DataHealthDomain, gap: string): string {
  const reason = domainReason(domain)
  if (!gap.startsWith('停在') || !domain.latest) return reason
  const kept = reason.split(/[；;]/).map((s) => s.trim()).filter((s) => s && !s.includes(domain.latest!))
  return kept.length ? kept.join('；') : reason
}

/** v7 W1：接口在没有一键修复时给的“什么时候自动恢复”（recover）。 */
export type DataHealthDomainWithRecover = DataHealthDomain & { recover?: string }

export function anomalyRow(domain: DataHealthDomainWithRecover): AnomalyRow {
  const gap = anomalyGap(domain)
  return {
    key: domain.domain,
    label: domain.label,
    note: domain.note || undefined,
    group: domain.group || '其他',
    status: domain.syncing ? '补齐中' : HEALTH_STATUS_TEXT[domain.status],
    tone: domain.syncing ? 'muted' : healthTone(domain.status),
    syncing: !!domain.syncing,
    gap,
    reason: anomalyReason(domain, gap),
    raw: domain.lastError?.raw || undefined,
    rawAt: domain.lastError?.at || undefined,
    affects: (domain.affects ?? []).join('、'),
    fix: domain.fix && !domain.syncing ? { label: domain.fix.label, estimate: domain.fix.estimate } : undefined,
    recover: domain.recover || (!domain.fix && !domain.syncing ? '请点“重新检查”，仍有问题可在系统菜单反馈' : undefined),
  }
}

export type AnomalySection = { group: string; rows: AnomalyRow[] }

/**
 * 需要处理的项（groupDomains 已排好序：核心指标在前）+ 正在补齐的项，按分组切段，保持原顺序。
 * 只有一个分组时调用方不画分组标题行。
 */
export function anomalySections(problems: DataHealthDomain[], syncing: DataHealthDomain[] = []): AnomalySection[] {
  const byGroup = new Map<string, AnomalyRow[]>()
  for (const domain of [...problems, ...syncing]) {
    const row = anomalyRow(domain)
    const rows = byGroup.get(row.group)
    if (rows) rows.push(row)
    else byGroup.set(row.group, [row])
  }
  return [...byGroup].map(([group, rows]) => ({ group, rows }))
}

/** 页头状态徽标：“4 项异常”“初始化中”“个别数据缺失”（只有影响很小的项）“全部正常”。 */
export function anomalyBadge(problemCount: number, initializing: boolean, minorCount = 0): { text: string; tone: 'warn' | 'ok' | 'muted' } {
  if (problemCount > 0) return { text: `${problemCount} 项异常`, tone: 'warn' }
  if (initializing) return { text: '初始化中', tone: 'muted' }
  if (minorCount > 0) return { text: '个别数据缺失', tone: 'muted' }
  return { text: '全部正常', tone: 'ok' }
}
