import type {
  Situations,
  StockSituations,
  USSecurityStatus, USStatus, USDaily, USIntraday, USHit, USWatchItem, USOvernight,
  AblationResp,
  MinuteResp,
  MinuteDayResp,
  StockFundamentals,
  TicksResp,
  AlertWatchStatus,
  AIConfigResp,
  AIConfigSaveBody,
  AIProbeBody,
  AIProbeResult,
  AICallRecord,
  AIToolsResp,
  AISessionDetail,
  AIScreenResult,
  AISessionInfo,
  AppConfig,
  AppConfigSaveResp,
  AppConfigResp,
  AuditEntry,
  BacktestResp,
  Book,
  BookSnap,
  BtConfig,
  CalendarEvent,
  EventSyncReport,
  ResearchExtResp,
  ChannelInput,
  ComboResult,
  ComboRun,
  CompositeAlert,
  CryptoBackfillStatus,
  CryptoDerivatives,
  CryptoFunding,
  CryptoKlinesResponse,
  CryptoResonance,
  CryptoState,
  CryptoTick,
  CryptoTickerSnapshot,
  CustomBacktestResult,
  CustomSpec,
  CustomStrategyItem,
  DiagnosticsConfig,
  ERPHistory,
  EngineStats, StorageCompact,
  FactorResearchResp,
  FreshnessReport,
  FreshnessSettings,
  FullParams,
  FundInfo,
  FundComparison,
  IndustryAttribution,
  IntradayResp,
  JobRun,
  InitStatus,
  JobStatus,
  LiveQuote,
  MarketBreadth,
  Metric,
  ModelHealth,
  TrackRecord,
  PresetTrack,
  TrackRecordKind,
  NotifyChannel,
  NotifyDelivery,
  NotifyStatus,
  NotifyState,
  Overview,
  PMAccountView,
  PMArbResp,
  PMEvalConfig,
  PMEvalReport,
  PMEvent,
  PMExecConfig,
  PMOrder,
  PMOrderReq,
  PMProposal,
  PMSignal,
  PMSimParams,
  PMState,
  PMTrade,
  PMWhale,
  ParamsResp,
  PluginSource,
  PluginsCatalogResp,
  PortfolioAdvanced,
  PortfolioAnalysis,
  PortfolioData,
  PriceAlert,
  PriceAlertInput,
  PriceAlertLog,
  PricePoint,
  QualityReport,
  RadarResp,
  ResearchBrief,
  ResearchNote,
  RobustResp,
  RotationResult,
  RotationSpec,
  ScanAxis,
  ScanResult,
  ScoreSeries,
  ScreenerPreset,
  ScreenerResp,
  ScreenerRow,
  SectorETFRow,
  Sufficiency,
  SecurityHit,
  SecuritySeries,
  Series,
  SignalsResp,
  SimAccount,
  SimAttribution,
  SimJournalStats,
  SimOrderInput,
  SimParams,
  SimRiskRules,
  MultiFactorSpec,
  MultiFactorResult,
  BoardWithCount,
  SimPlan,
  SimProposal,
  SimView,
  SnapshotInfo,
  SourceHealth,
  StrategyDiagnosticsResult,
  StrategyIndex,
  StyleGroup,
  MarketStatus,
  HomeMarket,
  MyDay,
  Watchworthy,
  IndustryHeat,
  StockBoards,
  TemperatureLabResp,
  TdxCapitalFlow,
  TdxTopBoardResp,
  TdxUnusualResp,
  WatchedFund,
  WorkspaceGroup,
  WorkspaceImportReport
  ,NewsItem
  ,NewsCounts
  ,DataHealth
  ,DataHealthFixResult
  ,AIInsight
  ,AIUsage
} from './types'
import type { MCPToken, MCPTokenIssued, MCPTokenList } from '../mcpRemote'
// 运行时依赖写 .ts 扩展名，让 node --test 可以直接加载本模块（见 endpoints.test.mjs）；tsc 产出时改写为 .js。
import { newsQuery, type NewsQueryOptions } from '../newsLogic.ts'
import { requestTimeoutMs, withTimeout } from './timeouts.ts'
import { bootstrapPrimer } from './bootstrap.ts'
import { prefetchStore } from './prefetch.ts' // v4 P16
import type { AppConfigPatch, AppConfigPatchResp } from './types' // v4 P3
import type { CloudKline, CloudScopeKey, CloudSizeKey, MarketCloud, MarketCloudSector } from './types' // v4 P6
import type { NewsAIResp, NewsTodayTop } from './types' // v4 P10
import type { RiskSettings, SecurityReadbar } from './types' // K 线读盘与风险地图
import type { ScreenerBacktestJob, ScreenerBacktestRequest, ScreenerNLResp } from './types' // v4 P11
import type { HomeBundle, OvernightContext, OvernightComparison } from './types'
import type { OnboardingResp, OnboardingUpdate, WatchPreviewResp } from './types' // v4 P14

export class ApiError extends Error {
  status: number
  /** 服务端要求等多少秒后再试（登录与口令确认被限制时），没有就是 0。 */
  retryAfterSec: number
  /** 被限制的原因（source / network / slow / busy），没有就是空串。 */
  reason: string
  constructor(status: number, message: string, retryAfterSec = 0, reason = '') {
    super(message)
    this.status = status
    this.retryAfterSec = retryAfterSec
    this.reason = reason
  }
}

let onUnauthorized: () => void = () => {}
export function setUnauthorizedHandler(f: () => void) {
  onUnauthorized = f
}

/** 供不走 request() 的流式请求（AI 副驾 SSE）在 401 时触发登出。 */
export function notifyUnauthorized() {
  onUnauthorized()
}

async function request<T>(method: string, path: string, body?: unknown, signal?: AbortSignal, headers?: Record<string, string>): Promise<T> {
  // v4 P1：外壳首屏的 GET 先查 bootstrap 预置数据（见 ./bootstrap.ts）；写操作让预置数据作废。
  // 只有 bootstrap 在途且覆盖该地址时才异步等待，其余请求的执行时序不变。
  if (method === 'GET') {
    const primed = bootstrapPrimer.take(path)
    const hit = primed instanceof Promise ? await primed : primed
    if (hit && !signal?.aborted) return hit.data as T
    // v4 P16：顶栏悬停时预取的首个接口（./prefetch.ts），命中就不再发请求。
    const pre = prefetchStore.take(path)
    const prefetched = pre ? await pre : undefined
    if (prefetched && !signal?.aborted) return prefetched.data as T
  } else {
    bootstrapPrimer.clear()
    prefetchStore.clear()
  }
  const rawBody = typeof body === 'string'
  // P9-B4：默认超时（普通 30s、长耗时接口 180s），调用方取消仍按 AbortError 传播。
  const timeoutMs = requestTimeoutMs(path)
  const guard = withTimeout(signal, timeoutMs)
  let res: Response
  let data: unknown
  try {
    res = await fetch(path, {
      method,
      credentials: 'same-origin',
      signal: guard.signal,
      headers: body === undefined ? undefined : headers ?? { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : rawBody ? body : JSON.stringify(body),
    })
    data = await res.json().catch(() => null)
  } catch (err) {
    if (guard.timedOut()) throw new ApiError(408, `请求超时（${Math.round(timeoutMs / 1000)} 秒未响应），请稍后重试`)
    throw err
  } finally {
    guard.dispose()
  }
  if (guard.timedOut()) throw new ApiError(408, `请求超时（${Math.round(timeoutMs / 1000)} 秒未响应），请稍后重试`)
  if (!res.ok) {
    if (res.status === 401 && path !== '/api/auth/login') onUnauthorized()
    const failure = data as { error?: string; retryAfterSec?: number; reason?: string } | null
    throw new ApiError(res.status, failure?.error ?? `HTTP ${res.status}`, failure?.retryAfterSec, failure?.reason)
  }
  return data as T
}

// backupMeta 以 POST 下载元数据库备份（需再次输入登录口令；默认剔除密钥）。返回文件内容与服务端给出的文件名。
async function downloadMetaBackup(password: string, includeSecrets: boolean): Promise<{ blob: Blob; fileName: string }> {
  const timeoutMs = requestTimeoutMs('/api/storage/backup-meta')
  const guard = withTimeout(undefined, timeoutMs)
  try {
    const res = await fetch('/api/storage/backup-meta', {
      method: 'POST',
      credentials: 'same-origin',
      signal: guard.signal,
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ password, includeSecrets }),
    })
    if (!res.ok) {
      const data = (await res.json().catch(() => null)) as { error?: string } | null
      if (res.status === 401) onUnauthorized()
      throw new ApiError(res.status, data?.error ?? `HTTP ${res.status}`)
    }
    const match = /filename="([^"]+)"/.exec(res.headers.get('Content-Disposition') ?? '')
    return { blob: await res.blob(), fileName: match?.[1] ?? 'maitu-meta.db' }
  } catch (err) {
    if (guard.timedOut()) throw new ApiError(408, `请求超时（${Math.round(timeoutMs / 1000)} 秒未响应），请稍后重试`)
    throw err
  } finally {
    guard.dispose()
  }
}

// 列表接口返回的 Promise 带一个只存在于类型层面的标记：只有 requestList 能产出 ApiListPromise（null → []）。
// 解析值仍是普通数组，调用方不受影响。api/listEndpoints.typecheck.ts 遍历 api 的全部接口，
// 凡是解析为数组的都必须返回 ApiListPromise，否则 tsc（CI 的 Typecheck 步骤）报错，防止新接口绕过归一化。
declare const API_LIST: unique symbol
export type ApiListPromise<T> = Promise<T[]> & { readonly [API_LIST]: true }

async function requestListData<T>(path: string, signal?: AbortSignal): Promise<T[]> {
  const data = await request<T[] | null>('GET', path, undefined, signal)
  return data ?? []
}

function requestList<T>(path: string, signal?: AbortSignal): ApiListPromise<T> {
  return requestListData<T>(path, signal) as ApiListPromise<T>
}

/**
 * 温度计回测、稳健性与消融接口把请求里的参数合并到“生效参数”上（只提交改动的字段即可）。
 * 后端有两个字段为空时不进 JSON：position.rule（空 = 分层持仓）与 valuationMode（空 = 股债利差）。
 * 预览一套没有这两个字段的参数（例如旧的“方案C+昂贵卖顶”方案、三个内置风格模板、取消“仓位只看估值”）时，
 * 缺省字段会被生效参数的值顶替，回测实际跑的是生效方案，看起来“切不过去”。这里显式补上空值，按所见即所得回测。
 */
export function explicitThermoParams(params: FullParams | null): FullParams | undefined {
  if (!params) return undefined
  const position = params.position && typeof params.position === 'object' ? params.position as Record<string, unknown> : null
  return {
    ...params,
    valuationMode: params.valuationMode ?? 'erp',
    ...(position ? { position: { ...position, rule: typeof position.rule === 'string' ? position.rule : '' } } : {}),
  }
}

// ---- 加密货币与预测市场 ----

export const api = {
  authStatus: () => request<{ initialized: boolean; authenticated: boolean; setupTokenRequired?: boolean }>('GET', '/api/auth/status'),
  authSetup: (password: string, setupToken = '') => request<{ ok: boolean }>('POST', '/api/auth/setup', { password, setupToken }),
  changePassword: (oldPassword: string, newPassword: string) =>
    request<{ ok: boolean }>('POST', '/api/auth/password', { oldPassword, newPassword }),
  appConfig: () => request<AppConfigResp>('GET', '/api/config'),
  // AI 设置由独立接口保存。其他分区不回传快照中的 AI，避免覆盖或读取损坏的密钥。
  saveAppConfig: (cfg: AppConfig, confirmPublic = false) =>
    request<AppConfigSaveResp>('PUT', '/api/config', { ...cfg, ai: undefined, confirmPublic }),
  aiConfig: () => request<AIConfigResp>('GET', '/api/ai/config'),
  saveAIConfig: (body: AIConfigSaveBody) => request<AIConfigResp>('PUT', '/api/ai/config', body),
  testAI: (body: AIProbeBody) => request<AIProbeResult>('POST', '/api/ai/test', body),
  aiCalls: () => request<{ calls: AICallRecord[] }>('GET', '/api/ai/calls'),
  aiTools: () => request<AIToolsResp>('GET', '/api/ai/tools'),
  // WP-13 远程只读 MCP 令牌：签发需再次输入登录口令，明文只在签发响应中出现一次。
  mcpTokens: () => request<MCPTokenList>('GET', '/api/mcp/tokens'),
  issueMCPToken: (name: string, expiresDays: number, password: string) =>
    request<MCPTokenIssued>('POST', '/api/mcp/tokens', { name, expiresDays, password }),
  revokeMCPToken: (id: number) => request<{ ok: boolean; info: MCPToken }>('DELETE', `/api/mcp/tokens/${id}`),
  aiSessions: (limit = 100) => request<{ items: AISessionInfo[] }>('GET', `/api/ai/sessions?limit=${limit}`),
  aiSession: (id: number, signal?: AbortSignal) => request<AISessionDetail>('GET', `/api/ai/sessions/${id}`, undefined, signal),
  deleteAISession: (id: number) => request<{ ok: boolean }>('DELETE', `/api/ai/sessions/${id}`),
  screenProposal: (codes: string[], useLLM: boolean, signal?: AbortSignal) => request<AIScreenResult>('POST', '/api/ai/screen/proposal', { codes, useLLM }, signal),
  testProxy: (httpProxy: string, targetUrl = '') =>
    request<{ ok: boolean; elapsedMs: number; status?: number; error?: string; target: string }>('POST', '/api/config/test-proxy', { httpProxy, targetUrl }),
  me: () => request<{ ok: boolean }>('GET', '/api/auth/me'),
  login: (password: string) => request<{ ok: boolean }>('POST', '/api/auth/login', { password }),
  logout: () => request<{ ok: boolean }>('POST', '/api/auth/logout'),
  /** 退出所有设备：撤销全部登录会话（含当前这个）与登录设备标识。 */
  logoutAll: () => request<{ ok: boolean }>('POST', '/api/auth/logout-all'),
  metrics: () => requestList<Metric>('/api/metrics'),
  saveMetricRoute: (metric: string, sources: string[]) =>
    request<{ ok: boolean; route: string[] }>('PUT', '/api/metrics/route', { metric, sources }),
  series: (metric: string, source = '') =>
    request<Series>('GET', `/api/series?metric=${encodeURIComponent(metric)}&source=${encodeURIComponent(source)}`),
  startSync: (full: boolean, coreOnly = false) => request<JobStatus>('POST', '/api/jobs/sync', { full, coreOnly }),
  startSyncFast: (signal?: AbortSignal) => request<JobStatus>('POST', '/api/jobs/sync', { fast: true }, signal),
  stockStats: () =>
    request<{ stats: { stocks: number; withBars: number; delisted: number; funds: number; first: string; last: string }; source: string }>('GET', '/api/stocks/stats'),
  startBreadth: (full: boolean) => request<JobStatus>('POST', '/api/jobs/breadth', { full }),
  currentJob: (signal?: AbortSignal) => request<JobStatus | null>('GET', '/api/jobs/current', undefined, signal),
  initStatus: (signal?: AbortSignal) => request<InitStatus>('GET', '/api/init', undefined, signal),
  initAction: (action: 'start' | 'pause' | 'resume') => request<InitStatus>('POST', `/api/init/${action}`),
  cancelJob: (id: number) => request<{ ok: boolean }>('POST', '/api/jobs/cancel', { id }),
  overview: () => request<Overview>('GET', '/api/overview'),
  modelHealth: () => request<ModelHealth>('GET', '/api/model/health'),
  presetTracks: () => request<Record<string, PresetTrack>>('GET', '/api/track-record/presets'),
  trackRecord: (kind: TrackRecordKind, subject = '', horizon = 20) =>
    request<TrackRecord>('GET', `/api/track-record?kind=${encodeURIComponent(kind)}&subject=${encodeURIComponent(subject)}&horizon=${horizon}`),
  radar: (refresh = false, signal?: AbortSignal) => request<RadarResp>('GET', `/api/radar${refresh ? '?refresh=1' : ''}`, undefined, signal),
  erpHistory: (code: string) => request<ERPHistory>('GET', `/api/erp/history?code=${encodeURIComponent(code)}`),
  scores: (from = '', to = '') =>
    request<ScoreSeries>('GET', `/api/scores?from=${encodeURIComponent(from)}&to=${encodeURIComponent(to)}`),
  indicesHistory: (codes: string[], from = '') =>
    request<{
      catalog: { code: string; market: string; name: string; short: string; color: string }[]
      series: Record<string, Record<string, number>>
      sources: Record<string, string>
    }>('GET', `/api/indices/history?codes=${encodeURIComponent(codes.join(','))}&from=${encodeURIComponent(from)}`),
  globalMarketHistory: (codes: string[], from: string) => request<{
    series: Record<string, Record<string, number>>; sources: Record<string, string>; errors: Record<string, string>
  }>('GET', `/api/markets/history?codes=${encodeURIComponent(codes.join(','))}&from=${encodeURIComponent(from)}`),
  signals: () => request<SignalsResp>('GET', '/api/signals'),
  params: () => request<ParamsResp>('GET', '/api/params'),
  saveParams: (name: string, params: FullParams, activate: boolean) =>
    request<{ version: string }>('POST', '/api/params', { name, params, activate }),
  backtest: (params: FullParams | null, config: Pick<BtConfig, 'from' | 'split' | 'costBps' | 'execLag' | 'riskFree' | 'cashYield' | 'cashRate' | 'benchmark'>, signal?: AbortSignal) =>
    request<BacktestResp>('POST', '/api/backtest', { params: explicitThermoParams(params), config }, signal),
  robust: (params: FullParams | null, config: Pick<BtConfig, 'from' | 'split' | 'costBps' | 'execLag' | 'riskFree' | 'cashYield' | 'cashRate' | 'benchmark'>, signal?: AbortSignal) =>
    request<RobustResp>('POST', '/api/backtest/robust', { params: explicitThermoParams(params), config }, signal),
  ablation: (params: FullParams | null, config: Pick<BtConfig, 'from' | 'split' | 'costBps' | 'execLag' | 'riskFree' | 'cashYield' | 'cashRate' | 'benchmark'>, signal?: AbortSignal) =>
    request<AblationResp>('POST', '/api/backtest/ablation', { params: explicitThermoParams(params), config }, signal),
  temperatureLab: (body: Record<string, unknown>, signal?: AbortSignal) => request<TemperatureLabResp>('POST', '/api/backtest/temperature-lab', body, signal),
  factorResearch: (from = '', to = '') => request<FactorResearchResp>('GET', `/api/screener/factor-research?from=${encodeURIComponent(from)}&to=${encodeURIComponent(to)}`),
  customStrategies: (signal?: AbortSignal) =>
    request<{ items: CustomStrategyItem[]; plugins: { name: string; label: string }[]; indices: StrategyIndex[] }>('GET', '/api/custom-strategies', undefined, signal),
  rotationBacktest: (spec: RotationSpec) => request<Sufficiency & RotationResult>('POST', '/api/backtest/rotation', spec),
  comboBacktest: (spec: ComboRun) => request<Sufficiency & ComboResult>('POST', '/api/backtest/combo', spec),
  setStrategyWatch: (id: number, enabled: boolean) => request<{ enabled: boolean }>('PATCH', `/api/custom-strategies/${id}/watch`, { enabled }),
  runCustomBacktest: (spec: CustomSpec, signal?: AbortSignal) =>
    request<Sufficiency & { result: CustomBacktestResult; elapsedMs: number }>('POST', '/api/backtest/custom', spec, signal),
  scanCustomBacktest: (spec: CustomSpec, axes: ScanAxis[]) => request<ScanResult>('POST', '/api/backtest/custom/scan', { spec, axes }),
  strategyDiagnostics: (spec: CustomSpec | { rotation: RotationSpec }, config: DiagnosticsConfig) =>
    request<StrategyDiagnosticsResult>('POST', '/api/backtest/custom/diagnostics', { spec, config }),
  researchBrief: (model: boolean) => request<ResearchBrief>('POST', '/api/ai/research-brief', { model }),
  researchBriefs: (limit = 30) => request<{ items: ResearchBrief[] }>('GET', `/api/ai/research-briefs?limit=${limit}`),
  funds: () => request<{ watched: WatchedFund[]; infoCount: number; configured: boolean }>('GET', '/api/funds'),
  fundNotice: (code: string) => request<{ code: string; title: string; date: string; url: string } | null>('GET', `/api/funds/${encodeURIComponent(code)}/fund-notice`),
  fundCloseGap: (code: string) => request<FundComparison>('GET', `/api/funds/${encodeURIComponent(code)}/close-gap`),
  searchFunds: (q: string) => requestList<FundInfo>(`/api/funds/search?q=${encodeURIComponent(q)}`),
  watchFund: (code: string) => request<{ ok: boolean }>('POST', '/api/funds/watch', { code }),
  unwatchFund: (code: string) => request<{ ok: boolean }>('DELETE', `/api/funds/watch/${encodeURIComponent(code)}`),
  startFunds: () => request<JobStatus>('POST', '/api/jobs/funds'),
  jobs: () => requestList<JobRun>('/api/jobs'),
  quality: () => request<QualityReport>('GET', '/api/quality'),
  startCrossCheck: (codes: string[]) => request<JobStatus>('POST', '/api/jobs/crosscheck', { codes }),
  startExtBackfill: () => request<JobStatus>('POST', '/api/jobs/ext-backfill'),
  startGapFill: (source: string, codes: string[]) => request<JobStatus>('POST', '/api/jobs/gapfill', { source, codes }),
  searchSecurities: (q: string, signal?: AbortSignal, palette = false) => request<{ items: SecurityHit[]; names: number }>('GET', `/api/securities/search?q=${encodeURIComponent(q)}${palette ? '&palette=1' : ''}`, undefined, signal),
  /** 方案 M1：美股类别（us）的状态；插件未接入时返回“还没有安装美股插件”。 */
  securityUS: (code: string, signal?: AbortSignal) => request<USSecurityStatus>('GET', `/api/securities/us/${encodeURIComponent(code)}`, undefined, signal),
  // 美股（方案 U2）：数据由美股插件提供；usStatus.installed=false 时前端隐藏全部美股入口。
  usStatus: (signal?: AbortSignal) => request<USStatus>('GET', '/api/us/status', undefined, signal),
  usDaily: (code: string, signal?: AbortSignal) => request<USDaily>('GET', `/api/securities/us/${encodeURIComponent(code)}/daily`, undefined, signal),
  usMinuteDay: (code: string, date: string, signal?: AbortSignal, retry = false) =>
    request<MinuteDayResp>('GET', `/api/securities/us/${encodeURIComponent(code)}/minute-day?date=${encodeURIComponent(date)}${retry ? '&retry=1' : ''}`, undefined, signal),
  usIntraday: (code: string, period: string, signal?: AbortSignal) => request<USIntraday>('GET', `/api/securities/us/${encodeURIComponent(code)}/intraday?period=${encodeURIComponent(period)}`, undefined, signal),
  usSearch: (q: string, signal?: AbortSignal) => request<{ items: USHit[]; installed?: boolean }>('GET', `/api/us/search?q=${encodeURIComponent(q)}`, undefined, signal),
  usWatch: (signal?: AbortSignal) => request<{ items: USWatchItem[]; installed: boolean }>('GET', '/api/us/watch', undefined, signal),
  usWatchAdd: (code: string) => request<{ ok: boolean; code: string }>('POST', '/api/us/watch', { code }),
  usWatchRemove: (code: string) => request<{ ok: boolean }>('DELETE', `/api/us/watch/${encodeURIComponent(code)}`),
  usOvernight: (signal?: AbortSignal) => request<USOvernight>('GET', '/api/us/overnight', undefined, signal),
  priceAlerts: () => requestList<PriceAlert>('/api/alerts'),
  alertWatchStatuses: () => requestList<AlertWatchStatus>('/api/alerts/watch-status'),
  savePriceAlert: (data: PriceAlertInput, id?: number) => request<PriceAlert>(id ? 'PUT' : 'POST', id ? `/api/alerts/${id}` : '/api/alerts', data),
  deletePriceAlert: (id: number) => request<{ ok: boolean }>('DELETE', `/api/alerts/${id}`),
  priceAlertLogs: (limit = 50, signal?: AbortSignal) => requestList<PriceAlertLog>(`/api/alerts/logs?limit=${limit}`, signal),
  securityAlertLogs: (kind: string, code: string, limit: number, signal: AbortSignal, id?: number) => {
    const q = new URLSearchParams({ kind, code, limit: String(limit) })
    if (id !== undefined) q.set('id', String(id))
    return requestList<PriceAlertLog>(`/api/alerts/logs?${q}`, signal)
  },
  compositeAlerts: () => requestList<CompositeAlert>('/api/alerts/composite'),
  saveCompositeAlert: (data: Omit<CompositeAlert, 'id' | 'createdAt' | 'lastTriggeredAt'>, id?: number) => request<CompositeAlert>(id ? 'PUT' : 'POST', id ? `/api/alerts/composite/${id}` : '/api/alerts/composite', data),
  deleteCompositeAlert: (id: number) => request<{ ok: boolean }>('DELETE', `/api/alerts/composite/${id}`),
  eventCalendar: (from?: string, to?: string) => request<{ from: string; to: string; source: string; fallback: string; syncAvailable?: boolean; items: CalendarEvent[]; checks: import('./types').EventChecks }>('GET', `/api/calendar/events${from && to ? `?from=${Math.floor(new Date(from).getTime() / 1000)}&to=${Math.floor(new Date(to).getTime() / 1000)}` : ''}`),
  /** V15：只看指定持仓的公司事件（不含预测市场），codes 为空时返回空列表。 */
  holdingEvents: (codes: string[], signal?: AbortSignal) => request<{ from: string; to: string; syncAvailable?: boolean; syncedAt?: string; items: CalendarEvent[] }>('GET', `/api/calendar/events?codes=${encodeURIComponent(codes.join(','))}`, undefined, signal),
  calendarReminders: () => request<import('./types').CalendarReminders>('GET', '/api/calendar/reminders'),
  setCalendarReminders: (enabled: boolean) => request<import('./types').CalendarReminders>('PUT', '/api/calendar/reminders', { enabled }),
  syncCorporateEvents: (scope: 'watchlist' | 'market', kinds?: string[]) => request<EventSyncReport>('POST', '/api/events/sync', { scope, ...(kinds?.length ? { kinds } : {}) }),
  importCorporateEvents: (csv: string) => request<{ imported: number }>('POST', '/api/calendar/import', csv, undefined, { 'Content-Type': 'text/csv' }),
  industryAttribution: (portfolio?: number) => request<IndustryAttribution>('GET', `/api/industry/attribution${portfolio ? `?portfolio=${portfolio}` : ''}`),
  securitySeries: (kind: string, code: string, opts?: { before?: string; refresh?: boolean; from?: string; local?: boolean; signal?: AbortSignal }) => {
    const q = new URLSearchParams()
    if (opts?.before) q.set('before', opts.before)
    if (opts?.refresh) q.set('refresh', '1')
    if (opts?.from) q.set('from', opts.from)
    if (opts?.local) q.set('local', '1')
    const qs = q.toString()
    return request<SecuritySeries>('GET', `/api/securities/${kind}/${encodeURIComponent(code)}/series${qs ? `?${qs}` : ''}`, undefined, opts?.signal)
  },
  news: (opts: NewsQueryOptions = {}, signal?: AbortSignal) =>
    requestList<NewsItem>(`/api/news?${newsQuery(opts)}`, signal),
  newsCounts: (since = 0, signal?: AbortSignal) => request<NewsCounts>('GET', `/api/news/counts${since > 0 ? `?since=${Math.floor(since)}` : ''}`, undefined, signal),
  // V11：按 id 标已读（unread=true 撤销），或 all=true 把 before 之前（可限定分类）全部标为已读；返回最新计数。
  markNewsRead: (body: { ids?: string[]; all?: boolean; before?: number; category?: string; unread?: boolean }, since = 0) => request<NewsCounts>('POST', `/api/news/read${since > 0 ? `?since=${Math.floor(since)}` : ''}`, body),
  newsFeedback: (id: string, expected: string) => request<{ ok: boolean }>('POST', '/api/news/feedback', { id, expected }),
  newsQuotes: (codes: string[], signal?: AbortSignal) =>
    request<Record<string, { price: number; changePct: number; trading: boolean; time: string; halted?: boolean; noTrade?: boolean }>>('GET', `/api/news/quotes?codes=${codes.slice(0, 50).join(',')}`, undefined, signal),
  securityNews: (kind: string, code: string, limit = 100, signal?: AbortSignal) => requestList<NewsItem>(`/api/securities/${kind}/${encodeURIComponent(code)}/news?limit=${limit}`, signal),
  /** 批量取一次报价（最多 160 只），keys 为 kind:code，指数带市场前缀（index:sh000300）。 */
  quotesBatch: (keys: string[]) => requestList<LiveQuote>(`/api/quotes?keys=${encodeURIComponent(keys.join(','))}`),
  securityQuote: (kind: string, code: string) =>
    request<LiveQuote>('GET', `/api/securities/${encodeURIComponent(kind)}/${encodeURIComponent(code)}/quote`),
  securityIntraday: (kind: string, code: string, interval: string, offset = 0, limit = 320) =>
    request<IntradayResp>(
      'GET',
      `/api/securities/${encodeURIComponent(kind)}/${encodeURIComponent(code)}/intraday?interval=${encodeURIComponent(interval)}&offset=${offset}&limit=${limit}`,
    ),
  securityReadbar: (kind: string, code: string, signal?: AbortSignal) =>
    request<SecurityReadbar>('GET', `/api/securities/${encodeURIComponent(kind)}/${encodeURIComponent(code)}/readbar`, undefined, signal),
  riskMapSettings: () => request<{ settings: RiskSettings; defaults: RiskSettings }>('GET', '/api/risk-map/settings'),
  saveRiskMapSettings: (s: RiskSettings) => request<{ settings: RiskSettings; defaults: RiskSettings }>('PUT', '/api/risk-map/settings', s),
  securityMinute: (kind: string, code: string, signal?: AbortSignal) =>
    request<MinuteResp>('GET', `/api/securities/${encodeURIComponent(kind)}/${encodeURIComponent(code)}/minute`, undefined, signal),
  securityMinuteDay: (kind: string, code: string, date: string, signal?: AbortSignal) =>
    request<MinuteDayResp>('GET', `/api/securities/${encodeURIComponent(kind)}/${encodeURIComponent(code)}/minute-day?date=${encodeURIComponent(date)}`, undefined, signal),
  securityTicks: (kind: string, code: string, since = 0, limit = 200, signal?: AbortSignal) =>
    request<TicksResp>('GET', `/api/securities/${encodeURIComponent(kind)}/${encodeURIComponent(code)}/ticks?since=${since}&limit=${limit}`, undefined, signal),
  stockFundamentals: (code: string, signal?: AbortSignal) =>
    request<StockFundamentals>('GET', `/api/securities/stock/${encodeURIComponent(code)}/fundamentals`, undefined, signal),
  startNames: () => request<JobStatus>('POST', '/api/jobs/names'),
  portfolios: () => requestList<PortfolioData>('/api/portfolios'),
  savePortfolio: (p: PortfolioData) => (p.id ? request<PortfolioData>('PUT', `/api/portfolios/${p.id}`, p) : request<PortfolioData>('POST', '/api/portfolios', p)),
  deletePortfolio: (id: number) => request<{ ok: boolean }>('DELETE', `/api/portfolios/${id}`),
  analyzePortfolio: (id: number, rebalance = 'none', dca = 0, costBps = 0) =>
    request<PortfolioAnalysis>('GET', `/api/portfolios/${id}/analysis?rebalance=${encodeURIComponent(rebalance)}&dca=${dca}&costBps=${costBps}`),
  tryPortfolioWeights: (id: number, weights: Record<string, number>, rebalance = 'none', dca = 0, costBps = 0) =>
    request<PortfolioAnalysis>('POST', `/api/portfolios/${id}/analysis?rebalance=${encodeURIComponent(rebalance)}&dca=${dca}&costBps=${costBps}`, { weights }),
  advancedPortfolio: (id: number, maxWeight: number) => request<PortfolioAdvanced>('GET', `/api/portfolios/${id}/advanced?maxWeight=${maxWeight}`),
  syncFundamentals: (from = '') => request<JobStatus>('POST', '/api/screener/sync-fundamentals', { from }),
  screener: (params: Record<string, string>, signal?: AbortSignal) =>
    request<ScreenerResp>('GET', `/api/screener?${new URLSearchParams(params).toString()}`, undefined, signal),
  boards: (kind: 'industry' | 'concept' | '' = '') => request<{ items: BoardWithCount[] }>('GET', `/api/boards${kind ? `?kind=${kind}` : ''}`),
  screenerPresets: () => request<{ items: ScreenerPreset[] }>('GET', '/api/screener/presets'),
  saveScreenerPreset: (name: string, filtersJson: string) =>
    request<ScreenerPreset>('POST', '/api/screener/presets', { name, filtersJson }),
  deleteScreenerPreset: (id: number) => request<{ ok: boolean }>('DELETE', `/api/screener/presets/${id}`),
  sectorETFs: () => request<Sufficiency & { asOf: string; items: SectorETFRow[]; elapsedMs: number }>('GET', '/api/sector-etfs'),
  marketBreadth: () => request<MarketBreadth>('GET', '/api/market/breadth-detail'),
  styleCompass: () => request<{ groups: StyleGroup[] }>('GET', '/api/market/style-compass'),
  marketStatus: (signal?: AbortSignal) => request<MarketStatus>('GET', '/api/market/status', undefined, signal),
  // V8 首页“今日”
  homeMarket: (signal?: AbortSignal) => request<HomeMarket>('GET', '/api/home/market', undefined, signal),
  homeMyDay: (signal?: AbortSignal) => request<MyDay>('GET', '/api/home/my-day', undefined, signal),
  homeWatchworthy: (signal?: AbortSignal) => request<Watchworthy>('GET', '/api/home/watchworthy', undefined, signal),
  industryHeat: (mine = false, signal?: AbortSignal) => request<IndustryHeat>('GET', mine ? '/api/market/industry-heat?mine=1' : '/api/market/industry-heat', undefined, signal),
  dataFreshness: () => request<FreshnessReport>('GET', '/api/data/freshness'),
  sourceHealth: () => request<{ scope: string; items: SourceHealth[] }>('GET', '/api/data/source-health'),
  dataHealth: () => request<DataHealth>('GET', '/api/data/health'),
  fixDataHealth: (domain: string) => request<DataHealthFixResult>('POST', '/api/data/health/fix', { domain }),
  importWorkspace: (mode: 'preview' | 'merge', workspace: unknown, selection: WorkspaceGroup[], confirm?: string) =>
    request<WorkspaceImportReport>('POST', '/api/workspace/import', { mode, workspace, selection, confirm }),
  saveFreshnessSettings: (patch: Partial<FreshnessSettings>) => request<FreshnessSettings>('PUT', '/api/data/freshness/settings', patch),
  stockWatch: () => requestList<{ kind: 'stock' | 'fund' | 'ofund'; code: string; name: string }>('/api/stocks/watch'),
  watchStocks: (items: Pick<ScreenerRow, 'kind' | 'code'>[]) => request<{ added: number }>('POST', '/api/stocks/watch/bulk', items),
  watchStock: (kind: string, code: string) => request<{ ok: boolean }>('POST', '/api/stocks/watch', { kind, code }),
  unwatchStock: (kind: string, code: string) => request<{ ok: boolean }>('DELETE', `/api/stocks/watch/${encodeURIComponent(kind)}/${encodeURIComponent(code)}`),
  securityFills: (kind: string, code: string, signal?: AbortSignal) =>
    requestList<{ id: number; accountId: number; accountName: string; side: 'buy' | 'sell'; fillDate: string; fillPrice: number; qty: number; amount: number; note?: string }>(
      `/api/securities/${encodeURIComponent(kind)}/${encodeURIComponent(code)}/fills`, signal,
    ),
  pmEventMarkers: (slug: string, signal?: AbortSignal) =>
    request<{
      signals: PMSignal[]
      orders: { id: number; accountName: string; time: string; outcome: number; outcomeName: string; side: string; shares: number; gross: number; avgPrice: number }[]
    }>('GET', `/api/pm/events/${encodeURIComponent(slug)}/markers`, undefined, signal),
  notes: (target = '', limit = 50) =>
    requestList<ResearchNote>(`/api/notes?target=${encodeURIComponent(target)}&limit=${limit}`),
  saveNote: (n: { id?: number; target: string; title: string; content: string; tags: string }) =>
    n.id ? request<ResearchNote>('PUT', `/api/notes/${n.id}`, n) : request<ResearchNote>('POST', '/api/notes', n),
  deleteNote: (id: number) => request<{ ok: boolean }>('DELETE', `/api/notes/${id}`),
  /** run 是页面给这次回测起的编号，排队时凭它查 multiFactorWait。 */
  multiFactorBenchmark: (input: MultiFactorSpec | ScreenerBacktestRequest) => request<{ from?: string; to?: string; screener?: string; fullDay?: string; gaps?: [string, string][]; message?: string }>('GET', `/api/multifactor/benchmark?${'filters' in input ? 'screener' : 'spec'}=${encodeURIComponent(JSON.stringify(input))}`),
  multiFactorBacktest: (spec: MultiFactorSpec, signal?: AbortSignal, run = '') => request<Sufficiency & { result: MultiFactorResult; elapsedMs: number }>('POST', `/api/multifactor/backtest?run=${encodeURIComponent(run)}`, spec, signal),
  /** 这次回测是不是还在排队：queuedBehind 是前面在算什么，没有在排队时为空。 */
  multiFactorWait: (run: string) => request<{ queuedBehind: string; waitedSec: number }>('GET', `/api/multifactor/backtest/wait?run=${encodeURIComponent(run)}`),
  simRisk: () => request<SimRiskRules>('GET', '/api/sim/risk'),
  saveSimRisk: (rules: SimRiskRules) => request<SimRiskRules>('PUT', '/api/sim/risk', rules),
  simHalt: (halted: boolean, reason = '') => request<SimRiskRules>('POST', '/api/sim/halt', { halted, reason }),
  simAccounts: () => request<{ accounts: SimAccount[]; defaults: SimParams }>('GET', '/api/sim/accounts'),
  createSimAccount: (a: { name: string; cash: number; start: string; params: SimParams }) => request<{ id: number }>('POST', '/api/sim/accounts', a),
  simAccount: (id: number, signal?: AbortSignal) => request<SimView>('GET', `/api/sim/accounts/${id}`, undefined, signal),
  deleteSimAccount: (id: number) => request<{ ok: boolean }>('DELETE', `/api/sim/accounts/${id}`),
  simProposals: (id: number) => requestList<SimProposal>(`/api/sim/accounts/${id}/proposals`),
  approveSimProposal: (id: number, proposal: number) => request<{ ids: number[] }>('POST', `/api/sim/accounts/${id}/proposals/${proposal}/approve`, {}),
  dismissSimProposal: (id: number, proposal: number) => request<{ ok: boolean }>('POST', `/api/sim/accounts/${id}/proposals/${proposal}/dismiss`, {}),
  simAttribution: (id: number, from = '') => request<SimAttribution>('GET', `/api/sim/accounts/${id}/attribution${from ? `?from=${encodeURIComponent(from)}` : ''}`),
  simJournal: (id: number) => request<SimJournalStats>('GET', `/api/sim/accounts/${id}/journal-stats`),
  updateSimReview: (id: number, orderId: number, review: { tags: string[]; note: string }) => request<void>('PATCH', `/api/sim/accounts/${id}/orders/${orderId}/review`, review),
  placeSimOrders: (id: number, source: string, orders: SimOrderInput[]) => request<{ ids: number[] }>('POST', `/api/sim/accounts/${id}/orders`, { source, orders }),
  cancelSimOrder: (id: number, oid: number) => request<{ ok: boolean }>('POST', `/api/sim/accounts/${id}/orders/${oid}/cancel`),
  planSimRebalance: (id: number, body: { portfolioId?: number; strategyCode?: string; useThermometer?: boolean; followAdvice?: boolean }) =>
    request<SimPlan>('POST', `/api/sim/accounts/${id}/rebalance`, body),
  pluginsCatalog: () => request<PluginsCatalogResp>('GET', '/api/plugins'),
  installPlugin: (sourceId: string, id: string, password: string, opts: { version?: string; allowUnsigned?: boolean } = {}) =>
    request<{ ok: boolean; previous?: string }>('POST', '/api/plugins/install', { sourceId, id, password, version: opts.version ?? '', allowUnsigned: !!opts.allowUnsigned }),
  rollbackPlugin: (kind: string, name: string, password: string) =>
    request<{ ok: boolean; previous?: string }>('POST', `/api/plugins/${encodeURIComponent(kind)}/${encodeURIComponent(name)}/rollback`, { password }),
  uninstallPlugin: (kind: string, name: string) =>
    request<{ ok: boolean }>('DELETE', `/api/plugins/${encodeURIComponent(kind)}/${encodeURIComponent(name)}`),
  savePlugin: (kind: string, name: string, body: { enabled: boolean; config: Record<string, string> }) =>
    request<{ ok: boolean }>('PUT', `/api/plugins/${encodeURIComponent(kind)}/${encodeURIComponent(name)}`, body),
  testPlugin: (kind: string, name: string) =>
    request<{ target: string; count: number; elapsedMs: number; last?: unknown; error?: string }>('POST', `/api/plugins/${kind}/${name}/test`),
  addPluginSource: (name: string, url: string, password: string, pubkey = '') =>
    request<PluginSource>('POST', '/api/plugins/sources', { name, url, password, pubkey }),
  refreshPluginSources: (id = '') =>
    request<{ ok: boolean }>('POST', '/api/plugins/sources/refresh', { id }),
  removePluginSource: (id: string) =>
    request<{ ok: boolean }>('DELETE', `/api/plugins/sources/${encodeURIComponent(id)}`),
  uiModules: () => request<Record<string, boolean>>('GET', '/api/modules'),
  saveUIModules: (modules: Record<string, boolean>) =>
    request<Record<string, boolean>>('PUT', '/api/modules', modules),
  notify: () => request<NotifyState>('GET', '/api/notify'),
  /** live：刚收到失败事件，要最新的。带上参数就不会命中首屏 5 秒内的预置数据（按完整地址匹配，见 bootstrap.ts）。 */
  notifyFailures: (live = false) => request<{ items: NotifyDelivery[]; okAt: Record<string, number> }>('GET', `/api/notify/failures${live ? '?live=1' : ''}`),
  notifyStatus: () => request<NotifyStatus>('GET', '/api/notify/status'),
  saveNotifySettings: (body: { signals?: boolean; daily?: boolean; dailyBrief?: boolean; dailyBriefModel?: boolean; weekly?: boolean; opsAlerts?: boolean; links?: boolean; scheduleStart?: string; scheduleDeadline?: string }) =>
    request<NotifyState>('POST', '/api/notify/settings', body),
  sendDailyTest: () =>
    request<{ results: { id: number; name: string; kind: string; error?: string }[] }>('POST', '/api/notify/daily-test'),
  storageState: () =>
    request<{ engineStats: EngineStats; tickStats: { books: number; tokens: number; spots: number; first: number; last: number }; migrationBackups: { name: string; bytes: number }[]; compact: StorageCompact }>('GET', '/api/storage'),
  backupMeta: downloadMetaBackup,
  cleanupMigrationBackups: (names: string[]) =>
    request<{ deleted: string[]; failed: string[]; bytes: number }>('POST', '/api/storage/cleanup-backups', { names }),
  compactStorage: () =>
    request<{ compact: StorageCompact; engineStats?: EngineStats }>('POST', '/api/storage/compact'),
  pruneTickHistory: (keepDays: number) =>
    request<{ deleted: number; engineStats: EngineStats; tickStats: { books: number; tokens: number; spots: number; first: number; last: number } }>('POST', '/api/storage/prune-tick', { keepDays }),
  exportParquetSnapshot: (label = '') =>
    request<{ snapshot: SnapshotInfo; engineStats: EngineStats }>('POST', '/api/storage/snapshots/export', { label }),
  importParquetSnapshot: (name: string) =>
    request<{ imported: Record<string, number>; engineStats: EngineStats }>('POST', '/api/storage/snapshots/import', { name }),
  deleteSnapshot: (name: string) =>
    request<{ engineStats: EngineStats }>('DELETE', `/api/storage/snapshots/${encodeURIComponent(name)}`),
  audits: (action = '', limit = 100) =>
    requestList<AuditEntry>(`/api/audit?action=${encodeURIComponent(action)}&limit=${limit}`),
  saveChannel: (id: number, c: ChannelInput) =>
    id ? request<NotifyChannel>('PUT', `/api/notify/channels/${id}`, c) : request<NotifyChannel>('POST', '/api/notify/channels', c),
  deleteChannel: (id: number) => request<{ ok: boolean }>('DELETE', `/api/notify/channels/${id}`),
  testChannel: (id: number) => request<{ id: number; name: string; error?: string; detail?: string }>('POST', `/api/notify/channels/${id}/test`),
  crypto: (signal?: AbortSignal) => request<CryptoState>('GET', '/api/crypto', undefined, signal),
  cryptoMinuteDay: (symbol: string, date: string, venue = 'auto', signal?: AbortSignal) =>
    request<MinuteDayResp>('GET', `/api/crypto/minute-day?symbol=${encodeURIComponent(symbol)}&date=${encodeURIComponent(date)}&venue=${encodeURIComponent(venue)}`, undefined, signal),
  cryptoKlines: (symbol: string, interval: string, to = 0, limit = 1500, live: boolean | 'local' = false, venue = 'auto', market = 'spot') =>
    request<CryptoKlinesResponse>(
      'GET',
      `/api/crypto/klines?symbol=${encodeURIComponent(symbol)}&interval=${encodeURIComponent(interval)}&to=${to}&limit=${limit}${live === 'local' ? '&local=1' : live ? '&live=1' : ''}&venue=${encodeURIComponent(venue)}&market=${encodeURIComponent(market)}`,
    ),
  cryptoPrice: (symbol: string) => request<CryptoTick>('GET', `/api/crypto/price?symbol=${encodeURIComponent(symbol)}`),
  cryptoBackfillStart: (body: { venue: string; market: string; symbol: string; interval: string; days: number }) =>
    request<CryptoBackfillStatus>('POST', '/api/crypto/backfill', body),
  cryptoBackfillState: () => request<CryptoBackfillStatus>('GET', '/api/crypto/backfill'),
  cryptoBackfillCancel: () => request<{ ok: boolean }>('DELETE', '/api/crypto/backfill'),
  cryptoTickers: () => request<{ items: CryptoTickerSnapshot[] }>('GET', '/api/crypto/tickers'),
  cryptoResonance: (symbol: string) => request<CryptoResonance>('GET', `/api/crypto/resonance?symbol=${encodeURIComponent(symbol)}`),
  cryptoFunding: (symbol: string) => request<{ funding: CryptoFunding | null }>('GET', `/api/crypto/funding?symbol=${encodeURIComponent(symbol)}`),
  cryptoPerpDerivatives: (symbol: string, venue: string, days: number, signal?: AbortSignal) =>
    request<CryptoDerivatives>('GET', `/api/crypto/perp/${encodeURIComponent(symbol)}/derivatives?venue=${encodeURIComponent(venue)}&days=${days}`, undefined, signal),
  syncCrypto: () => request<{ ok: boolean }>('POST', '/api/crypto/sync'),
  pm: () => request<PMState>('GET', '/api/pm'),
  pmEvents: (series: string, state: 'upcoming' | 'closed', limit = 50, before = 0) =>
    requestList<PMEvent>(`/api/pm/events?series=${encodeURIComponent(series)}&state=${state}&limit=${limit}&before=${before}`),
  pmEvent: (slug: string, signal?: AbortSignal) => request<{ event: PMEvent; watched: boolean }>('GET', `/api/pm/events/${encodeURIComponent(slug)}`, undefined, signal),
  pmSearch: (q: string) => requestList<PMEvent>(`/api/pm/search?q=${encodeURIComponent(q)}`),
  pmPrices: (token: string, from = 0, to = 0, fidelity = 0, signal?: AbortSignal) =>
    request<{ points: PricePoint[]; source: string }>('GET', `/api/pm/prices?token=${encodeURIComponent(token)}&from=${from}&to=${to}&fidelity=${fidelity}`, undefined, signal),
  pmSignals: (since = 0) => requestList<PMSignal>(`/api/pm/signals?since=${since}`),
  pmEval: (cfg: Partial<PMEvalConfig>) => request<{ report: PMEvalReport; elapsedMs: number }>('POST', '/api/pm/eval', cfg),
  pmArb: (shares = 50, discover = true, cached = false) =>
    request<PMArbResp>('GET', `/api/pm/arb?shares=${shares}&discover=${discover ? 1 : 0}&cached=${cached ? 1 : 0}`),
  pmWhales: () => requestList<PMWhale>('/api/pm/whales'),
  pmWhaleSave: (w: { address: string; label?: string; note?: string }) => request<{ ok: boolean }>('POST', '/api/pm/whales', w),
  pmWhaleDelete: (addr: string) => request<{ ok: boolean }>('DELETE', `/api/pm/whales/${encodeURIComponent(addr)}`),
  pmTrades: (params: { user?: string; cond?: string; minUsd?: number; limit?: number } = {}) => {
    const q = new URLSearchParams()
    if (params.user) q.set('user', params.user)
    if (params.cond) q.set('cond', params.cond)
    if (params.minUsd) q.set('minUsd', String(params.minUsd))
    if (params.limit) q.set('limit', String(params.limit))
    return requestList<PMTrade>(`/api/pm/trades?${q.toString()}`)
  },
  pmExec: () => request<PMExecConfig>('GET', '/api/pm/exec'),
  pmExecSave: (cfg: PMExecConfig) => request<PMExecConfig>('POST', '/api/pm/exec', cfg),
  pmProposals: () => requestList<PMProposal>('/api/pm/proposals'),
  pmProposalApprove: (id: number, body: { accountId?: number; amount?: number }) =>
    request<{ order: PMOrder }>('POST', `/api/pm/proposals/${id}/approve`, body),
  pmProposalReject: (id: number) => request<{ ok: boolean }>('POST', `/api/pm/proposals/${id}/reject`),
  pmBooks: (token: string, from = 0, to = 0, signal?: AbortSignal) => requestList<BookSnap>(`/api/pm/books?token=${encodeURIComponent(token)}&from=${from}&to=${to}`, signal),
  pmBook: (token: string, signal?: AbortSignal) => request<Book>('GET', `/api/pm/book?token=${encodeURIComponent(token)}`, undefined, signal),
  pmWatch: (slug: string) => request<{ ok: boolean }>('POST', '/api/pm/watch', { slug }),
  pmUnwatch: (slug: string) => request<{ ok: boolean }>('DELETE', `/api/pm/watch/${encodeURIComponent(slug)}`),
  syncPM: () => request<{ ok: boolean }>('POST', '/api/pm/sync'),
  pmSim: () => request<{ accounts: PMAccountView[]; readOnly: boolean; globalHalt: boolean; defaults: PMSimParams }>('GET', '/api/pm/sim'),
  pmSimCreate: (name: string, cash: number, params?: PMSimParams) => request<{ id: number }>('POST', '/api/pm/sim/accounts', { name, cash, params }),
  pmSimAccount: (id: number) => request<PMAccountView & { readOnly: boolean }>('GET', `/api/pm/sim/accounts/${id}`),
  pmSimParams: (id: number, p: Partial<PMSimParams>) => request<{ ok: boolean; params: PMSimParams }>('PATCH', `/api/pm/sim/accounts/${id}/params`, p),
  pmSimDelete: (id: number) => request<{ ok: boolean }>('DELETE', `/api/pm/sim/accounts/${id}`),
  pmSimOrder: (o: PMOrderReq) => request<PMOrder>('POST', '/api/pm/sim/orders', o),
  pmHalt: (on: boolean) => request<{ on: boolean }>('POST', '/api/pm/halt', { on }),
  // ---- 通达信监控（T2）----
  researchExt: (code: string, parts: string[], signal?: AbortSignal) => request<ResearchExtResp>('GET', `/api/securities/stock/${encodeURIComponent(code)}/research-ext?parts=${encodeURIComponent(parts.join(','))}`, undefined, signal),
  tdxCapitalFlow: (code: string, signal?: AbortSignal) => request<TdxCapitalFlow>('GET', `/api/tdx/capital-flow?code=${encodeURIComponent(code)}`, undefined, signal),
  tdxUnusual: (limit = 20, signal?: AbortSignal, opts: { mineOnly?: boolean } = {}) => request<TdxUnusualResp>('GET', `/api/tdx/unusual?limit=${limit}&mine=1${opts.mineOnly ? '&mineOnly=1' : ''}`, undefined, signal),
  tdxTopBoard: (type: string, limit = 10, signal?: AbortSignal) => request<TdxTopBoardResp>('GET', `/api/tdx/top-board?type=${encodeURIComponent(type)}&limit=${limit}`, undefined, signal),
  stockBoards: (code: string, signal?: AbortSignal) => request<StockBoards>('GET', `/api/stocks/${encodeURIComponent(code)}/boards`, undefined, signal),
  // ---- v4 P2：AI 解读与用量 ----
  aiInsight: (kind: string, subject: string, signal?: AbortSignal) =>
    request<AIInsight>('GET', `/api/ai/insight?kind=${encodeURIComponent(kind)}&subject=${encodeURIComponent(subject)}`, undefined, signal),
  regenerateAIInsight: (kind: string, subject: string) => request<AIInsight>('POST', '/api/ai/insight', { kind, subject, force: true }),
  aiUsage: () => request<AIUsage>('GET', '/api/ai/usage'),
  // ---- v4 P3：设置项即时生效（JSON Merge Patch，只放行可热生效的白名单路径；被拒时 400 写明原因）----
  patchAppConfig: (patch: AppConfigPatch) => request<AppConfigPatchResp>('PATCH', '/api/config', patch),
  // ---- v4 P6：云图页（数据接口在 P4）----
  marketCloud: (scope: CloudScopeKey, size: CloudSizeKey, signal?: AbortSignal) =>
    request<MarketCloud>('GET', `/api/market/cloud?scope=${encodeURIComponent(scope)}&size=${encodeURIComponent(size)}`, undefined, signal),
  marketCloudSector: (code: string, signal?: AbortSignal) =>
    request<MarketCloudSector>('GET', `/api/market/cloud/sector?code=${encodeURIComponent(code)}`, undefined, signal),
  marketCloudKline: (code: string, signal?: AbortSignal, revision?: number) =>
    request<CloudKline>('GET', `/api/market/cloud/kline?code=${encodeURIComponent(code)}${revision ? `&v=${revision}` : ''}`, undefined, signal),
  // ---- v4 P10：资讯 AI 状态与方向判断战绩、“今天与你有关的 3 件事” ----
  newsAI: (signal?: AbortSignal) => request<NewsAIResp>('GET', '/api/news/ai', undefined, signal),
  newsTodayTop: (signal?: AbortSignal) => request<NewsTodayTop>('GET', '/api/news/today-top', undefined, signal),
  // ---- v4 P11：一句话选股（只生成条件）与“这组条件过去 3 年回测”（后台排队）----
  screenerNL: (text: string) => request<ScreenerNLResp>('POST', '/api/screener/nl', { text }),
  startScreenerBacktest: (req: ScreenerBacktestRequest) => request<ScreenerBacktestJob>('POST', '/api/screener/backtest', req),
  screenerBacktest: (id: string, signal?: AbortSignal) => request<ScreenerBacktestJob>('GET', `/api/screener/backtest/${encodeURIComponent(id)}`, undefined, signal),
  // ---- v4 P8：首页首屏一次取齐；仓位卡只要近 60 个交易日 ----
  homeBundle: (signal?: AbortSignal) => request<HomeBundle>('GET', '/api/home/bundle', undefined, signal),
  overnightContext: (recent: boolean, signal?: AbortSignal) => request<OvernightContext>('GET', recent ? '/api/home/overnight-context?recent=1' : '/api/home/overnight-context', undefined, signal),
  overnightOpen: (params: { recent: string; date: string; side: string; group: string; page: string }, signal?: AbortSignal) =>
    request<OvernightComparison>('GET', '/api/home/overnight-open?' + new URLSearchParams(params), undefined, signal),
  homeBundleLower: (signal?: AbortSignal) => request<HomeBundle>('GET', '/api/home/bundle?part=lower', undefined, signal),
  overviewRecent: (days = 60) => request<Overview>('GET', `/api/overview?recent=${days}`),
  // ---- v4 P14：上手清单（服务端进度、自动打勾）、“新功能”已读版本、粘贴代码加自选的预览 ----
  onboarding: (signal?: AbortSignal) => request<OnboardingResp>('GET', '/api/onboarding', undefined, signal),
  updateOnboarding: (body: OnboardingUpdate) => request<OnboardingResp>('PUT', '/api/onboarding', body),
  watchPreview: (text: string) => request<WatchPreviewResp>('POST', '/api/onboarding/watch-preview', { text }),
  // ---- v4 P18：首页云图小图只取每个二级行业面积最大的前 N 只（复评 P2-5）----
  marketCloudTop: (top: number, signal?: AbortSignal) =>
    request<MarketCloud>('GET', `/api/market/cloud?scope=all&size=mv&top=${top}`, undefined, signal),
  // ---- T2：专题数据集（涨停池、异动原因）；没装或没配提供方插件时 available=false ----
  homeSituations: (signal?: AbortSignal) => request<Situations>('GET', '/api/home/situations', undefined, signal),
  stockSituations: (code: string, signal?: AbortSignal) =>
    request<StockSituations>('GET', `/api/securities/stock/${encodeURIComponent(code)}/situations`, undefined, signal),
  // ---- v5 W7：资讯页日历“全市场”范围（今天起的全市场公司事件，不含预测市场，最多 500 条）----
  eventCalendarMarket: () => request<import('./types').MarketCalendarResp>('GET', '/api/calendar/events?scope=market'),
  // ---- v5-W5：加密交易所现货交易对清单（缓存 24 小时，按 24h 成交额排序；失败时 502，左栏退回只显示已关注）----
  cryptoSymbols: (params: import('./types').CryptoSymbolsQuery, signal?: AbortSignal) =>
    request<import('./types').CryptoSymbolsResp>('GET', `/api/crypto/symbols?${cryptoSymbolsSearch(params)}`, undefined, signal),
  // ---- v6-W1a：按策略调仓带资金上限（allocPct，缺省 0.3）；预览返回范围、资金上限、不会动的持仓 ----
  previewSimStrategyScoped: (id: number, body: import('./types').SimStrategyScopedInput) =>
    request<import('./types').SimStrategyScopedPreview>('POST', `/api/sim/accounts/${id}/from-strategy`, body),
  confirmSimStrategyScoped: (id: number, body: import('./types').SimStrategyScopedInput, confirm: string) =>
    request<{ ids: number[] }>('POST', `/api/sim/accounts/${id}/from-strategy`, { ...body, confirm }),
  planSimRebalanceScoped: (id: number, body: import('./types').SimRebalanceScopedBody) =>
    request<import('./types').SimPlanScoped>('POST', `/api/sim/accounts/${id}/rebalance`, body),
  /** 账户视图加 owned（每只持仓按策略拆分的名下数量）。 */
  simAccountOwned: (id: number, signal?: AbortSignal) =>
    request<import('./types').SimView & { owned: import('./types').SimHoldingOwners }>('GET', `/api/sim/accounts/${id}`, undefined, signal),
  // ---- v6-W1b：多策略跟踪（绑定列表、整体替换、立即试算；提案带策略名称）----
  simBindings: (id: number, signal?: AbortSignal) =>
    request<import('./types').SimBindingsResp>('GET', `/api/sim/accounts/${id}/bindings`, undefined, signal),
  simBindingBudget: (id: number, signal?: AbortSignal) =>
    request<import('./types').SimBindingBudget>('GET', `/api/sim/accounts/${id}/bindings?forBinding=1`, undefined, signal),
  putSimBindings: (id: number, bindings: import('./types').SimBindingInput[], expected: import('./types').SimBindingSnapshot[]) =>
    request<import('./types').SimBindingsResp>('PUT', `/api/sim/accounts/${id}/bindings`, {
      bindings, expected: expected.map(({ id, accountId, strategyKey, allocPct, mode, createdAt, updatedAt, migrated }) =>
        ({ id, accountId, strategyKey, allocPct, mode, createdAt, updatedAt, migrated })),
    }),
  previewSimBinding: (id: number, key: string) =>
    request<import('./types').SimBindingPreview>('POST', `/api/sim/accounts/${id}/bindings/${encodeURIComponent(key)}/preview`),
  previewBindingDraft: (id: number, input: import('./types').SimBindingInput, signal: AbortSignal) =>
    request<import('./types').SimBindingPreview>('POST', `/api/sim/accounts/${id}/bindings/preview`, input, signal),
  simProposalsV6: (id: number, signal?: AbortSignal) =>
    requestList<import('./types').SimProposalV6>(`/api/sim/accounts/${id}/proposals`, signal),
  bindableStrategies: (signal?: AbortSignal) =>
    request<{ items: import('./types').SimBindableStrategy[] }>('GET', '/api/strategies?forBinding=1', undefined, signal),
}

// v5-W5：/api/crypto/symbols 的查询串（只带有值的参数）。
function cryptoSymbolsSearch(params: import('./types').CryptoSymbolsQuery): string {
  const q = new URLSearchParams()
  if (params.venue && params.venue !== 'auto') q.set('venue', params.venue)
  if (params.q) q.set('q', params.q)
  if (params.quote) q.set('quote', params.quote)
  if (params.symbols?.length) q.set('symbols', params.symbols.join(','))
  if (params.limit) q.set('limit', String(params.limit))
  return q.toString()
}

// ---- v6-W3：信号表现（两段结构）与每行的推送开关（PUT /api/track-record/push，目前只有择时信号一行可配置）----
export const signalApi = {
  overview: (horizon = 20, signal?: AbortSignal) => request<import('./types').SignalOverview>('GET', `/api/track-record/overview?horizon=${horizon}`, undefined, signal),
  setPush: (key: string, enabled: boolean) =>
    request<{ key: string; push: import('./types').SignalPush }>('PUT', '/api/track-record/push', { key, enabled }),
}

// ---- v6-W6：策略注册表（方案 4.4）。新页面只用这一组；旧接口 /api/custom-strategies 等行为不变 ----
const strategyPath = (key: string) => `/api/strategies/${encodeURIComponent(key)}`
/**
 * 保存时的 spec：温度计参数在服务端是“合并到已存参数上”的，缺 position.rule / valuationMode 键会继承旧值（#121、#132 同一类），
 * 所以按 explicitThermoParams 显式写出空规则与默认估值锚；其他 kind 原样提交。
 */
export function strategySpecBody(kind: import('./types').StrategyKind, spec: unknown): unknown {
  return kind === 'thermo' ? explicitThermoParams(spec as FullParams) : spec
}
export const strategyApi = {
  list: (hidden = false, signal?: AbortSignal) =>
    request<import('./types').StrategyListResp>('GET', `/api/strategies${hidden ? '?hidden=1' : ''}`, undefined, signal),
  checkState: (key: string, signal?: AbortSignal) => request<{ state: 'queued' | 'running' | 'done' | 'failed'; reason: string; check: import('./types').StrategyCheckSummary; specVersion: string }>('GET', strategyPath(key) + '?check=1', undefined, signal),
  get: (key: string, signal?: AbortSignal) => request<import('./types').StrategyItem>('GET', strategyPath(key), undefined, signal),
  /** 首页在用的那条；没有对应的策略时 404。 */
  home: (signal?: AbortSignal) => request<import('./types').StrategyItem>('GET', '/api/strategies/home', undefined, signal),
  create: (body: import('./types').StrategyWriteBody) => request<import('./types').StrategyWriteResp>('POST', '/api/strategies', body),
  update: (key: string, body: import('./types').StrategyWriteBody) => request<import('./types').StrategyWriteResp>('PUT', strategyPath(key), body),
  remove: (key: string) => request<{ ok: boolean }>('DELETE', strategyPath(key)),
  copy: (key: string, name?: string) => request<import('./types').StrategyWriteResp>('POST', `${strategyPath(key)}/copy`, name ? { name } : {}),
  setHidden: (key: string, hidden: boolean) => request<{ key: string; hidden: boolean }>('PATCH', `${strategyPath(key)}/pref`, { hidden }),
  /** 不带 confirm 只返回影响清单；confirm=true 才设为首页在用。 */
  activate: (key: string, confirm = false) => request<import('./types').StrategyActivateResp>('POST', `${strategyPath(key)}/activate`, confirm ? { confirm: true } : {}),
  compare: (body: import('./types').StrategyCompareBody, signal?: AbortSignal) =>
    request<import('./types').StrategyCompareResp>('POST', '/api/strategies/compare', body, signal),
}

// ---- v6-W4b：一句话建策略页（方案 6.3）。保存走 W2 的 POST /api/strategies；带 key 的体检由服务端按库里版本重算并落库 ----
export const draftApi = {
  draft: (body: { text: string; base?: import('./types').CustomSpec | import('./types').RotationSpec; mode: 'auto' | 'rules' }, signal?: AbortSignal) =>
    request<import('./types').StrategyDraftResp>('POST', '/api/ai/strategy-draft', body, signal),
  check: (body: import('./types').StrategyCheckBody, signal?: AbortSignal) =>
    request<import('./types').StrategyCheckResult>('POST', '/api/strategies/check', body, signal),
  save: (body: import('./types').StrategyDraftSaveBody) => request<{ key: string }>('POST', '/api/strategies', body),
  /** 同一条草稿再存：PUT 到第一次保存得到的 key，spec 变了时 W2 留一版，note 是这一版改了什么。 */
  saveVersion: (key: string, body: { name: string; spec: import('./types').CustomSpec | import('./types').RotationSpec; note: string }) =>
    request<{ key: string }>('PUT', `/api/strategies/${encodeURIComponent(key)}`, body),
}

// ---- v6.1 P2-9：当前运行的版本号、提交号、构建时间（系统菜单底部显示；评审脚本用它确认部署版本） ----
export const versionApi = {
  check: () => request<{ update: string }>('POST', '/api/version/check').then(r => r.update).catch(() => ''),
  diagnostics: () => request<{ text: string }>('GET', '/api/diagnostics'),
  get: (signal?: AbortSignal) => request<import('./types').VersionInfo>('GET', '/api/version', undefined, signal),
}

// v7-W4：选股页盘中订阅当前页行情前看一眼行情引擎开没开（没开时服务端旧链路只收 16 个行情主题，要少订一些）。
export const quoteStatusApi = {
  get: (signal?: AbortSignal) => request<{ enabled: boolean }>('GET', '/api/quote/status', undefined, signal),
}

// ---- v7-W5：策略库卡片“立即计算”（不等后台队列和数据同步；200 带更新后的信封，多因子没算完回 202 running） ----
export const strategyStatApi = {
  computeNow: (key: string) =>
    request<{ key: string; strategy?: import('./types').StrategyItem; running?: boolean }>('POST', `${strategyPath(key)}/stat`),
}

// v7-W6：持仓页盘中估值、可卖数量与下一个成交日（只读，见 internal/web/holdings_live.go）。
export const simLiveApi = {
  get: (id: number, signal?: AbortSignal) => request<import('./types').SimLive>('GET', `/api/sim/accounts/${id}/live`, undefined, signal),
}

// v8-G4：美股告警规则的监控状态与现价（只读，规则表约 30 秒取一次，见 internal/web/alerts.go）。
export const usAlertWatchApi = {
  get: (signal?: AbortSignal) => request<{ items: Record<string, import('./types').USAlertWatchItem> }>('GET', '/api/alerts/us-watch', undefined, signal),
}

// v8-G2：美股估值快照（报价头，腾讯口径）与美股、加密的“概况”（服务端算，前端只格式化）。
export const globalOverviewApi = {
  usValuation: (code: string, signal?: AbortSignal) =>
    request<import('./types').USValuation>('GET', `/api/securities/us/${encodeURIComponent(code)}/valuation`, undefined, signal),
  usOverview: (code: string, signal?: AbortSignal) =>
    request<import('./types').MarketOverview>('GET', `/api/securities/us/${encodeURIComponent(code)}/overview`, undefined, signal),
  cryptoOverview: (symbol: string, venue: string, market: string, signal?: AbortSignal) =>
    request<import('./types').MarketOverview>('GET',
      `/api/crypto/overview?symbol=${encodeURIComponent(symbol)}&venue=${encodeURIComponent(venue)}&market=${encodeURIComponent(market)}`, undefined, signal),
}

// v8-G3：美股财报日（只读库：报价头标签、风险地图提示、取不到时的一行原因，见 internal/web/us_earnings.go）。
export const usEarningsApi = {
  get: (code: string, signal?: AbortSignal) => request<import('./types').USEarnings>('GET', `/api/us/earnings/${encodeURIComponent(code)}`, undefined, signal),
}

// v8-G3b：美股个股资讯（选中停留 800 毫秒后才问；宿主只在内存缓存 10 分钟）与季度财务（读库）。
export const usResearchApi = {
  news: (code: string, signal?: AbortSignal) =>
    request<import('./types').USNewsResp>('GET', `/api/securities/us/${encodeURIComponent(code)}/news`, undefined, signal),
  financials: (code: string, signal?: AbortSignal, ensure = false) =>
    request<import('./types').USFinancialsResp>('GET', `/api/securities/us/${encodeURIComponent(code)}/financials${ensure ? '?ensure=1' : ''}`, undefined, signal),
}

// v8-G6：首页“我的”里有情况的美股自选和加密关注（普通请求，60 秒一次，不占推流名额）。
export const homeGlobalApi = {
  get: () => request<import('./types').HomeGlobal>('GET', '/api/home/global'),
}
