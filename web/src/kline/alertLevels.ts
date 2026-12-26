import type { PriceAlert } from '../api/types'
import type { KlinePriceLevel } from './kline'

export const PRICE_ALERTS_KEY = 'watch:price-alerts'

/** 这只证券每条启用中的价格告警一条线：“预警 ≥ 1550.00”，琥珀色。涨跌幅、估值、RSI 类告警没有价位，不画。 */
export function alertLevels(alerts: readonly PriceAlert[] | null | undefined, kind: string, code: string, digits: number | ((price: number) => number)): KlinePriceLevel[] {
  const out: KlinePriceLevel[] = []
  const seen = new Set<string>()
  for (const a of alerts ?? []) {
    if (!a.enabled || a.metric !== 'price' || a.kind !== kind || a.code !== code || !(a.threshold > 0)) continue
    const title = `预警 ${a.op === 'lte' ? '≤' : '≥'} ${a.threshold.toFixed(typeof digits === 'number' ? digits : digits(a.threshold))}`
    if (seen.has(title)) continue
    seen.add(title)
    out.push({ price: a.threshold, title, tone: 'alert', edgeText: title })
  }
  return out
}
