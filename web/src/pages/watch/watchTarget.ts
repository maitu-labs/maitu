import type { KlineTradeFocus } from '../../kline/kline'
import { resolveHash } from '../../navigationModel.ts'
import { isExchangeFundCode } from '../../newsLogic.ts'
import { isQuoteTarget, simAccountFromHash, simQuoteHash } from '../../quoteTargets.ts'

export function watchTabHref(tab: WatchTarget, hash: string) {
  const current = watchTarget(hash)
  if (current?.kind === tab.kind && current.code === tab.code) return hash
  return simQuoteHash(tab, simAccountFromHash(hash))
}

export type WatchTarget = { kind: string; code: string; tradeFocus?: KlineTradeFocus; alertLog?: number }
const datePattern = /^\d{4}-\d{2}-\d{2}$/

/** #/watch?kind=&code=、#/watch/<kind>/<code>、#/watch/<code>，以及旧 #/quote… 都由 resolveHash 统一解析。 */
export function watchTarget(hash: string): WatchTarget | null {
  const route = resolveHash(hash)
  if (route.page !== 'quote') return null
  const [first = '', second = ''] = route.rest
  // v7-W7（v5 盘中补测 P2-7）：手输 #/watch/stock/510300 这类地址把场内基金当股票（2 位小数、标签“沪 A”），按代码纠正成 fund。
  const fixKind = (kind: string, code: string) => (kind === 'stock' && isExchangeFundCode(code) ? 'fund' : kind)
  if (route.rest.length === 2 && /^(stock|fund|ofund|index)$/.test(first) && /^\d{6}$/.test(second)) return { kind: fixKind(first, second), code: second }
  if (route.rest.length === 1 && /^\d{6}$/.test(first)) return { kind: fixKind('stock', first), code: first }
  if (route.rest.length) return null
  const params = new URLSearchParams(route.query)
  const code = params.get('code') ?? '', kind = fixKind(params.get('kind') ?? '', code)
  if (!isQuoteTarget(kind, code)) return null
  const date = params.get('date') ?? '', end = params.get('end') || date
  const tradeFocus = datePattern.test(date) && datePattern.test(end) && date <= end ? { from: date, to: end, open: params.get('open') === '1' } : undefined
  const id = params.get('alertLog') ?? ''
  if ((kind === 'stock' || kind === 'fund') && /^[1-9]\d*$/.test(id) && Number.isSafeInteger(Number(id))) {
    return { kind, code, tradeFocus, alertLog: Number(id) }
  }
  return { kind, code, tradeFocus }
}
