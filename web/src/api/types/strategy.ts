// 策略库：自定义、轮动、多因子、体检、信号表现。
import type { RiskFreeMode } from './backtest.ts'
import type { Num } from './common.ts'

export type TrackRecordKind = 'position' | 'timing' | 'alert' | 'screener' | 'news' | 'unusual' | 'news_ai' | 'strategy'
export type TrackRecordVerdict = 'beats_baseline' | 'ties_baseline' | 'lags_baseline' | 'insufficient'
export type TrackRecordStrategy = { name: string; label: string; cagr: number; totalRet: number; maxDD: number }
/** 单类信号的回测与上线（V6 /api/track-record，战绩徽章用）：两段分开；样本不足时上线部分只有次数。 */
export type PresetTrack = TrackRecord & {
  benchmark?: string
  history?: RelativeHistory
  historyStatus?: 'pending' | 'ready' | 'unavailable' | 'error'
  status: 'matched' | 'pending' | 'insufficient' | 'unsupported' | 'mismatch' | 'error'
  from?: string
  to?: string
}

export type TrackRecord = {
  kind: TrackRecordKind
  subject: string
  horizon: number
  backtest: {
    kind: TrackRecordKind
    from: string
    to: string
    strategy?: TrackRecordStrategy
    baseline?: TrackRecordStrategy
    hold?: TrackRecordStrategy
    excess: number
    signals?: number
    hitRate?: number | null
    avgRet?: number | null
    baseRet?: number | null
    horizon?: number
    note?: string
    warnings?: string[]
    /** screener：调仓次数、其中选出股票的次数、后台回测原样方案（用于复算） */
    updating?: boolean
    periods?: number
    picked?: number
    spec?: Partial<MultiFactorSpec>
  } | null
  live: { note?: string; count: number; n: number; entryDays?: number; excessN?: number; hitN?: number; hits?: number; since?: string; horizon: number; hitRate: number | null; avgRet: number | null; avgExcess: number | null; maxDD: number | null }
  sufficient: boolean
  verdict: TrackRecordVerdict
  minSamples: number
  reason?: string
}

export type CustomTarget = { kind: 'index' | 'stock' | 'fund' | 'crypto'; code: string; name: string; venue?: string; market?: 'spot' | 'perp' }
export type CustomRuleType =
  | 'ma_cross'
  | 'price_ma'
  | 'rsi'
  | 'macd'
  | 'boll'
  | 'roc'
  | 'bias'
  | 'kdj'
  | 'drawdown'
  | 'breakout'
  | 'vol_ratio'
  | 'atr_pct'
  | 'thermo'
  | 'valuation'
  | 'pe'
  | 'pb'
  | 'roe' | 'div_yield' | 'profit_yoy' | 'debt_ratio'
export type CustomRuleOp = 'cross_up' | 'cross_down' | 'gt' | 'gte' | 'lt' | 'lte'
export type CustomRule = { type: CustomRuleType; op: CustomRuleOp; param1?: number; param2?: number; value?: number }
export type CustomSpec = {
  plugin?: string; pluginSettings?: Record<string, number>
  target: CustomTarget
  benchmark?: string
  buyLogic: 'and' | 'or'
  buyRules: CustomRule[]
  sellLogic: 'and' | 'or'
  sellRules: CustomRule[]
  positionPct: number
  buyStepPct?: number
  sellStepPct?: number
  cooldownDays?: number
  addDropPct?: number
  stopLossPct: number
  takeProfitPct: number
  trailingPct: number
  from: string
  to?: string
  split: string
  costBps: number
  execLag?: number
  riskFree?: RiskFreeMode
  initialCash?: number
  roundLots?: boolean
}
export type RotationSpec = {
  universe: string[]; lookback: number; factor: 'roc' | 'sharpe' | 'slope_r2'; frequency: 'days' | 'weekly' | 'monthly'
  every: number; top: number; weighting: 'equal' | 'inverse_vol'; filter: 'none' | 'positive' | 'ma'; filterMA: number
  safeAsset: string; costBps: number; from: string; to: string; split: string
}
export type YearlyStat = { year: string; return: number; benchmark: number; excess: number; maxDD: number }
export type RelativeHistory = {
  from: string; to: string; longest: number; current: number; peak?: string; last?: string
  years: (YearlyStat & { partial?: boolean; missing?: boolean })[]
}
export type RotationResult = {
  spec: RotationSpec; dates: string[]; equity: number[]; benchEquity: number[]; weights: Record<string, number[]>
  target: Record<string, number>; targetDate: string; turnover: number; rebalances: number; limitBlocked?: number
  summary: CustomMetrics; inSample?: CustomMetrics; outSample?: CustomMetrics; yearly: YearlyStat[]
  trades?: (CustomTrade & { code: string })[]
}
export type ComboMetrics = { totalRet: number; cagr: Num; sharpe: Num; maxDD: number; from: string; to: string }
export type ComboRun = {
  members: ({ strategyId: number } | { thermo: string })[]; weights: number[]
  rebalance: 'fixed_monthly' | 'fixed_quarterly' | 'inverse_vol_monthly' | 'inverse_vol_quarterly'
  period: { split: string; from: string; to: string; costBps?: number }
}
export type ComboResult = {
  dates: string[]; equity: number[]; drawdown: number[]; members: { name: string; equity: number[] }[]
  initialWeights: number[]; finalWeights: number[]; rebalances: number; correlation: Num[][]; split: string
  summary: ComboMetrics; inSample?: ComboMetrics; outSample?: ComboMetrics; yearly: YearlyStat[]
  comparison: { sharpeMember: string; sharpeDelta: Num; drawdownMember: string; drawdownDelta: number; benchmarkMember: string }
  costBps?: number; totalCost?: number; contributions?: number[]
}
export type CustomStrategyItem = { id: number; name: string; description: string; spec: CustomSpec & { rotation?: RotationSpec }; createdAt: string; updatedAt: string; watchEnabled: boolean; lastSignalDate?: string; lastSignalSide?: 'buy' | 'sell' | 'rebalance'; lastSignalSummary?: string }
export type StrategyIndex = { code: string; name: string }
export type CustomTrade = {
  buyDate: string; buyPrice: number; sellDate: string; sellPrice: number
  holdDays: number; ret: number; buyWhy: string; sellWhy: string; tranches?: number; open?: boolean; crossSplit?: boolean
}
export type CustomSignalMark = { date: string; signalDate?: string; side: 'buy' | 'sell' | 'cancel'; price: number; reason: string }
export type CustomMetrics = {
  period: string; from: string; to: string; days: number
  totalRet: number; cagr: Num; maxDD: number; sharpe: number; exposure: number
  trades: number; winRate: number; profitFactor: number
  benchRet: number; benchCAGR: Num; benchMaxDD: number
}
export type CustomBacktestResult = {
  ohlcFallbackDays?: number
  spec: CustomSpec; from: string; to: string; days: number
  dates: string[]; close: number[]; equity: number[]; benchEquity: number[]; position: number[]
  marks: CustomSignalMark[] | null; trades: CustomTrade[] | null
  summary: CustomMetrics; inSample?: CustomMetrics; outSample?: CustomMetrics
  yearly: YearlyStat[]
}
export type ScanAxis = { field: string; side?: 'buy' | 'sell'; rule?: number; values: number[] }
export type ScanResult = { axes: ScanAxis[]; cells: { return: number; sharpe: number; maxDD: number }[][] }
export type DiagnosticsConfig = { axis: ScanAxis; trainMonths: number; testMonths: number; stepMonths: number; runs: number }
export type WalkWindow = { trainFrom: string; trainTo: string; testFrom: string; testTo: string; selected: number; trainRet: number; testRet: number; benchRet: number; excess: number; winRate: Num }
export type StrategyDiagnosticsResult = {
  walk: { windows: WalkWindow[]; dates: string[]; equity: number[]; benchmark: number[] }
  monteCarlo: { runs: number; trades: number; seed: number; p5: number; p25: number; p50: number; p75: number; p95: number; drawdownP95: number; lossRate: number } | null
  tradeCount: number
}

/** 多因子回测的选股条件（与选股页查询参数同名），后端在每个决策日按当日截面逐期过滤股票池。 */
export type MultiFactorScreen = {
  kind?: 'stock'
  q?: string; industry?: string; board?: string; exclude?: string; prefix?: string; market?: string
  priceMin?: number; priceMax?: number; chgMin?: number; chgMax?: number; turnoverMin?: number; turnoverMax?: number; amtMax?: number
  peMin?: number; peMax?: number; pbMin?: number; pbMax?: number; pePctMax?: number; pbPctMax?: number
  mvMin?: number; mvMax?: number; ret20Min?: number; ret20Max?: number
  roeMin?: number; divYieldMin?: number; profitYoYMin?: number; debtRatioMax?: number; vol20Max?: number
  industryPePctMax?: number; aboveMa200?: '1' | '0'; watched?: boolean
}
export type MultiFactorSpec = {
  presetId?: string
  from: string; to: string; weights: Record<string, number>
  rebalance: 'monthly' | 'biweekly' | 'weekly'; topN: number; weighting: 'equal' | 'inv_vol'
  excludeST: boolean; minAvgAmount: number; maxPerIndustry: number; costBps: number; stampDutyBps: number
  screen?: MultiFactorScreen
}
export type MultiFactorPick = { code: string; name: string; industry: string; score: number; weight: number; factors: Record<string, number> }
export type MultiFactorRebalance = { decision: string; exec: string; universe: number; neutral?: string[]; picks: MultiFactorPick[]; turnover: number; cost: number; blockedBuys: string[]; blockedSells: string[]; limitBuys?: string[]; limitSells?: string[] }
export type MultiFactorSummary = {
  totalRet: number; cagr: number; vol: number; maxDD: number; sharpe: number | null; infoRatio: number | null
  annualTurnover: number; totalCost: number; benchRet: number; benchCAGR: number; excessCAGR: number
  blockedBuys: number; blockedSells: number; limitBuys?: number; limitSells?: number; liquidations: number
}
export type MultiFactorResult = {
  history?: RelativeHistory; presetHistory?: RelativeHistory
  spec: MultiFactorSpec; dates: string[]; equity: number[]; bench: number[]; drawdown: number[]
  summary: MultiFactorSummary; yearly: YearlyStat[]; rebalances: MultiFactorRebalance[]
  liquidations: { code: string; lastDate: string; date: string; value: number }[]; warnings: string[]
}

// ---- v6-W3：信号表现（GET /api/track-record/overview 的两段结构，方案 4.6） ----
// v6-W7：v5 信号总览的旧类型（TrackOverview / TrackOverviewRow / TrackTier，带分档）删掉；/api/track-record/overview 的两段结构见下面的 SignalOverview。
export type SignalGroup = 'market' | 'strategy' | 'screener' | 'event'
/** 回测段：比率为 null 表示不适用或算不出；*Of 是悬停里的口径。verdict：win 跑赢 / lose 跑输 / none 没有回测。 */
export type SignalBacktest = {
  updating?: boolean
  available: boolean; from?: string; to?: string; unit?: string; n: number
  hitRate: number | null; avgExcess: number | null; maxDD: number | null
  baseline?: string; annual: boolean; approx: boolean; verdict: 'tie' | 'win' | 'lose' | 'none'
  sampleOf?: string; hitOf?: string; excessOf?: string; maxDDOf?: string; note?: string
}
/** 上线段：到期样本不足 minSamples 时比率为 null。firstDue 是最早一条记录的预计到期日（未来日历按工作日估算）。 */
export type SignalLive = {
  since?: string; recorded: number; matured: number; entryDays?: number; minSamples: number; firstDue?: string
  /** 有方向的到期次数与其中的命中次数。旧响应不含这两个字段。 */
  hitN?: number; hits?: number; excessN?: number
  hitRate: number | null; avgExcess: number | null; maxDD: number | null
  note?: string; observed: number; estimated?: number; versioned: boolean; verdict: 'collecting' | 'win' | 'lose' | 'tie' | 'unknown' | 'none'
  hitOf?: string; excessOf?: string; maxDDOf?: string
}
/** 推送开关：master 是信号推送总开关（关着时这一行开着也不推）。 */
export type SignalPush = { enabled: boolean; configurable: boolean; master: boolean }
export type SignalRow = {
  key: string; kind: TrackRecordKind; subject: string; label: string; desc: string; group: SignalGroup
  backtest: SignalBacktest; live: SignalLive; push: SignalPush
}
export type SignalOverview = {
  horizon: number; minSamples: number; liveSince?: string; firstDue?: string; anyMatured: boolean; rows: SignalRow[]
}

// ---- v6-W6：策略注册表（GET/POST/PUT/DELETE /api/strategies…，方案 4.1、4.4；后端 internal/strategy/registry）。
// 比率都是小数（0.05 = 5%）；没算出来的字段为 null，不是 0。check / live 由 W4a、W1b 填，这里只按状态读。----
export type StrategyKind = 'thermo' | 'rule' | 'rotation' | 'multifactor'
export type StrategySource = 'builtin' | 'user' | 'ai'
export type StrategyTarget = { kind: string; code?: string; name: string; codes?: string[] }
export type StrategyOrigin = { type?: 'template' | 'copy' | 'ai'; from?: string; text?: string; model?: string; generatedAt?: string; dataTo?: string }
export type StrategyBacktestSummary = {
  checkError?: string
  available: boolean
  reason?: string
  from?: string
  to?: string
  split?: string
  cagr: number | null
  benchCagr: number | null
  oosCagr: number | null
  oosBenchCagr: number | null
  maxDD: number | null
  benchMaxDD?: number | null
  trades: number | null
  /** 年化单边换手（成交额 / 净值）。 */
  turnover: number | null
  benchmark?: string
  dataTo?: string
  computedAt?: string
}
export type StrategyBinding = { accountId: number; accountName: string; allocPct: number; mode: string }
/** 体检摘要（W4a）：只读 status；没体检过为 null。 */
export type StrategyCheckSummary = {
  status?: 'pass' | 'caution' | 'fail' | 'none' | 'unsupported'
  /** 总评的一句话原因（谨慎 / 未通过时有，服务端给出，前端不拼），如“交易次数：只有 3 轮买卖，样本太少”。 */
  headline?: string
  /** 顶层 reason 只在 status=unsupported 时有：本轮为什么不做体检（每项的原因在 items[].reason）。 */
  reason?: string
  items?: { id: string; label?: string; status?: string; reason?: string }[]
  /** 体检按哪天的数据算的；和回测摘要的 dataTo 不同就不能放在一起比。 */
  dataTo?: string
  /** 体检那次回测的数字（服务端一直有下发）；卡片上的回测摘要没有基准回撤，从这里取。大盘择时不做体检，没有这一段。 */
  backtest?: { split?: string; oosCagr?: number | null; oosBenchCagr?: number | null; benchMaxDD?: number | null } | null
} | null
/** 上线摘要（W1b / W3）：未接入前为 null。 */
export type StrategyLiveSummary = {
  note?: string
  tracking?: boolean
  since?: string
  recorded?: number
  matured?: number
  excessN?: number
  hitN?: number
  hits?: number
  hitRate?: number | null
  minSamples?: number
  firstDue?: string
  avgExcess?: number | null
  verdict?: 'collecting' | 'win' | 'lose' | 'none' | 'tie' | 'unknown'
} | null
export type StrategyItem = {
  key: string
  kind: StrategyKind
  presetId?: string
  kindLabel: string
  source: StrategySource
  name: string
  /** 服务端从 spec 确定性生成的一句白话。 */
  summary: string
  description?: string
  formula?: string
  /** 成交与成本口径，如“下一交易日收盘成交 · 单边万 5”。 */
  execution?: string
  target: StrategyTarget | null
  /** 只有单条接口返回：thermo → FullParams，rule → CustomSpec，rotation → RotationSpec，multifactor → MultiFactorSpec。 */
  spec?: unknown
  specVersion: string
  uses: string[]
  editable: boolean
  copyable: boolean
  homeable: boolean
  hidden: boolean
  home: boolean
  homeStale: boolean
  origin: StrategyOrigin | null
  backtest: StrategyBacktestSummary | null
  check: StrategyCheckSummary
  live: StrategyLiveSummary
  bindings: StrategyBinding[]
  pending?: boolean
  createdAt?: string
  updatedAt?: string
}
export type StrategyListResp = { items: StrategyItem[]; hiddenCount: number; dataDate: string; homeVersion: string }
export type StrategyWriteBody = { kind?: StrategyKind; name?: string; description?: string; spec?: unknown; note?: string; origin?: StrategyOrigin }
export type StrategyWriteResp = { key: string; strategy: StrategyItem }
export type StrategyImpact = { id: string; text: string; items?: string[] }
export type StrategyActivateResp = {
  key: string
  name: string
  version: string
  homeVersion: string
  alreadyHome: boolean
  impacts: StrategyImpact[]
  activated: boolean
}
export type StrategyCompareBody = { keys: string[]; benchmark?: string; from?: string; to?: string; costBps?: number; execLag?: number }
export type StrategyCompareSeries = {
  key?: string
  name: string
  kind?: string
  ownFrom?: string
  ownTo?: string
  equity: number[]
  totalRet: number | null
  cagr: number | null
  maxDD: number | null
  /** 相对基准的年化超额。 */
  excess: number | null
  error?: string
}
export type StrategyCompareResp = {
  from: string
  to: string
  dates: string[]
  series: StrategyCompareSeries[]
  benchmark: StrategyCompareSeries | null
  benchmarkLabel: string
  note?: string
}

// ---- v6-W4b：一句话建策略与体检（POST /api/ai/strategy-draft {text, base?, mode}、POST /api/strategies/check，后端 internal/web/strategy_ai.go）。
// 比率都是小数；没有的数字为 null。名称避开 W6 的 Strategy* 类型（#130 合入后再对齐）。----
export type StrategyDraftIgnored = { text: string; reason: string }
export type StrategyDraftResp = {
  kind: 'rule' | 'rotation'
  /** rule → CustomSpec，rotation → RotationSpec。 */
  spec: CustomSpec | RotationSpec
  /** 服务端从 spec 确定性生成的白话说明。 */
  summary: string
  via: 'rules' | 'model' | 'cache'
  ignored: StrategyDraftIgnored[]
  warnings: string[]
  /** 模型对自己做法的说明：不可信文本，只能纯文本显示，不参与计算。 */
  note?: string
  /** spec 已通过校验、可以直接回测；否则 missing 写明还缺什么。 */
  complete: boolean
  missing?: string
  /** 为什么没用模型（没配、额度用完、模型失败、输出不合格）。 */
  fallback?: string
  model?: string
  configured: boolean
  generatedAt: string
  dataTo: string
  /**
   * v6.1 P2-1：模型判定这句话转不成规则（no_strategy：没有买卖条件；multi_target：要在多个标的之间切换）。
   * 有值时 spec 是空规则、complete=false，页面只显示 unsupportedText（服务端给的白话）、AI 说明和句式示例，不画规则片、不回测。
   */
  unsupported?: 'no_strategy' | 'multi_target'
  unsupportedText?: string
  /** v6.1 P2b：unsupported 时本地规则解析已经认出的部分（白话）；ignored 同时给出没认出的片段。 */
  recognized?: string
  /** v6.1 P2-2：默认名称（标的 + 主要条件，不超过 14 个字），服务端生成，页面只读。 */
  name?: string
}
export type StrategyCheckStatus = 'pass' | 'caution' | 'fail'
export type StrategyCheckItem = {
  id: 'trades' | 'oos' | 'perturb' | 'cost' | 'sanity' | string
  label: string
  status: StrategyCheckStatus
  value: number | null
  unit: string
  threshold: string
  detail: string
  /** 谨慎、未通过时的一句话原因。 */
  reason?: string
}
export type StrategyCheckBacktest = {
  from: string; to: string; split: string
  cagr: Num; benchCagr: Num; oosCagr: number | null; oosBenchCagr: number | null
  maxDD: number; benchMaxDD: number; trades: number; oosTrades: number; unit: string; exposure: number
}
export type StrategyCheckResult = {
  dataTo?: string
  state?: 'queued' | 'running' | 'done' | 'failed'
  pending?: boolean
  status: StrategyCheckStatus | 'unsupported' | 'none'
  /** status=unsupported 时：为什么不做体检。 */
  reason?: string
  /** 总评的一句话原因（第一项未通过或谨慎的）。 */
  headline?: string
  items: StrategyCheckItem[]
  hints: { id: string; text: string }[]
  backtest: StrategyCheckBacktest | null
  runs?: number
  key?: string
  specVersion?: string
  persisted?: boolean
  elapsedMs?: number
  /** v6.1 P2-2：草稿体检（不带 key）时这一版的默认名称；手改规则片的版本从这里取名。 */
  name?: string
}
export type StrategyCheckBody = { kind: 'rule' | 'rotation'; spec: CustomSpec | RotationSpec; attempt?: number; origin?: { type: 'ai'; dataTo?: string } } | { key: string }
export type StrategyDraftSaveBody = {
  kind: 'rule' | 'rotation'; name: string; spec: CustomSpec | RotationSpec
  origin?: { type?: 'ai'; text?: string; model?: string; generatedAt?: string; dataTo?: string }
}
/** 策略信封的 v7-W5 附加字段：摘要排队时的一句说明（数据同步进行中时写“同步完自动计算”）。 */
export type StrategyPendingInfo = { pendingNote?: string }
