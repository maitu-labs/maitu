// 模拟盘全局风控规则的表单转换与摘要（纯函数，node --test 见 simRisk.test.mjs）。
import type { SimRiskRules, SimRiskUsage } from '../../api'
import { secLabel } from '../../ui/secNameModel.ts'

// 名单文本 → 6 位代码数组：支持逗号、空白、顿号、换行分隔，去重保序；返回 { codes, invalid }。
export function parseCodeList(text: string): { codes: string[]; invalid: string[] } {
  const codes: string[] = []
  const invalid: string[] = []
  for (const raw of String(text ?? '').split(/[\s,，、;；]+/)) {
    const code = raw.trim()
    if (!code) continue
    if (!/^\d{6}$/.test(code)) {
      if (!invalid.includes(code)) invalid.push(code)
      continue
    }
    if (!codes.includes(code)) codes.push(code)
  }
  return { codes, invalid }
}

export function formatCodeList(codes: string[] | undefined): string {
  return (codes ?? []).join(', ')
}

// 生效规则的中文摘要；没有任何限制时返回空数组。
export function riskSummary(rules: SimRiskRules | null | undefined): string[] {
  if (!rules) return []
  const out: string[] = []
  if (rules.halted) out.push(`已熔断${rules.haltReason ? `（${rules.haltReason}）` : ''}：暂停买入与自动跟单，仅允许人工卖出降仓`)
  if (rules.maxDailyBuy > 0) out.push(`单日买入 ≤ ${Number(rules.maxDailyBuy).toLocaleString('zh-CN')} 元`)
  if (rules.maxPositionPct > 0) out.push(`单标的持仓 ≤ 总资产 ${rules.maxPositionPct}%`)
  if (rules.maxDailyOrders > 0) out.push(`单日委托 ≤ ${rules.maxDailyOrders} 笔`)
  if (rules.whitelist?.length) out.push(`白名单 ${rules.whitelist.length} 只`)
  if (rules.blacklist?.length) out.push(`黑名单 ${rules.blacklist.length} 只`)
  if (rules.rejectST) out.push('禁止买入 ST / 退市整理股')
  return out
}

export const EMPTY_RISK_RULES: Readonly<SimRiskRules> = Object.freeze({ halted: false, maxDailyBuy: 0, maxPositionPct: 0, maxDailyOrders: 0, whitelist: [], blacklist: [], rejectST: false })

// ---------- V15：风控额度进度条 ----------

export type QuotaTone = 'ok' | 'warn' | 'bad' | 'none'
export type QuotaBar = {
  key: 'dailyBuy' | 'position' | 'dailyOrders'
  label: string
  /** 已用 / 上限的比例（0–1 以上）；没有设上限时为 null（只显示已用，不画 0/0）。 */
  ratio: number | null
  tone: QuotaTone
  usedText: string
  limitText: string
  /** 进度条下方的一句话：还剩多少，或“未设上限”。 */
  remainText: string
  /** 口径说明（悬停）。 */
  hint: string
  /** 单标的占比：占比最高的证券代码。 */
  code?: string
}

const yuan = (x: number) => {
  const abs = Math.abs(x)
  if (abs >= 1e8) return `${(x / 1e8).toFixed(2)} 亿元`
  if (abs >= 1e4) return `${(x / 1e4).toFixed(2)} 万元`
  return `${Math.round(x).toLocaleString('zh-CN')} 元`
}

export function quotaTone(ratio: number | null): QuotaTone {
  if (ratio == null || !Number.isFinite(ratio)) return 'none'
  if (ratio >= 1 - 1e-9) return 'bad'
  if (ratio >= 0.8) return 'warn'
  return 'ok'
}

/**
 * 由后端 riskUsage（与 sim.Checkers 同口径）生成三条额度进度条：单日买入、单标的占比（取占比最高的一只）、当日笔数。
 * 上限为 0 表示不限：不画比例，只写已用量和“未设上限”。names 用于给单标的占比标上证券名称。
 */
export function quotaBars(u: SimRiskUsage | null | undefined, names: Record<string, string> = {}): QuotaBar[] {
  if (!u) return []
  const ratio = (used: number, limit: number) => (limit > 0 ? Math.max(0, used) / limit : null)
  const buyRatio = ratio(u.dailyBuy, u.maxDailyBuy)
  const top = u.positions?.[0]
  const topPct = top?.pct ?? 0
  const posRatio = ratio(topPct, u.maxPositionPct)
  const orderRatio = ratio(u.dailyOrders, u.maxDailyOrders)
  const topName = top ? secLabel(top.code, names[top.code]) : ''
  return [
    {
      key: 'dailyBuy', label: '今日买入', ratio: buyRatio, tone: quotaTone(buyRatio),
      usedText: yuan(u.dailyBuy), limitText: u.maxDailyBuy > 0 ? yuan(u.maxDailyBuy) : '不限',
      remainText: u.maxDailyBuy > 0 ? (u.dailyBuy >= u.maxDailyBuy ? '今日买入额度已用完' : `今天还能买入约 ${yuan(u.maxDailyBuy - u.dailyBuy)}`) : '未设上限',
      hint: '今天提交的待成交与已成交买单，按最新收盘价估算（已撤、已拒不计）',
    },
    {
      key: 'position', label: '单只最高占比（含待成交）', ratio: posRatio, tone: quotaTone(posRatio), code: top?.code,
      usedText: top ? `${topPct.toFixed(1)}%` : '空仓', limitText: u.maxPositionPct > 0 ? `${u.maxPositionPct}%` : '不限',
      remainText: !top ? (u.maxPositionPct > 0 ? `每只最多占总资产 ${u.maxPositionPct}%` : '未设上限')
        : u.maxPositionPct > 0 ? `${topName}${topPct >= u.maxPositionPct ? ' 已到上限，不能再买' : ` 还能加到 ${u.maxPositionPct}%`}` : `${topName} · 未设上限`,
      hint: '持仓加待成交买单按最新收盘价估算，占账户总资产的比例；与下单时的风控检查同口径',
    },
    {
      key: 'dailyOrders', label: '今日委托笔数', ratio: orderRatio, tone: quotaTone(orderRatio),
      usedText: `${u.dailyOrders} 笔`, limitText: u.maxDailyOrders > 0 ? `${u.maxDailyOrders} 笔` : '不限',
      remainText: u.maxDailyOrders > 0 ? (u.dailyOrders >= u.maxDailyOrders ? '今日委托笔数已用完' : `今天还能下 ${u.maxDailyOrders - u.dailyOrders} 笔`) : '未设上限',
      hint: '今天提交的全部委托（含已撤、已拒）',
    },
  ]
}
