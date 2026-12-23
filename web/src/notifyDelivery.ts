// 外发消息的发送记录（设置页“最近发送记录”）与“最终没发出去”的站内提示。纯逻辑，可被 node --test 直接导入。
// 状态由后端发送队列写（internal/job/notify_deliver.go）：发送中 / 等待重试 / 已发出 / 放弃。
import type { NotifyDelivery } from './api/types.ts'
import { bjClock } from './fmt.ts'

/** raw 是对方返回的原文，页面放悬停；没有时为空。 */
export type DeliveryView = { tone: 'ok' | 'warn' | 'bad'; text: string; detail: string; raw: string }

/** 悬停里的原文；没有原文时为空（不出 ⓘ）。 */
export function rawTip(detail: string | undefined): string {
  return detail ? `对方返回的原文：${detail}` : ''
}

export function deliveryView(d: NotifyDelivery): DeliveryView {
  const raw = d.status === 'sent' ? '' : rawTip(d.detail)
  const times = d.attempts > 1 ? `，共试 ${d.attempts} 次` : ''
  switch (d.status) {
    case 'sent': return { tone: 'ok', text: '已发出', detail: d.attempts > 1 ? `第 ${d.attempts} 次发出` : '', raw }
    case 'failed': return { tone: 'bad', text: '没发出去', detail: `${d.error || '原因未知'}${d.error?.includes('试了') ? '' : times}`, raw }
    case 'sending': return { tone: 'warn', text: '发送中', detail: d.attempts > 1 ? `第 ${d.attempts} 次` : '', raw }
    default: return { tone: 'warn', text: d.attempts > 0 ? `${bjClock(d.nextAt)} 重试` : '等待发送', detail: d.error ? `第 ${d.attempts} 次失败：${d.error}` : '', raw }
  }
}

/** 提示过的失败，按渠道记在这个浏览器里（多个标签页共用）。 */
export const FAILURE_SEEN_KEY = 'mt-notify-failure-seen'
/** at：看到哪一刻为止；reasons：这个渠道坏着期间提示过的原因。 */
export type FailureSeen = Record<string, { at: number; reasons: string[] }>

export function parseFailureSeen(raw: string | null): FailureSeen {
  try {
    const value: unknown = JSON.parse(raw ?? '{}')
    return value && typeof value === 'object' && !Array.isArray(value) ? value as FailureSeen : {}
  } catch {
    return {}
  }
}

/** 失败原因归一：去掉“试了 N 次”这类外壳，抹掉请求号之类每次都变的长串，同一个毛病得到同一个字串。 */
export function failureReason(error: string | undefined): string {
  const text = (error ?? '').split(/最后一次：|上一次：/).at(-1) ?? ''
  return text.replace(/[\w-]*\d[\w-]{7,}/g, '#').slice(0, 120)
}

/**
 * 还没提示过的失败 → 一条提示；没有新的返回 null。同一渠道同一原因只提示一次（坏掉的 Webhook 会被反复重试），
 * 发成功过（okAt，含测试）再坏才重新提示。seen 是要记下的新状态。
 */
export function failureNotice(items: readonly NotifyDelivery[], okAt: Record<string, number>, seen: FailureSeen): { text: string; seen: FailureSeen } | null {
  const known = (d: NotifyDelivery) => {
    const s = seen[d.channelId]
    if (!s) return false
    return d.updatedAt <= s.at || ((okAt[d.channelId] ?? 0) <= s.at && s.reasons.includes(failureReason(d.error)))
  }
  const fresh = items.filter((d) => !known(d)).sort((a, b) => b.updatedAt - a.updatedAt)
  if (fresh.length === 0) return null
  const next: FailureSeen = { ...seen }
  for (const d of fresh) {
    const s = next[d.channelId]
    const recovered = s !== undefined && s === seen[d.channelId] && (okAt[d.channelId] ?? 0) > s.at
    next[d.channelId] = { at: Math.max(s?.at ?? 0, d.updatedAt), reasons: [...new Set([...(s && !recovered ? s.reasons : []), failureReason(d.error)])] }
  }
  const last = fresh[0]
  const text = fresh.length === 1
    ? `没推送到「${last.channel}」：${last.title}`
    : `有 ${fresh.length} 条消息没推送出去，最近一条：${last.title}`
  return { text, seen: next }
}
