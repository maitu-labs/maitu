// v7 N2：告警触发的去处（站内提示的“去看盘”、系统通知的点击）。可被 node --test 直接导入。
// 与 W3（#147）规则表、触发记录用的 alertTargetHref 同一口径：A 股、场内 ETF 进看盘页，加密交易对进加密行情页；代码不合法时没有去处。
import { pageHref } from './navigationModel.ts'
import { quoteHash } from './quoteTargets.ts'

export function alertWatchHref(kind: string, code: string): string {
  if ((kind === 'stock' || kind === 'fund') && /^\d{6}$/.test(code)) return quoteHash({ kind, code })
  if (kind === 'crypto' && /^[A-Z0-9]{2,30}$/.test(code)) return pageHref('crypto', { symbol: code })
  return ''
}

/** 触发提示上按钮的文字：A 股、ETF 是“去看盘”，加密是“去行情”。 */
export function alertJumpLabel(kind: string): string {
  return kind === 'crypto' ? '去行情' : '去看盘'
}
