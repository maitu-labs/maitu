// 共享状态组件（StateViews / Panel / KpiStrip）的纯逻辑，可在 Node 里直接测试。

/** 拼接 class，忽略空值。 */
export function cx(...parts: Array<string | false | null | undefined>): string {
  return parts.filter(Boolean).join(' ')
}

/** 站内 hash 路由，例如 "#/data"。 */
export type HashHref = `#/${string}`

/** 把任意错误值转成一行可读的摘要。 */
export function errorMessage(error: unknown): string {
  if (error instanceof Error) return error.message || error.name
  if (typeof error === 'string') return error
  if (error == null) return ''
  try {
    return String(error)
  } catch {
    return '未知错误'
  }
}

/** 是否真的有错误需要展示：空串、null、undefined、false 都视为无错误。 */
export function hasError(error: unknown): boolean {
  return error !== undefined && error !== null && error !== false && error !== ''
}

/**
 * 空状态 / 面板操作里的链接只允许站内 hash 路由；类型上已限定为 `#/…`，
 * 这里再做一次运行时兜底，防止外部数据拼出 javascript: 等链接。
 * 已登记为 local/safe-external-link 规则的站内链接函数。
 */
export function hashHref(href: string): HashHref {
  return href.startsWith('#/') ? (href as HashHref) : '#/'
}

export type PanelStatus = 'error' | 'loading' | 'empty' | 'ready'

/** 面板显示哪一种状态：错误优先，其次加载中，再次空数据。 */
export function panelStatus({ loading, error, empty }: { loading?: boolean; error?: unknown; empty?: unknown }): PanelStatus {
  if (hasError(error)) return 'error'
  if (loading) return 'loading'
  if (empty) return 'empty'
  return 'ready'
}

/** KPI 数值配色：A 股红涨绿跌（up/down）、美股绿涨红跌（us-up/us-down），以及通用语义色。 */
export type KpiTone = 'up' | 'down' | 'us-up' | 'us-down' | 'ok' | 'warn' | 'bad' | 'muted' | ''

const TONE_CLASS: Record<KpiTone, string> = {
  up: 'up',
  down: 'down',
  'us-up': 'us-up',
  'us-down': 'us-down',
  ok: 'text-[var(--ok)]',
  warn: 'text-[var(--warn)]',
  bad: 'text-[var(--bad)]',
  muted: 'text-[var(--ink-2)]',
  '': '',
}

export function kpiToneClass(tone: KpiTone | undefined): string {
  return tone ? TONE_CLASS[tone] : ''
}

/** 按数值正负给出 A 股涨跌色；|x| < eps 视为持平。 */
export function toneOf(value: number | null | undefined, eps = 0.0005): KpiTone {
  if (value == null || !Number.isFinite(value) || Math.abs(value) < eps) return ''
  return value > 0 ? 'up' : 'down'
}

// ---- 方案 11.4：全站统一的 5 种数据状态（Loading / Empty / Insufficient / Stale / Error） ----

export type DataState = 'error' | 'loading' | 'insufficient' | 'empty' | 'stale' | 'ready'

/**
 * 面板该显示哪一种数据状态。优先级：错误 > 加载中 > 数据不足 > 空 > 过期 > 正常。
 * “数据不足”排在“空”前面：后端明确说样本不够时，空表的真正原因是缺数据，而不是“没有内容”。
 * “过期”不阻断内容：调用方在内容上方叠加 StaleState 提示。
 */
export function dataState({ loading, error, insufficient, empty, stale }: {
  loading?: boolean; error?: unknown; insufficient?: unknown; empty?: unknown; stale?: unknown
}): DataState {
  if (hasError(error)) return 'error'
  if (loading) return 'loading'
  if (insufficient) return 'insufficient'
  if (empty) return 'empty'
  if (stale) return 'stale'
  return 'ready'
}

/** 后端统计类接口的样本标志：`sufficient:false` 时 `reason` 用白话写缺什么（含当前与需要的数量）。 */
export type Sufficiency = { sufficient?: boolean; reason?: string }

/** 只有后端明确返回 `sufficient:false` 才算数据不足；旧接口没有该字段时按充足处理，不靠前端猜。 */
export function isInsufficient(value: Sufficiency | null | undefined): boolean {
  return value?.sufficient === false
}

/** 常见原始错误串到白话的映射；原文保留在折叠的技术细节里。 */
const PLAIN_ERRORS: { test: RegExp; text: string }[] = [
  { test: /context deadline exceeded|deadline exceeded|timed? ?out|\btimeout\b/i, text: '数据源响应超时，可能是上游网络较慢，稍后重试通常可以恢复' },
  { test: /failed to fetch|networkerror|network error|load failed|connection refused|ECONNREFUSED|ECONNRESET|\bEOF\b/i, text: '网络连接失败，请检查服务是否在运行或网络是否通畅' },
  { test: /\b(http|status)\s*(500|502|503|504)\b|\b(502|503|504) (Bad Gateway|Service Unavailable|Gateway Timeout)/i, text: '数据源暂时不可用，稍后会自动重试' },
  { test: /\b(http|status)\s*429\b|too many requests|rate limit/i, text: '请求过于频繁，数据源暂时限流，请稍后再试' },
  { test: /\b(http|status)\s*401\b|unauthorized/i, text: '登录已过期，请重新登录' },
  { test: /\b(http|status)\s*403\b|forbidden/i, text: '数据源拒绝了请求（可能是访问过于频繁），稍后会自动重试' },
]

/**
 * 把错误值拆成“白话摘要 + 技术细节”。能识别的原始错误串（如 context deadline exceeded）换成白话，
 * 原文放进 detail 供折叠展示；识别不了的（通常已经是中文业务文案）原样作为摘要，detail 为空。
 */
export function plainError(error: unknown): { message: string; detail: string } {
  const raw = errorMessage(error).trim()
  if (!raw) return { message: '', detail: '' }
  const hit = PLAIN_ERRORS.find((item) => item.test.test(raw))
  return hit ? { message: hit.text, detail: raw } : { message: raw, detail: '' }
}

/** “0 墙 / — 墙”里算作没有数据的值：空值、NaN、0，以及占位文本“—”“-”“”。 */
export function isBlankValue(value: unknown): boolean {
  if (value === null || value === undefined) return true
  if (typeof value === 'number') return !Number.isFinite(value) || value === 0
  if (typeof value === 'string') {
    const text = value.trim()
    return text === '' || text === '—' || text === '-' || text === '--'
  }
  return false
}

/**
 * DataTable requireData 的判定：有行、至少有一个数值列，而且所有数值列的所有取值都是 0 或空。
 * 只看数值列（取值全是 number / 空的列），代码、名称这类文本列不参与。没有行时返回 false（那是“空”，不是“数据不足”）。
 */
export function lacksData<T>(rows: readonly T[], accessors: readonly ((row: T) => unknown)[]): boolean {
  if (rows.length === 0) return false
  let numericColumns = 0
  for (const accessor of accessors) {
    const values = rows.map(accessor)
    const numeric = values.every((value) => value === null || value === undefined || typeof value === 'number')
    if (!numeric) continue
    numericColumns++
    if (values.some((value) => !isBlankValue(value))) return false
  }
  return numericColumns > 0
}

// ---- v5 Panel 的 meta（方案 4.5：区块副标题只写“范围 + 时间”，不超过 12 个字）----

/** 区块副标题（Panel 的 meta）最多几个字。 */
export const PANEL_META_MAX = 12

type NodeLike = { props?: { children?: unknown } } | string | number | boolean | null | undefined | NodeLike[]

/** 取 React 节点里的纯文本（字符串、数字、数组、元素的 children），给字数检查用。 */
export function nodeText(node: unknown): string {
  if (node == null || typeof node === 'boolean') return ''
  if (typeof node === 'string' || typeof node === 'number') return String(node)
  if (Array.isArray(node)) return node.map(nodeText).join('')
  if (typeof node === 'object' && 'props' in (node as object)) return nodeText((node as { props?: { children?: NodeLike } }).props?.children)
  return ''
}

/**
 * 按“字”数：一个汉字算 1 个字，一串连续的字母数字（“12-18”“PE(TTM)”里的“PE”、“3.5%”）算 1 个字，空格与标点不算。
 * 例：“自选 9 · 持仓 5 · 12-18 收盘”= 自选(2) 9(1) 持仓(2) 5(1) 12-18(1) 收盘(2) = 9 个字。
 */
export function metaLength(text: string): number {
  const han = text.match(/\p{Script=Han}/gu)?.length ?? 0
  const words = text.match(/[A-Za-z0-9][A-Za-z0-9.,:%/+\-−]*/g)?.length ?? 0
  return han + words
}

/** 副标题超过上限时返回告警文字（开发环境在控制台提示），否则返回空串。 */
export function metaWarning(meta: unknown, title?: unknown): string {
  const text = nodeText(meta).trim()
  if (!text) return ''
  const n = metaLength(text)
  if (n <= PANEL_META_MAX) return ''
  const name = nodeText(title).trim()
  return `[Panel] ${name ? `“${name}”的` : ''}副标题有 ${n} 个字（上限 ${PANEL_META_MAX}）：“${text}”。只写“范围 + 时间”，其余说明收进 ⓘ（v5 方案 4.5）。`
}
