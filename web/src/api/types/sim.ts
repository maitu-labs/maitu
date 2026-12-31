// 模拟盘。
import type { Num } from './common.ts'
import type { CustomSpec, RotationSpec } from './strategy.ts'

export type SimRiskRules = {
  halted: boolean; haltReason?: string; haltedAt?: string
  maxDailyBuy: number; maxPositionPct: number; maxDailyOrders: number
  whitelist: string[]; blacklist: string[]; rejectST: boolean
}
export type SimParams = {
  commissionRate: number; minCommission: number; stampDuty: number; slippageBps: number; lotSize: number
  expireDays: number; maxOrderAmount: number; checkPriceLimit?: boolean
}
export type SimFollowMode = 'off' | 'proposal' | 'auto_sim'
export type SimAccount = { id: number; name: string; cash: number; start: string; params: SimParams; note: string; createdAt: string; followStrategyId: number; followMode: SimFollowMode }
export type SimOrder = {
  id: number; code: string; kind: string; side: 'buy' | 'sell'; qty: number; placedDate: string; source: string; note?: string
  status: 'pending' | 'filled' | 'rejected' | 'expired' | 'canceled'; fillDate?: string; fillPrice?: number; amount?: number; fee?: number; reason?: string
  reviewTags?: string; reviewNote?: string
}
export type SimJournalGroup = { label: string; fills: number; sales: number; pnl: number; avgPnl: Num; winRate: Num }
export type SimJournalSale = {
  pnl: number; holdDays: number
  move?: { days: number; to?: string; stock?: number; bench?: number; note?: string }
}
export type SimJournalStats = { tags: SimJournalGroup[]; holds: SimJournalGroup[]; months: SimJournalGroup[]; sales?: Record<number, SimJournalSale> }
export type SimPosition = { code: string; kind: string; qty: number; cost: number; price: number; priceDate: string; value: number; pnl: number }
export type SimPositionUsage = { code: string; kind: string; value: number; pct: number }
export type SimRiskUsage = {
  date: string; halted: boolean; haltReason?: string
  dailyBuy: number; maxDailyBuy: number; dailyOrders: number; maxDailyOrders: number; maxPositionPct: number
  equity: number; positions: SimPositionUsage[]
}
export type SimStats = {
  totalRet: number; cagr: Num; vol: Num; maxDD: number; sharpe: Num; benchRet: Num; excessRet: Num; filledOrders: number; tradingDays: number
}
export type SimView = {
  replayVersion: string
  /** 从开户日到 cutoff 前，交易日历有而回放曲线没有的日期。 */
  replayMissingDays?: string[]
  replayCalendarUnavailable?: boolean
  account: SimAccount
  state: { cash: number; positions: SimPosition[] | null; equity: number; realized: number; fees: number; curve: { date: string; equity: number; cash: number }[] | null; asOf: string }
  stats?: SimStats
  orders: SimOrder[]
  bench: number[] | null
  names: Record<string, string>
  cutoff: string
  /** V15：当日风控额度占用（与提交时 sim.Checkers 同口径）。 */
  riskUsage?: SimRiskUsage
}
export type SimOrderInput = { code: string; kind?: string; side: 'buy' | 'sell'; qty: number; note?: string }
export type SimStrategyInput = { strategyId: number } | { spec: CustomSpec | { rotation: RotationSpec } }
export type SimPlan = {
  plan: { targets: { Code: string; Kind: string; Weight: number }[]; orders: SimOrderInput[]; note: string }
  strategy: { date: string; tier: string; base: number; overlay: number; weight: number; lastSignal?: string } | null
  names?: Record<string, string>
  /** V15：与 orders 对齐的逐笔风控预检结果，通过为空串；提交时仍会完整重新校验。 */
  checks?: string[]
  /** V15：确认提交时使用的委托来源。 */
  source?: 'manual' | 'rebalance' | 'strategy'
}
export type SimProposal = {
  id: number; accountId: number; strategyId: number; signalDate: string; mode: SimFollowMode; status: 'pending' | 'submitted' | 'rejected' | 'superseded' | 'dismissed' | 'no_orders'
  plan: SimPlan['plan'] & { prices?: Record<string, number>; priceDates?: Record<string, string> }; reason?: string
}
export type SimAttribution = {
  asOf: string; equity: number; initialCash: number; baseEquity: number
  items: { code: string; kind: string; name?: string; realized: number; unrealized: number; commission: number; stampDuty: number; sales: number; winRate: Num; avgHoldDays: Num; contribution: Num }[]
}

// v6-W1a：调仓范围与资金上限（方案 v6 §4.5）。按策略生成的调仓只动范围内、归策略名下的持仓。
/** 预览里列出的一只持仓；inScope=true 表示在策略范围内但不归它（例如手工买的那部分）。 */
export type RebalanceHolding = { code: string; name: string; qty: number; value: number; inScope?: boolean }
/** 调仓预览的范围信息（from-strategy / from-multifactor / rebalance 响应顶层都带）。 */
export type RebalanceScopeInfo = {
  scope?: { codes: string[] }
  /** 资金上限（占账户总资产，0–1）。 */
  allocPct?: number
  /** 总资产 × 资金上限（元）。 */
  budget?: number
  /** 策略目标仓位（相对资金上限）。 */
  targetWeight?: number
  strategyKey?: string
  strategyName?: string
  /** 未保存的回测策略：只买不卖。 */
  buyOnly?: boolean
  /** 这次调仓不会动的持仓。 */
  protected?: RebalanceHolding[]
  /** 目标组合之外的持仓：不带 confirmSellOthers 时不卖。 */
  outOfTarget?: RebalanceHolding[]
}
export type SimStrategyScopedInput = SimStrategyInput & { allocPct?: number; strategyKey?: string }
export type SimStrategyScopedPreview = RebalanceScopeInfo & {
  plan: SimPlan['plan'] & { prices?: Record<string, number> }
  date: string
  confirm: string
  names?: Record<string, string>
}
/** /api/sim/accounts/{id}/rebalance 的请求：目标组合与代理 ETF 方式下，confirmSellOthers=true 才卖目标之外的持仓。 */
export type SimRebalanceScopedBody = { portfolioId?: number; strategyCode?: string; useThermometer?: boolean; followAdvice?: boolean; confirmSellOthers?: boolean }
/** /rebalance 的响应：原有字段加范围信息（目标组合两种方式带 outOfTarget）。 */
export type SimPlanScoped = SimPlan & RebalanceScopeInfo & { plan: SimPlan['plan'] & { prices?: Record<string, number> } }
/** GET /api/sim/accounts/{id} 的 owned：证券代码 → 各策略名下的数量（与调仓同一口径）；持仓数量减去合计为手工部分，没有条目的持仓全部是手工。 */
export type SimHoldingOwner = { strategyKey: string; strategyName: string; qty: number }
export type SimHoldingOwners = Record<string, SimHoldingOwner[]>

// v6-W1b：多策略跟踪（一个账户至多 4 条绑定，资金上限合计 ≤100%；方式：只记录 / 提案审批 / 自动模拟）。
export type SimBindingMode = 'track' | 'proposal' | 'auto_sim'
/** 体检结论：none 为当前版本还没有体检；温度计为 unsupported（不拦自动模拟）。多因子 v7 起有 3 项体检，按结论拦。 */
export type SimCheckStatus = 'updating' | 'pass' | 'caution' | 'fail' | 'unsupported' | 'none'
/** 策略的上线记录摘要（按当前版本统计，命中和超额分别计数）。 */
export type SimStrategyLive = {
  tracking: boolean; since?: string; recorded: number; matured: number; estimated?: number; minSamples: number; firstDue?: string; horizon: number
  note?: string; hitN: number; hits: number; excessN: number
  hitRate: number | null; avgExcess: number | null; verdict: 'none' | 'collecting' | 'win' | 'lose' | 'tie' | 'unknown'
}
/** 最近一次收盘评估的目标（权重相对资金上限）。 */
export type SimTrackState = { date: string; specVersion: string; weight: number; targets: { Code: string; Kind: string; Weight: number }[] }
export type SimBindingInfo = {
  id: number; accountId: number; strategyKey: string; allocPct: number; mode: SimBindingMode; createdAt: string; updatedAt: string
  /** 从旧单策略跟随迁来、资金上限沿用 100% 还没改过。 */
  migrated?: boolean
  strategyName: string; kind: string; kindLabel: string; source: string; specVersion?: string; checkStatus: SimCheckStatus
  /** 非空时这条策略不能选“自动模拟”（原因）。 */
  autoBlocked?: string
  gone?: boolean
  ownedValue: number; ownedCodes: number
  target: SimTrackState | null
  /** 最近一个收盘日因为分数或日线不完整没有评估：text 直接显示，tip 放悬停；long 非空表示同一维连续两天以上取不到，单独醒目提示。 */
  hold?: { date: string; text: string; tip: string; closed: boolean; long?: string }
  nextEvalAt: string
  live: SimStrategyLive
}
export type SimBindingsResp = { bindings: SimBindingInfo[]; max: number; allocUsed: number; nextEvalAt: string }
export type SimBindingInput = { strategyKey: string; allocPct: number; mode: SimBindingMode; specVersion?: string }
export type SimBindingSnapshot = Pick<SimBindingInfo, 'id' | 'accountId' | 'strategyKey' | 'allocPct' | 'mode' | 'createdAt' | 'updatedAt' | 'migrated'>
export type SimBindingBudget = { bindings: SimBindingSnapshot[]; max: number; equity: number }
/** 立即试算：按最近一个收盘算一次调仓清单，只预览，不生成提案、不下单。 */
export type SimBindingPreview = RebalanceScopeInfo & {
  plan: SimPlan['plan'] & { prices?: Record<string, number>; reservedCash?: number; emptyReason?: string } & RebalanceScopeInfo
  date: string; nextEvalAt: string; checks: string[]; names: Record<string, string>
  checkStatus: SimCheckStatus; autoBlocked?: string; mode: SimBindingMode
  /** 非空时那天的数据不完整（写明缺什么）。 */
  gap?: string
}
/** 提案（v6）：带策略 key、名称、出提案时的体检结论与下一次评估时间。 */
export type SimProposalV6 = Omit<SimProposal, 'mode' | 'plan'> & {
  mode: SimBindingMode; strategyKey: string; strategyName: string; nextEvalAt: string; specVersion?: string; checkStatus?: SimCheckStatus
  plan: SimProposal['plan'] & RebalanceScopeInfo
}
/** 绑定对话框用的策略清单（GET /api/strategies 的子集字段）。 */
export type SimBindableStrategy = {
  specVersion: string
  key: string; kind: string; kindLabel: string; source: 'builtin' | 'user' | 'ai'; name: string; summary: string
  target: { kind: string; code?: string; name: string; codes?: string[] } | null
  copyable: boolean; hidden: boolean
  pendingNote?: string
  check: { status?: SimCheckStatus } | null
  bindings: { accountId: number; accountName: string; allocPct: number; mode: string }[]
}

// ---- v7-W6：GET /api/sim/accounts/{id}/live（持仓页盘中估值，方案 5.1）----
/** 一只持仓的盘中估值。金额都由服务端算；quoted=false（取不到报价或报价待核）时金额为空。 */
export type SimLiveRow = {
  code: string; kind: string; name: string; qty: number
  /** 现在能提交卖出的数量（持仓 − 待成交卖单，与提交时的风控同口径）。 */
  sellable: number
  /** 本地最近收盘与日期（收盘口径的现价）。 */
  close: number; closeDate: string
  price: number | null; preClose: number | null; pct: number | null
  value: number | null; dayPnL: number | null; pnl: number | null; pnlPct: number | null
  quoted: boolean; suspect?: boolean; quoteTime?: string
  /** quoted=false 时为什么按收盘价计：暂无报价、报价待核、停牌、今日除权。value、pnl 按 close 计，dayPnL 为空。 */
  reason?: 'missing' | 'suspect' | 'halted' | 'exrights' | 'stale'
  /** price 是已入库的当天日线收盘价（收盘后同步到这一只了）。 */
  daily?: boolean
  /** 当天还没有成交，price 就是昨收：涨跌写“无成交”，不写 0.00%。 */
  noTrade?: boolean
}
export type SimLive = {
  replayVersion: string
  asOf: string
  /** 与 /api/market/status 的 phase 同一套。 */
  phase: string; phaseLabel: string
  /** 金额按实时价估算（交易时段）。 */
  estimated: boolean
  /** 金额的口径：live 实时价估算、close 收盘后按 15:00 的收盘报价、daily 当天日线已入库；没有时金额为空，页面显示账户视图的收盘口径。 */
  basis?: 'live' | 'close' | 'daily'
  /** 金额所属的日期（YYYY-MM-DD），basis 有值时才有。 */
  day?: string
  cash: number
  equity: number | null; value: number | null; dayPnL: number | null; dayPnLPct: number | null; pnl: number | null; pnlPct: number | null
  rows: SimLiveRow[]
  missing: number; suspect: string[]
  /** 缺少当日报价的持仓数，非零时不展示当日盈亏合计。 */
  waiting?: number
  /** 按收盘价计入的持仓数（rows[].reason 非空）。 */
  atClose: number
  closeDate: string
  /** 现在提交的模拟委托在哪一天按收盘价成交（YYYY-MM-DD）。 */
  nextMatchDate: string
  note?: string
}
