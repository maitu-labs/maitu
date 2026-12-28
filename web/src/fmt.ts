
export function fmtNumber(value: number | null | undefined, digits = 2): string {
  return value == null || !Number.isFinite(value) ? '—' : value.toFixed(digits)
}
export function round(value: number, digits = 2): number {
  const factor = 10 ** digits
  return Math.round(value * factor) / factor
}
/** 不带正号的百分比（权重、仓位、胜率、波动等）。 */
export function pct(value: number | null | undefined, digits = 1): string { return value == null || !Number.isFinite(value) ? '—' : `${(value * 100).toFixed(digits)}%` }
/** 涨跌方向 class（up/down/空串），|x| < eps 视为持平。 */
export function dir(x: number | null | undefined, eps = 0.0005): '' | 'up' | 'down' {
  if (x == null || !Number.isFinite(x) || Math.abs(x) < eps) return ''
  return x > 0 ? 'up' : 'down'
}
/** 证券类型中文名（组合、看盘等共用）。 */
export const SECURITY_KIND_TEXT: Record<string, string> = { stock: '股票', fund: '场内基金', ofund: '场外基金', index: '指数' }
/** 涨跌类百分比：正数带 +，0 与负数不加（0 显示为 0.0%）。 */
export function signedPct(value: number | null | undefined, digits = 1): string { return value == null || !Number.isFinite(value) ? '—' : `${value > 0 ? '+' : ''}${(value * 100).toFixed(digits)}%` }
export function price(value: number | null | undefined, digits = 2): string { return fmtNumber(value, digits) }
/** 人民币金额：千分位 + 固定小数位（模拟盘、跟单等）。 */
export function money(value: number | null | undefined, digits = 2): string { return value == null || !Number.isFinite(value) ? '—' : value.toLocaleString('zh-CN', { minimumFractionDigits: digits, maximumFractionDigits: digits }) }
/** 盈亏类人民币金额：正数带 +，0 与负数同 money（色弱用户靠符号而不只靠红绿区分盈亏）。 */
export function signedMoney(value: number | null | undefined, digits = 2): string {
  const text = money(value, digits)
  return value != null && Number.isFinite(value) && value > 0 ? `+${text}` : text
}
/** 美元金额（Polymarket 模拟盘 / 评估）：$ 前缀、负数用 − 号、不加千分位，例如 −$12.50。 */
export function usdMoney(value: number | null | undefined, digits = 2): string {
  if (value == null || !Number.isFinite(value)) return '—'
  return `${value < 0 ? '−' : ''}$${Math.abs(value).toFixed(digits)}`
}
export function bigNum(value: number | null | undefined, digits = 1): string {
  if (value == null || !Number.isFinite(value)) return '—'
  const abs = Math.abs(value)
  if (abs >= 1e8) return `${(value / 1e8).toFixed(digits)} 亿`
  if (abs >= 1e4) return `${(value / 1e4).toFixed(digits)} 万`
  return value.toLocaleString('zh-CN', { maximumFractionDigits: digits })
}

// v4 P18（复评 P2-7）：加密页的时间与顶栏时钟、Polymarket 页一致，一律按北京时间显示（不用 toISOString 的 UTC，也不跟浏览器时区）。
// 全站口径：时刻一律按北京时间显示。不要对 Date 直接用 toLocaleTimeString / toLocaleString / getHours 等，
// 它们跟浏览器时区走：不在东八区的浏览器（或无头浏览器）会把 22:31 显示成 06:31。统一用下面的 bjClock / bjDateTime。
const SH_PARTS = new Intl.DateTimeFormat('en-CA', { timeZone: 'Asia/Shanghai', hourCycle: 'h23', year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit' })

/** 时刻输入：毫秒时间戳、带时区的时间串（RFC3339，如 …Z 或 …+08:00）或 Date。 */
export type TimeInput = number | string | Date

type ShParts = { year: string; month: string; day: string; hour: string; minute: string; second: string }

function shParts(t: TimeInput | null | undefined): ShParts | null {
  if (t == null || t === '') return null
  const d = t instanceof Date ? t : new Date(t)
  if (!Number.isFinite(d.getTime())) return null
  const p = Object.fromEntries(SH_PARTS.formatToParts(d).map((x) => [x.type, x.value]))
  return { year: p.year, month: p.month, day: p.day, hour: p.hour === '24' ? '00' : p.hour, minute: p.minute, second: p.second }
}

/** 北京时间钟点：“HH:MM:SS”（seconds=false 时“HH:MM”）；无效输入返回 '—'。 */
export function bjClock(t: TimeInput | null | undefined, seconds = true): string {
  const p = shParts(t)
  if (!p) return '—'
  return seconds ? `${p.hour}:${p.minute}:${p.second}` : `${p.hour}:${p.minute}`
}

/** 北京时间日期时间：默认“YYYY-MM-DD HH:MM:SS”；year=false 去掉年份（“MM-DD …”），seconds=false 去掉秒；无效输入返回 '—'。 */
export function bjDateTime(t: TimeInput | null | undefined, opts: { year?: boolean; seconds?: boolean } = {}): string {
  const p = shParts(t)
  if (!p) return '—'
  const date = opts.year === false ? `${p.month}-${p.day}` : `${p.year}-${p.month}-${p.day}`
  return `${date} ${opts.seconds === false ? `${p.hour}:${p.minute}` : `${p.hour}:${p.minute}:${p.second}`}`
}

/** 北京时间日期“YYYY-MM-DD”；无效输入返回 '—'。 */
export function bjDate(t: TimeInput | null | undefined): string {
  const p = shParts(t)
  return p ? `${p.year}-${p.month}-${p.day}` : '—'
}

/** ECharts 时间轴刻度（北京时间）：整点零分的日界显示“MM-DD”，其余显示“HH:MM”（withDate 时“MM-DD HH:MM”，用于跨多日的轴）。 */
export function bjAxisLabel(t: TimeInput, withDate = false): string {
  const p = shParts(t)
  if (!p) return ''
  if (p.hour === '00' && p.minute === '00') return `${p.month}-${p.day}`
  return withDate ? `${p.month}-${p.day} ${p.hour}:${p.minute}` : `${p.hour}:${p.minute}`
}

/** 毫秒时间戳 → 北京时间“YYYY-MM-DD HH:MM”（dateOnly 时只要日期）。 */
export function beijingStamp(ms: number, dateOnly = false): string {
  if (!Number.isFinite(ms)) return '—'
  return dateOnly ? bjDate(ms) : bjDateTime(ms, { seconds: false })
}

/** 价格小数位：≥1 美元 2 位，<1 美元 4 位（与后端 market.USMeta.PriceDigits 一致）。 */
export function usDigits(price: number): number {
  return price > 0 && price < 1 ? 4 : 2
}

export function fmtUSPrice(price: number | undefined | null): string {
  if (price == null || !Number.isFinite(price) || price <= 0) return ''
  return price.toFixed(usDigits(price))
}
