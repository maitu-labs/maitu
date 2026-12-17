// V0 产品体验评审：自动检查的纯函数（不依赖 playwright 与 DOM）。
// 浏览器端（extract.mjs）只负责把页面上的表格、列表、标题和首屏区块提取成纯数据，
// 判定逻辑全部放在这里，由 web/src/uxReviewChecks.test.mjs 在 CI 中覆盖。
// 规则口径见 docs/ux-review/README.md 第 5 节。

// ---------------------------------------------------------------------------
// 裸代码：表格或列表行里出现 6 位证券代码，但同一处没有中文名称。
// ---------------------------------------------------------------------------

// 6 位代码：前后不能紧挨数字、小数点、冒号、斜杠、连字符、逗号或百分号（排除 338812.00、19.81/338812、日期与时间）。
// 允许 sh/sz/bj 前缀与 .SH/.SZ/.BJ 后缀。
export const CODE_SOURCE = String.raw`(?<![\d.:/\-,%A-Za-z])(?:sh|sz|bj|SH|SZ|BJ)?([0-9]{6})(?:\.(?:SH|SZ|BJ|sh|sz|bj))?(?![\d.:/\-,%])`

// A 股、场内基金、北交所与常见指数的首位：0/1/2/3/4/5/6/8/9 都可能出现，7 开头的 6 位数在 A 股不是证券代码。
const VALID_FIRST_DIGIT = /^[012345689]/

export function findCodes(text) {
  const out = []
  const re = new RegExp(CODE_SOURCE, 'g')
  let m
  while ((m = re.exec(String(text ?? ''))) !== null) {
    if (VALID_FIRST_DIGIT.test(m[1])) out.push(m[1])
  }
  return out
}

// 不算“名称”的中文词：证券类别、操作按钮、列名和状态词。
const NOT_NAME_WORDS = [
  '场外基金', '场内基金', '可转债', '股票', '指数', '基金', '债券', '港股', '美股',
  '加入自选', '取消自选', '自选', '持仓', '查看', '详情', '看盘', '模拟盘', '带入', '删除', '移除', '添加', '分时', '日线', 'K线', 'K 线',
  '名称', '代码', '简称', '证券', '标的', '品种', '同步中', '待同步',
]

/** 名称是否同步中（V1 约定的“代码（名称同步中）”过渡态）。 */
export function isPendingName(text) {
  return /名称\s*(?:同步|待同步|获取|补齐)中|名称待同步/.test(String(text ?? ''))
}

/** 去掉代码、类别词与操作词后，是否还有至少 2 个连续汉字（视为证券名称）。 */
export function hasNameToken(text, code = '') {
  let s = String(text ?? '')
  if (code) s = s.split(code).join(' ')
  for (const word of NOT_NAME_WORDS) s = s.split(word).join(' ')
  // 至少 2 个连续汉字；或 300ETF、500LOF 这类字母数字组成的基金简称。
  return /\p{Script=Han}{2,}/u.test(s) || /(?<![A-Za-z])\d{0,4}(?:ETF|LOF|REITs?)(?![A-Za-z])/i.test(s)
}

/**
 * 判定一次代码出现是否“裸代码”。
 * occurrence: { code, context, nameCells? }
 *   context   代码所在单元格（或列表里代码所在的最小元素及其父级短文本）
 *   nameCells 同一行中表头为“名称/简称/证券/股票…”的单元格文本（可为空）
 * 返回 'named' | 'pending' | 'bare'。
 */
export function classifyCodeOccurrence({ code, context, nameCells = [] }) {
  const texts = [context, ...nameCells]
  if (texts.some((text) => hasNameToken(text, code))) return 'named'
  if (texts.some(isPendingName)) return 'pending'
  return 'bare'
}

/** 汇总：输入 extract 得到的 occurrences，输出裸代码与名称同步中的明细（同一 where+code 去重）。 */
export function findBareCodes(occurrences) {
  const bare = []
  const pending = []
  const seen = new Set()
  for (const occ of occurrences ?? []) {
    const key = `${occ.where ?? ''}|${occ.code}`
    if (seen.has(key)) continue
    const verdict = classifyCodeOccurrence(occ)
    if (verdict === 'named') continue
    seen.add(key)
    const item = { where: occ.where ?? '', code: occ.code, sample: truncate(occ.rowText ?? occ.context, 80) }
    ;(verdict === 'bare' ? bare : pending).push(item)
  }
  return { bare, pending }
}

// ---------------------------------------------------------------------------
// 0 墙：一个表格里超过 50% 的数值单元格是 0、0.0%、0.000、0/0 或“—”。
// ---------------------------------------------------------------------------

const PLACEHOLDER = /^(?:—|－|-|--|–|——|N\/A|n\/a|NaN|暂无|无数据)$/
// 复合单元格里的标签：Q1…Q5、1M:…12M:、5日:、20D 等，先去掉再取数字。
const CELL_LABEL = /(?:\bQ\d{1,2}\b|\b\d{1,3}[MDWY]\b|\d{1,3}(?:日|月|周|年))\s*[:：]?/g
const NUMBER = /[+\-−]?\d+(?:,\d{3})*(?:\.\d+)?/g
const UNIT = /[%‰亿万元手股倍次只天个bpBP×x°]|bp/g
const DATE_OR_TIME = /\d{4}-\d{1,2}-\d{1,2}|\d{4}\/\d{1,2}\/\d{1,2}|\b\d{1,2}:\d{2}(?::\d{2})?\b/

/**
 * 单元格分类：'zero'（数值 0，如 0、0.0%、0.000、0/0）、'placeholder'（“—”“暂无”等占位符）、
 * 'number'（非零数值）、'text'（文字、日期、时间、证券代码，不是数值单元格）。
 */
export function classifyCell(raw) {
  const text = String(raw ?? '').replace(/\s+/g, ' ').trim()
  if (!text) return 'text'
  if (PLACEHOLDER.test(text)) return 'placeholder'
  if (DATE_OR_TIME.test(text)) return 'text'
  const stripped = text.replace(CELL_LABEL, ' ')
  const numbers = stripped.match(NUMBER)
  if (!numbers) return 'text'
  // 去掉数字、单位与分隔符后还剩文字，说明是文本单元格（名称、说明等）。
  const rest = stripped.replace(NUMBER, ' ').replace(UNIT, ' ').replace(/[\s/·,，()（）~～:：|+\-−—]/g, '')
  if (rest.length > 0) return 'text'
  // 单独一个 6 位整数多半是证券代码，不算数值。
  if (numbers.length === 1 && /^\d{6}$/.test(numbers[0])) return 'text'
  return numbers.every((n) => Number(n.replace(/[,+]/g, '').replace('−', '-')) === 0) ? 'zero' : 'number'
}

/**
 * table: { where, rows: [[{ text, header }]] }
 * 返回 { where, numericCells, zeroCells, ratio, isWall, zeroRows }。
 * - 行表头（th）不计入。
 * - 按列判断：一列里只要有文字单元格（名称、来源、日期等），这一列就是文字列，其中的“—”不计入；
 *   只有数值与占位符的列才计入，因此整列都是“—”的数值表（如 ETF 热度）仍会被判为 0 墙。
 * - 数值单元格少于 minCells 的小表不判墙。
 * - zeroRows：至少 3 个数值单元格且全部为 0 或“—”的行数（如回测对比表里整行为 0 的策略）。
 */
export function zeroWallStats(table, { minCells = 6, threshold = 0.5 } = {}) {
  const rows = (table?.rows ?? []).map((row) => row.map((cell) => (cell.header ? 'header' : classifyCell(cell.text))))
  const textColumns = new Set()
  for (const row of rows) row.forEach((kind, i) => { if (kind === 'text') textColumns.add(i) })
  let numericCells = 0
  let zeroCells = 0
  let zeroRows = 0
  for (const row of rows) {
    let rowNumeric = 0
    let rowZero = 0
    row.forEach((kind, i) => {
      if (kind === 'header' || kind === 'text' || textColumns.has(i)) return
      rowNumeric += 1
      if (kind !== 'number') rowZero += 1
    })
    numericCells += rowNumeric
    zeroCells += rowZero
    if (rowNumeric >= 3 && rowZero === rowNumeric) zeroRows += 1
  }
  const ratio = numericCells ? zeroCells / numericCells : 0
  return { where: table?.where ?? '', numericCells, zeroCells, ratio: Math.round(ratio * 1000) / 1000, isWall: numericCells >= minCells && ratio > threshold, zeroRows }
}

export function findZeroWalls(tables, options) {
  return (tables ?? []).map((table) => zeroWallStats(table, options)).filter((stats) => stats.isWall)
}

/** 不构成 0 墙、但有整行为 0 的表格（P2，提示“这一行是真 0 还是缺数据”）。 */
export function findZeroRows(tables, options) {
  return (tables ?? []).map((table) => zeroWallStats(table, options)).filter((stats) => !stats.isWall && stats.zeroRows > 0)
}

// ---------------------------------------------------------------------------
// 原始错误串：页面可见文本里出现程序内部的错误或空值。
// ---------------------------------------------------------------------------

export const RAW_ERROR_PATTERNS = [
  { key: 'undefined', re: /(?<![A-Za-z_])undefined(?![A-Za-z_])/g },
  { key: 'NaN', re: /(?<![A-Za-z_])NaN(?![A-Za-z_])/g },
  { key: '[object Object]', re: /\[object Object\]/g },
  { key: 'context deadline exceeded', re: /context deadline exceeded/gi },
  { key: 'context canceled', re: /context canceled/gi },
  { key: 'i/o timeout', re: /i\/o timeout/gi },
  { key: 'connection refused', re: /connection refused/gi },
  { key: 'connection reset', re: /connection reset by peer/gi },
  { key: 'no such host', re: /no such host/gi },
  { key: 'unexpected EOF', re: /unexpected EOF/g },
  { key: 'panic', re: /\bpanic:/g },
  { key: 'Infinity', re: /(?<![A-Za-z_])-?Infinity(?![A-Za-z_])/g },
  // v4 P0：任务日志里的英文错误（数据健康页“当前任务”日志、修复反馈）。长串优先：已被上面
  // “context deadline exceeded”“unexpected EOF”覆盖的位置用后顾排除，同一处不重复计数。
  { key: 'deadline exceeded', re: /(?<!context )deadline exceeded/gi },
  { key: 'EOF', re: /(?<!unexpected )(?<![A-Za-z_])EOF(?![A-Za-z_])/g },
  { key: 'dial tcp', re: /\bdial tcp\b/gi },
  { key: 'Client.Timeout', re: /Client\.Timeout exceeded/g },
  { key: 'TLS handshake timeout', re: /TLS handshake timeout/gi },
  { key: 'HTTP 状态码', re: /\bstatus code:? [45]\d\d\b/gi },
]

export function findRawErrors(text) {
  const source = String(text ?? '')
  const hits = []
  for (const { key, re } of RAW_ERROR_PATTERNS) {
    re.lastIndex = 0
    let m
    while ((m = re.exec(source)) !== null) {
      const start = Math.max(0, m.index - 24)
      const end = Math.min(source.length, m.index + m[0].length + 24)
      hits.push({ key, snippet: source.slice(start, end).replace(/\s+/g, ' ').trim() })
      if (hits.filter((hit) => hit.key === key).length >= 5) break
    }
  }
  return hits
}

/** 原始 JSON：页面上直接摊开的 {"key":…} 结构（例如操作记录把审计明细原样显示）。 */
export function findRawJson(text) {
  const source = String(text ?? '')
  const re = /\{\s*"[A-Za-z_][A-Za-z0-9_]*"\s*:/g
  const hits = []
  let m
  while ((m = re.exec(source)) !== null && hits.length < 5) {
    hits.push({ key: 'JSON', snippet: source.slice(m.index, m.index + 60).replace(/\s+/g, ' ').trim() })
  }
  return hits
}

// ---------------------------------------------------------------------------
// v4 P0：就地帮助覆盖（方案 9 节②、11.4）。
// 每个面板级 data-ux-block 应有帮助条目：区块自身或其内部（面板标题的 ⓘ）带 data-help-key。
// 整页没有任何 data-help-key 时记为“未接入”（P3 合入、各页面包挂上 ⓘ 之前的常态），不逐块报问题。
// ---------------------------------------------------------------------------

/** 不是“面板”的条目级标记：每条资讯、每张卡片、单个数字等，不要求单独的帮助条目。 */
export const ITEM_LEVEL_BLOCKS = new Set([
  'news-item', 'research-card', 'preset', 'risk-quota', 'notification', 'last-price', 'quote-status', 'health-fix',
  'module-enable', 'settings-group', 'run-backtest', 'factor-research-tab', 'conclusion', 'panel-conclusion', 'track-record',
  'search', 'market-status', 'health-dot', 'news-bell', 'research-summary', 'rebalance', 'condition-chip', 'cloud-tile',
  'ai-cite', 'undo', 'timing-zero-reason', 'conclusion-overview', 'position-verdict',
  'ma-periods', // v4 P17：K 线工具栏里的均线周期下拉，是控件不是面板
])

/**
 * blocks: [{ key, helpKey, panel }]（extract.mjs 的 extractUxSignals 输出）。
 * 返回 { status: 'not-wired' | 'ok' | 'partial' | 'none', total, covered, missing: [key] }。
 */
export function evaluateHelpCoverage(blocks) {
  const panels = []
  const seen = new Set()
  for (const block of blocks ?? []) {
    if (!block?.key || ITEM_LEVEL_BLOCKS.has(block.key) || !block.panel) continue
    if (seen.has(block.key)) {
      // 同一种区块出现多次（例如每个设置分组）：任一处有帮助即算覆盖。
      if (block.helpKey) panels.find((p) => p.key === block.key).helpKey = block.helpKey
      continue
    }
    seen.add(block.key)
    panels.push({ key: block.key, helpKey: block.helpKey || '' })
  }
  const anyHelp = (blocks ?? []).some((block) => block?.helpKey)
  const covered = panels.filter((p) => p.helpKey).length
  const missing = panels.filter((p) => !p.helpKey).map((p) => p.key)
  if (!panels.length) return { status: 'none', total: 0, covered: 0, missing: [] }
  if (!anyHelp) return { status: 'not-wired', total: panels.length, covered: 0, missing }
  return { status: missing.length ? 'partial' : 'ok', total: panels.length, covered, missing }
}

// ---------------------------------------------------------------------------
// v4 P0：AI 卡片必须可核对（方案 8.2、11.2 维度 I、11.4）。
// 卡片要么有引用标记（悬停看原值与来源），要么明确标“规则摘要”；两者都没有记 P1。
// ---------------------------------------------------------------------------

/** card: { where, text, cites, rule, source }。返回 'cited' | 'rule' | 'unmarked'。 */
export function classifyAICard(card) {
  if ((card?.cites ?? 0) > 0) return 'cited'
  if (card?.rule || card?.source === 'rule' || /规则摘要/.test(String(card?.text ?? ''))) return 'rule'
  return 'unmarked'
}

export function findUnmarkedAICards(cards) {
  return (cards ?? []).filter((card) => classifyAICard(card) === 'unmarked').map((card) => ({ where: card.where ?? '', sample: truncate(card.text, 80) }))
}

// ---------------------------------------------------------------------------
// v4 P0：设置页（方案 2.4、7.10、决策 D5）。每个分组“保存”按钮 ≤1 个；不出现浏览器原生英文文件框。
// ---------------------------------------------------------------------------

/** saveButtons: [{ text, where }]；fileInputs: [{ where, native }]。返回发现列表。 */
export function evaluateSettingsGroup({ group = '', saveButtons = [], fileInputs = [] } = {}) {
  const findings = []
  if (saveButtons.length > 1) {
    findings.push({ kind: 'multiSave', group, count: saveButtons.length, sample: saveButtons.map((b) => b.text).join('、').slice(0, 120) })
  }
  for (const input of fileInputs) {
    if (input.native) findings.push({ kind: 'nativeFile', group, count: 1, sample: `原生文件选择框（Choose File / No file chosen）@ ${input.where}` })
  }
  return findings
}

// ---------------------------------------------------------------------------
// v4 P0：每次导航的外壳请求数与首屏 API 数（方案 10.2、10.4）。
// ---------------------------------------------------------------------------

/** 外壳接口的路径：每个页面都会发的那一批（方案 10.2 的 13 个 + P1 的 bootstrap + P16 的 pm）。 */
export const SHELL_API_PATHS = [
  '/api/auth/status', '/api/config', '/api/modules', '/api/market/status', '/api/jobs/current', '/api/data/health',
  '/api/news', '/api/news/counts', '/api/alerts/logs', '/api/alerts/watch-status', '/api/bootstrap', '/api/pm',
]
/**
 * v4 P17：外壳真正发出的请求（与 web/src/api/bootstrap.ts 的 BOOTSTRAP_COVERED 一致，查询参数按键名排序后精确匹配）。
 * 页面自己的请求即使落在外壳路径上（资讯页的 /api/news 列表、看盘的 /api/alerts/logs?limit=50、数据健康的 /api/config、
 * 模拟盘的 /api/news?codes=），也不算外壳，单独记为 pageOwn。/api/bootstrap 与 /api/news/counts 不看查询参数。
 */
export const SHELL_API_KEYS = [
  '/api/auth/status', '/api/modules', '/api/market/status', '/api/jobs/current', '/api/data/health',
  '/api/news?category=mine&collapse=cluster&limit=20&minImportance=1&unread=1',
  '/api/news?category=all&collapse=cluster&limit=50&minImportance=2&unread=1',
  '/api/alerts/watch-status', '/api/alerts/logs?limit=1', '/api/pm', '/api/us/status',
]
const SHELL_ANY_QUERY = ['/api/bootstrap', '/api/news/counts']
/** 长连接与流式接口不计入首屏 API 数（SSE 一直挂着，计入会让数字随观察时长变化）。 */
export const STREAM_API_PATHS = ['/api/stream', '/api/ai/chat', '/api/ai/stream']

export const REQUEST_BUDGET = { shell: 1, todayApi: 6 }

function apiPath(url) {
  try {
    return new URL(url, 'http://x').pathname.replace(/\/+$/, '')
  } catch {
    return ''
  }
}

/** 路径 + 按键名排序的查询参数（与前端 canonicalPath 同一规则）。 */
export function apiKey(url) {
  try {
    const u = new URL(url, 'http://x')
    const path = u.pathname.replace(/\/+$/, '')
    const params = [...u.searchParams].sort(([a, av], [b, bv]) => (a < b ? -1 : a > b ? 1 : av < bv ? -1 : av > bv ? 1 : 0))
    const query = new URLSearchParams(params).toString()
    return query ? `${path}?${query}` : path
  } catch {
    return ''
  }
}

/**
 * urls: 一次导航（goto 或点击）期间发出的请求 URL。
 * 返回 { api, shell, stream, pageOwn, shellByPath: { key: n }, duplicates: [key] }。
 * shell 只数外壳真正发出的请求（SHELL_API_KEYS 精确匹配 + bootstrap、news/counts）；
 * 落在外壳路径上但查询参数不同的页面自身请求记入 pageOwn，不算外壳（v4 P17 修正口径）。
 */
export function classifyApiRequests(urls) {
  let api = 0
  let shell = 0
  let stream = 0
  let pageOwn = 0
  const shellByPath = {}
  for (const url of urls ?? []) {
    const path = apiPath(url)
    if (!path.startsWith('/api/')) continue
    if (STREAM_API_PATHS.some((p) => path === p || path.startsWith(`${p}/`))) { stream += 1; continue }
    api += 1
    const key = SHELL_ANY_QUERY.includes(path) ? path : apiKey(url)
    if (SHELL_ANY_QUERY.includes(path) || SHELL_API_KEYS.includes(key)) {
      shell += 1
      shellByPath[key] = (shellByPath[key] ?? 0) + 1
    } else if (SHELL_API_PATHS.includes(path)) {
      pageOwn += 1
    }
  }
  const duplicates = Object.entries(shellByPath).filter(([, n]) => n > 1).map(([p]) => p)
  return { api, shell, stream, pageOwn, shellByPath, duplicates }
}

/** 超出目标值的记 P2：外壳请求 >1（任意页面）；首页首屏 API >6。 */
export function requestBudgetFindings(stats, { hash = '' } = {}) {
  const findings = []
  if (!stats) return findings
  if (stats.shell > REQUEST_BUDGET.shell) {
    findings.push({ kind: 'shellRequests', text: `外壳请求 ${stats.shell} 个（目标 ≤${REQUEST_BUDGET.shell}）${stats.duplicates?.length ? `，重复：${stats.duplicates.map((p) => p.replace('/api/', '')).join('、')}` : ''}` })
  }
  if (/^#\/(today|overview)?(?:$|[/?])/.test(hash) && stats.api > REQUEST_BUDGET.todayApi) {
    findings.push({ kind: 'firstScreenApi', text: `首页首屏 API ${stats.api} 个（目标 ≤${REQUEST_BUDGET.todayApi}）` })
  }
  return findings
}

// ---------------------------------------------------------------------------
// v4 P0：性能统计（perf.mjs 用）。中位数与 P75，线性插值。
// ---------------------------------------------------------------------------

export function percentile(values, p) {
  const xs = (values ?? []).filter((v) => typeof v === 'number' && Number.isFinite(v)).sort((a, b) => a - b)
  if (!xs.length) return null
  if (xs.length === 1) return xs[0]
  const rank = (p / 100) * (xs.length - 1)
  const lo = Math.floor(rank)
  const hi = Math.ceil(rank)
  return Math.round((xs[lo] + (xs[hi] - xs[lo]) * (rank - lo)) * 10) / 10
}

export function median(values) {
  return percentile(values, 50)
}

/** samples: [{ page, mode, ...metrics }]，按 page × mode 汇总每个指标的中位数与 P75。 */
export function summarizePerf(samples, metrics = ['dcl', 'key', 'idle', 'requests', 'kb', 'shell', 'api', 'ttfb', 'tls']) {
  const groups = new Map()
  for (const s of samples ?? []) {
    if (s.skipped) continue
    const k = `${s.page}|${s.mode}`
    if (!groups.has(k)) groups.set(k, { page: s.page, mode: s.mode, rounds: 0, protocols: new Set(), samples: [] })
    const g = groups.get(k)
    g.rounds += 1
    g.samples.push(s)
    for (const proto of s.protocols ?? []) g.protocols.add(proto)
  }
  return Array.from(groups.values()).map((g) => {
    const out = { page: g.page, mode: g.mode, rounds: g.rounds, protocols: Array.from(g.protocols).sort() }
    for (const m of metrics) {
      const values = g.samples.map((s) => s[m])
      out[m] = { median: median(values), p75: percentile(values, 75), missing: values.filter((v) => v == null).length }
    }
    return out
  })
}

/**
 * 方案 10.4 的目标值（公网域名、已登录、P75；决策 D6）。单位毫秒或个数。
 * mode: warm = 热上下文（缓存命中），cold = 冷上下文（无缓存）。
 */
export const PERF_TARGETS = [
  { page: 'today', mode: 'warm', metric: 'key', max: 2000, label: '今日关键区块可见（缓存命中）' },
  { page: 'today', mode: 'cold', metric: 'key', max: 4000, label: '今日关键区块可见（冷）' },
  { page: 'watch', mode: 'warm', metric: 'key', max: 2000, label: '看盘现价与五档可见（缓存命中）' },
  { page: 'watch', mode: 'cold', metric: 'key', max: 4000, label: '看盘现价与五档可见（冷）' },
  { page: 'cloud', mode: 'warm', metric: 'key', max: 2500, label: '云图全图画出（缓存命中）' },
  { page: '*', mode: 'cold', metric: 'dcl', max: 2000, label: '冷加载 DOMContentLoaded' },
  { page: '*', mode: '*', metric: 'shell', max: 1, label: '每次导航的外壳请求数' },
  { page: 'today', mode: '*', metric: 'api', max: 6, label: '首页首屏 API 请求数' },
]

/** summary: summarizePerf 的输出。返回 [{ page, mode, label, value, max, pass, text }]（按 P75 判定）。 */
export function evaluatePerfTargets(summary) {
  const out = []
  for (const target of PERF_TARGETS) {
    for (const row of summary ?? []) {
      if (target.page !== '*' && row.page !== target.page) continue
      if (target.mode !== '*' && row.mode !== target.mode) continue
      const value = row[target.metric]?.p75
      if (value == null) continue
      const pass = value <= target.max
      const unit = ['shell', 'api'].includes(target.metric) ? ' 个' : 'ms'
      out.push({
        page: row.page, mode: row.mode, label: target.label, value, max: target.max, pass,
        text: `${target.label} · ${row.page}/${row.mode === 'warm' ? '热' : '冷'}：P75 ${value}${unit}（目标 ≤${target.max}${unit}）`,
      })
    }
  }
  return out
}

// ---------------------------------------------------------------------------
// 首屏四块：首页 1440×900 不滚动时，市场带、我的今天、仓位建议、数据状态是否同时可见。
// ---------------------------------------------------------------------------

export const FIRST_SCREEN_BLOCKS = [
  { key: 'market-strip', label: '市场带' },
  { key: 'my-day', label: '我的今天' },
  { key: 'position', label: '仓位建议' },
  { key: 'data-status', label: '数据状态' },
]

/**
 * blocks: { [key]: { found, top, bottom, via } }，top/bottom 为滚动到顶部时相对视口的像素位置。
 * 区块顶部必须落在视口内（至少露出 24px）才算“首屏可见”。
 */
export function evaluateFirstScreen(blocks, viewportHeight) {
  const items = FIRST_SCREEN_BLOCKS.map(({ key, label }) => {
    const block = blocks?.[key]
    const visible = !!block?.found && block.top < viewportHeight - 24 && block.bottom > 0
    return { key, label, found: !!block?.found, visible, via: block?.via ?? '', top: block?.top ?? null }
  })
  return { pass: items.every((item) => item.visible), missing: items.filter((item) => !item.visible).map((item) => item.label), items }
}

// ---------------------------------------------------------------------------
// 时间与时段（一律按北京时间；开发机时区可能不是东八区）
// ---------------------------------------------------------------------------
export function shanghaiParts(date = new Date()) {
  const parts = Object.fromEntries(new Intl.DateTimeFormat('en-CA', {
    timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', weekday: 'short', hourCycle: 'h23',
  }).formatToParts(date).map((p) => [p.type, p.value]))
  return parts
}
export function shanghaiStamp(date = new Date()) {
  const p = shanghaiParts(date)
  return `${p.year}${p.month}${p.day}-${p.hour}${p.minute}`
}
export function marketPhase(date = new Date()) {
  const p = shanghaiParts(date)
  if (p.weekday === 'Sat' || p.weekday === 'Sun') return 'closed'
  const hm = Number(p.hour) * 60 + Number(p.minute)
  if (hm < 9 * 60 + 15) return 'pre'
  if (hm < 11 * 60 + 30 || (hm >= 13 * 60 && hm < 15 * 60)) return 'intraday'
  if (hm < 13 * 60) return 'midday'
  return 'post'
}

// ---------------------------------------------------------------------------
// 汇总一页的自动检查结果。
// ---------------------------------------------------------------------------

/** snapshot: extract.mjs 的 extractPage 输出。 */
export function runPageChecks(snapshot, options = {}) {
  const { bare, pending } = findBareCodes(snapshot?.codeOccurrences)
  const zeroWalls = findZeroWalls(snapshot?.tables, options.zeroWall)
  const zeroRows = findZeroRows(snapshot?.tables, options.zeroWall)
  const rawErrors = findRawErrors(snapshot?.visibleText)
  const rawJson = findRawJson(snapshot?.visibleText)
  // v4 P0：帮助条目、AI 卡片标记、设置页保存按钮与原生文件框（extract.mjs 的 extractUxSignals）。
  const ux = snapshot?.ux ?? {}
  const help = evaluateHelpCoverage(ux.blocks)
  const aiCards = (ux.aiCards ?? []).map((card) => ({ where: card.where ?? '', verdict: classifyAICard(card), cites: card.cites ?? 0, text: truncate(card.text, 160) }))
  const aiUnmarked = findUnmarkedAICards(ux.aiCards)
  const settings = options.settingsGroup != null
    ? evaluateSettingsGroup({ group: options.settingsGroup, saveButtons: ux.saveButtons, fileInputs: ux.fileInputs })
    : evaluateSettingsGroup({ fileInputs: ux.fileInputs }) // 原生文件框在任何页面都算
  const notifyOverlap = findNotifyOverlap(ux.notifyOverlap)
  return { bareCodes: bare, pendingNames: pending, zeroWalls, zeroRows, rawErrors, rawJson, help, aiCards, aiUnmarked, settings, notifyOverlap, saveButtons: (ux.saveButtons ?? []).length }
}

/**
 * v4 P18（复评 P2-1）：悬浮通知盖住了不能挡的区域（extract.mjs 第 5 步的原始记录）。同一个通知盖住同一个区域只记一次。
 * 返回 [{ notice, covered }]。
 */
export function findNotifyOverlap(list) {
  const seen = new Set()
  const out = []
  for (const item of list ?? []) {
    const key = `${item?.notice}|${item?.covered}`
    if (!item?.covered || seen.has(key)) continue
    seen.add(key)
    out.push({ notice: item.notice || 'notification', covered: item.covered })
  }
  return out
}

/** 自动检查发现对应的问题级别（README 第 5 节）。 */
export function autoFindingSeverity(kind) {
  return {
    rawError: 'P1', bareCode: 'P1', zeroWall: 'P1', firstScreen: 'P0', pendingName: 'P2', zeroRow: 'P2',
    aiUnmarked: 'P1', rawJson: 'P2', helpMissing: 'P2', multiSave: 'P2', nativeFile: 'P2', shellRequests: 'P2', firstScreenApi: 'P2', notifyOverlap: 'P2',
  }[kind] ?? 'P2'
}

/** 评分维度（README 第 3 节）。H、I 为 v4 新增（方案 11.2）。 */
export const DIMENSIONS = {
  A: '找到答案', B: '数据诚实', C: '术语可懂', D: '点击效率', E: '可信度', F: '视觉层级', G: '实时性', H: '可发现性', I: 'AI 可核对',
}

/** 场景状态：脚本能判断的“不能评”原因（报告里替代分数）。 */
export const STATUS_LABEL = { 'not-live': '页面尚未上线', 'no-model': '未配置模型', 'not-observed': '未观察' }

function truncate(text, max) {
  const s = String(text ?? '').replace(/\s+/g, ' ').trim()
  return s.length > max ? `${s.slice(0, max - 1)}…` : s
}
