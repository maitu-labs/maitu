// v5 W4：美股页（#/us）三栏的纯函数。node --test 行为测试见 usPageModel.test.mjs。
// 原则：数字一律来自接口（美股证券状态、/api/us/watch、/api/us/search、/api/us/overnight、推流 us:quote:*、K 线读盘），
// 这里只做挑选、格式化和“有就显示、没有就不显示”的判断，不估算、不补数，也不写“—”冒充。
// 注意：本文件需能被 node --test 直接导入（只用可擦除的类型语法，运行时导入写 .ts 扩展名）。
import type { ReadbarReading, USOvernight, USOvernightItem, USQuote, USSecurityStatus, USSessionToday } from '../../api/types'
import { patternLabel } from '../watch/readbarModel.ts'
import { fmtSignedPct, fmtUSPrice, toneOf, US_CHINA, US_ETFS, US_INDICES, usDisplayName, type USRef } from '../watch/usWatchModel.ts'

// ---- 左栏分类 ----

export type USGroupKey = 'watch' | 'index' | 'china' | 'etf'

/** 左栏分类（方案 5.5：自选 / 指数 / 中概 / ETF）。指数、中概、ETF 是宿主同步与首页“隔夜美股”用的同一组代码。 */
export const US_GROUPS: { key: USGroupKey; label: string; items: USRef[] }[] = [
  { key: 'watch', label: '自选', items: [] },
  { key: 'index', label: '指数', items: US_INDICES },
  { key: 'china', label: '中概', items: US_CHINA },
  { key: 'etf', label: 'ETF', items: US_ETFS },
]

export function parseUSGroup(v: string | null | undefined): USGroupKey | null {
  return v === 'watch' || v === 'index' || v === 'china' || v === 'etf' ? v : null
}

/**
 * 当前分类：记住的分类优先；没记过时有自选就开自选，否则开指数（自选还在读时先开自选，读完为空再落到指数）。
 */
export function pickUSGroup(stored: USGroupKey | null, watchCount: number | null): USGroupKey {
  if (stored) return stored
  return watchCount === 0 ? 'index' : 'watch'
}

/** /api/us/overnight 分组的键 → 左栏 / 右栏分类键（接口里中概叫 china、指数叫 index，和左栏一致）。 */
export function overnightItems(data: USOvernight | null | undefined, key: string): USOvernightItem[] {
  if (!data?.show) return []
  return data.groups?.find((g) => g.key === key)?.items ?? []
}

/** 一组代码对应的名称：插件给的名称（自选 / 搜索 / 隔夜接口）优先，其次是看盘页原有的兜底名。 */
export function usRefName(code: string, ...names: (string | null | undefined)[]): string {
  for (const n of names) if (n && n.trim()) return n.trim()
  return usDisplayName(code)
}

export type USRow = {
  code: string
  name: string
  /** 现价（已格式化）；没有报价时为空串。 */
  price: string
  /** 现价数值（跳价闪烁用）；没有报价时为 null。 */
  value: number | null
  /** 涨跌幅（百分数）；没有昨收时为 null（不着色、不写 0）。 */
  pct: number | null
  /** 数据来自哪里：live 实时报价 / overnight 隔夜收盘 / none 还没取到。 */
  from: 'live' | 'overnight' | 'none'
}

/**
 * 一行行情：实时报价（推流或接口）优先；还没有实时报价时用 /api/us/overnight 的收盘；两者都没有时价格留空（界面写“取价中”）。
 * 涨跌幅只在有昨收时给出（报价的 pct 或隔夜接口的 pct），不自己算。
 */
export function usRow(ref: USRef, quote: USQuote | null | undefined, overnight?: USOvernightItem | null): USRow {
  const name = usRefName(ref.code, ref.name, overnight?.name)
  if (quote && quote.price > 0) {
    return { code: ref.code, name, price: fmtUSPrice(quote.price), value: quote.price, pct: quote.prevClose ? quote.pct : null, from: 'live' }
  }
  if (overnight && overnight.close > 0) {
    return { code: ref.code, name, price: fmtUSPrice(overnight.close), value: overnight.close, pct: overnight.prevClose > 0 ? overnight.pct : null, from: 'overnight' }
  }
  return { code: ref.code, name, price: '', value: null, pct: null, from: 'none' }
}

/** 一组行：按 refs 的顺序，每只找它的实时报价和隔夜收盘。 */
export function usRows(refs: USRef[], quotes: Record<string, USQuote | undefined>, overnight: USOvernightItem[] = []): USRow[] {
  const byCode = new Map(overnight.map((it) => [it.code, it]))
  return refs.map((ref) => usRow(ref, quotes[ref.code], byCode.get(ref.code)))
}

/** 涨跌家数（只数有涨跌幅的行；平盘不计入涨跌）。 */
export function upDownCount(rows: USRow[]): { up: number; down: number; known: number } {
  let up = 0, down = 0, known = 0
  for (const r of rows) {
    if (r.pct == null || !Number.isFinite(r.pct)) continue
    known++
    if (r.pct > 0) up++
    else if (r.pct < 0) down++
  }
  return { up, down, known }
}

/**
 * 右栏卡片的元信息（方案 4.5：只写“范围 + 时间”，≤12 字）：有常规时段的报价时写“盘中”，
 * 否则写最近一场的美东日期“美东 12-18 收盘”（取报价日期，没有报价时用隔夜接口的日期）；都没有时为空。
 */
export function usBoardMeta(quotes: (USQuote | null | undefined)[], overnightDate?: string): string {
  if (quotes.some((q) => q?.session === 'regular' && q.price > 0)) return '盘中'
  const dates = quotes.map((q) => q?.date ?? '').filter(Boolean).sort()
  const date = dates[dates.length - 1] || overnightDate || ''
  return date ? `美东 ${date.slice(5)} 收盘` : ''
}

// ---- 报价头 ----

export type USStat = { key: string; label: string; value: string }

/**
 * 报价头的统计格：只列插件报价里真的有的字段（开盘、最高、最低、昨收、成交量），没有的整格不显示，不写“—”。
 * 指数没有成交量（插件给的是 0 或不给），不显示这一格。市值、PE、52 周区间插件没有给出估值快照，这里不显示，也不自己算。
 */
export function usQuoteStats(q: USQuote | null | undefined, isIndex: boolean): USStat[] {
  if (!q) return []
  const out: USStat[] = []
  const price = (key: string, label: string, v: number | undefined) => { const s = fmtUSPrice(v); if (s) out.push({ key, label, value: s }) }
  price('open', '开盘', q.open)
  price('high', '最高', q.high)
  price('low', '最低', q.low)
  price('prevClose', '昨收', q.prevClose)
  if (!isIndex && q.volume && q.volume > 0) out.push({ key: 'volume', label: '成交量', value: fmtVolume(q.volume) })
  return out
}

/** 成交股数：≥1 亿写“x.xx 亿股”，≥1 万写“x 万股”，否则写整数股。 */
export function fmtVolume(v: number): string {
  if (!(v > 0)) return ''
  if (v >= 1e8) return `${(v / 1e8).toFixed(2)} 亿股`
  if (v >= 1e4) return `${Math.round(v / 1e4)} 万股`
  return `${Math.round(v)} 股`
}

/** 涨跌额文本：“+10.51”“−0.32”（位数跟现价走）。 */
export function fmtSignedChange(change: number | undefined | null, digits: number): string {
  if (change == null || !Number.isFinite(change)) return ''
  return `${change > 0 ? '+' : change < 0 ? '−' : ''}${Math.abs(change).toFixed(digits)}`
}

export { fmtSignedPct, fmtUSPrice, toneOf }

// ---- 交易时段条（右栏底部两行） ----

const hhmm = (s?: string) => (s && s.length >= 16 ? s.slice(11, 16) : '')

/**
 * 交易时段条第一行：今天（美东日期）开不开市、北京时间开收盘时刻。数据来自美股证券状态的 today（宿主按 NYSE 规则和本地日历算）。
 * 例：“美东 12-18 · 开市 · 北京 22:30–05:00”、“美东 12-25 · 休市（圣诞节）”、“美东 11-27 · 13:00 提前收盘 · 北京 22:30–02:00”。
 */
export function usSessionLine(t: USSessionToday | null | undefined): string {
  if (!t?.date) return ''
  const day = `美东 ${t.date.slice(5)}`
  if (!t.open) return `${day} · 休市${t.reason ? `（${t.reason}）` : ''}`
  const range = t.openAt && t.closeAt ? ` · 北京 ${hhmm(t.openAt)}–${hhmm(t.closeAt)}` : ''
  const state = t.trading ? '交易中' : t.earlyClose ? `${t.earlyClose} 提前收盘` : '开市'
  return `${day} · ${state}${range}`
}

/** 交易时段条第二行：规则要点（来自宿主的美股市场定义）。例：“1 股起 · 无涨跌停 · 当天可卖 · 美元”。 */
export function usRulesLine(rules: USSecurityStatus['rules'] | null | undefined): string {
  if (!rules) return ''
  const parts = [
    rules.lotSize > 0 ? `${rules.lotSize} 股起` : '',
    rules.priceLimit ? '有涨跌停' : '无涨跌停',
    rules.sameDaySell ? '当天可卖' : '次日可卖',
    rules.currency === 'USD' ? '美元' : rules.currency,
  ]
  return parts.filter(Boolean).join(' · ')
}

/** 抽屉里“今天”的一句：开市 / 休市 / 提前收盘，加北京时间的开收盘日期时刻。 */
export function usTodayText(t: USSessionToday): string {
  if (!t.open) return `休市${t.reason ? `（${t.reason}）` : ''}`
  const range = t.openAt && t.closeAt ? `，北京时间 ${t.openAt.slice(5)} 开盘、${t.closeAt.slice(5)} 收盘` : ''
  return `${t.earlyClose ? `美东 ${t.earlyClose} 提前收盘${t.reason ? `（${t.reason}）` : ''}` : '开市'}${range}${t.trading ? ' · 正在交易' : ''}`
}

const WEEKDAYS = ['日', '一', '二', '三', '四', '五', '六']

const usDayText = (date: string) => `美东 ${date.slice(5)}（周${WEEKDAYS[new Date(`${date}T00:00:00Z`).getUTCDay()]}）`

/** 休市时写下一个开市日和北京时间开盘时刻，如“美东 12-28（周一）· 北京 22:30”（开盘时两地是同一天，日期只写一次）。开市的日子为空。 */
export function usNextOpenLine(today: USSessionToday | null | undefined, next: USSessionToday | null | undefined): string {
  if (!today?.date || today.open || !next?.date) return ''
  return `${usDayText(next.date)}${next.openAt ? `· 北京 ${hhmm(next.openAt)}` : ''}${next.earlyClose ? ` · ${next.earlyClose} 提前收盘` : ''}`
}

/** 抽屉里“下一个休市或提前收盘”的一句，如“美东 12-25（周五）休市：圣诞节”。 */
export function usNextSpecialText(next: USSessionToday | null | undefined): string {
  if (!next?.date) return ''
  const day = usDayText(next.date)
  const reason = next.reason ? `：${next.reason}` : ''
  if (!next.open) return `${day}休市${reason}`
  return `${day}${next.earlyClose} 提前收盘${reason}${next.closeAt ? `，北京时间 ${next.closeAt.slice(5)} 收盘` : ''}`
}

/** 时段条的预告：下一个休市日或提前收盘日在 7 天以内才写，平时不占地方。 */
export function usNextSpecialLine(today: USSessionToday | null | undefined, next: USSessionToday | null | undefined): string {
  if (!today?.date || !next?.date) return ''
  const days = (Date.parse(next.date) - Date.parse(today.date)) / 86_400_000
  if (!(days > 0 && days <= 7)) return ''
  return `美东 ${next.date.slice(5)} · ${next.open ? `${next.earlyClose} 提前收盘` : '休市'}${next.reason ? `（${next.reason}）` : ''}`
}

/** 抽屉里“交易规则”的一句（与原看盘页右栏同一口径）。 */
export function usRulesText(rules: USSecurityStatus['rules']): string {
  return `${rules.lotSize} 股起买；${rules.priceLimit ? '有涨跌停' : '没有涨跌停'}；${rules.sameDaySell ? '当天买入当天可卖' : '当天买入次日才能卖'}；价格单位 ${rules.currency}`
}

// ---- K 线读盘的四张结论卡（设计稿 04） ----

export type ReadbarCard = { key: string; label: string; value: string; tone: 'up' | 'down' | '' }

const DIR_NAME: Record<string, string> = { bull: '阳线', bear: '阴线', flat: '平盘' }
const fmtPct0 = (v: number) => `${Math.round(v)}%`

/**
 * 四张结论卡，全部取自 K 线读盘接口的字段（形态名用与后端一致的中文映射）：
 * 形态与实体（阴阳 / 形态 + 实体占比）、量能（量比 20 日）、关键位（是否收破前一日高低）、近几日（阴阳根数 + 区间涨跌）。
 * 某项接口没给（null / 缺开高低）时这张卡不出现，不写“—”。
 */
export function usReadbarCards(reading: ReadbarReading | null | undefined, digits = 2): ReadbarCard[] {
  if (!reading) return []
  const c = reading.candle
  const tone = (d?: string): ReadbarCard['tone'] => (d === 'bull' ? 'up' : d === 'bear' ? 'down' : '')
  const cards: ReadbarCard[] = []
  if (c.direction) {
    const shape = patternLabel(c.pattern) || DIR_NAME[c.direction] || ''
    const body = c.bodyPct != null && Number.isFinite(c.bodyPct) ? `实体 ${fmtPct0(c.bodyPct)}` : ''
    if (shape || body) cards.push({ key: 'shape', label: '形态与实体', value: [shape, body].filter(Boolean).join(' · '), tone: tone(c.direction) })
  }
  if (c.relVol != null && Number.isFinite(c.relVol)) {
    cards.push({ key: 'volume', label: '量比（较 20 日均量）', value: `${c.relVol.toFixed(2)} 倍`, tone: '' })
  }
  if (c.closedAbovePrevHigh != null || c.closedBelowPrevLow != null) {
    const px = (v: number | null) => (v != null && v > 0 ? ` ${v.toFixed(digits)}` : '')
    if (c.closedAbovePrevHigh) cards.push({ key: 'level', label: '关键位', value: `收破前高${px(c.prevHigh)}`, tone: 'up' })
    else if (c.closedBelowPrevLow) cards.push({ key: 'level', label: '关键位', value: `收破前低${px(c.prevLow)}`, tone: 'down' })
    else cards.push({ key: 'level', label: '关键位', value: '收在前一日高低之间', tone: '' })
  }
  const r = reading.recent
  const n = (r?.bull ?? 0) + (r?.bear ?? 0) + (r?.flat ?? 0) + (r?.unknown ?? 0)
  if (r && n > 0 && r.bull + r.bear > 0) {
    const chg = r.changePct != null && Number.isFinite(r.changePct) ? ` · ${fmtSignedPct(r.changePct)}` : ''
    cards.push({ key: 'recent', label: `近 ${n} 日`, value: `${r.bull} 阳 ${r.bear} 阴${chg}`, tone: toneOf(r.changePct) })
  }
  return cards
}

// 下方面板标签：v8-G2 起在 ui/bottomTabsModel.ts（概况 / K 线读盘 / 笔记，与加密页同一套“退到第一个”的规则）。

// ---- 推流主题 ----

/** 一条推流连接里要订阅的美股报价主题：焦点证券 + 左栏当前分类 + 右栏核心指数与热门中概（去重、保序）。 */
export function usQuoteTopics(code: string, ...lists: string[][]): string {
  const codes = [code, ...lists.flat()].filter(Boolean)
  return [...new Set(codes)].map((c) => `us:quote:${c}`).join(',')
}

// ---- 插件状态 ----

/**
 * 美股证券状态是不是“插件在运行、可以看盘”：只认 state=ready。plugin_missing 和未知状态都按“未运行”处理。
 * ready 但 available=false 是“插件在跑、这只取不到报价”，照常显示三栏，报价头写 quoteError。
 */
export function usReady(status: Pick<USSecurityStatus, 'state'> | null | undefined): boolean {
  return status?.state === 'ready'
}

/**
 * 站内换了代码、新状态还没回来（要等报价，慢时 3–5 秒）时，三栏先用这份：代码是新的，时段、规则、来源沿用上一份（全市场一样），
 * 报价、自选、证券资料一律不带上一只的——否则从个股切到 ETF，“财务”页签会多留几秒。
 * 内置分组里的指数和 ETF 类型已知，先写上，页签与报价头一步到位；别的代码类型留空，等状态回来。
 */
export function pendingUSStatus(prev: USSecurityStatus, code: string, error?: unknown): USSecurityStatus {
  const inGroup = (refs: USRef[]) => refs.find((r) => r.code === code)
  const index = inGroup(US_INDICES)
  const known = index ?? inGroup(US_ETFS)
  return {
    ...prev, code, available: false, watched: undefined, quote: undefined,
    security: known ? { code, name: known.name, nameEn: '', type: index ? 'index' : 'etf' } : undefined,
    quoteError: error ? (error instanceof Error && error.message) || '读取失败，稍后再试' : undefined,
  }
}
