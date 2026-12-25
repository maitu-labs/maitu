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

/**
 * v5 W0 修正：带 data-sec 的证券行（行本身带，或代码所在元素的祖先带且名称非空）不再按旧口径判裸代码，
 * 只按 v5 的 data-sec 口径（evaluateSecRows，7.2 第 4 条）判。否则 MarketList 左栏第二行（.mlist-l2 里只有代码和涨跌幅）
 * 会被旧口径当成裸代码，例如“望变电气 12.19 603191 +3.22%”。
 * sec: extract.mjs 记下的 { attr, row, text, name }。
 */
export function secCoversOccurrence(occ) {
  const sec = occ?.sec
  if (!sec) return false
  if (sec.row) return true
  const code = parseSecAttr(sec.attr).code || occ.code || ''
  // 名称元素（.sec-name / .mlist-name）的文字；没有时用整块文字。去掉代码和数值后还剩汉字或字母才算名称非空。
  const rest = String(sec.name || sec.text || '').split(code).join(' ').replace(/[\d.,:%+\-−\s/（）()·]/g, '')
  return /[\p{Script=Han}A-Za-z]/u.test(rest)
}

/** 汇总：输入 extract 得到的 occurrences，输出裸代码与名称同步中的明细（同一 where+code 去重）。带 data-sec 的证券行跳过（见上）。 */
export function findBareCodes(occurrences) {
  const bare = []
  const pending = []
  const seen = new Set()
  for (const occ of occurrences ?? []) {
    if (secCoversOccurrence(occ)) continue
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
  'proposal-todo', 'advice-verdict', // v11-P2：一行提醒、一句依据，不是面板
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
  '/api/alerts/watch-status', '/api/alerts/logs?limit=1', '/api/pm', '/api/us/status', '/api/notify/failures', '/api/notify/status',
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
// 首屏三块：首页 1440×900 不滚动时，市场带、我的今天、仓位建议是否同时可见。
// v5 W6 起“数据状态”卡取消（数据异常改成只在有问题时出现的横幅 data-ux-block="data-banner"），不再算首屏必备块。
// ---------------------------------------------------------------------------

export const FIRST_SCREEN_BLOCKS = [
  { key: 'market-strip', label: '市场带' },
  { key: 'my-day', label: '我的今天' },
  { key: 'position', label: '仓位建议' },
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
  // v5 W0：snapshot.v5（extractV5）存在时加 7.2 节的检查；旧快照没有这一项，结果里也就没有 v5。
  const v5 = snapshot?.v5 ? runV5Checks(snapshot.v5, { hash: options.hash ?? '', bareCodes: bare }) : undefined
  // v6 W0：snapshot.v6（extractV6）存在时加方案 7.2 节的 v6 检查。
  const v6 = snapshot?.v6 ? runV6Checks(snapshot.v6, { hash: options.hash ?? '', otherHoldings: options.otherHoldings ?? null }) : undefined
  return { bareCodes: bare, pendingNames: pending, zeroWalls, zeroRows, rawErrors, rawJson, help, aiCards, aiUnmarked, settings, notifyOverlap, saveButtons: (ux.saveButtons ?? []).length, ...(v5 ? { v5 } : {}), ...(v6 ? { v6 } : {}) }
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

// ---------------------------------------------------------------------------
// v5 W0：方案 7.2 节的 8 项自动检查（提取在 extract.mjs 的 extractV5 / extractTopBar）。
// ---------------------------------------------------------------------------

/**
 * 小字口径（报告里原样写出）：
 * - 文本块：同一个块级祖先（display 不是 inline / contents）下的直接文字合成一个块；只算可见文字。
 * - 小字：块里至少一半的字是字号 ≤12px（按 12.5px 判，容忍亚像素），且块长度（去空白）≥12 字。
 * - raw：只按上面两条数，和截图 README 的脚本统计（今日 71、信号战绩 66、持仓 44、数据健康 86）同一口径，只作对照。
 * - 解释性小字（filtered，7.2 节第 1 条的门槛口径）：再排除表格（含表头）与 role=grid/row/cell、证券名（data-sec、.sec、
 *   指向看盘的链接）、今日“我的”栏每只股票的原因徽章（v5 F2 起）、按钮与标签页等控件、提示浮层、pre/code、资讯条目与详情、
 *   悬浮通知、AI / 规则摘要的正文；
 *   剩下的文字里汉字少于 4 个且英文单词少于 3 个的块，或“键 值”数据行（每段汉字 ≤4 个且数字不少于汉字段数），
 *   按“数据”算（如“12-18 15:00 · 1.35 万亿”“涨停 64 · 跌停 28 · 炸板率 32%”），不计入。
 * - 首屏：滚动条在顶部时块的顶部在视口内（top < 视口高，bottom > 0）。
 */
export const SMALL_TEXT = { minLen: 12, smallShare: 0.5, minHan: 4, minWords: 3, limit: 12, dataHealthLimit: 10 }
// 常驻白名单（方案 4.5）：数据异常、合规与授权、模拟与风控、时间与单位。只统计“其中有几条像白名单”，不从计数里减掉。
const WHITELIST_TEXT = /不构成投资建议|非交易所授权|仅供参考|过期|缺失|缺数据|估算|滞后|模拟|风控|休市|已收盘|最后更新|数据时间|截至/

export function isDataLikeText(text) {
  const s = String(text ?? '')
  const han = (s.match(/\p{Script=Han}/gu) ?? []).length
  const words = (s.match(/[A-Za-z]{2,}/g) ?? []).length
  if (han < SMALL_TEXT.minHan && words < SMALL_TEXT.minWords) return true
  // “键 值”数据行：每段汉字不超过 4 个，且数字不少于汉字段数（如“涨停 64 · 跌停 28 · 炸板率 32%”“美东 12-18 收盘（北京 12-19 05:00）”）。
  const segments = s.match(/\p{Script=Han}+/gu) ?? []
  const numbers = s.match(/\d+(?:[.:\-/]\d+)*/g) ?? []
  return segments.length > 0 && segments.every((seg) => seg.length <= 4) && numbers.length >= segments.length
}

/** 页面的小字上限：数据健康页 10，其余 12（7.2 节第 1 条）。 */
export function smallTextLimit(hash = '') {
  return /^#\/system\/data(?:$|[/?])/.test(String(hash)) ? SMALL_TEXT.dataHealthLimit : SMALL_TEXT.limit
}

/**
 * blocks: extractV5 的 smallText（每块 raw/rawLen/rawSmall 与 text/len/small、top/bottom）。
 * 返回 { raw: { page, firstScreen }, page, firstScreen, whitelist, limit, pass, items }。
 * items 是首屏的解释性小字（最多 40 条），报告里列样本。
 */
export function countSmallText(blocks, { viewportHeight = 900, limit = SMALL_TEXT.limit } = {}) {
  const isRaw = (b) => b.rawLen >= SMALL_TEXT.minLen && b.rawSmall / b.rawLen >= SMALL_TEXT.smallShare
  const isExplain = (b) => b.len >= SMALL_TEXT.minLen && b.small / b.len >= SMALL_TEXT.smallShare && !isDataLikeText(b.text)
  const first = (b) => b.top < viewportHeight && b.bottom > 0
  const raw = (blocks ?? []).filter(isRaw)
  const explain = (blocks ?? []).filter(isExplain)
  const firstExplain = explain.filter(first)
  return {
    raw: { page: raw.length, firstScreen: raw.filter(first).length },
    page: explain.length,
    firstScreen: firstExplain.length,
    whitelist: firstExplain.filter((b) => WHITELIST_TEXT.test(b.text)).length,
    limit,
    pass: firstExplain.length <= limit,
    items: firstExplain.slice(0, 40).map((b) => ({ where: b.where ?? '', text: truncate(b.text, 60) })),
  }
}

const fNum = (id) => Number(String(id).replace(/\D/g, '')) || 0

/** F 角标（7.2 节第 2 条）：list 为 extractV5 的 fBadges。正文里可见的应为 0。 */
export function summarizeFBadges(list, { viewportHeight = 900 } = {}) {
  const items = list ?? []
  const ids = Array.from(new Set(items.map((b) => b.id))).sort((a, b) => fNum(a) - fNum(b))
  const where = Array.from(new Set(items.map((b) => b.where).filter(Boolean)))
  return {
    count: items.length,
    firstScreen: items.filter((b) => b.top < viewportHeight).length,
    ids, where,
    plainText: items.filter((b) => b.kind === 'text').length,
    pass: items.length === 0,
  }
}

/** “F1, F2, F5”这种列表；连续编号合成区间（F1–F9）。 */
export function formatFIds(ids) {
  const nums = Array.from(new Set((ids ?? []).map(fNum))).sort((a, b) => a - b)
  const parts = []
  for (let i = 0; i < nums.length; i++) {
    let j = i
    while (j + 1 < nums.length && nums[j + 1] === nums[j] + 1) j++
    parts.push(j - i >= 2 ? `F${nums[i]}–F${nums[j]}` : nums.slice(i, j + 1).map((n) => `F${n}`).join('、'))
    i = j
  }
  return parts.join('、')
}

/** data-sec 的值："a:600519"、"us:AAPL"、"crypto:BTCUSDT"，或只有代码。 */
export function parseSecAttr(attr) {
  const s = String(attr ?? '').trim()
  const i = s.indexOf(':')
  return i > 0 ? { kind: s.slice(0, i).toLowerCase(), code: s.slice(i + 1) } : { kind: '', code: s }
}

const alnum = (s) => String(s ?? '').toUpperCase().replace(/[^0-9A-Z]/g, '')

/**
 * 证券行（7.2 节第 4 条）：有代码就要有名称，有名称就要有代码。加密没有中文名时只显示交易对，不算缺名称。
 * rows: extractV5 的 secRows；source 为 data-sec（v5 约定）或 sec-class（现状 SecName）。
 */
export function evaluateSecRows(rows, source = 'data-sec') {
  const missingName = []
  const missingCode = []
  for (const row of rows ?? []) {
    const text = String(row.text ?? '')
    if (isPendingName(text)) continue
    const { kind: attrKind, code: attrCode } = parseSecAttr(row.attr)
    const kind = (row.kind || attrKind || '').toLowerCase()
    let code = attrCode
    if (!code) code = findCodes(text)[0] ?? ''
    const hasCode = code ? alnum(text).includes(alnum(code)) || (kind === 'crypto' && alnum(text).includes(alnum(code).replace(/(USDT|USDC|USD|BTC|ETH)$/, ''))) : false
    let hasName = hasNameToken(text, code)
    if (!hasName && kind === 'us') hasName = /[A-Za-z]{3,}/.test(text.split(code).join(' ').replace(/\b(?:NASDAQ|NYSE|ETF|US)\b/gi, ' '))
    if (!hasName && kind === 'crypto') hasName = true
    const sample = { where: row.where ?? '', code: code || '—', sample: truncate(text, 60) }
    if (code && hasCode && !hasName) missingName.push(sample)
    else if (hasName && !hasCode) missingCode.push(sample)
  }
  return { source, total: (rows ?? []).length, missingName, missingCode }
}

const CANVAS_CODE = /^(?:sh|sz|bj|SH|SZ|BJ)?(\d{6})(?:\.(?:SH|SZ|BJ|sh|sz|bj))?$/

/**
 * 图表坐标轴只写代码（7.2 节第 4 条的图表部分，例：持仓收益归因的纵轴）。charts: extractV5 的 canvasCharts。
 * 一个代码标签附近（上下 18px、左右 160px）有带汉字的标签就算有名称（两行标签“贵州茅台 / 600519”）。
 * 为了不把数值轴当代码：同一张图里至少 2 个代码标签，或者这个代码在页面文字里也出现过，才判。
 */
export function findCanvasBareCodes(charts) {
  const out = []
  for (const chart of charts ?? []) {
    const labels = chart.labels ?? []
    const codes = labels.filter((l) => CANVAS_CODE.test(l.text) && VALID_FIRST_DIGIT.test(l.text.match(CANVAS_CODE)[1]))
    const han = labels.filter((l) => /\p{Script=Han}{2,}/u.test(l.text))
    const bare = codes.filter((l) => (codes.length >= 2 || l.inPage) && !han.some((h) => Math.abs(h.y - l.y) <= 18 && Math.abs(h.x - l.x) <= 160))
    if (bare.length) out.push({ where: chart.where ?? '', codes: Array.from(new Set(bare.map((l) => l.text.match(CANVAS_CODE)[1]))) })
  }
  return out
}

/** 值格子：在 classifyCell 之外，把“—°”“—%”“--”这类带单位的占位也算占位。 */
export function classifyValueCell(raw) {
  const kind = classifyCell(raw)
  if (kind !== 'text') return kind
  return /^[—–\-－]{1,2}\s*[%°‰]?$/.test(String(raw ?? '').replace(/\s+/g, '')) ? 'placeholder' : 'text'
}

/**
 * 满屏 0 和 —（7.2 节第 5 条）：同一个区块里“—”或 0 的格子超过 6 个且占值格子一半以上。
 * leaves：按文档顺序的短叶子文本；containers：[{ where, key, from, to }]，叶子区间。
 * 嵌套的区块只报最里面那一个。
 */
export function findPlaceholderBlocks(leaves, containers, { minBad = 7, threshold = 0.5 } = {}) {
  const kinds = (leaves ?? []).map(classifyValueCell)
  const flagged = []
  for (const c of containers ?? []) {
    let bad = 0
    let num = 0
    for (let i = c.from; i < c.to; i++) {
      if (kinds[i] === 'zero' || kinds[i] === 'placeholder') bad += 1
      else if (kinds[i] === 'number') num += 1
    }
    if (bad >= minBad && bad / (bad + num) > threshold) flagged.push({ where: c.where ?? '', key: c.key ?? '', from: c.from, to: c.to, bad, values: bad + num })
  }
  return flagged.filter((a, i) => !flagged.some((b, j) => j !== i && a.from <= b.from && b.to <= a.to && (b.to - b.from < a.to - a.from || j > i)))
    .map(({ where, key, bad, values }) => ({ where, key, bad, values }))
}

/** 空状态高度（7.2 节第 6 条）：≤160px。 */
export function evaluateEmptyStates(list, { max = 160 } = {}) {
  return (list ?? []).filter((e) => e.height > max).map((e) => ({ where: e.where ?? '', height: e.height, text: truncate(e.text, 40) }))
}

/** 二级导航（7.2 节第 8 条）：只有一页的工作区不该出现二级导航条。 */
export function evaluateSubnav(subnavs) {
  return (subnavs ?? []).filter((s) => (s.items ?? []).length <= 1).map((s) => ({ label: s.label ?? '', items: s.items ?? [] }))
}

/** 紧急资讯遮挡（7.2 节第 7 条）：没有通知条出现时记“未观察”。 */
export function evaluateOcclusion(occlusion) {
  const o = occlusion ?? {}
  const seen = new Set()
  const hits = (o.hits ?? []).filter((h) => { const k = `${h.notice}|${h.covered}`; if (seen.has(k)) return false; seen.add(k); return true })
  return { observed: (o.notices ?? 0) > 0, bar: !!o.bar, hits, guarded: o.guarded ?? [] }
}

/** v5 顶栏（方案 5.1、5.2）。可选项：美股插件在运行时显示“美股”，加密模块开启时显示“加密”。 */
export const V5_TOPBAR = { nav: ['今日', 'A股', '美股', '加密', '云图', '选股', '资讯', '策略', '持仓', '研究'], optional: ['美股', '加密'], controls: 5 }

/** 一级导航换行：有一项的顶部比最高那一项低出它自身高度的一半以上（几个像素的错位不算）。 */
export function isWrapped(boxes) {
  const list = (boxes ?? []).filter((b) => b && b.height > 0)
  if (list.length < 2) return false
  const top = Math.min(...list.map((b) => b.top))
  return list.some((b) => b.top - top > b.height / 2)
}

const navKey = (s) => String(s ?? '').replace(/\s+/g, '').replace(/[▾▼*]/g, '')

/**
 * 顶栏控件计数（7.2 节第 3 条）。bar: extractTopBar 的输出；options: { us, crypto } 为对应入口应否出现。
 * 返回 { pass, nav, expectedNav, missing, extra, controls, expectedControls, overflow, folded, wrapped, width }。
 */
export function evaluateTopBar(bar, { us = true, crypto = true } = {}) {
  if (!bar?.found) return { pass: false, found: false, findings: ['没有找到顶栏'] }
  const expected = V5_TOPBAR.nav.filter((label) => (label === '美股' ? us : label === '加密' ? crypto : true))
  const nav = (bar.navItems ?? []).map(navKey)
  const wrapped = bar.wrapped ?? isWrapped(bar.navBoxes)
  // 现状 1440 以下把后几项折进“更多 ▾”（top-nav-more）；导航里出现“更多”也算折叠。
  const folded = !!bar.folded || nav.includes('更多')
  const missing = expected.filter((label) => !nav.includes(navKey(label)))
  const extra = (bar.navItems ?? []).filter((label) => navKey(label) !== '更多' && !expected.map(navKey).includes(navKey(label)))
  const findings = []
  if (missing.length) findings.push(`顶栏缺：${missing.join('、')}`)
  if (extra.length) findings.push(`顶栏多出：${extra.join('、')}`)
  if ((bar.controls ?? []).length !== V5_TOPBAR.controls) findings.push(`右侧控件 ${(bar.controls ?? []).length} 个（目标 ${V5_TOPBAR.controls} 个）`)
  if (bar.overflow) findings.push(`${bar.viewportWidth} 宽度下顶栏横向溢出`)
  if (folded) findings.push(`${bar.viewportWidth} 宽度下一级导航折进了“更多”`)
  if (wrapped) findings.push(`${bar.viewportWidth} 宽度下一级导航换行`)
  // W2 的标记（market-group、topbar-utils）还没上线时，计数按现状结构量，结论里记“未上线”。
  const markers = bar.markers ?? {}
  const notLive = ['marketGroup', 'utils'].filter((k) => markers[k] === false).map((k) => (k === 'utils' ? 'topbar-utils' : 'market-group'))
  return {
    pass: findings.length === 0, found: true, width: bar.viewportWidth, notLive,
    nav: bar.navItems ?? [], expectedNav: expected, missing, extra,
    controls: bar.controls ?? [], expectedControls: V5_TOPBAR.controls,
    overflow: !!bar.overflow, folded, wrapped: !!wrapped, findings,
  }
}

/** 汇总 v5 的页面检查（runPageChecks 在 snapshot.v5 存在时调用）。 */
export function runV5Checks(v5, { hash = '', bareCodes = [] } = {}) {
  const vh = v5?.viewport?.height ?? 900
  const smallText = countSmallText(v5?.smallText, { viewportHeight: vh, limit: smallTextLimit(hash) })
  const fBadges = summarizeFBadges(v5?.fBadges, { viewportHeight: vh })
  const secRows = evaluateSecRows(v5?.secRows, v5?.secSource)
  const canvasBare = findCanvasBareCodes(v5?.canvasCharts)
  const nameCode = {
    secSource: secRows.source, secRows: secRows.total, missingName: secRows.missingName, missingCode: secRows.missingCode,
    canvas: canvasBare, canvasHook: !!v5?.canvasHook, charts: (v5?.canvasCharts ?? []).length,
    total: secRows.missingName.length + secRows.missingCode.length + canvasBare.reduce((n, c) => n + c.codes.length, 0) + (bareCodes?.length ?? 0),
  }
  return {
    smallText, fBadges, nameCode,
    placeholders: findPlaceholderBlocks(v5?.leaves, v5?.containers),
    emptyTall: evaluateEmptyStates(v5?.empties), emptySource: v5?.emptySource ?? '', empties: (v5?.empties ?? []).length,
    subnavSingle: evaluateSubnav(v5?.subnavs), subnavs: (v5?.subnavs ?? []).length, subnavSource: v5?.subnavSource ?? '',
    occlusion: evaluateOcclusion(v5?.occlusion),
  }
}

// ---------------------------------------------------------------------------
// v6 W0：方案 7.2 节的自动检查（来源标签、禁用词、策略卡、持仓页高度与面板数、调仓预览）。
// 浏览器端提取在 extract.mjs 的 extractV6，判定在这里；口径见 docs/ux-review/README.md 第 8c 节。
// ---------------------------------------------------------------------------

/** 7.2 第 2 条：策略和持仓两个工作区不出现的词。 */
export const V6_FORBIDDEN = ['值得信', '待观察', '不建议参考', '风格模板', '自定义模板']

/**
 * 7.2 节“做减法”的门槛（1440 宽）。基线（v5 现状，审计）：持仓页 15 个面板、2877px；信号战绩 2744px。
 * 持仓分段 ≤1100px、≤6 个面板；策略跟踪 ≤1200px；复盘 ≤2000px；任一分段 ≤6 个面板；信号表现 ≤1600px。
 */
export const V6_LIMITS = {
  holdings: { height: 1100, panels: 6 },
  follow: { height: 1200, panels: 6 },
  review: { height: 2000, panels: 6 },
  signals: { height: 1600 },
  // 目标组合分段（#/portfolio/plans）是例外：v6 方案 6.5 节“原样，不改内容”，不设高度和面板门槛，只记数字。
}
export const V6_BASELINE = { portfolioHeight: 2877, portfolioPanels: 15, signalsHeight: 2744 }

/** 页面属于哪一类（决定用哪条门槛）：holdings / follow / review / plans / signals / library / edit / new / tools / backtest / null。 */
export function v6PageKind(hash = '') {
  const h = String(hash ?? '')
  const [path, query = ''] = h.split('?')
  const tab = new URLSearchParams(query).get('tab') ?? ''
  if (path === '#/portfolio' || path === '#/portfolio/sim' || path === '#/sim') {
    if (tab === 'follow') return 'follow'
    if (tab === 'review') return 'review'
    return 'holdings'
  }
  if (path.startsWith('#/portfolio/plans')) return 'plans'
  const m = /^#\/strategy(?:\/([a-z]+))?/.exec(path)
  if (!m) return null
  return { signals: 'signals', library: 'library', edit: 'edit', new: 'new', tools: 'tools', backtest: 'backtest' }[m[1] ?? ''] ?? 'strategy'
}

/** 7.2 第 2 条的范围：策略、持仓两个工作区（含 v5 的旧地址 #/sim）。 */
export function inV6Workspace(hash = '') {
  return /^#\/(?:strategy|portfolio|sim)(?:$|[/?])/.test(String(hash ?? ''))
}

/** 7.2 第 2 条：可见文本里禁用词各出现几次。返回 { total, words: { 词: 次数 }, samples: ['…上下文…'] }。 */
export function countForbiddenWords(text, words = V6_FORBIDDEN) {
  const s = String(text ?? '')
  const out = { total: 0, words: {}, samples: [] }
  for (const w of words) {
    let i = s.indexOf(w)
    let n = 0
    while (i >= 0) {
      n += 1
      if (out.samples.length < 8) out.samples.push(truncate(s.slice(Math.max(0, i - 12), i + w.length + 12), 40))
      i = s.indexOf(w, i + w.length)
    }
    if (n) out.words[w] = n
    out.total += n
  }
  return out
}

/**
 * 7.2 第 1 条：带 data-evidence="backtest" 的数字，所在列头（含分组表头）或同一卡片里要有“回测”；"live" 要有“上线”。
 * 两种属性不能出现在同一个单元格。items: [{ kind, header, card, sample }]；mixedCells: [{ text }]。
 */
export function evaluateEvidenceLabels(items = [], mixedCells = []) {
  const word = { backtest: '回测', live: '上线' }
  const missing = []
  const counts = { backtest: 0, live: 0 }
  for (const it of items ?? []) {
    const need = word[it?.kind]
    if (!need) continue
    counts[it.kind] += 1
    if (!String(it.header ?? '').includes(need) && !String(it.card ?? '').includes(need)) {
      missing.push({ kind: it.kind, need, sample: truncate(it.sample, 40) })
    }
  }
  const mixed = (mixedCells ?? []).map((c) => ({ text: truncate(c?.text, 60) }))
  return { total: counts.backtest + counts.live, backtest: counts.backtest, live: counts.live, missing, mixed, pass: !missing.length && !mixed.length }
}

export const STRATEGY_KINDS = ['大盘择时', '条件择时', '轮动', '多因子']
export const STRATEGY_SOURCES = ['内置', '我的', 'AI']

/**
 * 7.2 第 3 条：每张 [data-strategy-card] 有名称、类型标签、来源标签；标的有名称 + 代码。
 * cards: [{ key, name, kind, source, text, secs: [{ attr, kind, text }], codes: [{ code, context }] }]。
 */
export function evaluateStrategyCards(cards = []) {
  const issues = []
  for (const c of cards ?? []) {
    const lack = []
    const text = String(c?.text ?? '')
    if (!String(c?.name ?? '').trim()) lack.push('名称')
    const kind = String(c?.kind ?? '').trim() || STRATEGY_KINDS.find((k) => text.includes(k)) || ''
    if (!kind) lack.push('类型标签')
    const source = String(c?.source ?? '').trim() || STRATEGY_SOURCES.find((k) => new RegExp(k === 'AI' ? '(?<![A-Za-z])AI(?![A-Za-z])' : k).test(text)) || ''
    if (!source) lack.push('来源标签')
    const secs = evaluateSecRows((c?.secs ?? []).map((x) => ({ attr: x.attr, kind: x.kind, text: x.text, where: String(c?.key ?? '') })), 'data-sec')
    for (const m of secs.missingName) lack.push(`标的 ${m.code} 没有名称`)
    for (const m of secs.missingCode) lack.push(`标的「${m.sample}」没有代码`)
    for (const occ of c?.codes ?? []) {
      if (!hasNameToken(occ.context, occ.code)) lack.push(`标的 ${occ.code} 没有名称`)
    }
    if (lack.length) issues.push({ key: String(c?.key ?? ''), name: truncate(c?.name, 30), lack })
  }
  return { total: (cards ?? []).length, issues, pass: !issues.length }
}

/**
 * 7.2 第 4 条的面板数。blocks: extractV6 的面板候选（已经是最外层），每个 { label, top, height, group, marked }；矮于 24px 的不算。
 * 有标了 data-ux-panel 的就只数它们；否则同一个容器里并排（顶部相差 ≤8px）、每个高度 ≤140px 的 2 个以上小卡片合成 1 块（资产卡）。
 * 返回 { count, source: 'marked' | 'structure', panels: [{ label, top, height, merged }] }。
 */
export function countPanels(blocks = [], markedBlocks = null) {
  const list = (blocks ?? []).filter((b) => b && b.height >= 24)
  const marked = (markedBlocks ?? list.filter((b) => b.marked)).filter((b) => b && b.height >= 24)
  const st = mergePanels(list.filter((b) => !b.marked), 'structure')
  if (!marked.length) return { ...st, markedCount: null, structureCount: st.count, mismatch: false }
  // 有标记时同时按结构数一遍：标记要么全加、要么不加；只给一部分面板打标记不能把数字压低（取两者较大的一个，并报出不一致）。
  const m = mergePanels(marked, 'marked')
  return { ...m, count: Math.max(m.count, st.count), markedCount: m.count, structureCount: st.count, mismatch: m.count !== st.count }
}

function mergePanels(pool, source) {
  const panels = []
  const done = new Set()
  for (let i = 0; i < pool.length; i++) {
    if (done.has(i)) continue
    const b = pool[i]
    if (source === 'structure' && b.group != null && b.height <= 140) {
      const row = []
      for (let j = i; j < pool.length; j++) {
        const o = pool[j]
        if (!done.has(j) && o.group === b.group && o.height <= 140 && Math.abs(o.top - b.top) <= 8) row.push(j)
      }
      if (row.length >= 2) {
        row.forEach((j) => done.add(j))
        panels.push({ label: `${truncate(b.label, 24)} 等 ${row.length} 张小卡`, top: b.top, height: Math.max(...row.map((j) => pool[j].height)), merged: row.length })
        continue
      }
    }
    done.add(i)
    panels.push({ label: truncate(b.label, 30), top: b.top, height: b.height, merged: 1 })
  }
  panels.sort((a, b) => a.top - b.top)
  return { count: panels.length, source, panels }
}

/** 7.2 第 4 条：整页高度与面板数对门槛。返回 { kind, height, panels, limits, findings, pass }。 */
export function evaluatePageSize({ height = 0, panels = 0, mismatch = null } = {}, hash = '') {
  const kind = v6PageKind(hash)
  const limits = V6_LIMITS[kind] ?? null
  const findings = []
  if (limits?.height && height > limits.height) findings.push(`整页高 ${height}px，超过 ${limits.height}px`)
  if (limits?.panels && panels > limits.panels) findings.push(`面板 ${panels} 个，超过 ${limits.panels} 个`)
  if (mismatch) findings.push(`data-ux-panel 只标了一部分：按标记 ${mismatch.marked} 个、按结构 ${mismatch.structure} 个（标记要么全加、要么不加）`)
  return { kind, height, panels, limits, findings, pass: !findings.length }
}

/**
 * 7.2 第 5 条：[data-rebalance-preview] 里要有来源行；账户里有范围外持仓时，要有“不会动的持仓”行或“目标之外的持仓”块之一。
 * previews: [{ source, protectedRow, outOfTarget, otherHoldings, text }]（otherHoldings：null 表示不知道）。
 * 没有范围外持仓时这两样本来就不渲染（W1a），不报；不知道有没有时记进 unknown，只观测。
 */
export function evaluateRebalancePreview(previews = [], { otherHoldings = null } = {}) {
  const issues = []
  const unknown = []
  for (const p of previews ?? []) {
    const lack = []
    if (!p?.source) lack.push('来源行')
    // 范围外持仓只数：页面上的 data-other-holdings 优先，没有时用场景传进来的（接口 protected 的条数）；都不知道时只记“未知”，不报缺项。
    const others = p?.otherHoldings ?? otherHoldings
    const shown = p?.protectedRow || p?.outOfTarget
    if (others > 0 && !shown) lack.push('“不会动的持仓”行或“目标之外的持仓”块')
    else if (others == null && !shown) unknown.push(truncate(p?.text, 60))
    if (lack.length) issues.push({ lack, sample: truncate(p?.text, 60) })
  }
  return { total: (previews ?? []).length, issues, unknown, pass: !issues.length }
}

/**
 * 只读模式下 apiSend 放行哪些请求（README 第 8c 节）：只有不落库的预览类 POST，且请求体里不能带 confirm / confirmSellOthers。
 * 返回 null 表示放行，否则返回拦下的原因。
 */
export const READONLY_POSTS = [
  /^\/api\/sim\/accounts\/\d+\/(?:from-strategy|from-multifactor|rebalance)$/,
  /^\/api\/sim\/accounts\/\d+\/bindings\/[^/]+\/preview$/,
  /^\/api\/strategies\/[^/]+\/activate$/,
  /^\/api\/strategies\/check$/,
  /^\/api\/ai\/strategy-draft$/,
]
export function readOnlyBlock(method, path, body) {
  const p = String(path ?? '').split('?')[0]
  if (String(method).toUpperCase() !== 'POST') return `只读模式不发 ${method} 请求`
  if (!READONLY_POSTS.some((re) => re.test(p))) return `只读模式不调 ${p}`
  if (body && typeof body === 'object' && !Array.isArray(body) && (body.confirm || body.confirmSellOthers)) return '只读模式不带 confirm / confirmSellOthers'
  return null
}

/** 汇总 v6 的页面检查（runPageChecks 在 snapshot.v6 存在时调用）。 */
export function runV6Checks(v6, { hash = '', otherHoldings = null } = {}) {
  const panels = countPanels(v6?.panels, v6?.markedPanels ?? null)
  const mismatch = panels.mismatch ? { marked: panels.markedCount, structure: panels.structureCount } : null
  const size = evaluatePageSize({ height: v6?.height ?? 0, panels: panels.count, mismatch }, hash)
  const workspace = inV6Workspace(hash)
  return {
    kind: size.kind,
    evidence: evaluateEvidenceLabels(v6?.evidence, v6?.mixedCells),
    forbidden: workspace ? countForbiddenWords(v6?.text) : { total: 0, words: {}, samples: [], skipped: true },
    cards: evaluateStrategyCards(v6?.cards),
    panels,
    size,
    preview: evaluateRebalancePreview(v6?.previews, { otherHoldings }),
  }
}

/** 自动检查发现对应的问题级别（README 第 5 节）。 */
export function autoFindingSeverity(kind) {
  return {
    rawError: 'P1', bareCode: 'P1', zeroWall: 'P1', firstScreen: 'P0', pendingName: 'P2', zeroRow: 'P2',
    aiUnmarked: 'P1', rawJson: 'P2', helpMissing: 'P2', multiSave: 'P2', nativeFile: 'P2', shellRequests: 'P2', firstScreenApi: 'P2', notifyOverlap: 'P2',
    // v5 W0（方案 7.2）
    smallText: 'P1', fBadge: 'P1', nameCode: 'P1', placeholderBlock: 'P1', occlusion: 'P1', topBar: 'P2', emptyTall: 'P2', subnavSingle: 'P2',
    // v6 W0（方案 7.2）
    evidenceLabel: 'P1', evidenceMixed: 'P1', forbiddenWord: 'P1', strategyCard: 'P1', pageSize: 'P1', rebalancePreview: 'P1',
  }[kind] ?? 'P2'
}

/** 评分维度（README 第 3 节）。H、I 为 v4 新增（方案 11.2）。 */
export const DIMENSIONS = {
  A: '找到答案', B: '数据诚实', C: '术语可懂', D: '点击效率', E: '可信度', F: '视觉层级', G: '实时性', H: '可发现性', I: 'AI 可核对',
}

/** 场景状态：脚本能判断的“不能评”原因（报告里替代分数）。 */
export const STATUS_LABEL = { 'not-live': '页面尚未上线', 'no-model': '未配置模型', 'not-observed': '未观察' }
/** v5 场景每一步的状态：未上线的步骤记“未上线”，不让场景失败（方案 8.3 W0）。 */
export const STEP_LABEL = { pass: '通过', fail: '未通过', 'not-live': '未上线', 'not-observed': '未观察', info: '观测' }

function truncate(text, max) {
  const s = String(text ?? '').replace(/\s+/g, ' ').trim()
  return s.length > max ? `${s.slice(0, max - 1)}…` : s
}

// v7-W2（方案 7.2 第 4 条）：名称在前。第 1 条（价格一致）的检查函数由 W4 写，这里不重复。

/**
 * 名称在前：rows 是 [{ code, text, where }]（证券行的代码与整行文字）。文字以代码开头（“600519 贵州茅台”）的记一条；
 * 只有代码、没有名称的行不在这里判（那是“名称同步中”的口径）。
 */
export function evaluateNameFirst(rows) {
  const out = []
  for (const r of rows ?? []) {
    const code = String(r?.code ?? '').trim()
    const text = String(r?.text ?? '').replace(/\s+/g, ' ').trim()
    if (!code || !text || text === code) continue
    if (text.startsWith(code)) out.push({ code, text: truncate(text, 40), where: String(r.where ?? '') })
  }
  return out
}

// v7-W4：方案 7.2 第 1 项“价格一致”。各包给新加的现价元素打 data-live-price=<价格数值> 与 data-live-sec="kind:code"
// （v7 协调方定的格式）。同一证券在同一页上的多个现价两两相差不超过 0.5%。W8 终审直接用这两个函数。

/** 在页面里执行（page.evaluate(extractLivePrices)）：收集带 data-live-price 的元素。不依赖外部变量。 */
export function extractLivePrices() {
  return [...document.querySelectorAll('[data-live-price]')].map((el) => {
    const box = el.getBoundingClientRect()
    const where = el.closest('[data-ux-block]')?.getAttribute('data-ux-block') ?? ''
    return { sec: el.getAttribute('data-live-sec') ?? '', price: el.getAttribute('data-live-price') ?? '', text: (el.textContent ?? '').trim(), where, visible: box.width > 0 && box.height > 0 }
  })
}

/**
 * 价格一致：按 data-live-sec 分组，组内最大价 / 最小价 − 1 不超过 tolerance（默认 0.5%）。
 * 返回 { checked, groups, unlabeled, invalid, mismatches: [{ sec, min, max, spread, where }] }：
 * unlabeled 是缺 data-live-sec 的元素数（没法分组，算格式问题）；invalid 是价格不是正数的元素数。
 */
export function evaluateLivePrices(list, { tolerance = 0.005 } = {}) {
  const groups = new Map()
  let unlabeled = 0
  let invalid = 0
  for (const item of list ?? []) {
    const price = Number(item?.price)
    if (!(price > 0) || !Number.isFinite(price)) { invalid++; continue }
    const sec = String(item?.sec ?? '').trim()
    if (!sec) { unlabeled++; continue }
    if (!groups.has(sec)) groups.set(sec, [])
    groups.get(sec).push({ price, where: item?.where ?? '' })
  }
  const mismatches = []
  for (const [sec, values] of groups) {
    if (values.length < 2) continue
    const prices = values.map((v) => v.price)
    const min = Math.min(...prices)
    const max = Math.max(...prices)
    const spread = max / min - 1
    if (spread > tolerance + 1e-12) mismatches.push({ sec, min, max, spread, where: [...new Set(values.map((v) => v.where).filter(Boolean))] })
  }
  return { checked: (list ?? []).length, groups: groups.size, unlabeled, invalid, mismatches }
}

// v7-W6：方案 7.2 第 2 项“盘中标注”。带 data-estimated 的金额（按实时价估算的总资产、市值、今日盈亏），
// 同一行（tr）或同一个卡片（最近的 [data-ux-block]）里必须出现“盘中估算”或时间（hh:mm），否则分不清它是哪个口径。

/** 在页面里执行（page.evaluate(extractEstimated)）：收集带 data-estimated 的元素及其所在行、卡片的文字。不依赖外部变量。 */
export function extractEstimated() {
  return [...document.querySelectorAll('[data-estimated]')].map((el) => {
    const row = el.closest('tr')
    const card = el.closest('[data-ux-block]')
    return {
      text: (el.textContent ?? '').trim(),
      row: row ? row.innerText : '',
      card: card ? card.innerText : '',
      where: card?.getAttribute('data-ux-block') ?? '',
    }
  })
}

/** 盘中标注：返回 { checked, missing: [{ text, where }] }，missing 是同一行和同一卡片里都没有“盘中估算”或时间的金额。 */
export function evaluateEstimated(list) {
  const labelled = (t) => /盘中估算|(?<!\d)\d{2}:\d{2}(?!\d)/.test(String(t ?? ''))
  const missing = []
  for (const it of list ?? []) {
    if (labelled(it?.row) || labelled(it?.card)) continue
    missing.push({ text: truncate(it?.text ?? '', 30), where: String(it?.where ?? '') })
  }
  return { checked: (list ?? []).length, missing }
}

// ---- v8-G2：新增块里不出现占位符单元格（方案 5.2 第 1 条、Y11）；带 data-asof 的块要有可见的日期或时间（第 2 条） ----

/**
 * cells：[{ where, text }]，只放“值”格子（报价头估值几格、概况的涨跌幅等）。
 * 返回占位符（“—”“暂无”）、数值 0 与空格子；没有问题时为空数组。
 */
export function findPlaceholderCells(cells) {
  const out = []
  for (const c of cells ?? []) {
    const text = String(c?.text ?? '').replace(/\s+/g, ' ').trim()
    const kind = text ? classifyValueCell(text) : 'empty'
    if (kind === 'placeholder' || kind === 'zero' || kind === 'empty') out.push({ where: String(c?.where ?? ''), text, kind })
  }
  return out
}

const ASOF_VISIBLE = /(\d{4}-)?\d{1,2}-\d{1,2}|(?<!\d)\d{1,2}:\d{2}(?!\d)/

/** blocks：[{ where, asof, text }]（text 是块的可见文字）。返回 data-asof 有值、但可见文字里没有日期或时间的块。 */
export function findAsOfWithoutDate(blocks) {
  return (blocks ?? []).filter((b) => String(b?.asof ?? '').trim() && !ASOF_VISIBLE.test(String(b?.text ?? '')))
    .map((b) => ({ where: String(b.where ?? ''), asof: String(b.asof) }))
}

/**
 * UX_BLOCK_AI 要拦的请求：/api/ai/ 全部，加上首页首屏聚合 /api/home/bundle——它在服务端顺带取 AI 摘要，
 * 而且在别的页面上也会被导航预取触发，只拦 /api/ai/ 挡不住。下半屏（part=lower）没有 AI，不拦。
 */
export function triggersModel(url) {
  const u = new URL(url, 'http://127.0.0.1')
  return u.pathname.startsWith('/api/ai/') || (u.pathname === '/api/home/bundle' && u.searchParams.get('part') !== 'lower')
}
