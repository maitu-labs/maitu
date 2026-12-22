import { BellOff } from 'lucide-react'
import type { NotifyStatus } from '../api/types'
import { useNotifyStatus } from '../hooks/useNotifyStatus'
import { channelHint, type PushFeature } from '../notifyChannel'
import { InfoTip } from '../settings/SettingInfo'
import { settingHref } from '../settings/settingsIndex'
import { cx, hashHref } from './stateViewsModel'

/** 一行短提示：“只在页面打开时提醒 · 去配置手机推送”。能外发时什么都不渲染；原因在 ⓘ 里。 */
export function ChannelHintView({ feature, status, className }: { feature: PushFeature; status: NotifyStatus | null | undefined; className?: string }) {
  const hint = channelHint(feature, status)
  if (!hint) return null
  return (
    <p className={cx('m-0 text-xs text-[var(--ink-2)]', className)} data-channel-hint={feature} data-reason={hint.reason}>
      <BellOff className="mr-1 inline h-3 w-3 align-[-1px] text-[var(--warn)]" aria-hidden />
      {hint.text} · <a className="text-[var(--accent)] hover:underline" href={hashHref(settingHref(hint.settingKey))}>{hint.action}</a>
      <InfoTip text={hint.tip} label="为什么" />
    </p>
  )
}

/** 设了提醒却没有可用推送渠道时的提示。active 为 false（这项没开）时不请求也不显示。 */
export function ChannelHint({ feature, active = true, className }: { feature: PushFeature; active?: boolean; className?: string }) {
  const status = useNotifyStatus(active)
  return active ? <ChannelHintView feature={feature} status={status} className={className} /> : null
}
