// 应用配置、审计、工作区、版本、上手清单。
import type { AIConfig, AIStatus } from './ai.ts'
import type { CryptoPerpConfig } from './crypto.ts'
import type { EngineStats } from './data.ts'
import type { NewsNotifyConfigDTO } from './news.ts'

export type NewsPushConfig = { enabled: boolean; minImportance: number; watchedMinImportance: number; quietStart: string; quietEnd: string; dryRun?: boolean }

export type AppConfig = {
  listen: string
  allowedHosts?: string[]
  dbPath: string
  tickDbPath: string
  httpProxy: string
  disableUpdateCheck?: boolean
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
export type AuditEntry = { id: number; at: string; actor: string; action: string; target: string; detail: Record<string, unknown> }

export type WorkspaceGroup = 'strategies' | 'rotations' | 'params' | 'portfolios' | 'watchlist' | 'presets' | 'alerts' | 'notes'
export type WorkspaceImportReport = { thermoWarnings?: string[]; skippedBindings?: number; incompletePresets?: number; groups: Partial<Record<WorkspaceGroup | 'thermoStrategies', { added: number; skipped: number; unlinked?: number }>>; confirm: string }

// ---- v4 P3：设置项即时生效（PATCH /api/config）----
/** JSON Merge Patch：字段名与 AppConfig 一致，只能含白名单路径（见 internal/web/config_patch.go）。 */
export type AppConfigPatch = Record<string, unknown>
export type AppConfigPatchResp = AppConfigSaveResp & { changed: string[] }

// ---- v4 P14：上手清单、“新功能”已读版本与粘贴代码加自选预览（GET/PUT /api/onboarding）----
export type OnboardingResp = import('../../onboarding/onboardingModel').OnboardingState & { updatedAt?: string }
export type OnboardingUpdate = { mark?: string[]; collapsed?: boolean; dismissed?: boolean; whatsNewSeen?: string }
export type WatchPreviewItem = { kind: 'stock' | 'fund'; code: string; name: string; watched?: boolean }
export type WatchPreviewResp = { items: WatchPreviewItem[]; skipped: { token: string; reason: string }[]; truncated: boolean }

// ---- v6.1 P2-9：GET /api/version ----
/** 构建时注入的版本号、提交号、构建时间；engine 是分析库引擎（duckdb | sqlite）。本地编译时是 dev / none / unknown。 */
export type VersionInfo = { version: string; commit: string; buildDate: string; engine: string }
