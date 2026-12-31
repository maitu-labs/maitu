// X4：合约指标面板纯逻辑——面板交易所默认、信号 status 过滤、强平行文案/5 分钟合计/汇总文案、
// 基差数据不足判断与数值格式化。UI 组件只消费这些结果。
import type { CryptoDerivatives, DerivativesSignal } from '../../api'

export type LiqRow =
  | { kind: 'liq'; time: number; side: 'long' | 'short'; price: number; qty: number | null; qtyUsd: number | null }
  | { kind: 'summary'; count: number; qtyUsd: number; qtyUsdMissing: number; from: number; to: number }

// 现货页沿用配置顺序。永续页只认主图实际来源，空串表示尚未确定，不能猜一家。
export function panelVenue(pageVenue: string, perpVenues: string[] | undefined | null, perpVenue?: string): string {
  const list = Array.isArray(perpVenues) ? perpVenues.filter(v => v === 'okx' || v === 'binance') : []
  if (perpVenue !== undefined) return list.find(v => v === perpVenue) ?? ''
  if (list.length === 0) return ''
  if ((pageVenue === 'okx' || pageVenue === 'binance') && list.includes(pageVenue)) return pageVenue
  return list[0]
}

// 只把 status==='triggered' 当信号（RQ4）；insufficient 仅用于「数据不足」说明，不做徽标。
export function triggeredSignals(signals: DerivativesSignal[] | undefined | null): DerivativesSignal[] {
  return (Array.isArray(signals) ? signals : []).filter(s => s && s.status === 'triggered')
}
export function insufficientSignals(signals: DerivativesSignal[] | undefined | null): DerivativesSignal[] {
  return (Array.isArray(signals) ? signals : []).filter(s => s && s.status === 'insufficient')
}
export function signalBadgeLabel(kind: string): string {
  return kind === 'overheat' ? '杠杆过热' : kind === 'freeze' ? '冰点' : ''
}

// liqSideLabel：强平行方向短标签（RS3：lg:w-80 窄列下一行显示完整，全称放 title）。
export function liqSideLabel(side: string): string {
  return side === 'long' ? '多爆' : side === 'short' ? '空爆' : '—'
}
export function liqSideTitle(side: string): string {
  return side === 'long' ? '多头爆仓' : side === 'short' ? '空头爆仓' : ''
}

// RS1：合约面板时间统一按 Asia/Shanghai 显示（全站口径），不用 toISOString（UTC）。
const shClock = new Intl.DateTimeFormat('en-GB', { timeZone: 'Asia/Shanghai', hour12: false, hour: '2-digit', minute: '2-digit', second: '2-digit' })
const shStamp = new Intl.DateTimeFormat('en-GB', { timeZone: 'Asia/Shanghai', hour12: false, month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
// liqTimeLabel：强平行时间 HH:mm:ss。
export function liqTimeLabel(ms: number): string {
  return shClock.format(new Date(ms))
}
// chartTimeLabel：图表 tooltip 时间 MM-DD HH:mm。
export function chartTimeLabel(ms: number): string {
  const p = Object.fromEntries(shStamp.formatToParts(new Date(ms)).map(x => [x.type, x.value]))
  return `${p.month}-${p.day} ${p.hour}:${p.minute}`
}

// 切曲线区间不改变当前解读，结算、年化或信号状态改变时让旧解读失效。
export function perpInsightKey({ settled, signals }: CryptoDerivatives): string {
  return JSON.stringify([settled?.t, settled?.rate, settled?.annualized, signals.map(s => [s.kind, s.status])])
}

// 刷新失败不复用旧灯或旧结算数字，历史曲线仍可核对。
export function historyOnly(prev: CryptoDerivatives | null): CryptoDerivatives | null {
  return prev ? { ...prev, settled: null, signals: [] } : null
}

export function signalTimes(stamp: CryptoDerivatives['asOf']): string {
  const time = (t: number) => t > 0 ? chartTimeLabel(t) : '暂无'
  return `北京时间 · 费率 ${time(stamp.funding)}，持仓量 ${time(stamp.oi)}，基差 ${time(stamp.basis)}`
}

// 数值格式化：费率 4 位小数百分比、年化 1 位百分比、金额按万/亿缩写、价格按加密精度。
export function fmtRatePct(rate: number | null | undefined): string {
  return rate == null || !Number.isFinite(rate) ? '—' : `${(rate * 100).toFixed(4)}%`
}
export function fmtAnnualPct(annual: number | null | undefined): string {
  return annual == null || !Number.isFinite(annual) ? '—' : `${(annual * 100).toFixed(1)}%`
}
export function fmtUsdAbbr(value: number | null | undefined): string {
  if (value == null || !Number.isFinite(value)) return '—'
  const abs = Math.abs(value)
  if (abs >= 1e8) return `${(value / 1e8).toFixed(1)} 亿`
  if (abs >= 1e4) return `${(value / 1e4).toFixed(1)} 万`
  return value.toLocaleString('en-US', { maximumFractionDigits: 2 })
}
export function cryptoPriceDigits(p: number): number {
  return p >= 100 ? 2 : p >= 1 ? 4 : 6
}
export function fmtLiqPrice(price: number | null | undefined): string {
  return price == null || !Number.isFinite(price) ? '—' : price.toFixed(cryptoPriceDigits(price))
}
export function fmtLiqQty(qty: number | null | undefined): string {
  if (qty == null || !Number.isFinite(qty)) return '—'
  return qty.toFixed(6).replace(/0+$/, '').replace(/\.$/, '')
}

// liqTotals：最近 5 分钟多头/空头爆仓金额合计（只累加非空金额；汇总行无方向不计入）。
export const LIQ_WINDOW_MS: number = 5 * 60 * 1000
export function liqTotals(rows: LiqRow[] | undefined | null, nowMs: number): { long: number; short: number } {
  const cutoff = nowMs - LIQ_WINDOW_MS
  let long = 0
  let short = 0
  for (const r of Array.isArray(rows) ? rows : []) {
    if (!r || r.kind !== 'liq' || r.time < cutoff) continue
    if (r.qtyUsd == null || !Number.isFinite(r.qtyUsd)) continue
    if (r.side === 'long') long += r.qtyUsd
    else if (r.side === 'short') short += r.qtyUsd
  }
  return { long, short }
}

// liqSummaryText：限流汇总行文案（含 qtyUsdMissing）。例「1 秒内 35 笔，合计 $1.2 万，其中 2 笔金额未知」。
export function liqSummaryText(s: { count: number; qtyUsd: number; qtyUsdMissing: number; from: number; to: number } | null | undefined): string {
  if (!s) return ''
  const secs = Math.max(1, Math.round((s.to - s.from) / 1000))
  let text = `${secs} 秒内 ${s.count} 笔`
  if (s.qtyUsd > 0) text += `，合计 $${fmtUsdAbbr(s.qtyUsd)}`
  if (s.qtyUsdMissing > 0) text += `，其中 ${s.qtyUsdMissing} 笔金额未知`
  return text
}

// basisIncomplete：已收盘点数少于 days × 24 × 0.8 时提示「该交易所现货数据不足，基差序列不完整」（RS2）。
// 1 天窗口最多 24 个已收盘 1h 点，固定阈值 24 会必然误报；days 缺省按 7。
export const BASIS_POINT_RATIO: number = 0.8
export function basisIncomplete(basis: unknown[] | undefined | null, days?: number): boolean {
  const d = Number.isFinite(days) && days! > 0 ? days! : 7
  return (Array.isArray(basis) ? basis.length : 0) < d * 24 * BASIS_POINT_RATIO
}
// P9-B3：永续未启用时的设置页直达链接（V16 起：系统设置 → 数据与网络 → 加密永续合约）。
export const PERP_SETTINGS_HREF: string = '#/system/settings?tab=data'

// ---- v4 P15：加密与预测页的“行情 / 永续与资金费率”两个视图与永续一键开启 ----

/** 默认开启的永续品种（与 settingsConfig.DEFAULT_PERP_SYMBOLS 一致；这里单列，保持本文件可被 node --test 直接导入）。 */
export const PERP_ENABLE_SYMBOLS: string[] = ['BTCUSDT', 'ETHUSDT', 'SOLUSDT']

/**
 * 一键开启永续合约行情写入的 crypto.perp（PATCH /api/config）：第一次开启时补上默认交易所（OKX，境内直连可用）
 * 与默认品种，否则后端没有可拉的对象；已经配过的交易所与品种原样保留。
 */
export function perpEnableValue(perp: { venues?: string[] | null; symbols?: string[] | null } | null | undefined): { enabled: true; venues?: string[]; symbols?: string[] } {
  const venues = perp?.venues ?? []
  const symbols = perp?.symbols ?? []
  if (venues.length && symbols.length) return { enabled: true }
  return { enabled: true, venues: venues.length ? [...venues] : ['okx'], symbols: symbols.length ? [...symbols] : [...PERP_ENABLE_SYMBOLS] }
}

/**
 * 永续视图要显示什么：off = 永续没开（给“一键开启”）；symbol = 当前品种不在永续监控里（给“加到永续品种”与抽屉）；
 * ready = 资金费率解读 + 合约指标面板。
 */
export function perpViewState(symbol: string, perpEnabled: boolean, perpSymbols: string[] | undefined | null): 'off' | 'symbol' | 'ready' {
  if (!perpEnabled) return 'off'
  if (!symbol || !(perpSymbols ?? []).includes(symbol)) return 'symbol'
  return 'ready'
}

/** 资金费率解读的对象：交易对:交易所（交易所跟合约面板一致；面板还没选时不带，由后端取永续配置的第一个）。 */
export function perpInsightSubject(symbol: string, venue: string): string {
  return venue === 'okx' || venue === 'binance' ? `${symbol}:${venue}` : symbol
}

// ---- v8-G5：主动买卖比、大户持仓多空比 ----

/** 比值写两位小数；非有限值返回空串（调用方此时不渲染这一块，不写“—”）。 */
export function fmtFlowRatio(ratio: number | null | undefined): string {
  return ratio == null || !Number.isFinite(ratio) ? '' : ratio.toFixed(2)
}

/** 主动买卖比的文字说明，与服务端 job.TakerSideText 同一口径：两位小数下大于 1 主动买入占优、小于 1 主动卖出占优、等于 1 不写。 */
export function takerSideText(ratio: number | null | undefined): string {
  if (ratio == null || !Number.isFinite(ratio)) return ''
  const r = Math.round(ratio * 100)
  return r > 100 ? '主动买入占优' : r < 100 ? '主动卖出占优' : ''
}

/** 两条新序列卡片上的说明：口径 · 最新值（主动买卖比带占优说明） · 截至时间（北京时间）。序列为空返回空串。 */
export function flowCardNote(kind: 'taker' | 'topPosition', points: { t: number; ratio: number }[] | undefined | null): string {
  const list = Array.isArray(points) ? points : []
  const last = list[list.length - 1]
  const value = fmtFlowRatio(last?.ratio)
  if (!last || !value) return ''
  const basis = kind === 'taker' ? '主动买入量 / 主动卖出量' : '大户多头持仓 / 空头持仓'
  const side = kind === 'taker' ? takerSideText(last.ratio) : ''
  return `${basis} · 最新 ${value}${side ? ` ${side}` : ''} · 截至 ${chartTimeLabel(last.t)}`
}

/** 币数缩写（Fable 评审 #170 建议 4：不借用 fmtUsdAbbr，免得以后给它加上货币符号时误伤）：≥1 亿写“x.x 亿”、≥1 万写“x.x 万”，其余最多 2 位小数。非有限值返回空串。 */
export function fmtCoinQty(qty: number | null | undefined): string {
  if (qty == null || !Number.isFinite(qty)) return ''
  const abs = Math.abs(qty)
  if (abs >= 1e8) return `${(qty / 1e8).toFixed(1)} 亿`
  if (abs >= 1e4) return `${(qty / 1e4).toFixed(1)} 万`
  return qty.toLocaleString('en-US', { maximumFractionDigits: 2 })
}
