import type { PriceAlert } from '../api/types'
import type { KlinePriceLevel } from './kline'

export const PRICE_ALERTS_KEY = 'watch:price-alerts'

// 后端存的是数字。按最短可还原的十进制表示取位数，也处理小于 1e-6 的科学计数法。
function decimals(price: number) {
  const [value, exponent] = String(price).split('e')
  return Math.max(0, (value.split('.')[1]?.length ?? 0) - Number(exponent ?? 0))
}

/** 美股共用价格轴不能把精细告警线显示为舍入后的另一档。 */
export function alertAxisDigits(base: number, levels?: readonly Pick<KlinePriceLevel, 'price'>[]): number {
  return levels?.reduce((n, level) => Math.max(n, decimals(level.price)), base) ?? base
}

/** 这只证券每条启用中的价格告警一条线：“预警 ≥ 1550.00”，琥珀色。涨跌幅、估值、RSI 类告警没有价位，不画。 */
export function alertLevels(alerts: readonly PriceAlert[] | null | undefined, kind: string, code: string, digits: number | ((price: number) => number)): KlinePriceLevel[] {
  const out: KlinePriceLevel[] = []
  const seen = new Set<string>()
  for (const a of alerts ?? []) {
    if (!a.enabled || a.metric !== 'price' || a.kind !== kind || a.code !== code || !(a.threshold > 0)) continue
    const base = typeof digits === 'number' ? digits : digits(a.threshold)
    const precision = kind === 'us' ? Math.max(base, decimals(a.threshold)) : base
    const value = precision <= 100 ? a.threshold.toFixed(precision) : String(a.threshold)
    const title = `预警 ${a.op === 'lte' ? '≤' : '≥'} ${value}`
    const key = kind === 'us' ? `${a.op}:${a.threshold}` : title
    if (seen.has(key)) continue
    seen.add(key)
    out.push({ price: a.threshold, title, tone: 'alert', edgeText: title })
  }
  return out
}
