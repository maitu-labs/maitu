// v7-W7 看盘决策线（方案 5.2、D6）：K 线与分时上的持仓成本线、价格告警线，快捷下单里的“成本 · 浮盈”。
// 数据都来自已有接口：成本取模拟盘账户视图（持仓的成本合计与数量，账户视图里的口径，含买入费用），
// 告警取价格告警列表；这里只做展示性换算（成本合计 ÷ 数量 = 每股成本，现价相对成本的百分比），不算金额。
import type { PriceAlert, SimView } from '../../api/types'
import type { PriceLevel } from './planModel'

/** 当前证券在当前账户里的持仓：每股成本（成本合计 ÷ 数量）与数量；没有持仓返回 null。 */
export function positionCost(view: SimView | null | undefined, kind: string, code: string): { avg: number; qty: number } | null {
  let qty = 0, cost = 0
  for (const p of view?.state.positions ?? []) {
    if (p.code !== code || (p.kind || 'stock') !== kind || !(p.qty > 0)) continue
    qty += p.qty
    cost += p.cost
  }
  return qty > 0 && cost > 0 ? { avg: cost / qty, qty } : null
}

/** 现价相对成本的涨跌，保留 1 位小数（“+0.5%”“−12.3%”）；算不出时空串。只到 1 位：线的标签不随每一跳都重画。 */
export function costPctText(price: number, avg: number): string {
  if (!(price > 0) || !(avg > 0)) return ''
  const v = Math.round((price / avg - 1) * 1000) / 10
  return `${v > 0 ? '+' : v < 0 ? '−' : ''}${Math.abs(v).toFixed(1)}%`
}

/** 成本线：“成本 93.38（+0.5%）”，中性色；超出价格轴时边缘标签写同一句。 */
export function costLevel(avg: number, price: number, digits: number): PriceLevel {
  const pct = costPctText(price, avg)
  const title = `成本 ${avg.toFixed(digits)}${pct ? `（${pct}）` : ''}`
  return { price: avg, title, tone: 'cost', edgeText: title }
}

/** 这只证券每条启用中的价格告警一条线：“预警 ≥ 1550.00”，琥珀色。涨跌幅、估值、RSI 类告警没有价位，不画。 */
export function alertLevels(alerts: readonly PriceAlert[] | null | undefined, kind: string, code: string, digits: number): PriceLevel[] {
  const out: PriceLevel[] = []
  const seen = new Set<string>()
  for (const a of alerts ?? []) {
    if (!a.enabled || a.metric !== 'price' || a.kind !== kind || a.code !== code || !(a.threshold > 0)) continue
    const title = `预警 ${a.op === 'lte' ? '≤' : '≥'} ${a.threshold.toFixed(digits)}`
    if (seen.has(title)) continue
    seen.add(title)
    out.push({ price: a.threshold, title, tone: 'alert', edgeText: title })
  }
  return out
}

/** 快捷下单里的一行：“成本 93.38 · 浮盈 +0.5%”（亏损写“浮亏”）；现价还没有时只写成本。 */
export function costLine(avg: number, price: number, digits: number): string {
  const pct = costPctText(price, avg)
  if (!pct) return `成本 ${avg.toFixed(digits)}`
  return `成本 ${avg.toFixed(digits)} · ${price < avg ? '浮亏' : '浮盈'} ${pct}`
}
