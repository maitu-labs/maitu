// AI 配置、会话、解读。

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

// ---- v4 P2：AI 解读（事实包 + 引用核对 + 规则回退）与用量 ----
export type AIInsightFact = { id: string; label: string; value: number; unit: string; text?: string; asOf?: string; source?: string }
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
