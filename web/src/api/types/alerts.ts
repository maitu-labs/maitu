// 价格告警。
import type { USQuote } from './us.ts'

export type AlertTarget = { kind: 'stock' | 'fund' | 'crypto' | 'us'; code: string; name: string }
export type AlertMetric = 'price' | 'change_pct' | 'pe_pct' | 'rsi14'
export type PriceAlertInput = AlertTarget & {
  metric: AlertMetric; op: 'gte' | 'lte'; threshold: number; cooldownMin: number; enabled: boolean; note: string
}
export type PriceAlert = PriceAlertInput & { id: number; createdAt: number; lastTriggeredAt: number }
export type PriceAlertLog = AlertTarget & { id: number; alertId: number; metric: AlertMetric; value: number; message: string; triggeredAt: number }
export type AlertWatchStatus = { topic: string; message: string }
export type CompositeMetric = 'price' | 'change_pct' | 'ma20' | 'rsi14' | 'valuation_pct' | 'thermo_tier' | 'factor_rank' | 'news_important' | 'funding_annual' | 'oi_growth_24h' | 'basis_pct' | 'perp_signal'
export type CompositeCondition = { kind: 'stock' | 'fund' | 'crypto' | 'index'; code: string; metric: CompositeMetric; op: 'gte' | 'lte' | 'gt' | 'lt' | 'cross_up' | 'cross_down'; threshold: number; rankN?: number; windowHours?: number; venue?: string }
export type CompositeAlert = { id: number; name: string; logic: 'and' | 'or'; conditions: CompositeCondition[]; enabled: boolean; cooldownMin: number; muteStart?: string; muteEnd?: string; lastTriggeredAt: number; createdAt: number; dailyNote?: string }

// v8-G4：美股告警规则的监控状态与现价（GET /api/alerts/us-watch，键为美股代码）。
export type USAlertWatchItem = {
  /** paused：美股插件没装或已停用；closed：不在美股常规时段；stale：常规时段内取不到报价；waiting：开盘 10 分钟后仍只有停在昨收的报价；watching：监控中。 */
  state: 'paused' | 'closed' | 'stale' | 'waiting' | 'watching'
  message: string
  /** 上次在常规时段内收到报价的时刻（Unix 毫秒，不论能否评估）。 */
  lastAt?: number
  quote?: USQuote
}
