// 日 K 双击弹出的“当天分时”卡片的纯逻辑（不依赖 React / 图表库，便于单测）。
import type { MinuteDayResp } from '../api/types'
import type { FiveDay } from '../pages/watch/liveModel'

// 指数的 avg 可能是通达信不加权线或合成快照的点位。入图前统一排除，
// 避免影响坐标范围、十字线与图例；不改订阅缓存。0 是历史卡已有的无均价标记。
export function minuteChartDays(days: FiveDay[], isIndex: boolean): FiveDay[] {
  return isIndex ? days.map(day => ({ ...day, points: day.points.map(p => ({ ...p, avg: 0 })) })) : days
}

const WEEKDAYS = ['周日', '周一', '周二', '周三', '周四', '周五', '周六']

/** YYYY-MM-DD 的星期（按日历日，与时区无关）。 */
export function weekdayLabel(date: string): string {
  const [y, m, d] = date.split('-').map(Number)
  if (!y || !m || !d) return ''
  return WEEKDAYS[new Date(Date.UTC(y, m - 1, d)).getUTCDay()]
}

/** 加密 UTC 日的 1440 个分钟槽（每分钟的开盘时刻，Unix 秒）：第 i 个对应后端分时点的 i。 */
export function utcDaySlots(date: string): number[] {
  const [y, m, d] = date.split('-').map(Number)
  const start = Date.UTC(y, m - 1, d) / 1000
  return Array.from({ length: 1440 }, (_, i) => start + i * 60)
}

/** 指数分时的量柱：通达信指数分时的“量”是成交额，后端换成元；图上按万元显示。当日实时分时与历史分时卡片共用。 */
export const INDEX_AMOUNT_VOLUME = { scale: 1e-4, unit: '万元', label: '成交额' }
/** 美股分时的量是股（不按手）。 */
export const US_SHARE_VOLUME = { scale: 1, unit: '股', label: '量' }

/** 分时图的成交量口径：A 股个股 / 基金按手（不传，用图表默认）；指数为成交额（万元）；加密为基础币数量。 */
export function minuteDayVolume(md: Pick<MinuteDayResp, 'volKind'> & { market?: MinuteDayResp['market'] }, baseAsset = ''): { scale: number; unit: string; label: string } | undefined {
  if (md.market === 'us') return US_SHARE_VOLUME
  if (md.volKind === 'amount') return INDEX_AMOUNT_VOLUME
  if (md.volKind === 'base') return { scale: 1, unit: baseAsset, label: '量' }
  return undefined
}

/** 交易对的基础币（BTCUSDT → BTC）。 */
export function baseAssetOf(symbol: string): string {
  for (const quote of ['USDT', 'USDC', 'FDUSD', 'BUSD', 'USD', 'BTC', 'ETH']) {
    if (symbol.length > quote.length && symbol.endsWith(quote)) return symbol.slice(0, -quote.length)
  }
  return symbol
}

export type HeaderCell = { label: string; value: string; tone?: 'up' | 'down' | '' }

const signed = (v: number, digits: number) => `${v > 0 ? '+' : v < 0 ? '−' : ''}${Math.abs(v).toFixed(digits)}`
const tone = (v: number): HeaderCell['tone'] => (v > 0 ? 'up' : v < 0 ? 'down' : '')

/** 大数读数：≥1 亿写“亿”，≥1 万写“万”。 */
export function bigNumber(v: number): string {
  if (!Number.isFinite(v) || v <= 0) return '—'
  if (v >= 1e8) return `${(v / 1e8).toFixed(2)} 亿`
  if (v >= 1e4) return `${(v / 1e4).toFixed(2)} 万`
  return v >= 100 ? v.toFixed(0) : v.toPrecision(3)
}

/** 卡片顶部的开高低收、涨跌、涨跌幅、振幅与量额（价格均为当天实际成交价，不复权）。 */
export function minuteDayHeader(md: MinuteDayResp, digits: number, baseAsset = ''): HeaderCell[] {
  const pre = md.preClose
  const vs = (v: number) => tone(pre > 0 ? v - pre : 0)
  const cells: HeaderCell[] = [
    { label: '开', value: md.open.toFixed(digits), tone: vs(md.open) },
    { label: '高', value: md.high.toFixed(digits), tone: vs(md.high) },
    { label: '低', value: md.low.toFixed(digits), tone: vs(md.low) },
    { label: '收', value: md.close.toFixed(digits), tone: vs(md.close) },
  ]
  if (pre > 0) {
    cells.push(
      { label: '涨跌', value: signed(md.change, digits), tone: tone(md.change) },
      { label: '涨跌幅', value: `${signed(md.changePct, 2)}%`, tone: tone(md.changePct) },
      { label: '振幅', value: `${md.amplitude.toFixed(2)}%` },
    )
  }
  if (md.market === 'crypto') {
    if (md.volume > 0) cells.push({ label: '成交量', value: `${bigNumber(md.volume)} ${baseAsset}`.trim() })
    if (md.amount > 0) cells.push({ label: '成交额', value: bigNumber(md.amount) })
  } else if (md.market === 'us') {
    if (md.volume > 0) cells.push({ label: '成交量', value: `${bigNumber(md.volume)}股` })
    if (md.amount > 0) cells.push({ label: '成交额', value: `${bigNumber(md.amount)}美元` })
  } else {
    if (md.volKind === 'shares' && md.volume > 0) cells.push({ label: '成交量', value: `${bigNumber(md.volume / 100)}手` })
    if (md.amount > 0) cells.push({ label: '成交额', value: `${bigNumber(md.amount)}元` })
  }
  return cells
}

/** 卡片放在点击处附近：优先在点击点右下方，放不下就翻到左 / 上方，并夹在视口内（留 8px 边）。 */
export function cardPosition(at: { x: number; y: number }, size: { w: number; h: number }, viewport: { w: number; h: number }): { left: number; top: number } {
  const gap = 12, margin = 8
  let left = at.x + gap
  if (left + size.w > viewport.w - margin) left = at.x - gap - size.w
  let top = at.y + gap
  if (top + size.h > viewport.h - margin) top = at.y - gap - size.h
  left = Math.min(Math.max(margin, left), Math.max(margin, viewport.w - margin - size.w))
  top = Math.min(Math.max(margin, top), Math.max(margin, viewport.h - margin - size.h))
  return { left, top }
}

/** dates（升序）里 date 的前一天 / 后一天；到头返回 null。 */
export function neighborDate(dates: readonly string[], date: string, dir: -1 | 1): string | null {
  const i = dates.indexOf(date)
  if (i < 0) return null
  return dates[i + dir] ?? null
}

/** 卡片里的说明：价格口径、时间口径与数据来源。 */
export function minuteDayNotes(md: MinuteDayResp): string[] {
  const notes: string[] = []
  if (md.market === 'cn') {
    notes.push('分时为当天实际成交价（不复权），与复权后的日 K 价格可能不同')
    if (md.preCloseNote) notes.push(md.preCloseNote)
    if (!md.hasAvg) notes.push('指数不画均价线；量柱为成交额')
  } else if (md.market === 'us') {
    const span = usSessionText(md)
    if (span) notes.push(span)
    if (md.priceNote) notes.push(md.priceNote)
    if (md.preCloseNote) notes.push(md.preCloseNote)
    if (!md.hasAvg) notes.push('指数不画均价线与量柱')
    if (md.source === 'yahoo' && md.hasAvg) notes.push('均价按分钟收盘价估算')
  } else {
    notes.push('UTC 日：北京时间 08:00 至次日 08:00，与加密日 K 同口径；均价为成交量加权均价（VWAP）')
  }
  if (md.ohlcNote) notes.push(md.ohlcNote)
  const src = md.source === 'tdx' ? '通达信' : md.source === 'tdx-ex' ? '通达信扩展行情' : md.source === 'yahoo' ? 'Yahoo' : md.source === 'binance' ? '币安' : md.source === 'okx' ? 'OKX' : md.source
  if (src) notes.push(`数据：${src}${md.cached ? '（本地缓存）' : ''}`)
  return notes
}

/** 美股：这一天常规时段的分钟槽（每分钟的结束时刻，Unix 秒），第 i 个对应后端分时点的 i。 */
export function usSessionSlots(md: Pick<MinuteDayResp, 'sessionOpen' | 'slots'>): number[] {
  const open = md.sessionOpen ?? 0, n = md.slots ?? 0
  return Array.from({ length: n }, (_, i) => open + (i + 1) * 60)
}

const hm = (unixSec: number, offsetSec: number) => new Date((unixSec + offsetSec) * 1000).toISOString().slice(11, 16)

/** 美股时段的美东与北京时间对照，如“美东 09:30–16:00（北京时间 22:30–次日 05:00）”。 */
export function usSessionText(md: Pick<MinuteDayResp, 'sessionOpen' | 'slots' | 'tzOffset'>): string {
  if (!md.sessionOpen || !md.slots || md.tzOffset === undefined) return ''
  const open = md.sessionOpen, close = md.sessionOpen + md.slots * 60, bj = 8 * 3600
  const dayOf = (t: number, off: number) => new Date((t + off) * 1000).toISOString().slice(0, 10)
  const next = dayOf(close, bj) > dayOf(open, bj) ? '次日 ' : ''
  return `美东 ${hm(open, md.tzOffset)}–${hm(close, md.tzOffset)}（北京时间 ${hm(open, bj)}–${next}${hm(close, bj)}）`
}
