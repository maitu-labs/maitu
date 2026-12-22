// P10-C1：AI 副驾前端纯逻辑（可被 node --test 直接导入）：SSE 增量解析、页面上下文感知、工具中文名、
// 会话导出 Markdown 与研究笔记归属。
import { pageMeta, resolveHash } from './navigationModel.ts'

export type AIPageContext = {
  page?: string
  /** stock / fund / ofund / index（A 股）或 us（美股） */
  kind?: string
  code?: string
  accountId?: number
  portfolioId?: number
  symbol?: string
  /** v7：页面上的界面选择（周期、加密交易所与现货 / 永续、图上开着的指标）。名称、现价由服务端查，不在这里传。 */
  period?: string
  venue?: string
  market?: string
  indicators?: string[]
}

export type ChatTool = {
  callId: string
  step: number
  tool: string
  args: string
  ok?: boolean
  error?: string
  durationMs?: number
  running: boolean
}

/**
 * 增量解析 text/event-stream。push 可接收任意切分的文本块（含跨块半行、CRLF），
 * 每解析出一个完整事件调用 onEvent(name, data)；data 非法 JSON 时跳过。
 */
export function createSSEParser(onEvent: (name: string, data: Record<string, unknown>) => void): { push(chunk: string): void; end(): void } {
  let buffer = ''
  let name = ''
  let data: string[] = []
  const dispatch = () => {
    if (data.length) {
      try {
        onEvent(name || 'message', JSON.parse(data.join('\n')))
      } catch {
        // 忽略无法解析的事件
      }
    }
    name = ''
    data = []
  }
  const line = (raw: string) => {
    const text = raw.endsWith('\r') ? raw.slice(0, -1) : raw
    if (text === '') return dispatch()
    if (text.startsWith(':')) return
    const idx = text.indexOf(':')
    const field = idx < 0 ? text : text.slice(0, idx)
    let value = idx < 0 ? '' : text.slice(idx + 1)
    if (value.startsWith(' ')) value = value.slice(1)
    if (field === 'event') name = value
    else if (field === 'data') data.push(value)
  }
  return {
    push(chunk: string) {
      buffer += chunk
      let idx = buffer.indexOf('\n')
      while (idx >= 0) {
        line(buffer.slice(0, idx))
        buffer = buffer.slice(idx + 1)
        idx = buffer.indexOf('\n')
      }
    },
    end() {
      if (buffer) line(buffer)
      buffer = ''
      dispatch()
    },
  }
}

// 页面主动发布的上下文（如模拟盘当前账户，不在 hash 中）。
const published = new Map<string, AIPageContext>()

/** v7：页面发布的上下文变了（切股、切周期），抽屉顶部的标签跟着刷新（只有 hashchange 时不够）。 */
export const AI_CONTEXT_EVENT = 'mt-ai-context'

/** 页面发布或清除自身的 AI 上下文（page 为页面键，见 navigationModel 的 PAGE_META.path）。 */
export function publishAIContext(page: string, ctx: AIPageContext | null | undefined): void {
  if (ctx && Object.keys(ctx).length) published.set(page, { ...ctx })
  else published.delete(page)
  if (typeof window !== 'undefined' && typeof window.dispatchEvent === 'function') window.dispatchEvent(new CustomEvent(AI_CONTEXT_EVENT))
}

/**
 * v7：图上开着的指标 → 上下文里的指标标签（服务端白名单：ma<n>、boll、vol、macd、rsi、kdj）。
 * 参数是技术指标设置（kline/technicalPrefs 的 TechnicalPreferences），这里只读几个字段，免得这份纯逻辑引入图表模块。
 */
export function technicalIndicatorTags(prefs: { ma: boolean; maPeriods: number[]; boll: boolean; pane: string } | null | undefined): string[] {
  if (!prefs) return []
  const out = prefs.ma ? prefs.maPeriods.filter((n) => Number.isInteger(n) && n > 0 && n < 1000).map((n) => `ma${n}`) : []
  if (prefs.boll) out.push('boll')
  const pane = prefs.pane === 'volume' ? 'vol' : prefs.pane
  if (['vol', 'macd', 'rsi', 'kdj'].includes(pane)) out.push(pane)
  return out.slice(0, 8)
}

const STOCK_CODE = /^\d{6}$/
const US_CODE = /^[A-Z][A-Z0-9]{0,9}(\.[A-Z0-9]{1,4})?$/
const SYMBOL = /^[A-Za-z0-9]{1,20}(?:[-/_][A-Za-z0-9]{1,12}){0,2}$/
const QUOTE_KINDS = ['stock', 'fund', 'ofund', 'index']

function positiveId(raw: unknown) {
  const n = Number(raw)
  return Number.isInteger(n) && n > 0 ? n : undefined
}

/** 从 location.hash（及页面发布的上下文）推导当前页面的 AI 上下文。 */
export function aiPageContext(hash: string | null | undefined): AIPageContext {
  // 页面键与路由无关（V7 起 #/watch… 与旧 #/quote… 都解析为 quote）；空 hash 不带页面。
  const blank = !String(hash ?? '').replace(/^#\/?/, '').split('?')[0]
  const route = resolveHash(String(hash ?? ''))
  const page = blank ? '' : route.page
  const segments = [page, ...route.rest]
  const params = new URLSearchParams(route.query)
  const ctx: AIPageContext = {}
  if (page) ctx.page = page
  if (page === 'quote') {
    let kind = params.get('kind') ?? ''
    let code = params.get('code') ?? ''
    if (segments.length === 3) [kind, code] = [segments[1], segments[2]] // 路径格式 #/watch/stock/600519（旧 #/quote/stock/600519）
    else if (segments.length === 2) code = segments[1] // #/watch/600519
    if (STOCK_CODE.test(code)) {
      ctx.code = code
      ctx.kind = QUOTE_KINDS.includes(kind) ? kind : 'stock'
    }
  } else if (page === 'us') {
    // v7：美股看盘 #/us?code=BABA（以前不认这个页，副驾不知道当前是哪只美股）
    const code = (params.get('code') ?? '').trim().toUpperCase()
    if (US_CODE.test(code)) { ctx.code = code; ctx.kind = 'us' }
  } else if (page === 'cloud') {
    // 云图定位到某只股票（⌘K“在云图里定位”的 #/cloud?code=600519）
    const code = params.get('code') ?? ''
    if (STOCK_CODE.test(code)) { ctx.code = code; ctx.kind = 'stock' }
  } else if (page === 'crypto') {
    const symbol = params.get('symbol') ?? ''
    if (SYMBOL.test(symbol)) ctx.symbol = symbol.toUpperCase()
  } else if (page === 'portfolio') {
    const id = positiveId(params.get('id'))
    if (id) ctx.portfolioId = id
  } else if (page === 'sim') {
    const code = params.get('code') ?? ''
    if (STOCK_CODE.test(code)) { ctx.code = code; ctx.kind = 'stock' }
  }
  const extra = page ? published.get(page) : undefined
  return extra ? { ...ctx, ...extra } : ctx
}

const VENUE_LABEL: Record<string, string> = { okx: 'OKX', binance: '币安' }
const MARKET_LABEL: Record<string, string> = { spot: '现货', perp: '永续' }
/** 与服务端 aiCtxPeriods 同一套周期键。 */
const PERIOD_LABEL: Record<string, string> = {
  ts: '分时', '5d': '五日', '1m': '1 分', '5m': '5 分', '15m': '15 分', '30m': '30 分', '60m': '60 分', '1h': '1 小时', '4h': '4 小时', '1d': '日 K', '1w': '周 K', '1M': '月 K',
}

/** 上下文的人读说明（用于抽屉顶部提示）。 */
export function describeAIContext(ctx: AIPageContext | null | undefined): string {
  if (!ctx) return ''
  const parts: string[] = []
  if (ctx.code) parts.push(`${ctx.kind === 'us' ? '美股' : ctx.kind === 'fund' ? '基金' : ctx.kind === 'ofund' ? '场外基金' : ctx.kind === 'index' ? '指数' : '股票'} ${ctx.code}`)
  if (ctx.accountId) parts.push(`模拟盘账户 #${ctx.accountId}`)
  if (ctx.portfolioId) parts.push(`组合 #${ctx.portfolioId}`)
  if (ctx.symbol) parts.push([ctx.symbol, VENUE_LABEL[ctx.venue ?? ''], MARKET_LABEL[ctx.market ?? '']].filter(Boolean).join(' '))
  if (ctx.period && PERIOD_LABEL[ctx.period]) parts.push(PERIOD_LABEL[ctx.period])
  return parts.join(' · ')
}

/** v4 P13：抽屉顶部的上下文标签，先写用户可读的页面名（“永续与资金费率 · BTCUSDT”），不显示内部页面键。 */
export function aiContextLabel(ctx: AIPageContext | null | undefined): string {
  const page = ctx?.page ? pageMeta(ctx.page)?.label ?? '' : ''
  return [page, describeAIContext(ctx)].filter(Boolean).join(' · ')
}

// ---- v4 P13：AI 模型配置状态（抽屉、工作台、⌘K 共用一份缓存）----

/** 共享缓存（hooks/useQuery）里 /api/ai/config 的键。 */
export const AI_CONFIG_QUERY_KEY = 'ai-config'

/** 配置状态：读取中 / 已配置 / 未配置 / 读不到（读不到时不拦提问，由服务端判断）。 */
export type AIConfigState = 'loading' | 'yes' | 'no' | 'error'

export function aiConfigState(data: { effectiveConfigured?: boolean } | undefined, error: unknown): AIConfigState {
  if (data) return data.effectiveConfigured ? 'yes' : 'no'
  return error ? 'error' : 'loading'
}

/**
 * v5 W9（方案 6.7）：没配模型时只显示一行“配置后可以问这些问题”加 3 个示例（不再展示 6 张能力卡）。
 * 示例按当前页面给出，最多 3 条。
 */
export function aiSetupExamples(ctx: AIPageContext | null | undefined): string[] {
  return quickPrompts(ctx).slice(0, 3)
}

/** 历史会话列表里的时间：今天写“今天 14:30”，今年写“12-17 14:30”，更早写“2025-12-17”（北京时间）。 */
export function aiSessionWhen(iso: string, now: number = Date.now()): string {
  const t = Date.parse(iso)
  if (!Number.isFinite(t)) return ''
  const bj = (ms: number) => new Date(ms + 8 * 3600_000).toISOString()
  const at = bj(t)
  const today = bj(now)
  if (at.slice(0, 10) === today.slice(0, 10)) return `今天 ${at.slice(11, 16)}`
  if (at.slice(0, 4) === today.slice(0, 4)) return `${at.slice(5, 10)} ${at.slice(11, 16)}`
  return at.slice(0, 10)
}

// ---- v4 P13：从任意位置打开 AI 抽屉（⌘K“问 AI”、术语举例等）----

export const AI_ASK_EVENT = 'mt-ask-ai'

/** 打开顶栏 AI 抽屉；question 非空时在模型已配置的情况下直接带当前页面上下文发送。 */
export function openAIDrawer(question = ''): void {
  if (typeof window === 'undefined' || typeof CustomEvent === 'undefined') return
  window.dispatchEvent(new CustomEvent(AI_ASK_EVENT, { detail: { question } }))
}

/**
 * v5 W9：问 AI 抽屉的全屏模式（替代原 AI 工作台页）。从别处打开全屏（例如 W11 把旧地址 #/research/ai 跳到当前页）：
 * 调 openAIFullscreen(会话号)。抽屉是懒加载的，所以先把请求记在 sessionStorage，抽屉挂载后或收到事件时取走。
 */
export const AI_FULLSCREEN_EVENT = 'mt-ai-fullscreen'
export const AI_FULLSCREEN_PENDING_KEY = 'mt-ai-fullscreen-pending'

export function openAIFullscreen(sessionId?: number): void {
  if (typeof window === 'undefined' || typeof CustomEvent === 'undefined') return
  try { window.sessionStorage.setItem(AI_FULLSCREEN_PENDING_KEY, sessionId && sessionId > 0 ? String(sessionId) : '0') } catch { /* 隐私模式下忽略 */ }
  openAIDrawer()
  window.dispatchEvent(new CustomEvent(AI_FULLSCREEN_EVENT))
}

/** 解析全屏请求：null 表示没有请求；0 表示全屏但不指定会话；正整数是要打开的会话号。 */
export function parseFullscreenRequest(raw: string | null | undefined): number | null {
  if (raw == null || raw === '') return null
  const id = Number(raw)
  return Number.isInteger(id) && id >= 0 ? id : null
}

/** 抽屉当前会话（sessionStorage，刷新页面后接着聊）。 */
export const AI_DRAWER_SESSION_KEY = 'mt-ai-drawer-session'

/** 按页面给出的快捷提问。 */
export function quickPrompts(ctx: AIPageContext | null | undefined): string[] {
  const code = ctx?.code
  if (ctx?.page === 'quote' && code) {
    return [`${code} 当前估值处于历史什么位置？`, `${code} 最近有哪些重要公告、新闻和解禁事件？`, `总结 ${code} 的研报一致预期与互动问答要点`]
  }
  if (ctx?.page === 'sim') return ['复盘当前模拟盘账户的持仓集中度与近期交易', '当前持仓股近期有哪些风险事件？']
  if (ctx?.page === 'portfolio') return ['分析当前组合的行业归因与集中度', '组合持仓近期有哪些需要关注的公告与事件？']
  if (ctx?.page === 'us' && code) return [`${code} 最近走势和均线位置怎么样？`, '美股大盘（标普、纳指）现在什么情况？', `${code} 和热门中概股比强还是弱？`]
  if (ctx?.page === 'us') return ['美股大盘（标普、纳指）现在什么情况？', '热门中概股今天谁强谁弱？']
  if (ctx?.page === 'crypto' && ctx.symbol) return [`${ctx.symbol} 当前资金费率、持仓量与多空比是否过热？`, '加密市场当前整体情绪如何？']
  if (ctx?.page === 'crypto') return ['加密市场当前整体情绪如何？', 'BTC 多周期趋势共振怎么样？']
  return ['今天大盘温度和宽基估值处于什么位置？', '按低估值高股息筛选 10 只股票', '最近的宏观利率与社融数据说明了什么？']
}

export const TOOL_LABELS: Record<string, string> = {
  get_market_overview: '大盘总览',
  get_stock_profile: '个股档案',
  get_stock_news_and_events: '新闻与事件',
  get_stock_research_and_qa: '研报与问答',
  query_screener: '选股器',
  get_portfolio_and_sim: '组合与模拟盘',
  get_crypto_derivatives: '加密衍生品',
  get_macro_snapshot: '宏观快照',
  run_custom_backtest_preview: '自定义回测试算',
  run_multifactor_preview: '多因子试算',
  search_research_notes: '研究笔记检索',
  get_track_record: '信号表现',
  get_market_cloud_summary: '行业云图摘要',
  get_unusual_moves: '盘中异动',
  get_market_news: '全市场重要资讯',
  get_data_health: '数据健康',
  get_us_security: '美股个股',
  get_us_market_overview: '美股大盘',
  get_crypto_market_overview: '加密市场概况',
}

export function toolLabel(name: string): string {
  return TOOL_LABELS[name] ?? name
}

/** 研究笔记归属：个股 → stock:代码，美股 → us:代码，加密页 → crypto:交易对，组合 → portfolio:id，其余 general。 */
export function noteTarget(ctx: AIPageContext | null | undefined): string {
  if (ctx?.code && (ctx.kind === 'stock' || !ctx.kind)) return `stock:${ctx.code}`
  if (ctx?.code && ctx.kind === 'fund') return `fund:${ctx.code}`
  if (ctx?.code && ctx.kind === 'us') return `us:${ctx.code}` // 与美股页“笔记”标签同一个归属
  if (ctx?.page === 'crypto' && ctx.symbol) return `crypto:${ctx.symbol}` // v8-G2：与加密页“笔记”标签同一个归属（不带交易所）
  if (ctx?.portfolioId) return `portfolio:${ctx.portfolioId}`
  return 'general'
}

const THINK_OPEN = '<think>'
const THINK_CLOSE = '</think>'

/**
 * 去掉模型夹带在正文开头的思考块（v6 尾项；后端已剥过，这里兜底流式中途与旧会话）。规则与后端 SplitThink 相同，
 * 只认模型输出格式，正文里正常提到这两个标签不剥：
 * - 正文（去掉开头空白后）以 <think> 开头：到 </think> 为止隐藏；还没有 </think>（还在思考或被截断）整段隐藏；
 * - 模板预填了 <think>、只有结尾标签：第一个 </think> 前面没有 <think>、前一个字符不是反引号、后面紧跟换行或就是结尾时，
 *   连同之前的内容隐藏。
 * streaming 时开头只有 <think> 的半截、或末尾可能是 </think> 的半截先不显示，等下一个增量再定。
 */
export function stripThink(text: string, streaming = false): string {
  if (!text || !text.includes('<')) return text
  const body = text.replace(/^\s+/, '')
  if (body.startsWith(THINK_OPEN)) {
    const end = body.indexOf(THINK_CLOSE, THINK_OPEN.length)
    return end < 0 ? '' : body.slice(end + THINK_CLOSE.length).replace(/^\s+/, '')
  }
  if (streaming && THINK_OPEN.startsWith(body)) return ''
  const close = text.indexOf(THINK_CLOSE)
  if (close >= 0 && !text.slice(0, close).includes(THINK_OPEN) && text[close - 1] !== '`') {
    const after = text.slice(close + THINK_CLOSE.length)
    if (after === '' || after[0] === '\n' || after[0] === '\r') return after.replace(/^\s+/, '')
  }
  if (streaming && !text.includes(THINK_OPEN)) {
    for (let n = THINK_CLOSE.length - 1; n > 1; n--) {
      if (text.endsWith(THINK_CLOSE.slice(0, n))) return text.slice(0, text.length - n)
    }
  }
  return text
}

/** 会话导出为 Markdown 文本。 */
export function conversationMarkdown(title: string, messages: { role: string; content: string; tools?: { tool: string; ok?: boolean }[] }[], exportedAt = ''): string {
  const out = [`# ${title || 'AI 投研对话'}`, '']
  if (exportedAt) out.push(`> 导出时间：${exportedAt}`, '')
  for (const m of messages ?? []) {
    const content = m?.role === 'assistant' ? stripThink(m.content) : m?.content
    if (!content) continue
    out.push(m.role === 'user' ? '## 提问' : '## AI 副驾', '', content, '')
    const tools = (m.tools ?? []).map((t) => `${toolLabel(t.tool)}${t.ok === false ? '（失败）' : ''}`)
    if (m.role === 'assistant' && tools.length) out.push(`> 调用的本地工具：${tools.join('、')}`, '')
  }
  out.push('---', '', '*以上内容由 AI 基于本地数据生成，不构成投资建议。*', '')
  return out.join('\n')
}

/** 规范化服务端保存的工具轨迹。 */
export function normalizeToolCalls(raw: unknown): ChatTool[] {
  if (!Array.isArray(raw)) return []
  return raw.filter((t) => t && typeof t.tool === 'string').map((t, i) => ({
    callId: String(t.callId ?? `saved-${i}`),
    step: Number(t.step) || 0,
    tool: t.tool,
    args: typeof t.args === 'string' ? t.args : '',
    ok: t.ok === true,
    error: typeof t.error === 'string' ? t.error : '',
    durationMs: Number(t.durationMs) || 0,
    running: false,
  }))
}
