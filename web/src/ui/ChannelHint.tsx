import { useEffect, useSyncExternalStore } from 'react'
import { BellOff } from 'lucide-react'
import type { NotifyStatus } from '../api/types'
import { claimHintScope, clearHintDismissed, dismissHint, hintDismissed, subscribeHintDismissed } from '../channelHintPrefs'
import { useNotifyStatus } from '../hooks/useNotifyStatus'
import { channelHint, type PushFeature } from '../notifyChannel'
import { InfoTip } from '../settings/SettingInfo'
import { settingHref } from '../settings/settingsIndex'
import { cx, hashHref } from './stateViewsModel'

type Props = {
  feature: PushFeature
  className?: string
  /** 同一功能有多个条目时（多条策略）传条目标识：只在其中一条上提示。 */
  scope?: string
}

/** 一行短提示：“只在页面打开时提醒 · 去配置手机推送 · 不再提示”。能外发或点过“不再提示”时什么都不渲染；原因在 ⓘ 里。 */
export function ChannelHintView({ feature, status, className, scope }: Props & { status: NotifyStatus | null | undefined }) {
  const hint = channelHint(feature, status)
  const reason = hint?.reason ?? ''
  const recovered = status?.state === 'ready' && !hint
  useEffect(() => { if (recovered) clearHintDismissed(feature) }, [recovered, feature])
  const hidden = useSyncExternalStore(subscribeHintDismissed,
    () => reason !== '' && (hintDismissed(feature, reason) || (scope !== undefined && !claimHintScope(feature, reason, scope))),
    () => false)
  if (!hint || hidden) return null
  return (
    <p className={cx('m-0 text-xs text-[var(--ink-2)]', className)} data-channel-hint={feature} data-reason={hint.reason}>
      <BellOff className="mr-1 inline h-3 w-3 align-[-1px] text-[var(--warn)]" aria-hidden />
      {hint.text} · <a className="text-[var(--accent)] hover:underline" href={hashHref(settingHref(hint.settingKey))}>{hint.action}</a>
      <InfoTip text={hint.tip} label="为什么" />
      <button type="button" className="ml-2 cursor-pointer border-0 bg-transparent p-0 text-xs text-[var(--ink-3)] hover:underline"
        onClick={() => dismissHint(feature, hint.reason)}>不再提示</button>
    </p>
  )
}

/** 设了提醒却没有可用推送渠道时的提示。active 为 false（这项没开）时不请求也不显示。 */
export function ChannelHint({ active = true, ...props }: Props & { active?: boolean }) {
  const status = useNotifyStatus(active)
  return active ? <ChannelHintView {...props} status={status} /> : null
}
