// P10-B1：「AI 投研配置」Tab 的纯逻辑。密钥只进不出：表单里的 apiKey 只保存用户新输入的值，
// 从不回填掩码；保存请求体只在用户输入新密钥或点击清空时携带密钥字段。
import { bjDateTime } from './fmt.ts'
import type { AICallRecord, AIConfig, AIConfigResp, AIConfigSaveBody, AIProbeBody, AIProbeResult, AIThinkingInfo, AIThinkingLevel, AIToolsResp, AppConfig } from './api'

export type AIForm = {
  enabled: boolean
  provider: string
  baseUrl: string
  model: string
  apiKey: string
  clearApiKey: boolean
  timeoutSec: number
  temperature: number
  maxToolSteps: number
  dailyLimit: number
  useProxy: boolean
  newsLlmTags: boolean
  thinking: AIThinkingLevel
  extraBody: string
}

/** 思考档位的选项（默认关闭）。 */
export const AI_THINKING_LEVELS: { value: AIThinkingLevel; label: string }[] = [
  { value: 'off', label: '关闭（默认）' },
  { value: 'low', label: '低' },
  { value: 'medium', label: '中' },
  { value: 'high', label: '高' },
  { value: 'auto', label: '跟随服务商默认' },
]

const THINKING_LABEL: Record<string, string> = { off: '关闭', low: '低', medium: '中', high: '高', auto: '跟随服务商默认' }
export const thinkingLabel = (level: string | null | undefined): string => THINKING_LABEL[level ?? ''] ?? '关闭'

/**
 * 哪些用途跟随设置页的思考档位（与后端 ai.WithReasoning / insight.Kind.Reasoning 一致）；其余固定关闭。
 * 测试连接按表单上选的档位试。
 */
export const AI_REASONING_PURPOSES = ['AI 副驾', '调仓提案排雷', '个股 AI 诊断', '复盘医生', '回测收益解释']
export const AI_THINKING_OFF_PURPOSES = ['资讯打标', '一句话建策略', '一句话选股', '盘后简报', '其他白话解读（今日一句话、术语举例等）']

/** 附加请求参数的限制（与后端 config.ParseAIExtraBody 一致）。 */
export const AI_EXTRA_BODY_MAX = 2048
export const AI_RESERVED_BODY_KEYS = ['model', 'messages', 'tools', 'tool_choice', 'functions', 'function_call', 'stream', 'stream_options', 'n', 'max_tokens', 'max_completion_tokens']

/** 校验附加请求参数：空串可以；否则须是 JSON 对象、不超过 2048 字节、不含关键字段。返回错误文本或空串。 */
export function extraBodyError(raw: string | null | undefined): string {
  const text = String(raw ?? '').trim()
  if (!text) return ''
  if (new TextEncoder().encode(text).length > AI_EXTRA_BODY_MAX) return `附加请求参数不能超过 ${AI_EXTRA_BODY_MAX} 字节`
  let value: unknown
  try {
    value = JSON.parse(text)
  } catch {
    return '附加请求参数须是 JSON 对象，例如 {"enable_thinking": false}'
  }
  if (!value || typeof value !== 'object' || Array.isArray(value)) return '附加请求参数须是 JSON 对象，例如 {"enable_thinking": false}'
  const bad = AI_RESERVED_BODY_KEYS.filter((k) => k in (value as Record<string, unknown>))
  return bad.length ? `附加请求参数不能包含 ${bad.join('、')}（由程序管理）` : ''
}

/**
 * 测试连接 / 最近调用里“思考”那一行：说清请求的档位、实际发了什么、有没有真的生效。
 * 关闭时：服务商报告思考 0 token → 已确认；没有思考内容也没有用量 → “未见思考”；还在思考 → 提示服务商可能不支持关闭。
 */
export function thinkingVerdict(info: AIThinkingInfo): string {
  const level = info.thinking ?? 'off'
  const tokens = typeof info.reasoningTokens === 'number' ? info.reasoningTokens : null
  const thought = !!info.reasoning || (tokens ?? 0) > 0
  const tokenText = tokens !== null && tokens > 0 ? ` · 思考 ${tokens} token` : ''
  const fellBack = info.thinkingFallback && info.thinkingSent && info.thinkingSent !== level
  if (level === 'auto') return `思考：跟随服务商默认 · 本次${thought ? `有思考${tokenText}` : '没有思考'}`
  if (level === 'off') {
    if (fellBack) return thought ? `思考：服务商不接受关闭参数，仍在思考${tokenText}` : '思考：服务商不接受关闭参数，本次没有思考'
    if (thought) return `思考：已发关闭参数，但模型仍在思考${tokenText}`
    return tokens === 0 ? '思考：已关闭（思考 0 token）' : '思考：已关闭（未见思考内容）'
  }
  const name = thinkingLabel(level)
  if (fellBack) return `思考：服务商不接受“${name}”，已改为${info.thinkingSent === 'off' ? '关闭' : '不发参数'}${thought ? `，本次有思考${tokenText}` : ''}`
  return thought ? `思考：已开启（${name}）${tokenText}` : `思考：已开启（${name}），本次没有思考内容`
}

/** ⓘ 里关于思考的明细：识别出的服务商与实际发出的参数。 */
export function thinkingDetail(info: AIThinkingInfo): string[] {
  if (!info.thinking) return []
  const lines = [`服务商：${info.provider || '未识别（发通用参数）'}`]
  lines.push(info.thinkingParams ? `思考参数：${info.thinkingParams}` : '思考参数：没有发送')
  return lines
}

/** 服务商标识：v4 决策 D3 只做通用 OpenAI 兼容接口，不预置任何厂商，保存时一律写 custom（地址、模型 id 与密钥由用户填写）。 */
export const AI_PROVIDER = 'custom'

export const AI_DEFAULTS: { timeoutSec: number; temperature: number; maxToolSteps: number; dailyLimit: number } = { timeoutSec: 60, temperature: 0.2, maxToolSteps: 8, dailyLimit: 100 }

const num = (value: unknown, fallback: number): number => (Number.isFinite(Number(value)) && value !== '' && value !== null ? Number(value) : fallback)

/** 从 GET /api/ai/config 响应读取表单（apiKey 恒为空串，只用于新输入）。 */
export function readAIForm(resp: AIConfigResp | null | undefined): AIForm {
  const cfg: Partial<AIConfig> = resp?.config ?? {}
  return {
    enabled: cfg.enabled === true,
    provider: cfg.provider || 'custom',
    baseUrl: cfg.baseUrl ?? '',
    model: cfg.model ?? '',
    apiKey: '',
    clearApiKey: false,
    timeoutSec: num(cfg.timeoutSec, AI_DEFAULTS.timeoutSec) || AI_DEFAULTS.timeoutSec,
    temperature: num(cfg.temperature, AI_DEFAULTS.temperature),
    maxToolSteps: num(cfg.maxToolSteps, AI_DEFAULTS.maxToolSteps) || AI_DEFAULTS.maxToolSteps,
    dailyLimit: num(cfg.dailyLimit, AI_DEFAULTS.dailyLimit) || AI_DEFAULTS.dailyLimit,
    useProxy: cfg.useProxy === true,
    newsLlmTags: resp?.newsLlmTags === true,
    thinking: (AI_THINKING_LEVELS.some((l) => l.value === cfg.thinking) ? cfg.thinking : 'off') as AIThinkingLevel,
    extraBody: cfg.extraBody ?? '',
  }
}

/**
 * API Key 输入框的属性。value 只来自用户本次输入（form.apiKey，readAIForm 恒置空），
 * 已保存密钥的掩码只出现在占位文字里，绝不进入输入框的值（否则再次保存会把掩码当成新密钥）。
 */
export function apiKeyInputProps(resp: Pick<AIConfigResp, 'apiKeySet' | 'apiKeyMask'>, form: Pick<AIForm, 'apiKey' | 'clearApiKey'>, needsKey: boolean): { value: string; disabled: boolean; placeholder: string } {
  return {
    value: form.apiKey,
    disabled: form.clearApiKey,
    placeholder: resp.apiKeySet ? `${resp.apiKeyMask ?? '***'}（留空保持不变）` : needsKey ? 'sk-...' : '可留空',
  }
}

const hostOf = (raw: string | null | undefined) => {
  try {
    const u = new URL(String(raw ?? '').trim())
    return `${u.protocol}//${u.host}`.toLowerCase()
  } catch {
    return ''
  }
}

/** 与已保存地址相比是否换了主机（换主机时已存密钥不会沿用，须重新填写或清空）。 */
export function hostChanged(form: AIForm, savedBaseUrl: string | null | undefined): boolean {
  if (!savedBaseUrl || !form.baseUrl) return false
  return hostOf(form.baseUrl) !== hostOf(savedBaseUrl)
}

/** 前端校验：返回错误文本或空串。 */
export function validateAIForm(form: AIForm): string {
  const base = String(form.baseUrl ?? '').trim()
  if (base) {
    let u: URL
    try {
      u = new URL(base)
    } catch {
      return '模型地址格式不正确，应形如 https://example.com/v1'
    }
    if (u.protocol !== 'http:' && u.protocol !== 'https:') return '模型地址只支持 http/https'
    if (u.username || u.password) return '模型地址不能包含账号口令，请把密钥填在 API Key 栏'
    if (u.search || u.hash) return '模型地址不能带查询参数'
  }
  if (form.enabled && (!base || !String(form.model ?? '').trim())) return '开启 AI 投研前请填写接口地址与模型 id'
  if (!(form.timeoutSec >= 1 && form.timeoutSec <= 600)) return '超时须在 1–600 秒之间'
  if (!(form.temperature >= 0 && form.temperature <= 2)) return '温度须在 0–2 之间'
  if (!(form.maxToolSteps >= 1 && form.maxToolSteps <= 20)) return '最大工具步数须在 1–20 之间'
  if (!(form.dailyLimit >= 1 && form.dailyLimit <= 100000)) return '每日配额须在 1–100000 之间'
  if (String(form.apiKey ?? '').includes('***')) return '请输入完整的 API Key（不要粘贴掩码）'
  return extraBodyError(form.extraBody)
}

/** PUT /api/ai/config 请求体：密钥只在新输入或清空时携带。 */
export function aiSaveBody(form: AIForm): AIConfigSaveBody {
  const body: AIConfigSaveBody = {
    enabled: !!form.enabled,
    provider: AI_PROVIDER,
    baseUrl: String(form.baseUrl ?? '').trim(),
    model: String(form.model ?? '').trim(),
    timeoutSec: Number(form.timeoutSec),
    temperature: Number(form.temperature),
    maxToolSteps: Number(form.maxToolSteps),
    dailyLimit: Number(form.dailyLimit),
    useProxy: !!form.useProxy,
    newsLlmTags: !!form.newsLlmTags,
    thinking: form.thinking ?? 'off',
    extraBody: String(form.extraBody ?? '').trim(),
  }
  const key = String(form.apiKey ?? '').trim()
  if (form.clearApiKey) body.clearApiKey = true
  else if (key) body.apiKey = key
  return body
}

/**
 * v4 P7：AI 启用开关即时生效。请求体只来自**已保存**的配置（不带表单里未保存的地址、模型、密钥草稿），只翻转 enabled；
 * 资讯自动打标取服务端当前值（它已改为单独即时生效），密钥字段不携带，后端保留库内已有密钥。
 */
export function aiEnabledBody(resp: AIConfigResp, enabled: boolean): AIConfigSaveBody {
  return aiSaveBody({ ...readAIForm(resp), enabled })
}

/** POST /api/ai/test 请求体：用当前表单（未保存）测试；未输入密钥时由后端按同主机规则复用已存密钥。 */
export function aiProbeBody(form: AIForm): AIProbeBody {
  const body: AIProbeBody = { baseUrl: String(form.baseUrl ?? '').trim(), model: String(form.model ?? '').trim(), useProxy: !!form.useProxy, thinking: form.thinking ?? 'off', extraBody: String(form.extraBody ?? '').trim() }
  const key = String(form.apiKey ?? '').trim()
  if (key && !form.clearApiKey) body.apiKey = key
  return body
}

/** 把 AI 保存结果写回设置页共享 AppConfig 快照，避免其他卡片用旧快照整份保存时回滚 AI 设置。 */
export function withSavedAI(latest: AppConfig, resp: AIConfigResp): AppConfig {
  if (!latest || !resp?.config) return latest
  return { ...latest, ai: { ...resp.config }, news: { ...latest.news, llmTags: resp.newsLlmTags === true } }
}

const SOURCE_LABEL: Record<string, string> = { db: '设置页配置', env: '环境变量 MT_RESEARCH_AI_*（回退）', none: '未生效' }

/** 当前生效状态的一行说明。 */
export function aiStatusText(resp: AIConfigResp | null | undefined): string {
  const st = resp?.status
  if (!st) return ''
  if (!st.effectiveConfigured) return st.reason ? `未生效：${st.reason}` : '未生效'
  return `已生效 · 来源：${SOURCE_LABEL[st.source] ?? st.source} · 模型 ${st.effectiveModel ?? ''}`
}

/** mcpServers JSON 片段（Antigravity / Cursor / Claude Desktop 通用格式）。 */
export function mcpServersJSON(resp: AIToolsResp | null | undefined): string {
  if (!resp) return ''
  const name = resp.serverName || 'market-thermometer'
  return JSON.stringify({ mcpServers: { [name]: { command: resp.command, args: resp.args ?? [] } } }, null, 2)
}

const shellQuote = (value: string) => (/^[A-Za-z0-9_./:\-]+$/.test(value) ? value : `"${String(value).replace(/"/g, '\\"')}"`)

/** Claude Code 一行添加命令。 */
export function claudeCodeCommand(resp: AIToolsResp | null | undefined): string {
  if (!resp) return ''
  const name = resp.serverName || 'market-thermometer'
  return ['claude', 'mcp', 'add', name, '--', resp.command, ...(resp.args ?? [])].map(shellQuote).join(' ')
}

/** 模型调用失败类型的白话标题（与后端 internal/ai/calls.go 的 Kind* 常量对应）。 */
export const AI_FAIL_TITLE: Record<string, string> = {
  network: '网络连不上',
  timeout: '超时',
  auth: '密钥无效',
  model: '模型 id 不存在',
  address: '接口地址不对',
  rate_limit: '被服务商限流',
  balance: '余额不足',
  quota: '本地配额用完',
  local_rate: '测试太频繁', // 本机防误触限频（每分钟 6 次），不是模型服务的问题
  bad_request: '服务商拒绝请求',
  server: '服务商出错',
  format: '响应格式不对',
  empty: '空回复',
  truncated: '回复被截断',
  interrupted: '响应中途断开',
  canceled: '已取消',
  config: '未配置',
  other: '调用失败',
}

export const aiFailTitle = (kind: string | null | undefined): string => AI_FAIL_TITLE[kind ?? ''] ?? '调用失败'

type CallLike = Pick<AICallRecord, 'kind' | 'status' | 'upstream' | 'latencyMs' | 'note'> & { attempts?: number; ok?: boolean }

/** 重试说明：attempts=1 → 空；attempts=3 → “共请求 3 次（重试 2 次）”。 */
export function retryText(attempts: number | null | undefined): string {
  const n = Number(attempts ?? 0)
  return n > 1 ? `共请求 ${n} 次（重试 ${n - 1} 次）` : ''
}

/**
 * ⓘ 里的明细（逐行）：类型、HTTP 状态码、上游错误摘要、耗时、重试次数与备注。
 * 上游摘要是后端截断去密钥后的纯文本，这里只当文字渲染。
 */
export function aiCallDetail(call: CallLike): string[] {
  const lines: string[] = []
  if (call.ok === false || (call.ok === undefined && call.kind)) lines.push(`类型：${aiFailTitle(call.kind)}`)
  if (call.status) lines.push(`HTTP 状态码：${call.status}`)
  if (call.upstream) lines.push(`上游错误：${call.upstream}`)
  lines.push(`耗时：${Math.max(0, Math.round(call.latencyMs ?? 0))} 毫秒`)
  lines.push(retryText(call.attempts) || (Number(call.attempts ?? 0) === 1 ? '请求 1 次，没有重试' : ''))
  if (call.note) lines.push(call.note)
  return lines.filter(Boolean)
}

/** 测试连接请求本身失败（拿不到 ProbeResult）时转成同一结构：本机限频单独归类，不显示成“连不上”。 */
export function probeFromError(status: number | null | undefined, message: string, model: string): AIProbeResult {
  if (status === 429) return { ok: false, latencyMs: 0, model, kind: 'local_rate', error: message || '测试太频繁，请稍后再试（本机限频）' }
  if (status === 408) return { ok: false, latencyMs: 0, model, kind: 'timeout', error: message }
  return { ok: false, latencyMs: 0, model, kind: 'other', error: message || '测试请求失败' }
}

/**
 * 测试连接一行的短标题（设置页说明一行 ≤20 字，v5 D2c）：类型 · HTTP 状态码 · 是否重试过。
 * 完整的白话原因与明细放 ⓘ（aiCallDetail）。
 */
export function probeHeadline(probe: AIProbeResult): string {
  const n = Number(probe.attempts ?? 0)
  const retried = n > 1 ? ` · 重试 ${n - 1} 次` : ''
  if (probe.ok) return `连接成功 · ${probe.latencyMs} 毫秒${retried}`
  return `${aiFailTitle(probe.kind)}${probe.status ? ` · HTTP ${probe.status}` : ''}${retried}`
}

/** 最近调用里的时间：北京时间 MM-DD HH:MM:SS；无效输入返回 '—'。 */
export function callTimeText(at: string): string {
  return bjDateTime(at, { year: false })
}
