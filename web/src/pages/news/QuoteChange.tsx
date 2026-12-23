import { quoteChange } from '../../quoteChange'
import { changeText } from './newsPageModel'

/** 关联证券的报价（GET /api/news/quotes，或推流快照转成同一形状）。 */
export type Quote = { price: number; changePct: number; trading: boolean; time: string; halted?: boolean; noTrade?: boolean }

/** 关联证券旁的涨跌；停牌、当天没有成交写文字，开盘前的空报价不显示。 */
export function QuoteChange({ quote }: { quote?: Quote }) {
  const change = quoteChange(quote)
  if (!quote || change.state === 'none') return null
  if (change.state !== 'value') return <span className="muted text-[11px]" title={change.state === 'noTrade' ? '当天没有成交，价格是前一次收盘' : undefined}>{change.text}</span>
  const cls = quote.changePct > 0 ? 'text-[var(--cn-up)]' : quote.changePct < 0 ? 'text-[var(--cn-down)]' : 'text-[var(--ink-2)]'
  return <span className={`mono text-[11px] ${cls}`} title={quote.time ? `行情时间 ${quote.time}` : undefined}>{changeText(quote.changePct)}</span>
}
