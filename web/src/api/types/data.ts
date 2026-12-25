// 数据同步任务、数据健康、首次初始化。
import type { PMTickHealth } from './predict.ts'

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
export type InitPhaseState = 'pending' | 'running' | 'done' | 'partial' | 'failed' | 'skipped'
export type InitPhase = {
  key: 'core' | 'names' | 'boards' | 'watchlist' | 'indices' | 'stocks' | 'valuation' | 'history' | 'fundamentals' | 'derived'; label: string; unlocks: string; estimate: string; state: InitPhaseState
  detail?: string; attempts?: number; done?: number; total?: number; startedAt?: string; finishedAt?: string; retryAt?: string
}
/** V3 首次初始化（GET /api/init）。 */
export type InitStatus = {
  state: 'idle' | 'running' | 'paused' | 'done'; reason?: string; startedAt?: string; finishedAt?: string
  phases: InitPhase[]; current?: string; waiting?: string; etaSec?: number; needed: boolean
  /** 长历史还没就绪（后端唯一的判断）：回测、因子、市场广度、多年分位这时不出数。 */
  longHistoryPending?: boolean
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
export type SnapshotInfo = {
  name: string
  createdAt: string
  bytes: number
  tables: Record<string, number>
}

/** 最近一次“整理空间”：state 为空表示程序启动后还没整理过；error 可以直接显示。 */
export type StorageCompact = {
  state: '' | 'running' | 'done' | 'failed'
  startedAt?: string
  finishedAt?: string
  report?: { beforeBytes: number; afterBytes: number; savedBytes: number; elapsedMs: number; market?: 'clustered' | 'vacuumed' | 'skipped' | 'checkpoint' }
  error?: string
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
  /** 能不能导出、导入行情快照：只有 DuckDB 版能，普通版为 false。 */
  snapshotSupported?: boolean
}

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
  initializing: boolean; initPaused?: boolean; initPhase?: string; expected: string; domains: DataHealthDomain[]
}
/** POST /api/data/health/fix；queued 表示首次初始化正在让出后台任务，修复会自动开始。 */
export type DataHealthFixResult = { domain: string; action: string; message: string; job?: JobStatus; queued?: boolean; deleted?: number }
export type FreshnessReport = { settings: FreshnessSettings; domains: {
  key: FreshnessKey; name: string; latest: string; expected: string; covered: number; current: number; total: number
  status: 'missing' | 'lagging' | 'partial' | 'fresh' | 'disabled'; detail?: string
}[] }
