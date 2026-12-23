// v9 L13-A 跟进：开盘前的报价。可被 node --test 直接导入。

/**
 * 这份报价是不是集合竞价开始（09:15）之前的空报价：交易日 09:10 左右行情源换到今天，价格还是昨收，成交量、涨跌全是 0。
 * 这时不写 0.00%、0 手、盈亏 0 元。后端同一条规则：internal/web/insight_today.go 的 preOpenQuoteTime，改一处要一起改。
 *time 为 “YYYY-MM-DD HH:MM:SS”；上一交易日收盘的报价时刻在下午，不算。
 */
export function isPreOpenQuote(time: string | null | undefined): boolean {
  const clock = /^\d{4}-\d{2}-\d{2}[ T](\d{2}:\d{2})/.exec(time ?? '')?.[1]
  return !!clock && clock < '09:15'
}
