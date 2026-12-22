// 「开着提醒却没有推送渠道」的共用判断与文案（v9）。渠道能不能用由后端判一次（GET /api/notify/status，
// internal/job/notify_status.go），这里只把状态翻成一句短提示和一个去处；各页用 ui/ChannelHint，不各写一份。
// 告警、策略巡检、简报都固定发给所有启用的机器人，没有“按类选渠道”；资讯推送默认关，关着是用户自己的选择，不提示；开着却没有可用渠道才提示。
// Polymarket 提案的推送另受“异常与中断告警”总开关管，勾了提案推送而总开关没开时也提示。
import type { NotifyStatus } from './api/types.ts'

/** alert 盯盘与复合告警；news 资讯弹出；strategy 策略收盘监控；timing 择时信号；auto 简报等自动推送；pmProposal Polymarket 提案。 */
export type PushFeature = 'alert' | 'news' | 'strategy' | 'timing' | 'auto' | 'pmProposal'

export type ChannelHintText = {
  reason: 'none' | 'disabled' | 'broken' | 'failing' | 'switch'
  /** 现状：不配会怎样。 */
  text: string
  /** 链接文字。 */
  action: string
  /** 链接去的设置项（settings/settingsIndex.ts 的键）。 */
  settingKey: string
  /** 悬浮说明。 */
  tip: string
}

const FEATURES: Record<PushFeature, { text: string; tip: string }> = {
  alert: { text: '只在页面打开时提醒', tip: '告警触发后只在打开着的本站页面弹出，关掉页面就收不到（触发记录仍会保存）。' },
  news: { text: '只在页面打开时弹出', tip: '资讯只在打开着的本站页面弹出，关掉页面就收不到（资讯页仍能看到）。' },
  strategy: { text: '信号只记在这里，不会推送', tip: '收盘后照常判断并把信号记在这条策略下面，但不会发到手机。' },
  timing: { text: '推送开着，但发不出去', tip: '择时信号照常记录，但不会发到手机。' },
  auto: { text: '已打开，但发不出去', tip: '打开的几项到点不会发到手机。' },
  pmProposal: { text: '提案只在本页显示，不会推送', tip: '新提案有时限，不看这一页就可能错过。' },
}

const REASONS = {
  none: { action: '去配置手机推送', tip: '还没有接收推送的机器人；加一个飞书、企业微信、钉钉或 Telegram 机器人，手机就能收到。' },
  disabled: { action: '机器人已停用，去启用', tip: '已添加的机器人都停用了。' },
  broken: { action: '机器人发不出去，去检查', tip: '启用的机器人缺少必填项，或对应的通知插件已卸载。' },
  failing: { action: '机器人最近没发出去，去检查', tip: '最近一次推送没有成功，原因在设置页的“最近发送记录”里；改好后点“发测试消息”，发出去了提示就消失。' },
} as const

/** 用户自己没打开的功能不提示：资讯推送到机器人默认关，出厂状态下不该一直催。 */
function featureOff(feature: PushFeature, status: NotifyStatus): boolean {
  return feature === 'news' && !status.newsPush
}

/** 这项功能要靠哪个总开关才会外发；开着时返回 null。 */
function closedSwitch(feature: PushFeature, status: NotifyStatus): { action: string; settingKey: string; tip: string } | null {
  if (feature === 'pmProposal' && !status.opsAlerts) return { action: '去打开异常告警', settingKey: 'notify.opsAlerts', tip: '提案随“异常与中断告警”一起推送，这个开关没打开。' }
  return null
}

/** 能外发时返回 null（不提示）；状态还没读到或读取失败也不提示，避免误报。 */
export function channelHint(feature: PushFeature, status: NotifyStatus | null | undefined): ChannelHintText | null {
  if (!status || featureOff(feature, status)) return null
  const { text, tip } = FEATURES[feature]
  if (status.state !== 'ready') {
    const reason = REASONS[status.state]
    return reason ? { reason: status.state, text, action: reason.action, settingKey: 'notify.channels', tip: `${reason.tip}${tip}` } : null
  }
  const gate = closedSwitch(feature, status)
  return gate ? { reason: 'switch', text, action: gate.action, settingKey: gate.settingKey, tip: `${gate.tip}${tip}` } : null
}

/** 没有机器人时推荐先配哪一种：飞书只需填一个 Webhook 地址；这个版本没有飞书渠道时用列表里的第一种。 */
export const EASIEST_KIND = 'feishu'
export function firstChannelKind<T extends { name: string }>(kinds: readonly T[]): T | undefined {
  return kinds.find((k) => k.name === EASIEST_KIND) ?? kinds[0]
}

/** 添加飞书机器人的步骤（表单里显示）。 */
export const FEISHU_STEPS: readonly string[] = [
  '在飞书里打开一个群，点“设置 → 群机器人 → 添加机器人 → 自定义机器人”',
  '复制它给出的 Webhook 地址，粘到下面（勾了“签名校验”再填密钥）',
  '点“确定添加”，再点“发测试消息”，手机收到就好了',
]
