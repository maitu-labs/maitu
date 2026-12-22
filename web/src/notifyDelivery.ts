// 外发消息的发送记录（设置页“最近发送记录”）与“最终没发出去”的站内提示。纯逻辑，可被 node --test 直接导入。
// 状态由后端发送队列写（internal/job/notify_deliver.go）：发送中 / 等待重试 / 已发出 / 放弃。
import type { NotifyDelivery } from './api/types.ts'
import { bjClock } from './fmt.ts'

export type DeliveryView = { tone: 'ok' | 'warn' | 'bad'; text: string; detail: string }

export function deliveryView(d: NotifyDelivery): DeliveryView {
  const times = d.attempts > 1 ? `，共试 ${d.attempts} 次` : ''
  switch (d.status) {
    case 'sent': return { tone: 'ok', text: '已发出', detail: d.attempts > 1 ? `第 ${d.attempts} 次发出` : '' }
    case 'failed': return { tone: 'bad', text: '没发出去', detail: `${d.error || '原因未知'}${d.error?.includes('试了') ? '' : times}` }
    case 'sending': return { tone: 'warn', text: '发送中', detail: d.attempts > 1 ? `第 ${d.attempts} 次` : '' }
    default: return { tone: 'warn', text: d.attempts > 0 ? `${bjClock(d.nextAt)} 重试` : '等待发送', detail: d.error ? `第 ${d.attempts} 次失败：${d.error}` : '' }
  }
}

/** 看过的最后一次失败时间（毫秒），存在这个浏览器里：同一条失败只提示一次。 */
export const FAILURE_SEEN_KEY = 'mt-notify-failure-seen'

/** 还没提示过的失败 → 一条提示；没有新的返回 null。seen 是要记下的新位置。 */
export function failureNotice(items: readonly NotifyDelivery[], seen: number): { text: string; seen: number } | null {
  const fresh = items.filter((d) => d.updatedAt > seen).sort((a, b) => b.updatedAt - a.updatedAt)
  if (fresh.length === 0) return null
  const last = fresh[0]
  const text = fresh.length === 1
    ? `没推送到「${last.channel}」：${last.title}`
    : `有 ${fresh.length} 条消息没推送出去，最近一条：${last.title}`
  return { text, seen: last.updatedAt }
}
