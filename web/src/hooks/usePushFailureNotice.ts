import { useCallback, useRef } from 'react'
import { api } from '../api'
import { FAILURE_SEEN_KEY, failureNotice, parseFailureSeen } from '../notifyDelivery'
import { readStorage, writeStorage } from '../safeStorage'
import { settingHref } from '../settings/settingsIndex'
import { BAR_NOTICE_MS, showBarNotice } from '../ui/barNotice'
import { useToast } from '../ui/Feedback'
import { refreshNotifyStatus } from './useNotifyStatus'

/**
 * 外发消息最终没发出去时在站内提示一条，点“查看”进设置页的发送记录。返回的函数在连上推流时和收到 notify_failed 时调用：
 * 页面没开着时失败的，打开后补提示一次；同一渠道同一原因在这个浏览器里只提示一次，恢复后再坏才重新提示（多个标签页共用 localStorage）。
 */
export function usePushFailureNotice(): (live?: boolean) => void {
  const toast = useToast()
  const state = useRef({ busy: false, again: false })
  return useCallback(function check(live = false) {
    // 正在读的时候又来一条：读完再读一次，不能漏。
    if (state.current.busy) { state.current.again = true; return }
    state.current = { busy: true, again: false }
    api.notifyFailures(live).then(({ items, okAt }) => {
      const notice = failureNotice(items, okAt ?? {}, parseFailureSeen(readStorage(FAILURE_SEEN_KEY)))
      if (!notice) return
      writeStorage(FAILURE_SEEN_KEY, JSON.stringify(notice.seen))
      refreshNotifyStatus()
      // 平时走悬浮条：跟着用户选的弹出位置，不盖首页的市场概况。有弹窗开着时悬浮条在遮罩下面，改用会进弹窗的轻提示。
      const href = settingHref('notify.log')
      if (document.querySelector('dialog[open]') || !showBarNotice({ text: notice.text, href, action: '查看' })) {
        toast.error(notice.text, { durationMs: BAR_NOTICE_MS, action: { label: '查看', onClick: () => { location.hash = href } } })
      }
    }, () => { /* 读不到就等下次连上再看 */ }).finally(() => {
      const { again } = state.current
      state.current = { busy: false, again: false }
      if (again) check(true)
    })
  }, [toast])
}
