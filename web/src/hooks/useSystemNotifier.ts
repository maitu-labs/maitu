import { useCallback, useEffect, useMemo, useRef } from 'react'
import { useToast } from '../ui/Feedback'
import { useNewsPrefs } from './useNewsPrefs'
import { SHOW_FAILED_HELP, acquireSystemNotifyGate, claimSystemNotice, showSystemNotice, systemNotifyAllowed } from '../systemNotify'

/**
 * v7 N2：资讯（NotificationCenter）与告警（AlertCenter）共用的系统通知入口：同一个“系统通知”开关、同一个主标签页、
 * 同一套多标签页去重（systemNotify.ts 的闸门单例）。
 * - allowed()：现在该不该弹（开关、权限、主标签页、有没有本站标签页在前台）；
 * - show(content, key, onClick)：认领后弹出；浏览器发不出（安卓 Chrome 等）时关掉开关并提示原因，返回 false。
 */
export function useSystemNotifier() {
  const [prefs, setPrefs] = useNewsPrefs()
  const feedback = useToast()
  const prefsRef = useRef(prefs)
  useEffect(() => { prefsRef.current = prefs }, [prefs])
  useEffect(() => (prefs.systemNotify ? acquireSystemNotifyGate() : undefined), [prefs.systemNotify])
  const allowed = useCallback(() => systemNotifyAllowed(prefsRef.current), [])
  const show = useCallback((content: { title: string; body: string; tag: string }, key: string, onClick: () => void): boolean => {
    if (!claimSystemNotice(key)) return false
    const ok = showSystemNotice(content, onClick)
    if (!ok) {
      setPrefs({ systemNotify: false })
      feedback.warn(SHOW_FAILED_HELP, { durationMs: 12_000 })
    }
    return ok
  }, [feedback, setPrefs])
  return useMemo(() => ({ allowed, show }), [allowed, show])
}
