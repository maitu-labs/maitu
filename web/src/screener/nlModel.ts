// v4 P11：一句话选股与自定义条件分组的纯函数（node --test 见 nlModel.test.mjs）。
// 条件片、“已选 N 个条件”、“我理解的是”和发给后端的参数都从同一份 ScreenerFilter 算出来，保证看到的就是要筛的。
// 注意：本文件需能被 node --test 直接导入（只用可擦除的类型语法，运行时导入写 .ts 扩展名）。
import type { ScreenerBacktestRequest, ScreenerNLResp } from '../api'
import { queueWaitText } from '../computeWait.ts'
import { SCREENER_INIT, type ScreenerFilter } from '../screenerFilters.ts'

/** 自定义条件的分组（方案 7.5）。 */
export type ConditionGroup = 'price' | 'valuation' | 'size' | 'trend' | 'finance' | 'industry'

export const CONDITION_GROUPS: { id: ConditionGroup; label: string; hint: string }[] = [
  { id: 'price', label: '价格与板块', hint: '' },
  { id: 'valuation', label: '估值', hint: 'PE、PB 与它们在自己近 5 年、在行业里的位置' },
  { id: 'size', label: '规模', hint: '总市值、成交额与换手率' },
  { id: 'trend', label: '走势', hint: '近 20 日涨跌、200 日均线与波动' },
  { id: 'finance', label: '财务', hint: 'ROE、股息率、净利润同比与负债率（来自财报与分红）' },
  { id: 'industry', label: '行业', hint: '通达信行业与概念板块' },
]

/** 条件里的字符串字段（不含排序、条数、历史截面与综合打分）。 */
export type ConditionKey =
  | 'peMin' | 'peMax' | 'pbMin' | 'pbMax' | 'pePctMax' | 'pbPctMax' | 'industryPePctMax'
  | 'priceMin' | 'priceMax' | 'chgMin' | 'chgMax' | 'turnoverMin' | 'turnoverMax'
  | 'mvMin' | 'mvMax' | 'amtMin' | 'amtMax' | 'ret20Min' | 'ret20Max' | 'vol20Max'
  | 'roeMin' | 'divYieldMin' | 'profitYoYMin' | 'debtRatioMax'
  | 'industry' | 'board' | 'exclude' | 'prefix' | 'market' | 'aboveMa200' | 'q'

/** 一次最多排除几个行业 / 概念（与后端 screen.MaxExclude 一致）。 */
export const MAX_EXCLUDE = 20

/** 上市板块（与后端 screen.Markets 一致）。 */
export const MARKETS: readonly (readonly [string, string])[] = [['main', '主板'], ['chinext', '创业板'], ['star', '科创板'], ['bse', '北交所']]
export const splitList = (v: string) => v.split(/[,，、\s]+/).filter(Boolean)
/** “main,star” → “主板、科创板”。 */
export const marketLabel = (v: string) => splitList(v).map((k) => MARKETS.find(([key]) => key === k)?.[1] ?? k).join('、')

export const NUMBER_KEYS = [
  'priceMin', 'priceMax', 'chgMin', 'chgMax', 'turnoverMin', 'turnoverMax', 'amtMax',
  'peMin', 'peMax', 'pbMin', 'pbMax', 'pePctMax', 'pbPctMax', 'industryPePctMax', 'mvMin', 'mvMax', 'amtMin',
  'ret20Min', 'ret20Max', 'vol20Max', 'roeMin', 'divYieldMin', 'profitYoYMin', 'debtRatioMax',
] as const satisfies readonly ConditionKey[]

/** 一个条件片：一个指标（区间算一个）。keys 是删除这一项时要清空的字段。 */
export type ConditionChip = {
  id: string
  group: ConditionGroup | 'other'
  label: string
  keys: (keyof ScreenerFilter)[]
  /** 排除条件：一个行业 / 概念一片，value 是它的代码（界面用不同颜色，删除时只去掉这一个）。 */
  exclude?: string
}

type ChipDef = { id: string; group: ConditionGroup; name: string; lo?: ConditionKey; hi?: ConditionKey; unit: string }

/** 数值条件的定义（顺序即条件片的顺序）。 */
export const NUMBER_CHIPS: ChipDef[] = [
  { id: 'price', group: 'price', name: '价格', lo: 'priceMin', hi: 'priceMax', unit: ' 元' },
  { id: 'chg', group: 'price', name: '当日涨跌', lo: 'chgMin', hi: 'chgMax', unit: '%' },
  { id: 'pe', group: 'valuation', name: 'PE(TTM)', lo: 'peMin', hi: 'peMax', unit: ' 倍' },
  { id: 'pb', group: 'valuation', name: 'PB', lo: 'pbMin', hi: 'pbMax', unit: '' },
  { id: 'pePct', group: 'valuation', name: '5年PE分位', hi: 'pePctMax', unit: '%' },
  { id: 'pbPct', group: 'valuation', name: '5年PB分位', hi: 'pbPctMax', unit: '%' },
  { id: 'industryPePct', group: 'valuation', name: '行业内PE分位', hi: 'industryPePctMax', unit: '%' },
  { id: 'mv', group: 'size', name: '总市值', lo: 'mvMin', hi: 'mvMax', unit: ' 亿' },
  { id: 'amt', group: 'size', name: '成交额', lo: 'amtMin', hi: 'amtMax', unit: ' 万' },
  { id: 'turnover', group: 'size', name: '换手率', lo: 'turnoverMin', hi: 'turnoverMax', unit: '%' },
  { id: 'ret20', group: 'trend', name: '近20日涨跌', lo: 'ret20Min', hi: 'ret20Max', unit: '%' },
  { id: 'vol20', group: 'trend', name: '20日年化波动', hi: 'vol20Max', unit: '%' },
  { id: 'roe', group: 'finance', name: 'ROE', lo: 'roeMin', unit: '%' },
  { id: 'divYield', group: 'finance', name: '股息率', lo: 'divYieldMin', unit: '%' },
  { id: 'profitYoY', group: 'finance', name: '净利润同比', lo: 'profitYoYMin', unit: '%' },
  { id: 'debtRatio', group: 'finance', name: '负债率', hi: 'debtRatioMax', unit: '%' },
]

const filled = (v: unknown) => typeof v === 'string' && v.trim() !== ''

function rangeLabel(name: string, lo: string, hi: string, unit: string): string {
  if (lo && hi) return `${name} ${lo}–${hi}${unit}`
  if (lo) return `${name} ≥ ${lo}${unit}`
  return `${name} ≤ ${hi}${unit}`
}

/**
 * 条件片（已设的条件，区间算一项）。names 把行业 / 板块代码换成名称；证券类别只在不是股票时算一项。
 * 排序、条数、历史截面与综合打分不是“选出谁”的条件，不出现在这里。
 */
export function conditionChips(f: Partial<ScreenerFilter>, names: Record<string, string> = {}): ConditionChip[] {
  const out: ConditionChip[] = []
  if (f.kind === 'fund') out.push({ id: 'kind', group: 'other', label: '场内基金（ETF/LOF）', keys: ['kind'] })
  if (f.kind === 'all') out.push({ id: 'kind', group: 'other', label: '股票和场内基金', keys: ['kind'] })
  if (filled(f.q)) out.push({ id: 'q', group: 'other', label: `代码 / 名称含「${f.q!.trim()}」`, keys: ['q'] })
  if (filled(f.prefix)) out.push({ id: 'prefix', group: 'price', label: `代码 ${splitList(f.prefix!).join('、')} 开头`, keys: ['prefix'] })
  if (filled(f.market)) out.push({ id: 'market', group: 'price', label: marketLabel(f.market!), keys: ['market'] })
  if (filled(f.industry)) out.push({ id: 'industry', group: 'industry', label: `行业：${names[f.industry!] ?? f.industry}`, keys: ['industry'] })
  if (filled(f.board)) out.push({ id: 'board', group: 'industry', label: `板块：${names[f.board!] ?? f.board}`, keys: ['board'] })
  if (filled(f.exclude)) {
    for (const code of splitList(f.exclude!)) out.push({ id: `exclude:${code}`, group: 'industry', label: `不含 ${names[code] ?? code}`, keys: ['exclude'], exclude: code })
  }
  for (const d of NUMBER_CHIPS) {
    const lo = d.lo && filled(f[d.lo]) ? String(f[d.lo]).trim() : ''
    const hi = d.hi && filled(f[d.hi]) ? String(f[d.hi]).trim() : ''
    if (!lo && !hi) continue
    out.push({ id: d.id, group: d.group, label: rangeLabel(d.name, lo, hi, d.unit), keys: [d.lo, d.hi].filter(Boolean) as ConditionKey[] })
  }
  if (f.aboveMa200 === '1' || f.aboveMa200 === '0') {
    out.push({ id: 'ma200', group: 'trend', label: f.aboveMa200 === '1' ? '股价站上 200 日均线' : '股价低于 200 日均线', keys: ['aboveMa200'] })
  }
  if (f.watched) out.push({ id: 'watched', group: 'other', label: '只看自选', keys: ['watched'] })
  return out
}

/** 每个分组已设几项（“估值 2”）。 */
export function groupCounts(chips: ConditionChip[]): Record<ConditionGroup, number> {
  const out: Record<ConditionGroup, number> = { price: 0, valuation: 0, size: 0, trend: 0, finance: 0, industry: 0 }
  for (const c of chips) if (c.group !== 'other') out[c.group]++
  return out
}

/** 删掉一个条件片：清空它的字段（证券类别回到股票）。 */
export function removeChip(f: ScreenerFilter, chip: ConditionChip): ScreenerFilter {
  const next: ScreenerFilter = { ...f }
  if (chip.exclude) return { ...next, exclude: splitList(f.exclude).filter((c) => c !== chip.exclude).join(',') }
  for (const key of chip.keys) {
    if (key === 'kind') next.kind = 'stock'
    else if (key === 'watched') next.watched = false
    else if (key === 'aboveMa200') next.aboveMa200 = ''
    else (next as Record<string, unknown>)[key] = ''
  }
  return next
}

/** 一句话选股的草稿：只含后端给出的条件，其余字段为空（不带默认的“市值 ≥50 亿”，看到的就是要筛的）。 */
export function draftFromNL(resp: Pick<ScreenerNLResp, 'filters'>): ScreenerFilter {
  const draft: ScreenerFilter = { ...SCREENER_INIT, mvMin: '' }
  const src = resp.filters ?? {}
  for (const key of NUMBER_KEYS) {
    const v = src[key]
    if (typeof v === 'string' && v.trim() !== '' && Number.isFinite(Number(v))) draft[key] = v.trim()
  }
  for (const key of ['industry', 'board', 'prefix', 'market'] as const) {
    const v = src[key]
    if (typeof v === 'string' && v.trim() && [...v.trim()].length <= 64) draft[key] = v.trim()
  }
  if (typeof src.exclude === 'string') draft.exclude = splitList(src.exclude).filter((v) => [...v].length <= 30).slice(0, MAX_EXCLUDE).join(',')
  if (src.kind === 'fund' || src.kind === 'stock' || src.kind === 'all') draft.kind = src.kind
  if (src.aboveMa200 === '1' || src.aboveMa200 === '0') draft.aboveMa200 = src.aboveMa200
  if (src.watched === '1') draft.watched = true
  return draft
}

/** 地址参数或 AI 工具参数带来的条件 → 完整选股条件：只含给出的条件（不带默认的“市值 ≥50 亿”），排序跟着走。没有任何条件时返回 null。 */
export function filterFromParams(src: Record<string, unknown>): ScreenerFilter | null {
  const filters: Record<string, string> = {}
  for (const [k, v] of Object.entries(src)) if (typeof v === 'string' || typeof v === 'number') filters[k] = String(v)
  const next = draftFromNL({ filters })
  if (filters.q?.trim()) next.q = filters.q.trim().slice(0, 40)
  if (/^[A-Za-z0-9]{1,20}$/.test(filters.sort ?? '')) next.sort = filters.sort
  next.desc = filters.desc === '0' ? '0' : '1'
  return conditionChips(next).length || filters.sort ? next : null
}

/** 选股条件 → 选股页地址参数（与 /api/screener 同名）。 */
export function screenerQuery(f: ScreenerFilter): string {
  const p = new URLSearchParams({ kind: f.kind })
  for (const key of [...NUMBER_KEYS, 'q', 'industry', 'board', 'exclude', 'prefix', 'market', 'aboveMa200'] as const) if (filled(f[key])) p.set(key, f[key].trim())
  if (f.watched) p.set('watched', '1')
  p.set('sort', f.sort)
  p.set('desc', f.desc)
  return p.toString()
}

export type ScreenerLink = { query: string; label: string }

/** 问 AI 用选股器查过的条件 → “在选股页打开”的入口：翻页（offset、limit）算同一组，最多给 3 组。 */
export function screenerLinks(tools: readonly { tool: string; args: string; ok?: boolean }[]): ScreenerLink[] {
  const out: ScreenerLink[] = []
  for (const t of tools) {
    if (t.tool !== 'query_screener' || !t.ok) continue
    let a: Record<string, unknown>
    try { a = JSON.parse(t.args) as Record<string, unknown> } catch { continue }
    if (!a || typeof a !== 'object') continue
    const f = filterFromParams({
      ...a, q: a.keyword, board: a.concept, watched: a.watchedOnly === true ? '1' : '', sort: a.sort || 'mv', desc: a.asc === true ? '0' : '1',
      aboveMa200: a.aboveMa200 === true ? '1' : a.aboveMa200 === false ? '0' : '',
    })
    if (!f) continue
    const query = screenerQuery(f)
    if (!out.some((x) => x.query === query)) out.push({ query, label: conditionChips(f).map((c) => c.label).join(' · ') })
  }
  return out.slice(-3)
}

/** 把草稿套到当前选股：条件全部换成草稿的，保留历史截面日期与排序、条数；不带综合打分。 */
export function applyDraft(current: ScreenerFilter, draft: ScreenerFilter): ScreenerFilter {
  const next: ScreenerFilter = { ...draft, asOf: current.asOf, sort: current.sort, desc: current.desc, limit: current.limit }
  delete next.factorWeights
  return next
}

/** “我理解的是……”：由条件片拼出来（编辑、删除后跟着变）。 */
export function understoodText(chips: ConditionChip[]): string {
  if (!chips.length) return '还没有条件。可以说说市值、市盈率、股息率、涨跌、ROE、负债率、行业等。'
  return `我理解的是：${chips.map((c) => c.label).join('、')}。`
}

/** 条件片对应的原话说明（模糊说法的取值口径），按条件片顺序，只保留仍在的条件。 */
export function chipNotes(chips: ConditionChip[], notes: Record<string, string> | undefined): string[] {
  if (!notes) return []
  const out: string[] = []
  for (const c of chips) {
    for (const k of c.keys) {
      const n = notes[k as string]
      if (n && !out.includes(n)) out.push(n)
    }
  }
  return out
}

/** 条件片来自模型的（任何一个字段来自模型即算）。 */
export function chipFromAI(chip: ConditionChip, sources: Record<string, string> | undefined): boolean {
  return !!sources && chip.keys.some((k) => sources[k as string] === 'ai')
}

/** 编辑一个数值条件片的取值；空串表示不限。非法数字返回 null（界面提示，不改条件）。 */
export function editChipValue(f: ScreenerFilter, key: ConditionKey, raw: string): ScreenerFilter | null {
  const v = raw.trim()
  if (v !== '' && (key as string) !== 'industry' && (key as string) !== 'board' && !Number.isFinite(Number(v))) return null
  return { ...f, [key]: v }
}

/** 选股条件 → 条件回测请求（后端按同一白名单解析）。带上排序列和方向以识别内置方案，综合打分模式带权重。 */
export function backtestRequest(f: ScreenerFilter): ScreenerBacktestRequest {
  const filters: Record<string, string> = { kind: f.kind }
  for (const key of NUMBER_KEYS) if (filled(f[key])) filters[key] = f[key].trim()
  for (const key of ['q', 'industry', 'board', 'exclude', 'prefix', 'market'] as const) if (filled(f[key])) filters[key] = f[key].trim()
  if (f.aboveMa200) filters.aboveMa200 = f.aboveMa200
  if (f.watched) filters.watched = '1'
  const req: ScreenerBacktestRequest = { filters, sort: f.sort, desc: f.desc }
  if (f.factorWeights) req.factorWeights = { ...f.factorWeights }
  return req
}

/** 历史日历被修订后，同一组条件也要重新计算。 */
export function backtestKey(req: ScreenerBacktestRequest, calendarRevision: number, dataVersion = ''): string {
  const filters = Object.keys(req.filters).sort().map((k) => `${k}=${req.filters[k]}`).join('&')
  const weights = req.factorWeights ? Object.keys(req.factorWeights).sort().map((k) => `${k}:${req.factorWeights![k]}`).join(',') : ''
  return `${calendarRevision}|${dataVersion}|${filters}|${req.sort}|${req.desc}|${weights}`
}

/** 回测状态的一行文字（结果出来前写“正在回测（约 N 分钟）”，N 由后端按实测给出）。 */
export function backtestProgressText(state: 'queued' | 'running', position: number, elapsedMs: number, estimateSec: number, queuedBehind = ''): string {
  const est = estimateSec >= 60 ? `约 ${Math.round(estimateSec / 60)} 分钟` : `约 ${estimateSec} 秒`
  if (state === 'queued') return `正在回测（${est}）· 排队中${position > 0 ? `，前面还有 ${position} 个` : ''}`
  const sec = Math.max(0, Math.round(elapsedMs / 1000))
  if (queuedBehind) return `正在回测（${est}）· ${queueWaitText(queuedBehind, sec)}`
  const used = sec >= 60 ? `${Math.floor(sec / 60)} 分 ${sec % 60} 秒` : `${sec} 秒`
  return `正在回测（${est}）· 已用 ${used}`
}
