// v7-W3：盯盘告警的现价、百分比预设、距触发与跳转目标（纯函数，行为测试见 alertTargetModel.test.mjs）。
// 这里只做两个接口数字之间的展示性换算（方案 9.1 第 5 条），不造数。
import type { CryptoSymbolsResp } from './api/types'
import { pageHref } from './navigationModel.ts'
import { quoteHash } from './quoteTargets.ts'
import { newsCodeKind } from './newsLogic.ts'

/** 默认现货的滚动行情。刷新失败或交易所不一致时，不用另一市场的涨跌补值。 */
export function spotAlertQuote(symbol: string, snapshot: CryptoSymbolsResp | null, quote?: AlertQuote): AlertQuote | undefined {
  if (!snapshot || snapshot.stale || !snapshot.tickersAt || (quote?.source && snapshot.venue !== quote.source)) return quote
  const item = snapshot.items.find(t => t.symbol === symbol)
  if (!item?.last || item.last <= 0) return quote
  return { price: quote?.price ?? item.last, changePct: item.pct24h != null && Number.isFinite(item.pct24h) ? item.pct24h : null }
}

export type AlertKind = 'stock' | 'fund' | 'crypto' | 'us'
export type AlertOp = 'gte' | 'lte'
/**
 * 一只告警标的的现价：price 为最新价，changePct 为今日（加密为 24 小时）涨跌幅（百分数，1.2 表示 +1.2%）。
 * trading 为 false 表示非交易时段，价格是收盘价，显示成“收盘”。
 */
export type AlertQuote = { price: number; source?: string; changePct: number | null; trading?: boolean; time?: string; halted?: boolean }

/** 设告警弹窗的快捷预设（方案 5.4 节，只有这 5 个）：相对现价的百分比。正数设“上穿或达到”，负数设“下穿或达到”。 */
export const PRICE_PRESETS = [3, 5, -3, -5, -8] as const

/** 价格的小数位：A 股 2 位，场内 ETF 3 位，美股 1 美元以上 2 位、以下 4 位，加密按量级（大币 2 位，小币到 8 位）。 */
export function priceDigits(kind: AlertKind, price: number): number {
  if (kind === 'stock') return 2
  if (kind === 'us') return Math.abs(price) >= 1 ? 2 : 4
  if (kind === 'fund') return 3
  const p = Math.abs(price)
  if (p >= 1000) return 2
  if (p >= 1) return 4
  return 8
}

/** 按现价和百分比算预设阈值，按品种的价位精度四舍五入；现价无效时返回 null。 */
export function presetThreshold(kind: AlertKind, price: number, pct: number): number | null {
  if (!Number.isFinite(price) || price <= 0 || !Number.isFinite(pct)) return null
  const digits = priceDigits(kind, price)
  return Number((price * (1 + pct / 100)).toFixed(digits))
}

/** 预设按钮的文字：“+3%”“−5%”。 */
export function presetLabel(pct: number): string {
  return `${pct > 0 ? '+' : '−'}${Math.abs(pct)}%`
}

export function presetOp(pct: number): AlertOp {
  return pct >= 0 ? 'gte' : 'lte'
}

function signedPct(value: number, digits = 2): string {
  const s = Math.abs(value).toFixed(digits)
  if (Number(s) === 0) return `${(0).toFixed(digits)}%`
  return `${value > 0 ? '+' : '−'}${s}%`
}

/** 价格按品种精度、带千分位：1,519.00。 */
export function priceText(kind: AlertKind, price: number): string {
  const digits = priceDigits(kind, price)
  return price.toLocaleString('en-US', { minimumFractionDigits: digits, maximumFractionDigits: digits })
}

/**
 * “现价”；非交易时段写“收盘”。午休（11:30–13:00）行情也标成非交易，但价格是上午收市价，写“午休”，不冒充收盘价。
 */
export function priceLabel(quote: AlertQuote): string {
  if (quote.halted) return '停牌'
  if (quote.trading !== false) return '现价'
  const m = /(\d{2}):(\d{2})(?::\d{2})?$/.exec(quote.time ?? '')
  const hm = m ? Number(m[1]) * 100 + Number(m[2]) : -1
  return hm >= 1130 && hm < 1300 ? '午休' : '收盘'
}

/** 弹窗顶部的“现价 1,519.00（+0.17%）”；非交易时段写“收盘”。 */
export function quoteText(kind: AlertKind, quote: AlertQuote): string {
  const price = `${priceLabel(quote)} ${priceText(kind, quote.price)}`
  return quote.halted || quote.changePct == null || !Number.isFinite(quote.changePct) ? price : `${price}（${signedPct(quote.changePct)}）`
}

export type TriggerDistance = {
  /** “现价 1,519.00”“收盘 1,519.00”“现涨跌 +1.20%”。 */
  current: string
  /** “距触发 +2.0%”“已越过阈值”。 */
  distance: string
  /** near：距离在 1%（或 1 个百分点）以内；passed：当前值已在阈值另一侧。 */
  state: 'far' | 'near' | 'passed'
  /** 悬停里的完整说明（已越过阈值时写清楚现在算不算满足、什么时候会再响）。 */
  tip?: string
}

/** 已越过阈值时悬停里的话（v7-W3 评审第 2 条）。 */
export const PASSED_TIP = '条件此刻已满足：告警只在穿越阈值的那一下响，回到阈值另一侧后再次穿越才会再响'

/**
 * 规则列表里一行的“现价 · 距触发”。只对价格和涨跌幅两种盘中指标给出；PE 分位、RSI 收盘后才算，返回 null。
 * 价格：距触发 = 阈值 / 现价 − 1（正数表示还要涨这么多）；涨跌幅：距触发 = 阈值 − 现涨跌，单位是百分点。
 */
export function triggerDistance(rule: { kind: AlertKind; metric: string; op: AlertOp; threshold: number }, quote: AlertQuote | undefined): TriggerDistance | null {
  if (!quote || !Number.isFinite(quote.price) || quote.price <= 0) return null
  // 停牌：价格不会动，告警也不评估，不写“距触发”。
  if (quote.halted && (rule.metric === 'price' || rule.metric === 'change_pct')) return { current: '停牌', distance: '', state: 'far' }
  if (rule.metric === 'price') {
    const current = `${priceLabel(quote)} ${priceText(rule.kind, quote.price)}`
    const gap = (rule.threshold / quote.price - 1) * 100
    const passed = rule.op === 'gte' ? gap <= 0 : gap >= 0
    if (passed) return { current, distance: '已越过阈值', state: 'passed', tip: PASSED_TIP }
    // 差距不到 0.1% 时多给一位小数，不写成“0.0%”。
    return { current, distance: `距触发 ${signedPct(gap, Math.abs(gap) < 0.1 ? 2 : 1)}`, state: Math.abs(gap) <= 1 ? 'near' : 'far' }
  }
  if (rule.metric === 'change_pct') {
    if (quote.changePct == null || !Number.isFinite(quote.changePct)) return null
    const current = `${priceLabel(quote) === '现价' ? '现涨跌' : `${priceLabel(quote)}涨跌`} ${signedPct(quote.changePct)}`
    const gap = rule.threshold - quote.changePct
    const passed = rule.op === 'gte' ? gap <= 0 : gap >= 0
    if (passed) return { current, distance: '已越过阈值', state: 'passed', tip: PASSED_TIP }
    return { current, distance: `距触发 ${gap > 0 ? '+' : '−'}${Math.abs(gap).toFixed(Math.abs(gap) < 0.1 ? 2 : 1)} 个百分点`, state: Math.abs(gap) <= 1 ? 'near' : 'far' }
  }
  return null
}

/** 告警标的的站内地址：A 股、场内 ETF 去看盘页，加密去加密行情页，美股去美股页（v8-G4）。代码不合法时返回空串（不渲染成链接）。 */
export function alertTargetHref(kind: string, code: string, logId?: number): string {
  if ((kind === 'stock' || kind === 'fund') && /^\d{6}$/.test(code)) {
    const href = quoteHash({ kind, code })
    return logId && Number.isSafeInteger(logId) && logId > 0 ? `${href}&alertLog=${logId}` : href
  }
  if (kind === 'crypto' && /^[A-Z0-9]{2,30}$/.test(code)) return pageHref('crypto', { symbol: code, venue: 'auto', market: 'spot' })
  if (kind === 'us' && US_CODE.test(code)) return pageHref('us', { code }) // 与 pages/us/usPageRoute.usPageHref 同一写法
  return ''
}

/**
 * 规则表批量取价用的 GET /api/news/quotes 只按 6 位代码猜类别（场内基金代码段归 fund，其余一律按股票），
 * 分不清指数和同代码的股票（000300 会被当成深市股票）。只有猜出的类别和规则的类别一致时才取价，
 * 不一致（包括指数）就不显示现价，不把别的证券的价格挂到这条规则上。
 */
export function batchQuotable(target: { kind: string; code: string }): boolean {
  return (target.kind === 'stock' || target.kind === 'fund') && /^\d{6}$/.test(target.code) && newsCodeKind(target.code) === target.kind
}

/**
 * 推流断开时弹窗里的现价停在哪一刻（v7 跨包约定，与 W4 选股页同口径）：reconnecting、offline 算中断；
 * connecting 是第一次连接，不算，免得每次打开都闪一下。time 取快照的行情时间（YYYY-MM-DD HH:MM:SS），只留时分秒。
 */
export function stalledNote(status: string, time: string | undefined): string {
  if (status !== 'reconnecting' && status !== 'offline') return ''
  const m = /(\d{2}:\d{2}:\d{2})/.exec(time ?? '')
  return m ? `推送中断，价格停在 ${m[1]}` : '推送中断，正在重连'
}

// ---------- v8-G4：美股价格告警（方案 4.8） ----------

/** 美股代码（与服务端 store.IsIntlSymbol 同口径）：大写字母打头，最多 10 位字母数字，可带一个点号类股后缀。 */
const US_CODE = /^[A-Z][A-Z0-9]{0,9}(\.[A-Z0-9]{1,4})?$/

/** 设美股告警时弹窗里常驻的一句：只在美股常规时段监控（夏令时、节假日、提前收盘由服务端按美股日历判断）。 */
export const US_SESSION_NOTE = '仅美股常规时段监控（北京 22:30–05:00，夏令时 21:30–04:00）'

/** 某类标的能设的告警指标：美股本轮只有价格和当日涨跌幅（RSI 等日线指标、PE 分位不支持）；PE 分位只有 A 股股票有。 */
export function alertMetricsFor(kind: AlertKind): readonly ('price' | 'change_pct' | 'pe_pct' | 'rsi14')[] {
  if (kind === 'us') return ['price', 'change_pct']
  if (kind === 'stock') return ['price', 'change_pct', 'pe_pct', 'rsi14']
  return ['price', 'change_pct', 'rsi14']
}

/**
 * 美股报价 → 告警用的现价。USQuote.pct 本来就是百分数，不再乘 100；没有昨收时涨跌幅算不出。
 * 不在常规时段（session 不是 regular）时写“收盘”。不传 time：priceLabel 按 A 股午休钟点判断“午休”，美股不适用。
 */
export function usAlertQuote(q: { price: number; prevClose?: number; pct: number; session?: string } | null | undefined): AlertQuote | undefined {
  if (!q || !(q.price > 0)) return undefined
  return { price: q.price, changePct: q.prevClose && q.prevClose > 0 && Number.isFinite(q.pct) ? q.pct : null, trading: q.session === 'regular' }
}

/**
 * 规则表里美股规则的监控状态一行（/api/alerts/us-watch）：已暂停、取不到报价写警示色；休市、今晚尚未收到实时报价写灰色；监控中不另写（行上已有“仅常规时段”）。
 */
export function usWatchLine(item: { state: string; message: string } | undefined): { text: string; tone: 'warn' | 'muted' } | null {
  if (!item || !item.message || item.state === 'watching') return null
  return { text: item.message, tone: item.state === 'paused' || item.state === 'stale' ? 'warn' : 'muted' }
}
