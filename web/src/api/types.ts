// 后端 JSON API 的类型与调用封装。

export type Coverage = {
  metric: string
  source: string
  first: string
  last: string
  count: number
  fetchedAt: string
}

export type SourceOption = {
  name: string
  label: string
}

export type Metric = {
  id: string
  market: string
  name: string
  unit: string
  lagDays: number
  note?: string
  derived?: boolean
  route: string[]
  routeLabels?: string[]
  availableSources?: SourceOption[]
  behindTradingDays?: number
  coverage: Coverage[] | null
  first: string
  last: string
  days: number
  sources: { source: string; label: string; first: string; last: string; days: number; priority?: number }[]
}

export type Point = { date: string; value: number }
export type Series = { metric: string; source: string; sourceLabel?: string; points: Point[] }

export type JobStatus = {
  id: number
  kind: `init-${string}` | 'sync' | 'sync-core' | 'sync-fast' | 'daily-maintenance' | 'follow-recheck' | 'backfill' | 'breadth' | 'breadth-backfill' | 'funds' | 'crosscheck' | 'gapfill' | 'names' | 'ext-backfill' | 'ohlc-backfill' | 'ohlc-fill' | 'valuation' | 'derived' | 'fundamentals' | 'cn-index-warmup' | 'global-index-warmup'
  phase?: 'core' | 'watchlist' | 'indices' | 'stocks' | 'valuation' | 'fundamentals' | 'derived'
  cancelable?: boolean
  cancelRequested?: boolean
  etaSec?: number
  state: 'running' | 'done' | 'failed' | 'partial' | 'canceled'
  total: number
  done: number
  current: string
  log: string[] | null
  startedAt: string
  finishedAt?: string
}

export type JobRun = {
  id: number
  job: string
  status: string
  detail: string
  startedAt: string
  finishedAt: string
}

export type FundInfo = { code: string; name: string; type: string }
export type FundNAV = { date: string; nav: number; accNav: number }
export type WatchedFund = FundInfo & { first: string; last: string; count: number; nav: number; accNav: number; addedAt: string }

export type Num = number | null

export type DayScore = {
  date: string
  close: Num
  erp: Num
  v: Num
  tier: '' | 'cheap' | 'fair' | 'expensive'
  heat: Num
  leverage: Num
  breadth: Num
  rsiD: Num
  rsiW: Num
  rMix: Num
  t: [Num, Num, Num, Num]
  tBase: Num
  tPct: Num
  tS: Num
  nLow: number
  nHigh: number
  degraded: boolean
}

export type ValuationMode = 'erp' | 'pe' | 'blend' | 'neutral'

export type Params = {
  cheapBelow: number
  expensiveAbove: number
  extreme: number
  weights: [number, number, number, number]
  valuationMode?: ValuationMode
  [k: string]: unknown
}

export type SignalEvent = {
  date: string
  type: 'ARMED_BOTTOM' | 'ARMED_TOP' | 'BUY_DIP' | 'SELL_PEAK' | 'DISARMED' | 'VALUATION_TIER_CHANGE' | 'DATA_DEGRADED' | string
  reason: string
  observe: boolean
  close: Num
  tS: Num
  v: Num
  tier: string
}

export type SignalsResp = { paramsVersion: string; events: SignalEvent[]; phase: string; phaseDate: string }

export type SignalParams = Record<string, number>
export type FullParams = Record<string, unknown> & { signal: SignalParams; weights: number[]; valuationMode?: ValuationMode }

export type ERPHistory = {
  code: string; name: string; dates: string[]; erp: Num[]; pe: Num[]; bondY10: Num[]; close: Num[]
  latestDate: string; latest: Num; mean: Num; plus1Std: Num; plus2Std: Num; minus1Std: Num; minus2Std: Num
  percentiles: Record<'3y' | '5y' | '10y' | 'all', Num>
}

export type ParamSet = { version: string; name: string; active: boolean; createdAt: string; params: FullParams }
export type ParamsResp = { sets: ParamSet[]; defaults: FullParams; defaultsVersion: string }

export type HStat = { n: number; median: Num; mean: Num; winRate: Num }
export type BtGroup = { source: string; side: number; period: 'all' | 'in' | 'out'; n: number; horizons: HStat[]; maeMedian: Num }
export type BtSignal = SignalEvent & { source: string; side: number; rets: Num[]; mae: Num }
export type BtStrategy = {
  name: string; label: string; totalRet: number; cagr: number; maxDD: number; exposure: number; switches: number; equity: number[]; position?: number[]
  sharpe?: Num; sortino?: Num; calmar?: Num; informationRatio?: Num; turnover?: Num
}
export type RiskFreeMode = 'fixed' | 'bond10y'
export type BtConfig = { from: string; to: string; split: string; horizons: number[]; maeWindow: number; costBps?: number; execLag?: number; riskFree?: RiskFreeMode; cashYield?: 'none' | 'fixed' | 'bond10y'; cashRate?: number; benchmark?: 'price' | 'total_return' }
export type AblationPeriod = {
  thermoRet: number; thermoDD: number; layeredRet: number; layeredDD: number; valRet: number; holdRet: number; buys: number; sells: number
}
export type AblationRow = { key: string; label: string; desc: string; params: FullParams; all: AblationPeriod; in: AblationPeriod; out: AblationPeriod }
export type AblationResp = { from: string; split: string; costBps: number; execLag?: number; rows: AblationRow[]; elapsedMs: number }
export type RadarRow = {
  code: string; name: string; style: string; isTR?: boolean; date: string; close: number
  pe: Num; peDate?: string; peDegraded?: boolean; erp: Num; pePct5Y: Num; pePct10Y: Num; ret20d: Num; ret60d: Num; ret250d: Num; ma200Dist: Num; tier: string; error?: string
}
export type RadarResp = Sufficiency & { asOf: string; stale: boolean; bondY10: Num; bondDate?: string; trSpread1y?: Num; trSpread5y?: Num; items: RadarRow[] }
export type BtResult = {
  config: BtConfig
  from: string
  to: string
  days: number
  signals: BtSignal[] | null
  groups: BtGroup[] | null
  baseRate: HStat[]
  strategies: BtStrategy[]
  dates: string[]
  close: number[]
  benchmark?: number[]
  benchmarkName?: string
  corrNames: string[] | null
  corr: Num[][] | null
  events: SignalEvent[] | null
}
export type RobustOutcome = {
  buySignals: number; sellSignals: number; few: boolean; error?: string
  strategies: { name: string; totalRet: number; cagr: number; maxDD: number }[]
}
export type RobustResp = {
  paramsVersion: string; ratio: number; from: string; elapsedMs: number
  base: RobustOutcome
  rows: { group: string; label: string; level: number; values: string; skip?: string; outcome?: RobustOutcome }[]
  years: { from: string; to: string; label: string; outcome: RobustOutcome }[]
}
export type BacktestResp = Sufficiency & { paramsVersion: string; activeVersion: string; params: FullParams; elapsedMs: number; result: BtResult }
export type TemperatureLabCandidate = { params: FullParams; version: string; trainSharpe: number; trainReturn: number; outSharpe: number; outReturn: number; outDrawdown: number; stabilityPenalty: number; score: number; windows?: number; equivalentCount?: number; equivalentParams?: FullParams[]; equivalentVersions?: string[] }
export type TemperatureLabResp = { activeVersion: string; activeOutSharpe?: number; activeOutReturn?: number; activeOutDrawdown?: number; count: number; windows?: number; trainMonths?: number; testMonths?: number; stepMonths?: number; lastCompleteTestTo?: string; cancelable: boolean; inertDims?: string[]; candidates: TemperatureLabCandidate[]; heatmap?: { x: number; y: number; value: number; version: string }[]; oosCurve?: { dates: string[]; equity: (number | null)[]; benchmark: (number | null)[]; breaks?: number[] } }
/** 统计类接口的样本标志（方案 11.4）：后端明确返回 sufficient:false 时 reason 是白话原因（含当前与需要的数量）。 */
export type Sufficiency = { sufficient?: boolean; reason?: string }
export type FactorResearchResp = Sufficiency & { asOf: string; from: string; to: string; samples: number; stocks?: number; eligibleMonths?: number; factors: { key: string; label: string; months: number; rankIc: number; ir: number; hitRate?: number; turnover: number; quintiles: number[]; decay: number[]; sampleCount: number }[] }

export type Overview = {
  market: string
  index: string
  paramsVersion: string
  paramsName?: string
  params: Params
  raw?: { pe?: number | null; peDate?: string; peDegraded?: boolean; bondY10?: number | null; bondDate?: string }
  /** 估值档未知时为 null（后端不再按“合理”档冒充 50%），原因见 positionBlocked。 */
  position?: { tier: string; base: number; overlay: number; weight: number; lastSignal?: string; rule?: '' | 'valuation'; ruleLabel?: string } | null
  positionBlocked?: DataBlocked
  /** 最新交易日温度为空时缺了什么（V3）。 */
  temperatureBlocked?: DataBlocked
  /** V3：打分输入完整性（收盘价、PE、国债、成交额、流通市值、两融、广度）。 */
  inputs?: CoreInput[]
  last?: DayScore
  prev?: DayScore
  recent?: { date: string; close: Num; tS: Num; v: Num; erp?: Num }[]
  phase?: string
  recentEvents?: SignalEvent[] | null
}
export type InitPhaseState = 'pending' | 'running' | 'done' | 'partial' | 'failed' | 'skipped'
export type InitPhase = {
  key: 'core' | 'names' | 'boards' | 'watchlist' | 'indices' | 'stocks' | 'valuation' | 'fundamentals' | 'derived'; label: string; unlocks: string; estimate: string; state: InitPhaseState
  detail?: string; attempts?: number; done?: number; total?: number; startedAt?: string; finishedAt?: string; retryAt?: string
}
/** V3 首次初始化（GET /api/init）。 */
export type InitStatus = {
  state: 'idle' | 'running' | 'paused' | 'done'; reason?: string; startedAt?: string; finishedAt?: string
  phases: InitPhase[]; current?: string; waiting?: string; etaSec?: number; needed: boolean
}
export type DataBlocked = {
  reason: string; missing: string[]; fix: { action: 'sync-core'; label: string; estimate?: string }
  /** 这几项指标最近一次同步失败的白话原因（例如“中证官网拒绝访问”）；没有记录时为空 */
  cause?: string
  /** 首次初始化核心阶段的下次自动重试时间（RFC3339）；为空时由每个交易日 17:30 的收盘同步重试 */
  retryAt?: string
}
export type CoreInputStatus = 'ok' | 'stale' | 'short' | 'missing' | 'disabled'
export type CoreInput = {
  role: string; metric: string; label: string; status: CoreInputStatus; count: number
  first?: string; latest?: string; expected?: string; source?: string; affects: string; note?: string
}
export type ModelHealth = { status: 'green' | 'yellow' | 'red' | 'insufficient'; message: string; generatedAt: string; sufficient?: boolean; reason?: string; periods: { key: string; label: string; from: string; to: string; thermometer: number; layered: number; valuation: number; hold: number; ma200: number; excessValuation: number; excessHold: number; excessMA200: number; maxDDDiff: number; sharpeDiff: number }[] }

export type TrackRecordKind = 'position' | 'timing' | 'alert' | 'screener' | 'news' | 'unusual' | 'news_ai'
export type TrackRecordVerdict = 'beats_baseline' | 'lags_baseline' | 'insufficient'
export type TrackRecordStrategy = { name: string; label: string; cagr: number; totalRet: number; maxDD: number }
/** 单类信号的回测与上线（V6 /api/track-record，战绩徽章用）：两段分开；样本不足时上线部分只有次数。 */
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
    /** screener：调仓次数、其中选出股票的次数、后台回测原样方案（用于复算） */
    periods?: number
    picked?: number
    spec?: Partial<MultiFactorSpec>
  } | null
  live: { count: number; n: number; since?: string; horizon: number; hitRate: number | null; avgRet: number | null; avgExcess: number | null; maxDD: number | null }
  sufficient: boolean
  verdict: TrackRecordVerdict
  minSamples: number
  reason?: string
}

// v6-W7：v5 信号总览的旧类型（TrackOverview / TrackOverviewRow / TrackTier，带分档）删掉；/api/track-record/overview 的两段结构见文件末尾 v6-W3 块的 SignalOverview。

export type NewsPushConfig = { enabled: boolean; minImportance: number; watchedMinImportance: number; quietStart: string; quietEnd: string; dryRun?: boolean }

export type AppConfig = {
  listen: string
  allowedHosts?: string[]
  dbPath: string
  tickDbPath: string
  httpProxy: string
  backfillStart: string
  sources: { enabled: string[] | null; routes: Record<string, string[]>; options: Record<string, Record<string, unknown>> }
  stocks: { sources: string[] | null; fundSources: string[] | null; skipFunds: boolean; concurrency: number; options: Record<string, Record<string, unknown>> }
  funds: { sources: string[] | null }
  plugins?: { dir: string; command: string[]; timeoutS: number; config?: Record<string, string>; disabled?: boolean }[] | null
  crypto: { /** 后台采集：空跟随模块开关，on 一直采，off 不采 */ collect?: string; sources: string[] | null; symbols: string[] | null; history: Record<string, number>; everyMin: number; proxy: boolean; options: Record<string, Record<string, unknown>>; primary?: string; perp?: CryptoPerpConfig }
  polymarket: {
    collect?: string
    source: string; series: string[] | null; historyDays: number; everyMin: number; proxy: boolean
    book: { everyMs: number; levels: number; keepDays: number; series?: string[] | null; ws: boolean }
    strategy: { shadow: boolean; minEdge: number; df: number }
  }
  news: {
    enabled: boolean; sources: string[] | null
    retention: { defaultDays: number; importantDays: number; announcementDays: number }
    proxy: boolean
    push?: NewsPushConfig
    notify?: NewsNotifyConfigDTO // V11 分级通知偏好（网页通知与机器人推送共用阈值）
    llmTags?: boolean // 新闻 LLM 打标签（默认关闭）
  }
  ai?: AIConfig // P10-B1：不含密钥（密钥只进不出）
}

// P10-B1 AI 投研配置（OpenAI 兼容）。响应永不包含明文密钥，只给 apiKeySet 与掩码。
export type AIConfig = {
  enabled: boolean
  provider: string // v4 D3：通用 OpenAI 兼容接口，保存一律为 custom（旧的服务商标识读入时也归为 custom）
  baseUrl: string
  model: string
  timeoutSec: number
  temperature: number
  maxToolSteps: number
  dailyLimit: number
  useProxy: boolean
  /** 思考档位（fix/ai-thinking）：off（默认）| low | medium | high | auto（跟随服务商默认）；旧配置没有这个字段时按 off。 */
  thinking?: AIThinkingLevel
  /** 附加请求参数（JSON 对象文本），合并进每次请求体。 */
  extraBody?: string
}
export type AIThinkingLevel = 'off' | 'low' | 'medium' | 'high' | 'auto'
/** 一次调用的思考档位与实际效果（测试连接结果与最近调用记录里都有）。 */
export type AIThinkingInfo = {
  /** 请求的档位 */
  thinking?: AIThinkingLevel
  /** 实际发出的参数对应的档位；auto 表示没发思考参数 */
  thinkingSent?: AIThinkingLevel
  /** 实际发出的思考参数，例如 “thinking.type=disabled” */
  thinkingParams?: string
  /** 服务商不接受请求的参数，退过级 */
  thinkingFallback?: boolean
  /** 按接口地址识别出的服务商 */
  provider?: string
  /** 回复里带了思考内容 */
  reasoning?: boolean
  /** 服务商报告的思考 token 数 */
  reasoningTokens?: number
}
export type AIStatus = {
  source: 'db' | 'env' | 'none'
  effectiveConfigured: boolean
  effectiveBaseUrl?: string
  effectiveModel?: string
  apiKeySet: boolean
  apiKeyMask?: string
  envConfigured: boolean
  envApiKeySet: boolean
  reason?: string
}
export type AIConfigResp = {
  config: AIConfig
  defaults: AIConfig
  status: AIStatus
  apiKey: '' // 恒为空串
  apiKeySet: boolean
  apiKeyMask?: string
  source: AIStatus['source']
  effectiveConfigured: boolean
  newsLlmTags: boolean
  ok?: boolean
  warnings?: string[] | null
}
export type AIConfigSaveBody = AIConfig & { apiKey?: string; clearApiKey?: boolean; newsLlmTags: boolean }
export type AIProbeBody = { baseUrl: string; model: string; apiKey?: string; useProxy: boolean; thinking: AIThinkingLevel; extraBody: string }
/** 测试连接结果：error 是白话一句；kind/status/upstream/attempts 供 ⓘ 展示（fix/ai-connection）。 */
export type AIProbeResult = { ok: boolean; latencyMs: number; model: string; replyPreview?: string; error?: string; kind?: string; status?: number; upstream?: string; attempts?: number; note?: string } & AIThinkingInfo
/** 一次模型调用的摘要（GET /api/ai/calls，最近 10 次，新的在前；进程内存记录，重启清空）。 */
export type AICallRecord = { at: string; purpose: string; model?: string; ok: boolean; kind?: string; message?: string; status?: number; upstream?: string; attempts: number; latencyMs: number; note?: string } & AIThinkingInfo
// P10-B3 mt mcp 接入：只读工具清单与启动参数。
// P10-C1 AI 副驾会话。
export type AISessionContext = { page?: string; kind?: string; code?: string; accountId?: number; portfolioId?: number; symbol?: string }
export type AISessionInfo = { id: number; title: string; context: AISessionContext; createdAt: string; updatedAt: string }
export type AIToolCallRecord = { step: number; tool: string; args: string; ok: boolean; error?: string; durationMs: number }
export type AIMessageRecord = { id: number; role: 'user' | 'assistant'; content: string; toolCalls: AIToolCallRecord[] | null; createdAt: string }
export type AISessionDetail = { session: AISessionInfo; messages: AIMessageRecord[] }
// P10-C2 调仓提案排雷（规则版 + 可选模型点评），只读。
export type AIScreenReason = { level: 'yellow' | 'red'; kind: string; text: string; date?: string; source?: string; url?: string }
export type AIScreenItem = { code: string; name?: string; level: 'green' | 'yellow' | 'red'; reasons: AIScreenReason[] }
export type AIScreenResult = {
  date: string; items: AIScreenItem[]; summary: Record<'green' | 'yellow' | 'red', number>; notice: string; markdown: string
  llmComment?: string; llmError?: string; llmReason?: string
}
export type AIToolsResp = { serverName: string; tools: { name: string; description: string }[]; command: string; args: string[]; note?: string }

// X2 永续合约行情与同步配置（crypto.perp），默认关闭。
export type CryptoPerpConfig = {
  enabled: boolean
  venues: string[] | null // okx / binance
  symbols: string[] | null // 统一写法，如 BTCUSDT
  history?: Record<string, number> | null
  fundingDays?: number
  oiPeriod?: string
  oiDays?: number
}
export type SnapshotInfo = {
  name: string
  createdAt: string
  bytes: number
  tables: Record<string, number>
}

export type EngineStats = {
  metaEngine: string
  metaPath: string
  metaBytes: number
  duckEngine: string
  duckPath: string
  duckBytes: number
  tickEngine: string
  tickPath: string
  tickBytes: number
  snapshots?: SnapshotInfo[]
}

export type AppConfigResp = {
  config: AppConfig
  defaults: AppConfig
  source: string
  updatedAt: string
  dbPath: string
  tickDbPath: string
  engineStats?: EngineStats
  hotReloadKeys: string[]
  restartKeys: string[]
  pluginsReadOnly: boolean
  aiStatus?: AIStatus
}

export type AppConfigSaveResp = { ok: boolean; config: AppConfig; hotApplied?: string[]; restartRequired?: boolean; restartKeys?: string[]; warnings?: string[] | null }

export type ScoreSeries = {
  paramsVersion: string
  dates: string[]
  tiers: string[]
  series: Record<'close' | 'v' | 'tS' | 't1' | 't2' | 't3' | 't4', Num[]>
  thresholds: { cheap: number; expensive: number; extreme: number }
}

export type NotifyField = { key: string; label: string; help?: string; type?: string; secret?: boolean; required?: boolean }
export type NotifyKind = { name: string; label: string; fields: NotifyField[] }
export type NotifyChannel = { id: number; kind: string; kindLabel: string; name: string; config: Record<string, string>; enabled: boolean; usable?: boolean }
/** 推送渠道可用情况（GET /api/notify/status）：没有 / 都停用 / 启用的都发不了 / 最近一次都没发出去 / 至少一个能发，以及两个另有总开关的类别。 */
export type NotifyStatus = { state: 'none' | 'disabled' | 'broken' | 'failing' | 'ready'; usable: number; opsAlerts: boolean; newsPush: boolean }
/** 一条外发消息在一个渠道上的发送情况（时间为毫秒）；不含渠道地址与密钥。 */
export type NotifyDelivery = {
  id: number; category: string; channelId: number; channel: string; title: string
  status: 'pending' | 'sending' | 'sent' | 'failed'; attempts: number; error?: string
  /** 对方返回的原文（服务端已擦掉渠道地址与密钥），只放悬停。 */
  detail?: string
  createdAt: number; updatedAt: number; nextAt: number; expiresAt: number
}
export type NotifyState = {
  kinds: NotifyKind[]; channels: NotifyChannel[]; deliveries: NotifyDelivery[]; signals: boolean; since: string; daily: boolean; weekly: boolean
  dailyBrief: boolean; dailyBriefModel: boolean
  opsAlerts: boolean; links: boolean; scheduleStart: string; scheduleDeadline: string
}
export type AuditEntry = { id: number; at: string; actor: string; action: string; target: string; detail: Record<string, unknown> }
export type PMTickHealth = {
  symbol: string; samples: number; first: number; last: number
  p50Ms: number; p95Ms: number; p99Ms: number; maxGapMs: number; gapsOver10s: number; uptimeRatio: number
}
export type ChannelInput = { kind: string; name: string; config: Record<string, string>; enabled: boolean }

export type QRun = { from: string; to: string; days: number }
export type QDiff = { code: string; src: string; date: string; kind: string; local: number; source: number; recent: boolean }
export type CrossSource = {
  source: string; codes: number; compared: number; close: number; mult: number
  onlySource: number; onlyLocal: number; recent: number; errors?: string[]; skipped?: string
  /** T2：参考源（专题数据插件附带的日线，只核对与补缺，不参与日常同步）。 */
  reference?: boolean
}
export type QualityReport = {
  calendarLast: string
  freshness: { id: string; name: string; source: string; last: string; expected: string; behind: number }[]
  coverage: { date: string; count: number; low: boolean }[] | null
  windowFrom: string
  gapStocks: number
  gapDays: number
  gaps: { code: string; missing: number; runs: QRun[] }[]
  crossCheck: { at: string; from: string; recentFrom: string; codes: string[]; sources: CrossSource[]; diffs: QDiff[] | null; truncated: boolean } | null
  pmTick?: PMTickHealth[] | null
  elapsedMs: number
}

export type PluginSource = {
  id: string
  name: string
  url: string
  builtin: boolean
  updatedAt?: string
  /** 第三方源固定的 minisign 公钥（不是机密）。 */
  pubkey?: string
  /** 验签公钥的 keyID（官方源为内置公钥）。 */
  keyId?: string
  /** 当前缓存的索引是否经过验签。 */
  signed?: boolean
  serial?: number
}

/** 插件来源的签名状态：官方源 / 第三方固定公钥 / 未签名 / 本机目录。 */
export type PluginSignature = 'official' | 'pinned' | 'unsigned' | 'local'

export type PluginVersionOption = { version: string; releasedAt?: string; compatible: boolean; reason?: string }

export type PluginInfo = {
  id: string
  name: string
  kind: string
  kindLabel: string
  version: string
  latestVersion?: string
  updateAvailable?: boolean
  label: string
  description?: string
  author?: string
  category?: string
  uiModule?: string
  icon?: string
  tags?: string[]
  recommended?: boolean
  runtime?: string
  sourceId?: string
  sourceName?: string
  installed: boolean
  builtin?: boolean
  enabled: boolean
  state: string
  editable: boolean
  testable: boolean
  uninstallable?: boolean
  metrics?: { id: string; name?: string; unit?: string }[]
  capabilities?: string[]
  config?: NotifyField[]
  values?: Record<string, string>
  process?: { running: boolean; disabled: boolean; pid?: number; starts: number; lastError?: string; lastErrorAt?: string; stderr: string[]; command: string[]; dir: string }
  signature?: PluginSignature
  previousVersion?: string
  /** 上一个版本比当前版本新（刚回滚过）：卡片只给“升级”，没有可升级版本时写“切回”。 */
  previousNewer?: boolean
  versions?: PluginVersionOption[]
  incompatible?: string
  lastError?: string
  /** 插件还不能工作、要先填设置时的白话说明（例如同花顺没填 Key）；有它时 state 为“待填写设置”。 */
  setup?: string
}

export type PluginsCatalogResp = {
  items: PluginInfo[]
  sources: PluginSource[]
  modules: Record<string, boolean>
}

export type SecurityHit = { code: string; kind: 'stock' | 'fund' | 'ofund'; name: string; type?: string; hasData: boolean; delisted?: boolean }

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
export type CalendarEvent = { id: string | number; kind?: string; code?: string; name?: string; type?: string; title: string; series?: string; date?: string; start?: string; end?: string; source?: string; closed?: boolean }
// P10-A3：按需投研扩展（各部分独立 available）
export type ResearchPart<T = unknown> = { available: boolean; cached?: boolean; error?: string; fetchedAt?: string; data?: T }
export type CYQBucket = { price: number; weight: number }
export type CYQData = { asOf: string; days: number; windowTurnover: number; price: number; profitRatio: number; avgCost: number; cost90Low: number; cost90High: number; cost70Low: number; cost70High: number; concentration90: number; concentration70: number; peakPrice: number; buckets: CYQBucket[]; window: number; turnoverSource: string; note: string }
export type ResearchReport = { date: string; title: string; org: string; rating?: string; type?: string; author?: string; url?: string; eps?: (number | null)[] }
export type ResearchConsensus = { windowDays: number; orgs: number; caution: boolean; years: { year: number; eps: number; min: number; max: number; orgs: number }[] }
export type ResearchReports = { source: 'eastmoney' | 'sina'; items: ResearchReport[]; consensus?: ResearchConsensus; note?: string }
export type ResearchQA = { id: string; code: string; name?: string; question: string; answer?: string; answerer?: string; questionTime?: string; answerTime?: string }
export type ResearchQAResult = { source: 'cninfo_irm' | 'sse_e'; items: ResearchQA[] }
export type LHBRecord = { date: string; code: string; name?: string; reason?: string; close?: number; changePct?: number; netBuy?: number; buy?: number; sell?: number; turnoverPct?: number; dealAmount?: number; deviation?: string }
export type StockLHB = { days: number; items: LHBRecord[] }
export type CninfoAnnouncement = { id: string; code: string; name: string; title: string; category: string; ts: number; date: string; url: string; pdfUrl?: string }
export type ResearchExtResp = { code: string; parts: { cyq?: ResearchPart<CYQData>; reports?: ResearchPart<ResearchReports>; qa?: ResearchPart<ResearchQAResult>; lhb?: ResearchPart<StockLHB>; announcements?: ResearchPart<CninfoAnnouncement[]> } }
export type MarketLHB = { date: string; source: 'eastmoney' | 'szse'; partial: boolean; total: number; note?: string; items: LHBRecord[] }
export type MacroCN = Record<'socialFinancing' | 'pmi' | 'lpr' | 'treasuryCurve', ResearchPart>
export type EventSyncKindReport = { kind: string; label: string; fetched: number; kept: number; inserted: number; error?: string }
export type EventSyncReport = { scope: 'watchlist' | 'market'; codes: number; inserted: number; kinds: EventSyncKindReport[]; message?: string; startedAt: string; finishedAt: string }
export type IndustryAttribution = { asOf: string; benchmark: number; benchmarkLabel?: string; portfolio?: number; warning?: string; items: { category: string; portfolioWeight: number; benchmarkWeight: number; portfolioReturn: number; benchmarkReturn: number; benchmarkReturnSource?: string; allocationEffect: number; selectionEffect: number; interactionEffect: number; activeContribution: number }[]; holdings?: { code: string; kind: string; name?: string; weight: number; industry: string; industrySource: string }[] }
export type PortfolioItem = { kind: string; code: string; weight: number; name?: string }
export type PortfolioData = { id: number; name: string; note: string; start: string; items: PortfolioItem[]; updatedAt: string }
export type PfStats = { totalRet: number; cagr: number; vol: number; maxDD: number; sharpe: number | null }
export type PortfolioAnalysis = {
  portfolio: PortfolioData
  elapsedMs: number
  result: {
    from: string; to: string; dates: string[]; nav: number[]; benchNav: number[]; drawdown: number[]
    stats: PfStats; bench: PfStats; beta: number | null; benchCorr: number | null
    assets: (PfStats & { key: string; label: string; weight: number; endWeight: number; first: string; last: string; stale: boolean; contribution: number })[]
    corrKeys: string[]; corr: (number | null)[][]
    years: { year: string; ret: number; bench: number; excess: number }[]
    missing: string[]; note?: string
    rebalance?: string; rebalances?: number; costBps?: number; totalCost?: number; warnings?: string[]
    dca?: { monthly: number; months: number; invested: number; finalValue: number; totalRet: number; benchValue: number; benchRet: number } | null
  }
}
export type FrontierPoint = { vol: number; ret: number; sharpe: Num }
export type PortfolioAllocation = FrontierPoint & { method: string; weights: Record<string, number>; riskContribution: Record<string, number> }
export type PortfolioStress = { return: number; maxDrawdown: number; recoveryDays: Num }
export type PortfolioAdvanced = {
  allocation: { from?: string; to?: string; samples: number; assets: { key: string; label: string; weight: number }[]; missing: string[];
    corr: Num[][] | null; allocations: PortfolioAllocation[] | null; cloud: FrontierPoint[] | null; frontier: FrontierPoint[] | null; note?: string }
  stress: { name: string; from: string; to: string; dataFrom?: string; dataTo?: string;
    portfolio: PortfolioStress | null; equal: PortfolioStress | null; benchmark: PortfolioStress | null }[]
}

export type FactorWeights = Record<'value' | 'quality' | 'dividend' | 'growth' | 'momentum' | 'lowVol', number>

export type ScreenerRow = {
  code: string; kind: 'stock' | 'fund'; name: string; date: string; close: number
  ret20: number | null; ret60: number | null; aboveMa200: boolean | null; distMa200: number | null
  peTtm: number | null; pb: number | null; pePct5Y: number | null; pbPct5Y: number | null
  totalMv: number | null; amount: number | null; watched?: boolean
  ret20Fwd?: number | null; ret60Fwd?: number | null; ret120Fwd?: number | null
  roe: Num; divYieldTtm: Num; profitYoY: Num; debtRatio: Num; vol20: Num
  industry?: string; industryCode?: string; industryPePct?: number | null; industryPbPct?: number | null
  compositeScore?: number; factorScores?: FactorWeights
  /** 当日涨跌幅（小数）与换手率（%）；price 是筛选用的不复权价，priceAt 是它的时间，noTrade 表示停牌或当天没有成交。 */
  ret1?: Num; turnover?: Num; price?: number; priceAt?: string; noTrade?: boolean
}
export type ScreenerHorizonStat = {
  days: number; sample: number; avgRet: Num; medianRet: Num; winRate: Num; benchRet: Num; alpha: Num
}
export type ScreenerBacktestSummary = {
  asOf: string; horizons: ScreenerHorizonStat[]
}
export type ScreenerPreset = {
  id: number; name: string; filtersJson: string; createdAt: string
}
export type SectorETFRow = {
  code: string; name: string; category: string; date: string; close: number
  ret5d: Num; ret20d: Num; ret60d: Num; ret250d: Num; distMa200: Num
  temp: number; status: 'cold' | 'cool' | 'warm' | 'hot'
}

export type MarketBreadth = Sufficiency & {
  asOf: string; stockCount: number; comparedCount: number; listedCount?: number
  distribution: { key: string; count: number }[]
  movingAverage: { period: number; above: number; coverage: number }[]
  themes: { code: string; name: string; date: string; ret1d: Num; ret5d: Num; ret20d: Num; distMa20: Num }[]
}
export type StyleGroup = {
  stale: boolean; behindTradingDays: number
  id: string; title: string; left: { code: string; name: string }; right: { code: string; name: string }; etfPool: string[]
  asOf: string; momentum20: Num; momentum60: Num; percentile: number; samples: number; leader: string
  series: { date: string; value: number }[]
}

export type FreshnessKey = 'core' | 'stocks' | 'fundamentals' | 'cn-indices' | 'global-indices' | 'crypto'
export type SourceHealth = { host: string; requests: number; successes: number; failures: number; forbidden: number; notImplemented: number; lastStatus: number; lastMs: number; lastAt: string }
export type FreshnessSettings = { prewarmIndices: boolean; weeklyFundamentals: boolean; firstBackfill: boolean; fullStocksMode: 'delayed' | 'manual' }
/** V7 顶栏市场状态（GET /api/market/status），时间以服务端北京时间为准。 */
export type MarketStatus = {
  now: string; date: string; tradingDay: boolean
  phase: 'holiday' | 'pre' | 'auction' | 'preopen' | 'open' | 'lunch' | 'closing' | 'closed'
  label: string; live: boolean; nextChange: string
}
/** V4 数据健康中心：数据域状态。前五种是问题状态；disabled（未配置）与 idle（暂无请求样本）不算问题。 */
export type DataHealthStatus = 'ok' | 'stale' | 'missing' | 'partial' | 'suspect' | 'disabled' | 'idle'
export type DataHealthDomain = {
  domain: string; label: string; group: string; status: DataHealthStatus
  latest?: string; expected?: string; coverage: number | null; source?: string; affects: string[]; detail?: string
  /** 口径说明（数据项名称的 L1 悬停，例如指数行看的是日线库、不是实时快照）。 */
  note?: string
  /** 最近一次失败：plain 是白话说明，raw 是脱敏后的原文（默认折叠）。 */
  lastError?: { plain: string; raw?: string; at?: string }
  fix?: { action: string; label: string; estimate?: string }
  /** 正在由后台任务（或首次初始化）补齐，不计入总体状态。 */
  syncing?: boolean
  /** 影响很小（例如个别美股取不到财报日）：只在数据健康页列出，首页横幅与顶栏不提示、不计数。 */
  minor?: boolean
}
/** GET /api/data/health */
export type DataHealth = {
  generatedAt: string; status: DataHealthStatus; problems: number; critical: boolean
  initializing: boolean; initPhase?: string; expected: string; domains: DataHealthDomain[]
}
/** POST /api/data/health/fix；queued 表示首次初始化正在让出后台任务，修复会自动开始。 */
export type DataHealthFixResult = { domain: string; action: string; message: string; job?: JobStatus; queued?: boolean; deleted?: number }
export type FreshnessReport = { settings: FreshnessSettings; domains: {
  key: FreshnessKey; name: string; latest: string; expected: string; covered: number; current: number; total: number
  status: 'missing' | 'lagging' | 'partial' | 'fresh' | 'disabled'; detail?: string
}[] }

export type WorkspaceGroup = 'strategies' | 'rotations' | 'params' | 'portfolios' | 'watchlist' | 'presets' | 'alerts' | 'notes'
export type WorkspaceImportReport = { groups: Partial<Record<WorkspaceGroup, { added: number; skipped: number; unlinked?: number }>>; confirm: string }
export type ScreenerResp = {
  asOf: string; universe: number; total: number; watched?: number; elapsedMs: number; items: ScreenerRow[]
  backtest?: ScreenerBacktestSummary | null
  factorWeights?: FactorWeights
  neutralFactors?: (keyof FactorWeights)[]
  /** 选了但本地一只都没有的上市板块名称。 */
  noDataMarkets?: string[]
  /** 价格条件用的是哪一刻的价：live 实时价（at 为行情时间）、close 收盘价（at 为收盘日）；section 是其余指标的截面日。 */
  pricing?: { basis: 'live' | 'close'; at: string; section: string; noTrade: number }
  fundamentalCoverage: { covered: number; total: number }
  /** V13：估值（市值 / PE / PB）与股息率的覆盖；valuationSource 为当前是否配置了估值数据源。 */
  valuationCoverage?: { covered: number; total: number }
  dividendCoverage?: { covered: number; total: number }
  valuationSource?: boolean
  industryCoverage?: number; boardNote?: string
  industry?: BoardInfo; board?: BoardInfo
  /** 按条件去掉的行业 / 概念；noIndustry 是命中的股票里没有行业信息、因此保留的只数。 */
  excluded?: BoardInfo[]; noIndustry?: number
}
export type BoardInfo = { code: string; name: string; kind: 'industry' | 'concept'; updatedAt: number }
export type BoardWithCount = BoardInfo & { members: number }
export type ResearchNote = { id: number; target: string; title: string; content: string; tags: string; createdAt: string; updatedAt: string }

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
  holdDays: number; ret: number; buyWhy: string; sellWhy: string; tranches?: number; open?: boolean
}
export type CustomSignalMark = { date: string; side: 'buy' | 'sell'; price: number; reason: string }
export type CustomMetrics = {
  period: string; from: string; to: string; days: number
  totalRet: number; cagr: number; maxDD: number; sharpe: number; exposure: number
  trades: number; winRate: number; profitFactor: number
  benchRet: number; benchCAGR: number; benchMaxDD: number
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
export type ResearchBrief = { date: string; sections: { title: string; lines: string[] }[]; narrative?: string; modelError?: string; modelUsed?: boolean; createdAt?: string }
export type NewsItem = {
  id: string; source: string; ts: number; title: string; content: string; url: string; codes: string[]; tags: string[]; importance: number; clusterId: string; market: string; firstSeen: number; sources: string[]; llmSentiment?: string; llmSectors?: string[]; llmConfidence?: number
  // V11：规则分类、已读、与我相关（自选或持仓）、关联证券代码 → 名称（缺名时没有该键）
  category?: string; read?: boolean; mine?: boolean; names?: Record<string, string>
  /** 个股资讯里并进这一条的其他来源的 id。 */
  mergedIds?: string[]
}
export type NewsCount = { total: number; unread: number; important: number; urgent: number; unreadNotable: number }
export type NewsCounts = { windowStart: number; all: NewsCount; mine: NewsCount; categories: Record<string, NewsCount>; notableSince: number }
export type NewsNotifyConfigDTO = { thresholds: Record<string, number>; mineBoost?: boolean | null; perMinute: number; quietStart: string; quietEnd: string }

/** GET /api/securities/us/{code}：美股（方案 M1 / U2）。没装插件时 state 为 plugin_missing、available 为 false，不含任何价格字段；
 * 装了插件时 state 为 ready，带名称、报价（取不到时为 quoteError，不给 0）与数据角标。 */
export type USSecurityStatus = {
  kind: 'us'; code: string; market: string; state: 'plugin_missing' | 'ready' | string; available: boolean; title?: string; message?: string
  rules: { name: string; currency: string; symbol?: string; tz: string; session: string; lotSize: number; priceLimit: boolean; sameDaySell: boolean; notes?: string[] }
  today: USSessionToday
  source?: string; security?: USSecurityInfo; watched?: boolean; quote?: USQuote; quoteError?: string; pollHintSec?: number; badge?: USBadge
  /** 插件自己的数据授权说明、最近一次同步的问题、插件规则与宿主不一致之处（页面“数据”一栏显示）。 */
  dataLicense?: string; syncError?: string; metaDiffs?: string[]
}
export type USSessionToday = { date: string; open: boolean; earlyClose?: string; reason?: string; openAt?: string; closeAt?: string; trading?: boolean }
export type USSecurityInfo = { code: string; name: string; nameEn: string; type?: string; exchange?: string }
/** 美股报价（推流事件 us_quote 与接口共用）：ts 为成交时间 Unix 毫秒，date 为美东日期；session=closed 时是最近一次常规时段的价格。 */
export type USQuote = {
  symbol: string; price: number; prevClose?: number; change: number; pct: number; open?: number; high?: number; low?: number; volume?: number
  ts: number; date: string; delayed: boolean; delaySec?: number; session?: string; source?: string
}
export type USBadge = { kind: 'license' | 'delayed'; text: string; title: string }
/** GET /api/us/status：installed=false 时前端隐藏全部美股入口。 */
export type USStatus = { installed: boolean; source?: string; dataLicense?: string; lastSync?: string; syncError?: string; metaDiffs?: string[]; today?: USSessionToday }
/** 美股日 K：日期为美东当地日期，价格按拆股前复权。 */
export type USDaily = { code: string; dates: string[]; open: number[]; high: number[]; low: number[]; close: number[]; volume: number[]; adjusted: string; splits?: { date: string; ratio: number; estimated?: boolean }[]; note?: string }
export type USIntradayBar = { t: number; o: number; h: number; l: number; c: number; v: number }
export type USIntraday = { code: string; period: string; bars: USIntradayBar[]; sessions: { open: number; close: number }[]; trading: boolean; date: string }
export type USHit = USSecurityInfo & { kind: 'us' }
export type USWatchItem = { kind: 'us'; code: string; name: string; nameEn: string; type?: string; addedAt: string }
export type USOvernightItem = { code: string; name: string; type?: string; close: number; prevClose: number; pct: number; date: string }
export type USOvernight = { show: boolean; installed: boolean; date?: string; closeAt?: string; dataLicense?: string; dataNote?: string; error?: string; groups?: { key: string; label: string; items: USOvernightItem[] }[] }

export type SecuritySeries = {
  kind: string; code: string; name: string; dates: string[]; close: number[]; adjusted: number[]
  hasMore?: boolean; needsRefresh?: boolean
  // 扩展字段（只有股票、且回填过时才有），与 dates 对齐
  open?: (number | null)[]; high?: (number | null)[]; low?: (number | null)[]; volume?: (number | null)[]
  peTtm?: (number | null)[]; pb?: (number | null)[]; totalMv?: (number | null)[]; floatMv?: (number | null)[]; extFrom?: string
  /** 成交额（元），与 dates 对齐，没有的日子为 null（v7 K1：K 线悬停信息框用）。 */
  amount?: (number | null)[]
}

export type QuoteLevel = { price: number; vol: number }
export type LiveQuote = {
  kind: string; code: string; name: string
  price: number; preClose: number; open: number; high: number; low: number
  change: number; changePct: number; volume: number; amount: number
  date: string; time: string; trading: boolean; source: string
  bids?: QuoteLevel[]; asks?: QuoteLevel[]
  /** V9b 行情引擎字段：服务端收到快照的 Unix 毫秒、供数状态（live/backup/slow/closed）、序号。旧链路没有。 */
  recvAt?: number; feed?: string; seq?: number
  /** 停牌 */
  halted?: boolean
}
/** V9b /minute：当日分时全量（第 i 个交易分钟，t 为该分钟结束时刻 Unix 秒；vol 为股）。 */
export type MinuteResp = {
  kind: string; code: string; date: string; preClose: number; seq: number; synthetic: boolean; trading: boolean
  points: { i: number; t: number; label: string; price: number; avg: number; vol: number }[]
}

/** 日 K 双击弹出的历史某一天分时（GET /api/securities/{kind}/{code}/minute-day、/api/crypto/minute-day）。 */
export type MinuteDayResp = {
  market: 'cn' | 'crypto' | 'us'
  kind?: string
  code: string
  /** YYYY-MM-DD：A 股为北京时间交易日，加密为 UTC 日期，美股为美东日期 */
  date: string
  available: boolean
  /** available 为 false 时的白话原因（停牌、非交易日、超出可回溯范围等） */
  reason?: string
  suspended?: boolean
  /** 当天（A 股走“分时”页的实时分时；加密现取不缓存） */
  live?: boolean
  cached?: boolean
  source?: string
  /** cn：A 股 240 个分钟槽；utc24：加密 UTC 日 1440 个分钟槽；us：美股常规时段（见 sessionOpen、slots、tzOffset） */
  session: 'cn' | 'utc24' | 'us'
  /** 美股：常规时段开盘时刻（Unix 秒）、分钟槽数（390，提前收盘日 210）、美东相对 UTC 的偏移（秒） */
  sessionOpen?: number
  slots?: number
  tzOffset?: number
  /** 美股：试了几台扩展行情主站（取到时即命中第几台）；retryable 为 true 时“没取到”可能是暂时的，卡片给“重试”。 */
  attempts?: number
  retryable?: boolean
  /** 价格口径提示（美股这一天之后发生过拆股时） */
  priceNote?: string
  preClose: number
  preCloseNote?: string
  open: number; high: number; low: number; close: number
  change: number; changePct: number; amplitude: number
  ohlcNote?: string
  volume: number
  amount: number
  /** 均价线是否有意义（指数为 false） */
  hasAvg: boolean
  /** shares 股；amount 成交额（元，指数）；base 基础币数量（加密） */
  volKind: 'shares' | 'amount' | 'base'
  points: { i: number; t: number; label: string; price: number; avg: number; vol: number }[]
}
/** V9b /ticks：逐笔成交（lots 为手；id 当日单调递增；focus=false 时 id 只在本次响应内有效）。 */
export type TicksResp = {
  kind: string; code: string; available: boolean; reason?: string; focus?: boolean; last?: number; truncated?: boolean
  ticks: { id: number; time: string; price: number; lots: number; num: number; side: string }[]
}
/** V10 /fundamentals：最近几期财报（百分数口径）与现金分红。 */
export type StockFundamentals = {
  code: string
  reports: { reportDate: string; published: string; roe: Num; profitYoY: Num; revenueYoY: Num; divYieldTtm: Num; debtRatio: Num }[]
  dividends: { exDate: string; cashPerShare: number }[]
}
export type IntradayBar = { t: number; label: string; o: number; h: number; l: number; c: number; v: number }
export type IntradayResp = {
  kind: string; code: string; interval: string; source: string
  offset: number; nextOffset: number; hasMore: boolean; trading: boolean
  bars: IntradayBar[]
}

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
export type SimJournalStats = { tags: SimJournalGroup[]; holds: SimJournalGroup[]; months: SimJournalGroup[] }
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
export type SimOrderInput = { code: string; side: 'buy' | 'sell'; qty: number; note?: string }
export type SimStrategyInput = { strategyId: number } | { spec: CustomSpec | { rotation: RotationSpec } }
export type SimStrategyPreview = { plan: SimPlan['plan']; date: string; confirm: string }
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
  id: number; strategyId: number; signalDate: string; mode: SimFollowMode; status: 'pending' | 'submitted' | 'rejected' | 'superseded' | 'dismissed' | 'no_orders'
  plan: SimPlan['plan']; reason?: string
}
export type SimAttribution = {
  asOf: string; equity: number; initialCash: number
  items: { code: string; kind: string; name?: string; realized: number; unrealized: number; commission: number; stampDuty: number; sales: number; winRate: Num; avgHoldDays: Num; contribution: Num }[]
}

export type Kline = { t: number; o: number; h: number; l: number; c: number; v: number; q: number } // t 为 UTC 毫秒
export type SyncStatus = { running: boolean; lastRun?: string; errors: number; log: string[]; every: string }
export type KlineCoverage = { venue?: string; market?: string; symbol: string; interval: string; first: number; last: number; count: number; source: string }
export type CryptoVenueMeta = { venues?: string[]; perpEnabled?: boolean; perpSymbols?: string[]; perpVenues?: string[]; primary?: string }
export type CryptoState =
  | ({ configured: false } & CryptoVenueMeta)
  | ({ configured: true; symbols: string[]; intervals: string[]; status: SyncStatus; coverage: KlineCoverage[] } & CryptoVenueMeta)
export type CryptoTick = { symbol: string; price: number; source: string; time: string; pct24h?: number; venue?: string; market?: string }
export type CryptoKlineMeta = { venue?: string; source?: string; requestedVenue?: string; fallback?: boolean; lastT?: number }
export type CryptoKlinesResponse = { klines: Kline[]; more: boolean } & CryptoKlineMeta
export type CryptoBackfillStatus = {
  state: 'idle' | 'running' | 'done' | 'failed' | 'cancelled'
  venue?: string; market?: string; symbol?: string; interval?: string; days?: number
  rows: number; pages: number; error?: string; startedAt?: number; finishedAt?: number
}
export type CryptoUnavailable = { venue: string; market: string; symbol: string; reason: string }
export type CryptoTickerSnapshot = { symbol: string; points: { t: number; price: number }[]; tick: CryptoTick | null }
export type CryptoDirection = 'up' | 'down' | 'flat' | 'unavailable'
export type DerivativesSignal = { kind: 'overheat' | 'freeze'; status: 'triggered' | 'insufficient'; venue: string; reasons: string[]; asOf: number }
export type CryptoResonance = { periods: { interval: string; trend: CryptoDirection; rsi: Num; macd: CryptoDirection; asOf: number }[]; up: number; down: number; ready: number; derivatives?: { signals: DerivativesSignal[] } | null }
export type CryptoFunding = { source: string; rate: number; annual: Num; hours: number }
export type DerivativesFundingPoint = { t: number; rate: number; annualized: Num }
export type DerivativesOIPoint = { t: number; oi: Num; oiUsd: number; price: Num }
export type DerivativesBasisPoint = { t: number; perp: number; spot: number; basis: number; basisPct: number }
export type DerivativesLSRPoint = { t: number; ratio: number; longPct: Num; shortPct: Num }
export type CryptoDerivatives = {
  symbol: string; venue: string; days: number
  funding: DerivativesFundingPoint[]; oi: DerivativesOIPoint[]; basis: DerivativesBasisPoint[]; lsr: DerivativesLSRPoint[]
  signals: DerivativesSignal[]; asOf: { funding: number; oi: number; basis: number; lsr: number }
}
export type CryptoLiquidation = { venue: string; symbol: string; side: 'long' | 'short'; price: number; qty: Num; qtyUsd: Num; time: number }
export type CryptoLiqSummary = { venue: string; symbol: string; count: number; qtyUsd: number; qtyUsdMissing: number; from: number; to: number }

export type PMMarket = {
  conditionId: string; slug: string; question: string; groupTitle?: string
  outcomes: string[]; tokens: string[]; prices: number[]
  bestBid: number; bestAsk: number; lastPrice: number; volume: number; volume24h: number; liquidity: number
  start: string; end: string; closed: boolean; accepting: boolean; tickSize: number; minSize: number
  feeType?: string; winner: number; resolution?: string
  feeRate?: number; feeExp?: number // 吃单手续费 = 股数 × feeRate × (p(1−p))^feeExp
}
export type PMEvent = {
  id: string; slug: string; title: string; series?: string; tags: string[]; start: string; end: string
  closed: boolean; negRisk: boolean; volume: number; volume24h: number; liquidity: number; markets: PMMarket[]
  priceToBeat?: number // 短期涨跌盘起始价（结束后才公布；-1 为没有）
}
export type PMSeriesStats = { series: string; events: number; closed: number; first: number; last: number; withHistory: number; resolved: number; firstWins: number }
export type PMState =
  | PMSetupState
  | { configured: true; source: string; series: string[]; status: SyncStatus; proxy?: boolean; proxySet?: boolean; stats: PMSeriesStats[]; watched: PMEvent[]; book: PMBookState; shadow?: PMShadowStatus }
export type PMBookTarget = { series: string; slug: string; token: string; symbol?: string; start: string; end: string; conditionId: string; feeRate?: number }
export type PMBookState =
  | { configured: false }
  | { configured: true
      status: { running: boolean; every: string; targets: PMBookTarget[]; ticks: number; books: number; spots: number; lastRun?: string; errors: number; lastErr?: string; errAt?: string; wsEnabled?: boolean; wsSpotOk?: boolean; wsBookOk?: boolean }
      stats: { books: number; tokens: number; spots: number; first: number; last: number } }
export type BookSnap = { t: number; bids: BookLevel[]; asks: BookLevel[] }
export type PMEval = {
  target: PMBookTarget; ok: boolean; reason?: string; p: number; normalP?: number; z?: number; df?: number
  bidUp: number; askUp: number; askDn: number; feeUp?: number; feeDn?: number
  edgeUp: number; edgeDn: number; k: number; kSrc: string; kErrBp?: number; endErrBp?: number; spot: number; sdBp: number; tau: number; at: string
}
export type PMShadowStatus = {
  strategy: string; minEdge: number; df?: number; distribution?: string; volMode?: string
  evals: PMEval[] | null; signals: number; basis: Record<string, number>; basisN: Record<string, number>
  sigma: Record<string, number>; basisErr: Record<string, number>; ptbLag: number; lastTick?: string; lastErr?: string; errAt?: string
}
export type PMSignal = {
  id: number; t: number; strategy: string; slug: string; conditionId: string; outcome: number; p: number; ask: number; askSize: number
  feeRate: number; edge: number; k: number; kSrc: string; sdBp: number; tau: number; spot: number; basis: number; winner: number
}
export type PMBucketStat = {
  key: string; n: number; resolved: number; wins: number; winRate: number
  avgModelP: number; avgAsk: number; avgEdge: number; brier: number; theoreticalPnL: number
}
export type PMCalibBin = { label: string; n: number; meanP: number; actualRate: number; gap: number }
export type PMReplayTrade = {
  id: number; t: number; slug: string; series: string; outcome: number; kSrc: string; tau: number
  p: number; signalAsk: number; fillAvg: number; slippage: number; shares: number; gross: number; fee: number
  pnl: number; won: boolean; status: string; skipReason: string; bookSource: string
}
export type PMEvalConfig = {
  days?: number; minEdge: number; askMin?: number; askMax?: number; kSrc: string; series: string; firstPerMarket: boolean
  execMode: 'taker' | 'maker'; makerOffset?: number
  delayMs: number; heartbeatMs: number; clusterMin: number; initialCash: number
  sizing: 'fixed' | 'kelly'; orderUsd: number; kellyFrac: number; maxAssetUsd: number; useFairLimit: boolean
}
export type PMEvalReport = {
  config: PMEvalConfig; rawSignals: number; filteredSignals: number; uniqueMarkets: number; clusters: number
  overall: PMBucketStat; byKSrc: PMBucketStat[]; bySeries: PMBucketStat[]; byTau: PMBucketStat[]
  byEdge: PMBucketStat[]; byAsk: PMBucketStat[]
  calibration: PMCalibBin[]
  replay: {
    executed: number; wins: number; losses: number; winRate: number
    skippedStale: number; skippedNoBook: number; skippedRisk: number; skippedNoFill: number
    initialCash: number; finalEquity: number; netPnl: number; totalGross: number; totalFees: number
    roiOnVolume: number; maxDD: number; avgSlippage: number; clusters: number; clusterWinRate: number; clusterSharpe: number
    curve: { t: number; equity: number; cumPnl: number; trades: number }[]
    trades: PMReplayTrade[]
  }
}

export type PricePoint = { t: number; p: number }
export type BookLevel = { price: number; size: number }
export type Book = { token: string; time: string; bids: BookLevel[]; asks: BookLevel[] }

// ---- 预测市场模拟盘 ----
export type PMSimParams = { maxOrderUsd: number; maxDailyUsd: number; maxMarketUsd: number; maxAssetUsd?: number; halted: boolean }
export type PMArbLeg = { conditionId: string; question: string; outcome: string; bestAsk: number; avgAsk: number; askSize: number; feeRate: number }
export type PMArbOpp = {
  kind: 'binary' | 'negrisk'; slug: string; title: string; series?: string; shares: number
  rawSumAsk: number; totalCost: number; payout: number; netProfit: number; netPerUnit: number; roi: number; legs: PMArbLeg[]
}
export type PMArbHit = {
  at: string; kind: 'binary' | 'negrisk'; slug: string; title: string; shares: number
  rawSumAsk: number; netPerUnit: number; netProfit: number
}
export type PMArbResp = {
  scannedEvents: number; scannedTokens: number; targetShares: number; discover?: boolean
  at: string; opportunities: PMArbOpp[]; positiveCount?: number; history?: PMArbHit[]
}
export type PMWhale = { address: string; label: string; note?: string; createdAt?: string }
export type PMTrade = {
  wallet: string; name?: string; whaleLabel?: string; side: string; tokenId: string; conditionId: string
  size: number; price: number; usdc: number; timestamp: number; title: string; slug: string; eventSlug: string; outcome: string; txHash?: string
}
export type PMExecConfig = {
  mode: 'shadow' | 'hitl' | 'auto_sim'; accountId: number; sizing: 'fixed' | 'kelly'; orderUsd: number
  kellyFrac: number; kSrc: string; minEdge: number; ttlSec: number; notify: boolean
}
export type PMProposal = {
  id: number; createdAt: number; expiresAt: number; strategy: string; slug: string; conditionId: string
  outcome: number; p: number; ask: number; edge: number; suggestedUsd: number; kSrc: string; tau: number
  status: 'pending' | 'approved' | 'rejected' | 'expired'; accountId: number; orderId?: number; reason?: string
}
export type PMFill = { shares: number; gross: number; fee: number; levels: BookLevel[] | null }
export type PMOrder = {
  id: number; account: number; time: string; slug: string; conditionId: string; token: string; outcome: number; outcomeName: string
  question: string; side: 'buy' | 'sell'; reqShares?: number; reqAmount?: number; limit?: number; source: string
  status: 'filled' | 'partial' | 'rejected'; reason?: string; fill: PMFill; bookTime?: string
}
export type PMPosition = {
  conditionId: string; slug: string; question: string; token: string; outcome: number; outcomeName: string
  shares: number; cost: number; end: string; settled: boolean; payout?: number; mark?: number
}
export type PMSimAccount = { id: number; name: string; cash: number; params: PMSimParams; note: string; createdAt: string }
export type PMAccountView = {
  account: PMSimAccount
  state: { cash: number; positions: PMPosition[] | null; realized: number; fees: number; volume: number; orders: number }
  equity: number; unrealized: number; orders: PMOrder[] | null; globalHalt: boolean
}
export type PMOrderReq = {
  account: number; slug: string; conditionId?: string; outcome: number; side: 'buy' | 'sell'
  shares?: number; amount?: number; limit?: number; dryRun?: boolean
}

// T2：通达信资金流（金额单位元；available=false 时只有 reason）。
export type TdxCapitalFlow = {
  available: boolean
  reason?: string
  code: string
  flow?: {
    todayMainIn: number; todayMainOut: number; todayMainNetIn: number
    todayRetailIn: number; todayRetailOut: number; todayRetailNetIn: number
    fiveDayMainBuy: number; fiveDayMainSell: number; fiveDayMainNetIn: number
    fiveDaySuperNet: number; fiveDayLargeNet: number; fiveDayMediumNet: number; fiveDaySmallNet: number
  }
  source: string
  asOf: number
  cached: boolean
}

// T2：通达信盘中异动 / 涨跌排行（desc/value 纯文本；金额价格单位元）。
// V2：异动来自后台采集器的内存缓冲。text 为白话描述，desc/value 为协议原文（悬停显示）；dir 1 偏多 / -1 偏空 / 0 中性；
// mine=与自选或持仓相关。warming=今日列表还在后台定位（elapsedSec 已用秒数）；stale=最近一轮采集失败、数据停在 asOf。
export type TdxUnusualItem = { code: string; name: string; market?: string; time: string; desc: string; value: string; type: number; text?: string; dir?: number; mine?: boolean }
export type TdxUnusualResp = {
  available: boolean; reason?: string; items: TdxUnusualItem[]; source: string; asOf: number; cached: boolean
  warming?: boolean; elapsedSec?: number; stale?: boolean; day?: string; total?: number; mineCount?: number
}
export type TdxTopBoardItem = { code: string; name: string; market: string; price: number; value: number }
export type TdxTopBoardResp = { available: boolean; reason?: string; type: string; items: TdxTopBoardItem[]; source: string; asOf: number; cached: boolean }

// T1：个股板块归属（主行业 + 概念；无数据 industry=null、concepts=[]）。
export type StockBoards = { code: string; industry: { code: string; name: string } | null; concepts: { code: string; name: string }[]; updatedAt: number }


/** 多因子回测的选股条件（与选股页查询参数同名），后端在每个决策日按当日截面逐期过滤股票池。 */
export type MultiFactorScreen = {
  q?: string; industry?: string; board?: string; exclude?: string; prefix?: string; market?: string
  priceMin?: number; priceMax?: number; chgMin?: number; chgMax?: number; turnoverMin?: number; turnoverMax?: number; amtMax?: number
  peMin?: number; peMax?: number; pbMin?: number; pbMax?: number; pePctMax?: number; pbPctMax?: number
  mvMin?: number; mvMax?: number; ret20Min?: number; ret20Max?: number
  roeMin?: number; divYieldMin?: number; profitYoYMin?: number; debtRatioMax?: number; vol20Max?: number
  industryPePctMax?: number; aboveMa200?: '1' | '0'; watched?: boolean
}
export type MultiFactorSpec = {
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
  spec: MultiFactorSpec; dates: string[]; equity: number[]; bench: number[]; drawdown: number[]
  summary: MultiFactorSummary; yearly: YearlyStat[]; rebalances: MultiFactorRebalance[]
  liquidations: { code: string; lastDate: string; date: string; value: number }[]; warnings: string[]
}
export type MultiFactorStrategy = { id: number; name: string; spec: MultiFactorSpec; createdAt: string; updatedAt: string }
export type MultiFactorProposal = { plan: SimPlan['plan']; date: string; picks: MultiFactorPick[]; universe: number; confirm: string; names: Record<string, string> }

// V8 首页“今日”（方案第 7 节）。金额单位元，涨跌幅为小数。sufficient=false 时 reason 写清缺什么，不用 0 冒充。
export type HomeIndexQuote = { code: string; name: string; price: number; preClose: number; pct: number; amount: number; time: string; spark: number[] }
export type HomeBreadth = {
  total: number; up: number; flat: number; down: number; halted: number
  limitUp: number; limitDown: number; broken: number; amountSH: number; amountSZ: number; amountBJ: number
}
export type HomeAmount = { today: number; sh: number; sz: number; bj: number; comparable: boolean; prevSame?: number; prevTotal?: number; prevDay?: string; /** 成交额所属的交易日（盘前、休市日是上一交易日）。 */ dataDay?: string }
export type HomeMarket = {
  phase: MarketStatus
  indices: HomeIndexQuote[]; indicesAsOf: string; indicesError: string
  sufficient: boolean; reason?: string; detail?: string; scanning?: boolean; stale?: boolean; staleReason?: string
  /** 开盘前：下面是上一交易日收盘的数据。 */
  note?: string
  breadth?: HomeBreadth; amount?: HomeAmount; asOf?: string; day?: string; pages?: number
}
export type HomeBreadthEvent = { breadth: HomeBreadth; amount: HomeAmount; asOf: string; day: string; pages: number }
export type HomeIndicesEvent = { indices: HomeIndexQuote[]; asOf: string; error: string }
export type HeatStock = { code: string; name: string; pct: number; price: number; amount: number; mine: boolean }
export type HeatGroup = { code: string; name: string; pct: number; amount: number; count: number; mine: number; estimated: boolean; stocks: HeatStock[] }
export type IndustryHeat = {
  available: boolean; reason?: string; fix?: string; mineOnly: boolean; scanning?: boolean
  groups: HeatGroup[]; asOf?: string; day?: string; boardsLive?: boolean
}
export type MyDayReasonKind = 'move' | 'alert' | 'unusual' | 'news' | 'ma' | 'volume' | 'event'
export type MyDayReason = { kind: MyDayReasonKind; tone: '' | 'up' | 'down' | 'warn' | 'bad' | 'info'; text: string; detail?: string; sev: number; time?: string; href?: string }
export type MyDayRow = {
  kind: 'stock' | 'fund'; code: string; name: string; group: 'hold' | 'watch'
  price: number | null; preClose: number | null; pct: number | null; quoteTime?: string
  /** v7 H1：报价待核等说明；有说明时 price 为空，持仓市值按本地收盘估。 */
  quoteNote?: string
  /** 报价那一天没有成交：price 是前一次收盘，涨跌写“无成交”。 */
  noTrade?: boolean
  qty?: number; value?: number | null; dayPnL?: number | null; sev: number; reasons: MyDayReason[]
  /** 今天“有情况”（零星大单异动不算）；旧接口没有该字段时按“有原因”判断。 */
  flagged?: boolean
}
export type MyDayHoldings = {
  available: boolean; count: number; accounts: number
  value: number | null; dayPnL: number | null; dayPnLPct: number | null; equity: number | null; stockWeight: number | null; note?: string
}
export type MyDay = {
  asOf: string; counts: Partial<Record<'mine' | 'hold' | 'watch' | 'flagged', number>>
  rows: MyDayRow[]; holdings: MyDayHoldings
  sources: Partial<Record<'unusual' | 'quotes', { available: boolean; reason?: string }>>
}
export type MyDayQuote = { kind: string; code: string; price: number; preClose: number; pct?: number; time: string; noTrade?: boolean }
export type WatchworthyItem = {
  code: string; name: string; price: number | null; pct: number | null; preset: string; presetLabel: string; newEntry: boolean; rank: number; tradeDate: string
  track: { excessCAGR: number; cagr: number; maxDD: number; from: string; to: string; rebalances: number; liveN: number; liveExcess: number | null }
}
export type Watchworthy = { sufficient: boolean; reason?: string; items: WatchworthyItem[]; skipped: { preset: string; label: string; reason: string }[]; minSamples: number }

// ---- v4 P2：AI 解读（事实包 + 引用核对 + 规则回退）与用量 ----
export type AIInsightFact = { id: string; label: string; value: number; unit: string; text?: string; asOf?: string; source?: string }

/** K 线读盘（GET /api/securities/{kind}/{code}/readbar）：只用已收盘日 K、前复权；缺数据的字段为 null。 */
export type ReadbarCandle = {
  date: string; open: number | null; high: number | null; low: number | null; close: number; volume: number | null
  direction?: 'bull' | 'bear' | 'flat'
  bodyPct: number | null; upperWickPct: number | null; lowerWickPct: number | null; closePosPct: number | null
  rangeAtr: number | null; rangePct: number | null; changePct: number | null; gapPct: number | null
  prevHigh: number | null; prevLow: number | null; closedAbovePrevHigh: boolean | null; closedBelowPrevLow: boolean | null
  pattern?: string; relVol: number | null; limitUp?: boolean; limitDown?: boolean; oneWord?: boolean
}
export type ReadbarLevel = { price: number; date: string }
export type ReadbarFactor = { key: string; name: string; score: number; max: number; reasons: string[]; missing?: boolean }
export type ReadbarReading = {
  candle: ReadbarCandle
  indicators: {
    emaFast: number | null; emaMid: number | null; emaSlow: number | null; stack?: string; slowSlope?: string
    rsi: number | null; macdHist: number | null; macdHistRising: boolean | null
    diPlus: number | null; diMinus: number | null; adx: number | null; atr: number | null; atrPct: number | null
    htfBias: string; htfClose: number | null; htfEma: number | null; htfWeek?: string
  }
  structure: { bias?: string; event: string; swingHigh: ReadbarLevel | null; swingLow: ReadbarLevel | null; prevSwingHigh: ReadbarLevel | null; prevSwingLow: ReadbarLevel | null }
  regime?: string
  score: { total: number; factors: ReadbarFactor[]; complete: boolean }
  setup: boolean
  recent: { candles: ReadbarCandle[]; bull: number; bear: number; flat: number; unknown: number; changePct: number | null }
  bars: number
}
/** 风险地图参数（设置页可调）。 */
export type RiskSettings = { account: number; riskPct: number; atrMult: number; target1R: number; target2R: number
  /** 美股账户规模（美元）：美股风险地图按它算仓位，与人民币账户分开。 */
  accountUsd: number }
/** 风险地图（只做多；价格为不复权价）。 */
export type RiskMap = {
  entry: number; atr: number; stop: number; risk: number; target1: number; target2: number
  shares: number; riskAmount: number; positionValue: number; positionPct: number; cappedByCash: boolean
  limitUp: number; limitDown: number; stopBelowLimit: boolean; target1AboveLimit: boolean; target2AboveLimit: boolean
  settings: RiskSettings
}
/** 规则结论：可买 / 观望 / 放弃；评分没通过回测时最多观望。 */
export type PlanDecision = { decision: 'LONG' | 'WAIT' | 'SKIP'; label: string; confidence: number; blocks: string[]; missing: string[] }
export type SecurityReadbar = {
  code: string; kind: string; name: string; asOf: string
  /** 市场（CN / US）与价格币种（CNY / USD）。 */
  market?: string; currency?: string
  /** false：不能直接买卖（美股指数），不给风险地图。 */
  tradable?: boolean
  risk: RiskMap | null
  plan: PlanDecision
  /** pending：评分尚未经回测验证；failed：未通过；passed：通过（才会出“可买”）。 */
  scoreStatus: 'pending' | 'failed' | 'passed'
  scoreStatusText: string
  /** 交易时段：今天这根还没收盘，读的是上一交易日。 */
  pending: boolean
  /** 最近一根日 K 明显早于最新交易日（停牌或本地未同步）。 */
  stale: boolean
  reading: ReadbarReading | null
  facts: AIInsightFact[]; notes: string[]
  /** 规则摘要，每个数字带 [F#]。 */
  lines: string[]
}
export type AIInsight = {
  kind: string; subject: string; label: string
  /** ai：核对过的 AI 解读；rule：规则摘要（没配模型、超额度、核对作废或生成中）。 */
  mode: 'ai' | 'rule'
  headline: string; points: string[]; text: string
  /** 正文里引用到的事实编号（F1、F2…），按出现顺序。 */
  cites: string[]
  /** 生成时使用的事实包（AI 版为生成当时的快照）。 */
  facts: AIInsightFact[]; notes: string[]; external: string[]
  asOf?: string; model?: string; createdAt?: string
  /** 为什么是规则版。 */
  fallback?: string
  /** 后台正在生成 AI 版，稍后再读。 */
  pending: boolean
  configured: boolean
  factsChanged?: boolean
  /** 数据还没准备好：只显示 reason。 */
  empty?: boolean; reason?: string
  tokensIn?: number; tokensOut?: number; removed?: number; factsHash: string
}
export type AIInsightUsageStat = { calls: number; tokensIn: number; tokensOut: number; estimated: boolean }
export type AIUsageKind = AIInsightUsageStat & { kind: string; label: string; used: number; limit: number; defaultLimit: number }
export type AIUsage = {
  day: string; month: string; configured: boolean; model?: string
  chat: { used: number; limit: number }
  kinds: AIUsageKind[]
  monthTotal: AIInsightUsageStat & { costYuan: number }
  pricing: { inputPerMillion: number; outputPerMillion: number; currency: string }
  note: string
}

// ---- v4 P3：设置项即时生效（PATCH /api/config）----
/** JSON Merge Patch：字段名与 AppConfig 一致，只能含白名单路径（见 internal/web/config_patch.go）。 */
export type AppConfigPatch = Record<string, unknown>
export type AppConfigPatchResp = AppConfigSaveResp & { changed: string[] }

// ---- v4 P4 / P6：云图（GET /api/market/cloud、/api/market/cloud/sector）----
/** 个股数组，列含义见 fields：[代码, 名称, 涨跌(小数，停牌 null), 现价, 成交额(元), 总市值(元|null), 流通市值(元|null), 振幅(小数|null)]。 */
export type CloudStockRow = (string | number | null)[]
export type CloudNode = {
  code: string; name: string; pct: number; est: boolean; amount: number; size: number; count: number
  up: number; flat: number; down: number; halted: number
  children?: CloudNode[]; stocks?: CloudStockRow[]
}
export type CloudScopeKey = 'all' | 'sh' | 'sz' | 'hs300' | 'a500' | 'cyb' | 'kcb' | 'bj' | 'mine'
export type CloudSizeKey = 'mv' | 'float' | 'amount'
export type CloudScopeView = {
  key: CloudScopeKey; name: string; indexCode?: string; available: boolean; reason?: string
  count: number; pct: number; source?: string; updatedAt?: string
}
export type CloudAmountCompare = { basis: string; today: number; comparable: boolean; prevDay?: string; prevTotal?: number; prevSame?: number; delta?: number; prevSource?: 'daily'; final?: boolean; prevFilling?: boolean }
export type CloudSummary = {
  count: number; up: number; flat: number; down: number; halted: number; amount: number; pct: number; noSize: number
  amountCompare?: CloudAmountCompare
}
export type MarketCloud = {
  scope: CloudScopeKey; size: CloudSizeKey; fields: string[]; groups: CloudNode[]; scanning: boolean; fix: string
  available: boolean; reason?: string; asOf?: string; day?: string; phase?: 'trading' | 'closed' | 'offhours'
  boardsLive?: boolean; l1Live?: boolean; capsDay?: string; stale?: boolean; staleReason?: string; note?: string
  scopes?: CloudScopeView[]; summary?: CloudSummary; counts?: { l1: number; l2: number; stocks: number }
  /** v4 P18：简称带交易所临时前缀（XD 等）的股票在加前缀之前的简称（code → 简称），只含记得的。 */
  plainNames?: Record<string, string>
  /** v9 L13-C：缺行业分类（fix=sync.boards）时的同步进度；enabled=false 表示这台实例不同步板块。 */
  boards?: BoardsProgress
}
export type BoardsProgress = { enabled: boolean; running: boolean; ready: boolean; done?: number; total?: number; etaSec?: number; retryAt?: string }
export type MarketCloudSector = {
  code: string; name: string; level: number; fields: string[]; stocks: CloudStockRow[]
  /** 与 stocks 对齐：当天每分钟一点，相对昨收的万分比整数，缺口为 null。 */
  spark: (number | null)[][]
  parent?: { code: string; name: string }
  available: boolean; reason?: string; pct?: number; est?: boolean
  up?: number; down?: number; flat?: number; halted?: number; amount?: number; count?: number
  minutes?: { day: string; slots: number; unit: string; live: boolean }; asOf?: string; day?: string
  plainNames?: Record<string, string>
}
/** v4 P6：云图浮窗的迷你日 K（最近 n 根，本地日线库，不复权）。 */
export type CloudKline = {
  code: string; name: string; needsRefresh: boolean; source: string
  dates: string[]; close: number[]
  /** 没有扩展数据时不返回这几列。 */
  open?: (number | null)[]; high?: (number | null)[]; low?: (number | null)[]; volume?: (number | null)[]
}
// ---- v4 P10：资讯 AI 摘要与影响判断（方案 7.4，决策 D4）----
export type NewsAIDirection = '利好' | '利空' | '中性' | '不确定'
export type NewsAITarget = { type: 'stock' | 'industry'; code: string; name: string }
/** 模型给出、已通过校验的摘要；只有 AI 生效（模型已配置且开关打开）时接口才返回。 */
export type NewsAIDigest = { summary: string; targets: NewsAITarget[]; direction: NewsAIDirection; evidence: string; newsId: string; at: number }
export type NewsItemWithAI = NewsItem & { ai?: NewsAIDigest }
export type NewsAIStatus = { configured: boolean; llmTags: boolean; enabled: boolean; reason?: string }
export type NewsAIHorizon = { horizon: number; n: number; hitRate: number | null; avgExcess: number | null }
export type NewsAITrack = { count: number; since?: string; minSamples: number; horizon: number; sufficient: boolean; horizons: NewsAIHorizon[]; text: string; basis: string }
export type NewsAIResp = NewsAIStatus & { track: NewsAITrack }
export type NewsTodayTop = { items: NewsItemWithAI[]; total: number; watching: number; since: number; ai: NewsAIStatus }
// ---- v4 P11：一句话选股与“这组条件过去 3 年回测” ----
/** 一句话选股里出现的行业 / 板块（kind：industry 二级行业、industry_l1 一级、industry_l3 三级、concept 概念）。 */
export type ScreenerNLBoard = { code: string; name: string; kind: string; members: number }
/** POST /api/screener/nl：只生成条件，不执行筛选。filters 的键与选股页查询参数一致（watched 为 "1"）。 */
export type ScreenerNLResp = {
  text: string
  filters: Record<string, string>
  /** 每个条件来自规则还是模型。 */
  sources: Record<string, 'rule' | 'ai'>
  /** 每个条件对应的原话片段（模型给的片段在原话里找不到时为空）。 */
  phrases: Record<string, string>
  /** 模糊说法的取值口径（例如“没怎么跌”按跌幅不超过 5% 理解）。 */
  notes: Record<string, string>
  boards: Record<string, ScreenerNLBoard>
  /** 行业有多个候选时的其他选项（条件片里可以切换）。 */
  alternatives?: ScreenerNLBoard[]
  understood: string
  ignored: { text: string; reason: string }[]
  mode: 'rule' | 'ai'
  model?: string
  /** 有没解析的说法却没交给模型的原因。 */
  fallback?: string
  configured: boolean
}
export type ScreenerConditionBacktest = {
  from: string; to: string; cagr: number; benchCAGR: number; excessCAGR: number; maxDD: number
  rebalances: number; picked: number; eligible: number
  usable: boolean; reason?: string; ranking: string; note: string; warnings?: string[]
  spec: MultiFactorSpec
}
export type ScreenerBacktestJob = {
  id: string
  state: 'queued' | 'running' | 'done' | 'failed'
  /** 排队时前面还有几个任务（含正在跑的）。 */
  position: number
  elapsedMs: number
  estimateSec: number
  error?: string
  result?: ScreenerConditionBacktest
}
export type ScreenerBacktestRequest = { filters: Record<string, string>; sort: string; factorWeights?: Record<string, number>; replaces?: string }

// ---- v4 P12：回测收益拆解（POST /api/backtest 的 breakdown，按策略名）----
export type BtYearReturn = { year: string; ret: number; bench: number | null; days: number; partial: boolean }
export type BtRebalance = { date: string; until: string; from: number; to: number; ret: number; bench: number | null }
export type BtBreakdown = { benchName?: string; years: BtYearReturn[]; rebalances: number; top: BtRebalance[]; worst: BtRebalance | null }
export type BacktestRespWithBreakdown = BacktestResp & { breakdown?: Record<string, BtBreakdown> }

// ---- v4 P8：首页（GET /api/home/bundle 首屏一次取齐；市场带成交额兜底与“我的今天”每行一句原因）----
/** 成交额：prevSource=daily 表示上一交易日全天来自本地日线（还没有分钟曲线）；final 表示这一轮扫描在收盘之后。 */
/** prevFilling（v9 L13-C）：上一交易日的全市场日线还没补齐，不给上一交易日成交额，也不写放量缩量。 */
export type HomeAmountV4 = HomeAmount & { prevSource?: 'daily'; final?: boolean; prevFilling?: boolean }
/** summary：规则合成的一句原因（最要紧的原因 + 同行业涨跌 + 其余原因），没有情况时为空。 */
export type MyDayRowV4 = MyDayRow & { summary?: string }
/** 与单独接口同一路径；失败时只有 error 与 status，前端对这一项回落单独请求。 */
export type HomeBundleItem<T> = { path?: string; data?: T; error?: string; status?: number }
export type HomeBundle = {
  at: string
  items: Partial<{
    status: HomeBundleItem<MarketStatus>
    market: HomeBundleItem<HomeMarket>
    myday: HomeBundleItem<MyDay>
    overview: HomeBundleItem<Overview>
    track: HomeBundleItem<TrackRecord>
    health: HomeBundleItem<DataHealth>
    cloud: HomeBundleItem<MarketCloud>
    brief: HomeBundleItem<AIInsight>
    // ?part=lower：第三行
    rank: HomeBundleItem<TdxTopBoardResp>
    unusual: HomeBundleItem<TdxUnusualResp>
    watchworthy: HomeBundleItem<Watchworthy>
    news: HomeBundleItem<NewsItem[]>
    situations: HomeBundleItem<Situations>
  }>
}

// ---- v4 P15：Polymarket 未配置时 GET /api/pm 的说明（internal/web/polymarket_builtin.go）----
/**
 * reason：off = polymarket.source 为空，可一键启用；source = 配置的数据源名不存在，一键启用改回内置数据源；
 * proxy = 设为经海外出站代理访问而代理地址无效；pending = 配置刚写入、运行时还在重建。
 * 旧版后端只返回 { configured: false }，其余字段可能缺省。
 */
export type PMSetupState = {
  configured: false
  available?: boolean
  builtin?: string
  defaultSeries?: string[]
  source?: string
  proxy?: boolean
  proxySet?: boolean
  reason?: 'off' | 'source' | 'proxy' | 'pending'
}

// ---- v4 P14：上手清单、“新功能”已读版本与粘贴代码加自选预览（GET/PUT /api/onboarding）----
export type OnboardingResp = import('../onboarding/onboardingModel').OnboardingState & { updatedAt?: string }
export type OnboardingUpdate = { mark?: string[]; collapsed?: boolean; dismissed?: boolean; whatsNewSeen?: string }
export type WatchPreviewItem = { kind: 'stock' | 'fund'; code: string; name: string; watched?: boolean }
export type WatchPreviewResp = { items: WatchPreviewItem[]; skipped: { token: string; reason: string }[]; truncated: boolean }

// ---- T2：专题数据集（涨停池、异动原因；首个提供方是同花顺金融数据插件）----
/**
 * GET /api/home/situations：今天哪些股票有情况。available=false 时其余字段缺省，首页照旧显示“盘中异动”卡片。
 * reason（涨停原因）、anomaly（异动原因）、boardText（几天几板）是第三方文本，只能纯文本渲染。
 * attribution 是署名，由后端给出；摘要里缺省的项表示没有这类数据（未授权或没同步），不是 0。
 */
export type SituationTag = { kind: 'up' | 'break' | 'down' | 'unusual'; text: string; time?: string }
export type SituationItem = {
  code: string
  name: string
  mine?: boolean
  kind: SituationTag['kind']
  tags: SituationTag[]
  boardText?: string
  boardCount?: number
  sealAmount?: number
  /** 封单峰值（元），数据源给了才有。 */
  maxSealAmount?: number
  /** ST、未开板新股：只在为真时给出。 */
  st?: boolean
  isNew?: boolean
  changePct?: number
  reason?: string
  anomaly?: string
  unusual?: string
  dir?: number
}
export type Situations = {
  available: boolean
  /** 有专题数据插件、但还没同步过：稍后再取一次（这时什么都不显示）。 */
  pending?: boolean
  day?: string
  today?: boolean
  asOf?: string
  summary?: {
    limitUp?: number; limitBreak?: number; limitDown?: number; maxBoard?: number; unusual?: number
    /** 封板率与各档晋级率（0–1），缺的项表示数据源没给，不是 0。 */
    sealRate?: number; promotion2?: number; promotion3?: number; promotion4?: number; promotion5Plus?: number
  }
  mineCount?: number
  total?: number
  items: SituationItem[]
  attribution?: string
  /** 最近一次更新没取到：显示的是数据时间那一刻的结果 */
  lagging?: boolean
}
/** GET /api/securities/stock/{code}/situations：个股近 30 天上过的池子与异动原因（第三方文本）。 */
export type StockSituations = {
  available: boolean
  code?: string
  pools: { date: string; kind: 'up' | 'break' | 'down'; text: string; boardText?: string; sealAmount?: number; reason?: string }[]
  anomalies: { date: string; code: string; time?: string; tag?: string; name?: string; reason: string }[]
  attribution?: string
  /** 后台正在补取近 30 天的异动原因：过几秒再取一次 */
  pending?: boolean
}
// ---- v5 W7：资讯页日历“全市场”范围（GET /api/calendar/events?scope=market）----
export type MarketCalendarResp = { from: string; to: string; scope: 'market'; truncated: boolean; limit: number; syncAvailable?: boolean; syncedAt?: string; items: CalendarEvent[] }

// ---- v5-W5：加密交易所现货交易对清单（GET /api/crypto/symbols）----
/** 查询参数：venue 默认 auto；q 模糊搜索；quote 为计价币（USDT）或 other；symbols 精确取（忽略 q、limit）。 */
export type CryptoSymbolsQuery = { venue?: string; q?: string; quote?: string; symbols?: string[]; limit?: number }
/** 一个交易对与交易所给的滚动 24h 行情；缺失的数值为 null（不用 0 冒充）。pct24h 为百分数（1.2 表示 +1.2%）。 */
export type CryptoSymbolItem = {
  symbol: string; base: string; quote: string
  last: number | null; open24h: number | null; high24h: number | null; low24h: number | null; quoteVolume24h: number | null
  pct24h: number | null; followed: boolean
}
/** symbolsAt / tickersAt 为 UTC 毫秒（tickersAt 为 0 表示 24h 行情没取到）；stale 表示刷新失败、用的是旧缓存。 */
export type CryptoSymbolsResp = { venue: string; total: number; symbolsAt: number; tickersAt: number; stale: boolean; items: CryptoSymbolItem[] }

// ---- v6-W3：信号表现（GET /api/track-record/overview 的两段结构，方案 4.6）。旧字段 tier / tierReason / counts 保留一个版本，新页面不读 ----
export type SignalGroup = 'market' | 'strategy' | 'screener' | 'event'
/** 回测段：比率为 null 表示不适用或算不出；*Of 是悬停里的口径。verdict：win 跑赢 / lose 跑输 / none 没有回测。 */
export type SignalBacktest = {
  available: boolean; from?: string; to?: string; unit?: string; n: number
  hitRate: number | null; avgExcess: number | null; maxDD: number | null
  baseline?: string; annual: boolean; approx: boolean; verdict: 'win' | 'lose' | 'none'
  sampleOf?: string; hitOf?: string; excessOf?: string; maxDDOf?: string; note?: string
}
/** 上线段：到期样本不足 minSamples 时比率为 null。firstDue 是最早一条记录的预计到期日（未来日历按工作日估算）。 */
export type SignalLive = {
  since?: string; recorded: number; matured: number; minSamples: number; firstDue?: string
  hitRate: number | null; avgExcess: number | null; maxDD: number | null
  observed: number; versioned: boolean; verdict: 'collecting' | 'win' | 'lose' | 'unknown' | 'none'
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

// ---- v6-W6：策略注册表（GET/POST/PUT/DELETE /api/strategies…，方案 4.1、4.4；后端 internal/strategy/registry）。
// 比率都是小数（0.05 = 5%）；没算出来的字段为 null，不是 0。check / live 由 W4a、W1b 填，这里只按状态读。----
export type StrategyKind = 'thermo' | 'rule' | 'rotation' | 'multifactor'
export type StrategySource = 'builtin' | 'user' | 'ai'
export type StrategyTarget = { kind: string; code?: string; name: string; codes?: string[] }
export type StrategyOrigin = { type?: 'template' | 'copy' | 'ai'; from?: string; text?: string; model?: string; generatedAt?: string; dataTo?: string }
export type StrategyBacktestSummary = {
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
} | null
/** 上线摘要（W1b / W3）：未接入前为 null。 */
export type StrategyLiveSummary = {
  tracking?: boolean
  since?: string
  recorded?: number
  matured?: number
  minSamples?: number
  firstDue?: string
  avgExcess?: number | null
  verdict?: 'collecting' | 'win' | 'lose' | 'none'
} | null
export type StrategyItem = {
  key: string
  kind: StrategyKind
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

// v6-W1b：多策略跟踪（一个账户至多 4 条绑定，资金上限合计 ≤100%；方式：只记录 / 提案审批 / 自动模拟）。
export type SimBindingMode = 'track' | 'proposal' | 'auto_sim'
/** 体检结论：none 为当前版本还没有体检；温度计为 unsupported（不拦自动模拟）。多因子 v7 起有 3 项体检，按结论拦。 */
export type SimCheckStatus = 'pass' | 'caution' | 'fail' | 'unsupported' | 'none'
/** 策略的上线记录摘要（按当前版本统计，超额相对满仓持有标的自身）。 */
export type SimStrategyLive = {
  tracking: boolean; since?: string; recorded: number; matured: number; minSamples: number; firstDue?: string; horizon: number
  hitRate: number | null; avgExcess: number | null; verdict: 'none' | 'collecting' | 'win' | 'lose' | 'unknown'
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
export type SimBindingInput = { strategyKey: string; allocPct: number; mode: SimBindingMode }
/** 立即试算：按最近一个收盘算一次调仓清单，只预览，不生成提案、不下单。 */
export type SimBindingPreview = RebalanceScopeInfo & {
  plan: SimPlan['plan'] & { prices?: Record<string, number> } & RebalanceScopeInfo
  date: string; nextEvalAt: string; checks: string[]; names: Record<string, string>
  checkStatus: SimCheckStatus; autoBlocked?: string; mode: SimBindingMode
  /** 非空时那天的数据不完整（写明缺什么）。 */
  gap?: string
}
/** 提案（v6）：带策略 key、名称、出提案时的体检结论与下一次评估时间。 */
export type SimProposalV6 = Omit<SimProposal, 'mode' | 'plan'> & {
  mode: SimBindingMode; strategyKey: string; strategyName: string; nextEvalAt: string; specVersion?: string; checkStatus?: SimCheckStatus
  plan: SimPlan['plan'] & RebalanceScopeInfo & { prices?: Record<string, number> }
}
/** 绑定对话框用的策略清单（GET /api/strategies 的子集字段）。 */
export type SimBindableStrategy = {
  key: string; kind: string; kindLabel: string; source: 'builtin' | 'user' | 'ai'; name: string; summary: string
  target: { kind: string; code?: string; name: string; codes?: string[] } | null
  copyable: boolean; hidden: boolean
  check: { status?: SimCheckStatus } | null
  bindings: { accountId: number; accountName: string; allocPct: number; mode: string }[]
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
  cagr: number; benchCagr: number; oosCagr: number | null; oosBenchCagr: number | null
  maxDD: number; benchMaxDD: number; trades: number; oosTrades: number; unit: string; exposure: number
}
export type StrategyCheckResult = {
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

// ---- v6.1 P2-9：GET /api/version ----
/** 构建时注入的版本号、提交号、构建时间；engine 是分析库引擎（duckdb | sqlite）。本地编译时是 dev / none / unknown。 */
export type VersionInfo = { version: string; commit: string; buildDate: string; engine: string }

// ---- v7-W3：估值雷达条目的对应场内 ETF（GET /api/radar，后端 job.IndexETF 映射，没有映射时省略） ----
export type RadarRowETF = RadarRow & { etf?: string; etfName?: string; watchable?: boolean }

// v7-W5 ----
/** 因子研究接口的附加字段：stale 表示这是上一次算好的结果（数据日期 asOf），updating 表示后台正在算最新一期。 */
export type FactorResearchFreshness = { stale?: boolean; updating?: boolean; updateError?: string; computedAt?: string }
/** 策略信封的 v7-W5 附加字段：摘要排队时的一句说明（数据同步进行中时写“同步完自动计算”）。 */
export type StrategyPendingInfo = { pendingNote?: string }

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
  reason?: 'missing' | 'suspect' | 'halted' | 'exrights'
  /** price 是已入库的当天日线收盘价（收盘后同步到这一只了）。 */
  daily?: boolean
}
export type SimLive = {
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
  /** 按收盘价计入的持仓数（rows[].reason 非空）。 */
  atClose: number
  closeDate: string
  /** 现在提交的模拟委托在哪一天按收盘价成交（YYYY-MM-DD）。 */
  nextMatchDate: string
  note?: string
}

// v8-G5：合约指标里的主动买卖比、大户持仓多空比（/api/crypto/perp/{symbol}/derivatives 新增字段）。
// 服务端只在最新一点不超过 6 小时（日粒度 3 个桶）时返回序列，否则为空数组、asOf 为 0；某个交易所不提供时也是空数组。
export type DerivativesTakerPoint = { t: number; ratio: number; buyVol: Num; sellVol: Num }
export type CryptoDerivativesFlow = {
  taker?: DerivativesTakerPoint[]
  topPosition?: DerivativesLSRPoint[]
  asOf: { taker?: number; topPosition?: number }
}

// v8-G4：美股告警规则的监控状态与现价（GET /api/alerts/us-watch，键为美股代码）。
export type USAlertWatchItem = {
  /** paused：美股插件没装或已停用；closed：不在美股常规时段；stale：常规时段内取不到报价；waiting：开盘 10 分钟后仍只有停在昨收的报价；watching：监控中。 */
  state: 'paused' | 'closed' | 'stale' | 'waiting' | 'watching'
  message: string
  /** 上次在常规时段内收到报价的时刻（Unix 毫秒，不论能否评估）。 */
  lastAt?: number
  quote?: USQuote
}

// ---- v8-G2：美股估值快照、美股与加密“概况” ----

/** GET /api/securities/us/{code}/valuation。available=false 时报价头整条不出现；缺的字段为 null。 */
export interface USValuation {
  code: string
  available: boolean
  /** 金额单位见 currency */
  marketCap?: number | null
  /** 市值币种（清单里这只证券的币种，us-market 都是 USD） */
  currency?: string
  /** 正数；亏损时为 null 且 loss=true */
  peTtm?: number | null
  loss?: boolean
  pb?: number | null
  /** 百分数（0.33 表示 0.33%），不再乘 100 */
  dividendYieldPct?: number | null
  /** 插件给的数据日期（美东） */
  asOf?: string
  source?: string
  /** 宿主取数时间（Unix 毫秒） */
  fetchedAt?: number
  /** 插件这次取不到，返回的是上次取到的 */
  stale?: boolean
}

/** GET …/overview：百分数与报价的 pct 同口径（3.2 表示 3.2%）；算不出的为 null。日期是交易所口径（美股美东、加密 UTC）。 */
export interface MarketOverview {
  bars: number
  firstDate: string
  asOf: string
  last: number | null
  chg5: number | null
  chg20: number | null
  chg60: number | null
  yearFrom?: string
  chg1y: number | null
  high52: number | null
  high52Date?: string
  low52: number | null
  low52Date?: string
  rangePos: number | null
  fromHigh: number | null
  maxDrawdown: number | null
  maxDrawdownFrom?: string
  maxDrawdownTo?: string
  note?: string
  venue?: string
}

// v8-G3：美股财报日（GET /api/us/earnings/{code}，文案由服务端算，见 internal/web/us_earnings.go）。
export type USEarningsDay = {
  /** 美东日期 */
  date: string
  dateEnd?: string
  timing: 'bmo' | 'amc' | ''
  /** null：插件没说，按“日期待确认” */
  estimated: boolean | null
  /** 距美东今天的日历日（预估区间已开始时为 0） */
  daysUntil: number
  /** 预估区间已开始、还没结束：财报随时可能出 */
  inWindow?: boolean
  etLabel: string
  bjLabel?: string
  source?: string
  fetchedAt?: string
}
export type USEarnings = {
  code: string
  /** ok | none（ETF、指数，本来就没有）| pending | failed | unsupported（插件不再提供，下面是以前取到的）| ''（从没同步过） */
  status: '' | 'ok' | 'none' | 'pending' | 'failed' | 'unsupported'
  next?: USEarningsDay
  /** 报价头那一格（14 天以内，或取不到时的一行）；没有时那一格不出现 */
  badge?: string
  tip?: string
  failed?: boolean
  /** 风险地图下面的一行提示（7 天以内） */
  riskNote?: string
  /** 从没同步过，服务端已在后台补取 */
  ensuring?: boolean
  /** 上次成功（ok 或 none）的时间，RFC3339 UTC */
  lastOkAt?: string
  /** 这一轮连续失败从什么时候开始，RFC3339 UTC */
  failedSince?: string
  /** 失败原因（白话） */
  reason?: string
}
/** v8-G3：事件日历里的美股财报（kind=us）带美东日期的展示文字；date 是用来排序、过滤的北京日期。 */
export type CalendarEventUS = CalendarEvent & { dateLabel?: string }

// v8-G3b：美股个股资讯（腾讯按名称匹配、宿主过滤）与季度财务（东财，第一行是 Yahoo 一致预期），见 internal/web/us_research.go。
export type USNewsItem = { id: string; title: string; url?: string; source?: string; publishedAt: number; lead?: boolean }
export type USNewsResp = {
  code: string
  /** false：资讯页签不出现（没装插件、插件 0.1.1、指数或 ETF、没有中文名、过滤后一条不剩、取不到）。 */
  available: boolean
  items: USNewsItem[]
  /** 按名称过滤掉的条数。 */
  dropped?: number
  /** 匹配用的中文简称。 */
  name?: string
  source?: string
  fetchedAt?: number
  /** 插件上游慢（已在后台继续取）：几秒后再问一次。 */
  retryAfterSec?: number
}
export type USFetchState = { status: 'ok' | 'none' | 'pending' | 'failed' | 'unsupported'; reason?: string; failedSince?: string; lastOkAt?: string; checkedAt?: string }
export type USEstimate = {
  period?: string
  epsEstimate: number | null
  revenueEstimate: number | null
  /** EPS 与营收预期的币种（BABA 是 CNY）。 */
  currency?: string
  ratings?: { strongBuy: number | null; buy: number | null; hold: number | null; sell: number | null; strongSell: number | null } | null
  targetMean: number | null
  targetHigh: number | null
  targetLow: number | null
  /** 目标价的币种（BABA 是 USD，与 currency 不同）。 */
  targetCurrency?: string
  asOf?: string
  source?: string
  fetchedAt?: string
}
/** 一个单季。金额是金额本身（按 currency）；同比、ROE、毛利率是百分数（11.7 表示 11.7%），单季 ROE 不年化。 */
export type USFinQuarter = {
  periodEnd: string
  revenue: number | null
  revenueYoY: number | null
  netIncome: number | null
  netIncomeYoY: number | null
  eps: number | null
  roe: number | null
  grossMargin: number | null
  currency?: string
}
export type USFinancialsResp = {
  code: string
  /** false：财务页签不出现（没有一致预期，单季也不足 2 期）。 */
  available: boolean
  estimate?: USEstimate | null
  quarters: USFinQuarter[]
  /** 各期币种一致时给出。 */
  currency?: string
  source?: string
  /** 这批数据的取数时间（RFC3339 UTC）。 */
  fetchedAt?: string
  /** 最近一次取失败时给出（页面写原因，照常显示上一次的数据）。 */
  state?: USFetchState
  /** 一致预期按每份 ADS（清单类型是 adr）。 */
  estimateAds?: boolean
  /** 季度表不列 EPS 的原因：adr（东财按普通股，预期按每份 ADS）| currency（财报币种不是 USD）。 */
  epsHidden?: 'adr' | 'currency'
  /** 一致预期确实同步失败（failed）时给出；没有分析师覆盖、没同步过、还在取时不给。 */
  estimateState?: { kind: 'failed' | 'unsupported'; since?: string; lastOk?: string; reason?: string }
  /** 季度财务或一致预期还没有结果、正在取。 */
  pending?: boolean
  /** 季度财务该取了：停留后带 ensure=1 再问，服务端在后台取。 */
  needsFetch?: boolean
}

// v8-G6：首页“我的”里有情况的美股自选和加密关注（只读，见 internal/web/home_global.go）。
export type HomeGlobalReason = { kind: 'alert' | 'earnings' | 'signal' | 'move'; tone: string; text: string; detail?: string; sev: number }
export type HomeGlobalRow = {
  kind: 'us' | 'crypto'
  code: string
  name?: string
  /** 美股证券类型：index 的点数前不写 $。 */
  type?: string
  /** 拿不到价格时没有这两项；pct 是百分数（−6.2 表示 −6.2%）。 */
  price?: number
  pct?: number
  /** 价格的口径：“盘中”“美东 12-21 收盘”“24 小时”。 */
  priceLabel?: string
  priceTip?: string
  /** 加密信号来自哪个交易所。 */
  venue?: string
  /** 已按“告警 > 财报 > 过热或冰点 > 大涨跌”排好。 */
  reasons: HomeGlobalReason[]
}
export type HomeGlobal = {
  asOf: string
  us: HomeGlobalRow[]
  crypto: HomeGlobalRow[]
}
