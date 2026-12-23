// 推送渠道。

export type NotifyField = { key: string; label: string; help?: string; type?: string; secret?: boolean; required?: boolean }
export type NotifyKind = { name: string; label: string; fields: NotifyField[] }
export type NotifyChannel = { id: number; kind: string; kindLabel: string; name: string; config: Record<string, string>; enabled: boolean; usable?: boolean }
/** 推送渠道可用情况（GET /api/notify/status）：没有 / 都停用 / 启用的都发不了 / 最近一次都没发出去 / 至少一个能发，以及两个另有总开关的类别。 */
export type NotifyStatus = { state: 'none' | 'disabled' | 'broken' | 'failing' | 'ready'; usable: number; opsAlerts: boolean; newsPush: boolean }
/** 一条外发消息在一个渠道上的发送情况（时间为毫秒）；不含渠道地址与密钥。 */
export type NotifyDelivery = {
  id: number; category: string; channelId: number; channel: string; title: string
  status: 'pending' | 'sending' | 'sent' | 'failed'; attempts: number; error?: string
  /** 对方返回的原文（服务端已擦掉渠道地址与密钥），只放悬停。 */
  detail?: string
  createdAt: number; updatedAt: number; nextAt: number; expiresAt: number
}
export type NotifyState = {
  kinds: NotifyKind[]; channels: NotifyChannel[]; deliveries: NotifyDelivery[]; signals: boolean; since: string; daily: boolean; weekly: boolean
  dailyBrief: boolean; dailyBriefModel: boolean
  opsAlerts: boolean; links: boolean; scheduleStart: string; scheduleDeadline: string
}
export type ChannelInput = { kind: string; name: string; config: Record<string, string>; enabled: boolean }
