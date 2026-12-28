// 方案 U2：美股看盘页的纯函数（node --test 行为测试见 usWatchModel.test.mjs）。
// 时间口径：分钟 K 与报价时间是 Unix 毫秒，界面按北京时间显示、悬停附美东时间（按 IANA America/New_York 换算夏令时，不写死时差）；
// 日 K 的日期是美东当地日期，原样显示，不换算成北京日期。

import type { USIntraday, USQuote, USSessionToday } from '../../api'
import { US_INDICES } from '../../usIndices.ts'

export { US_INDICES }

/** 首屏、推流和断线兜底共用。同一成交时刻仍可能收到收盘状态或统计修正。 */
export function mergeUSQuote(quotes: Record<string, USQuote>, next?: USQuote) {
  if (!next) return quotes
  const prev = quotes[next.symbol]
  if (prev) {
    // 和服务端一致：同日已收盘的价格优先，盘前的 closed 快照不能挡住开盘报价。
    const changed = prev.date && prev.date === next.date && prev.session !== next.session
    if (changed && prev.session === 'closed' && etTime(prev.ts).slice(6) >= '09:30') return quotes
    const closing = changed && next.session === 'closed' && etTime(next.ts).slice(6) >= '09:30'
    if (!closing && prev.ts > next.ts) return quotes
    if (prev.ts === next.ts) {
      if (prev.session === 'closed' && next.session === 'regular') return quotes
      const keys = Object.keys(next) as (keyof USQuote)[]
      if (keys.length === Object.keys(prev).length && keys.every(key => next[key] === prev[key])) return quotes
    }
  }
  return { ...quotes, [next.symbol]: next }
}

export type USRef = { code: string; name: string }

/** 默认分组（与后端 job.USOvernight* 同一组代码；U1 的写法：指数不带 ^）。名称只是插件清单还没同步时的兜底。 */
export const US_CHINA: USRef[] = [
  ['BABA', '阿里巴巴'], ['PDD', '拼多多'], ['JD', '京东'], ['BIDU', '百度'], ['NIO', '蔚来'], ['BILI', '哔哩哔哩'],
].map(([code, name]) => ({ code, name }))
export const US_ETFS: USRef[] = [
  ['QQQ', '纳指100ETF'], ['SPY', '标普500ETF'], ['SOXX', '半导体ETF'], ['KWEB', '中概互联网ETF'],
].map(([code, name]) => ({ code, name }))

const DEFAULT_NAMES = new Map([...US_INDICES, ...US_CHINA, ...US_ETFS].map((r) => [r.code, r.name]))

/** 显示名：插件给的名称优先，其次兜底名；都没有返回空串（界面写“名称同步中”）。 */
export function usDisplayName(code: string, name?: string): string {
  return (name ?? '').trim() || DEFAULT_NAMES.get(code) || ''
}

// 插件报价的上游（us-market 的 source 字段）在页面上的写法；认不出的原样显示。
const US_SOURCE_LABEL: Record<string, string> = { yahoo: 'Yahoo', tencent: '腾讯', eastmoney: '东财' }

/** 报价来源的显示名：yahoo → Yahoo、tencent → 腾讯、eastmoney → 东财。 */
export function usSourceLabel(source: string | undefined | null): string {
  const s = (source ?? '').trim()
  return US_SOURCE_LABEL[s.toLowerCase()] ?? s
}

export { fmtUSPrice, usDigits } from '../../fmt.ts'

export function fmtSignedPct(pct: number | undefined | null): string {
  if (pct == null || !Number.isFinite(pct)) return ''
  return `${pct > 0 ? '+' : pct < 0 ? '−' : ''}${Math.abs(pct).toFixed(2)}%`
}

export function toneOf(v: number | undefined | null): 'up' | 'down' | '' {
  if (v == null || !Number.isFinite(v) || v === 0) return ''
  return v > 0 ? 'up' : 'down'
}

const fmtCache = new Map<string, Intl.DateTimeFormat>()
function parts(ms: number, timeZone: string): Record<string, string> {
  let f = fmtCache.get(timeZone)
  if (!f) {
    f = new Intl.DateTimeFormat('en-CA', { timeZone, year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
    fmtCache.set(timeZone, f)
  }
  const out: Record<string, string> = {}
  for (const p of f.formatToParts(new Date(ms))) out[p.type] = p.value
  return out
}

/** 北京时间 "MM-DD HH:mm"。 */
export function bjTime(ms: number): string {
  const p = parts(ms, 'Asia/Shanghai')
  return `${p.month}-${p.day} ${p.hour}:${p.minute}`
}

/** 美东时间 "MM-DD HH:mm"（夏令时由浏览器时区库换算）。 */
export function etTime(ms: number): string {
  const p = parts(ms, 'America/New_York')
  return `${p.month}-${p.day} ${p.hour}:${p.minute}`
}

/** 分钟 K 悬停标签：“北京 12-18 22:31 · 美东 09:31”（美东与北京不在同一天时美东也带日期）。 */
export function bjEtLabel(ms: number): string {
  const bj = bjTime(ms), et = etTime(ms)
  return `北京 ${bj} · 美东 ${et.slice(0, 5) === bj.slice(0, 5) ? et.slice(6) : et}`
}

export type USBar = { t: number; o: number; h: number; l: number; c: number; v: number }

/**
 * 把实时报价并进分钟 K 的最后一根：报价时间落在最后一根的周期内就更新收盘与高低（不改成交量，下一次拉分钟 K 再校准）；
 * 落在下一根周期里时新开一根（开高低收都是报价价格、量为 0）。休市（session 不是 regular）的报价不动 K 线。
 */
export function mergeQuoteIntoBars(bars: USBar[], q: { price: number; ts: number; session?: string } | null | undefined, periodMs: number): USBar[] {
  if (!q || q.session !== 'regular' || !bars.length || !(q.price > 0) || !(q.ts > 0)) return bars
  const last = bars[bars.length - 1]
  if (q.ts < last.t) return bars
  const a = parts(last.t, 'America/New_York'), b = parts(q.ts, 'America/New_York')
  if (a.year !== b.year || a.month !== b.month || a.day !== b.day) return bars
  if (q.ts < last.t + periodMs) {
    if (last.c === q.price && last.h >= q.price && last.l <= q.price) return bars
    return [...bars.slice(0, -1), { ...last, c: q.price, h: Math.max(last.h, q.price), l: Math.min(last.l, q.price) }]
  }
  const t = last.t + Math.floor((q.ts - last.t) / periodMs) * periodMs
  return [...bars, { t, o: q.price, h: q.price, l: q.price, c: q.price, v: 0 }]
}

export type USDailyRows = { dates: string[]; open: number[]; high: number[]; low: number[]; close: number[]; volume: number[] }

/**
 * 把报价并成日 K 的“当天这根”（日期是报价的美东日期）：
 *   - 日线里还没有这一天：追加一根。收盘后照样追加，直到正式日线同步回来（美东 17:00 之后），当天这根不会先出现又消失；
 *   - 日线最后一根就是这一天：盘中更新收盘与高低，收盘后以同步回来的正式日线为准，不改。
 */
export function mergeQuoteIntoDaily(d: USDailyRows, q: { price: number; date: string; open?: number; high?: number; low?: number; volume?: number; session?: string } | null | undefined): USDailyRows {
  if (!q || !(q.price > 0) || !q.date || !d.dates.length) return d
  const n = d.dates.length
  const lastDate = d.dates[n - 1]
  if (q.date < lastDate || (q.date === lastDate && q.session !== 'regular')) return d
  const o = q.open && q.open > 0 ? q.open : q.price
  const h = Math.max(q.high && q.high > 0 ? q.high : q.price, q.price, o)
  const l = Math.min(q.low && q.low > 0 ? q.low : q.price, q.price, o)
  if (q.date === lastDate) {
    const set = <T,>(xs: T[], v: T) => [...xs.slice(0, -1), v]
    return { dates: d.dates, open: d.open, high: set(d.high, Math.max(d.high[n - 1], h)), low: set(d.low, Math.min(d.low[n - 1] || l, l)), close: set(d.close, q.price), volume: d.volume }
  }
  return {
    dates: [...d.dates, q.date], open: [...d.open, o], high: [...d.high, h], low: [...d.low, l], close: [...d.close, q.price], volume: [...d.volume, q.volume ?? 0],
  }
}

// 首屏的盘中标记只在没有更新的收盘报价时有效。
export function usTrading(today: USSessionToday, quote?: USQuote | null): boolean {
  return quote?.session === 'regular' || (!!today.trading && !(quote?.session === 'closed' && quote.date >= today.date))
}

export function keepQueuedMinutes(prev: USIntraday | null, next: USIntraday): USIntraday {
  return next.retryAfterSec && prev?.bars.length && prev.code === next.code && prev.period === next.period &&
    next.date && prev.date === next.date ? { ...next, bars: prev.bars, sessions: prev.sessions } : next
}

export const MAX_US_RETRIES = 5

// 返回前台时轮询器可能立即唤醒两次（还有上一轮在途）。按完成时刻计时，容许毫秒取整。
export function minutePollDue(completed: number, interval: number, now: number) {
  return now - completed >= interval - 1
}

/** 分钟 K 要不要接着轮询、隔多久：盘中 30 秒；刚收盘、最后一分钟可能还没补齐时 60 秒；其余不轮询。 */
export function usIntradayPollMs(trading: boolean, res: { trading: boolean; settling?: boolean; retryAfterSec?: number } | null | undefined, queued = 0): number | null {
  if (res?.retryAfterSec && res.retryAfterSec > 0 && queued <= MAX_US_RETRIES) return Math.min(10, Math.max(1, res.retryAfterSec)) * 1000
  if (trading || res?.trading) return 30_000
  return res?.settling ? 60_000 : null
}

/** 报价状态行：盘中写美东时间，收盘后写“已收盘（美东 MM-DD）”。 */
export function usQuoteStatus(q: { ts: number; session?: string; date?: string } | null | undefined): { tone: 'live' | 'idle'; text: string } {
  if (!q || !(q.ts > 0)) return { tone: 'idle', text: '' }
  if (q.session === 'regular') return { tone: 'live', text: `盘中 · 北京 ${bjTime(q.ts).slice(6)} · 美东 ${etTime(q.ts).slice(6)}` }
  return { tone: 'idle', text: `已收盘 · 美东 ${(q.date ?? '').slice(5) || etTime(q.ts).slice(0, 5)}` }
}
