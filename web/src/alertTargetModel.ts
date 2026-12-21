// v7-W3：盯盘告警的现价、百分比预设、距触发与跳转目标（纯函数，行为测试见 alertTargetModel.test.mjs）。
// 这里只做两个接口数字之间的展示性换算（方案 9.1 第 5 条），不造数。
import { pageHref } from './navigationModel.ts'
import { quoteHash } from './quoteTargets.ts'
import { newsCodeKind } from './newsLogic.ts'

export type AlertKind = 'stock' | 'fund' | 'crypto'
export type AlertOp = 'gte' | 'lte'
/**
 * 一只告警标的的现价：price 为最新价，changePct 为今日（加密为 24 小时）涨跌幅（百分数，1.2 表示 +1.2%）。
 * trading 为 false 表示非交易时段，价格是收盘价，显示成“收盘”。
 */
export type AlertQuote = { price: number; changePct: number | null; trading?: boolean; time?: string }

/** 设告警弹窗的快捷预设（方案 5.4 节，只有这 5 个）：相对现价的百分比。正数设“上穿或达到”，负数设“下穿或达到”。 */
export const PRICE_PRESETS = [3, 5, -3, -5, -8] as const

/** 价格的小数位：A 股 2 位，场内 ETF 3 位，加密按量级（大币 2 位，小币到 8 位）。 */
export function priceDigits(kind: AlertKind, price: number): number {
  if (kind === 'stock') return 2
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
  if (quote.trading !== false) return '现价'
  const m = /(\d{2}):(\d{2})(?::\d{2})?$/.exec(quote.time ?? '')
  const hm = m ? Number(m[1]) * 100 + Number(m[2]) : -1
  return hm >= 1130 && hm < 1300 ? '午休' : '收盘'
}

/** 弹窗顶部的“现价 1,519.00（+0.17%）”；非交易时段写“收盘”。 */
export function quoteText(kind: AlertKind, quote: AlertQuote): string {
  const price = `${priceLabel(quote)} ${priceText(kind, quote.price)}`
  return quote.changePct == null || !Number.isFinite(quote.changePct) ? price : `${price}（${signedPct(quote.changePct)}）`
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

/** 告警标的的站内地址：A 股、场内 ETF 去看盘页，加密去加密行情页。代码不合法时返回空串（不渲染成链接）。 */
export function alertTargetHref(kind: string, code: string): string {
  if ((kind === 'stock' || kind === 'fund') && /^\d{6}$/.test(code)) return quoteHash({ kind, code })
  if (kind === 'crypto' && /^[A-Z0-9]{2,30}$/.test(code)) return pageHref('crypto', { symbol: code })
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
