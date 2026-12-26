import type { PriceAlert, PriceAlertLog } from '../../api/types'
import { priceText } from '../../alertTargetModel.ts'
import { noTrade } from '../../quoteChange.ts'
import type { QuoteSnap } from '../../hooks/quoteStoreCore'

const beijing = (ms: number) => new Date(ms + 8 * 3600_000).toISOString().replace('T', ' ')

/** 日志没存方向和阈值。只信仍能对上原规则最后触发时间的那一笔，不解析原文。 */
export function alertFocus(log: PriceAlertLog, rules: PriceAlert[] | undefined, snap: QuoteSnap | undefined, connected: boolean, now: number) {
  const at = beijing(log.triggeredAt)
  const day = at.slice(0, 10)
  const today = day === beijing(now).slice(0, 10)
  const time = at.slice(today ? 11 : 5, 16)
  const facts = { time, text: log.message, state: '' }
  if (!today || log.metric !== 'price' || !connected || !snap || snap.code !== log.code || snap.kind !== log.kind ||
      snap.halted || snap.suspect || noTrade(snap) || snap.feed === 'slow' || snap.feed === 'suspect' || !(snap.price > 0) ||
      snap.date !== day || !snap.time || snap.time.slice(0, 10) !== day || snap.time < at.slice(0, 19)) return facts
  const rule = rules?.find((r) => r.enabled && r.id === log.alertId && r.kind === log.kind && r.code === log.code &&
    r.metric === log.metric && r.lastTriggeredAt === log.triggeredAt)
  if (!rule || !(rule.threshold > 0)) return facts
  const up = rule.op === 'gte'
  if (up ? log.value < rule.threshold : log.value > rule.threshold) return facts
  const text = `触发 ${priceText(log.kind, log.value)} · 提醒价 ${up ? '≥' : '≤'}${priceText(log.kind, rule.threshold)}`
  const state = snap.price === rule.threshold ? '现价等于提醒价'
    : up ? (snap.price > rule.threshold ? '仍在上方' : '已回到下方')
      : (snap.price < rule.threshold ? '仍在下方' : '已回到上方')
  return { time, text, state }
}

