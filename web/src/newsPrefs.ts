// v7 N1：资讯的本机偏好（只保存在这个浏览器）：资讯页自动并入新资讯、浏览器系统通知、前台时也弹系统通知；
// v7 N3 加网页弹出的同时显示条数和位置（屏幕大小、习惯因设备而异，也只存本机）。
// 系统通知的权限本来就按浏览器给，所以这三项不进 /api/config。可被 node --test 直接导入（只用可擦除的类型语法）。
import { readStorageJSON, writeStorageJSON, type StorageLike } from './safeStorage.ts'

export type NewsPrefs = {
  /** 资讯页的新资讯自动并入列表（默认开）；关掉时列表上方浮出“有 N 条新资讯 · 点击刷新”。 */
  autoRefresh: boolean
  /** 用浏览器的系统通知弹出资讯（默认关，打开时请求通知权限）。 */
  systemNotify: boolean
  /** 页面在前台时也弹系统通知（默认关：只在所有本站标签页都在后台或最小化时弹，前台用站内一行通知）。 */
  systemForeground: boolean
  /** v7 N3：网页里同时显示几条资讯弹出（1–5，默认 3）；超出时最旧的先收进消息中心。 */
  toastMax: number
  /** v7 N3：网页弹出的位置（默认底部居中：N1 验收里 5 个页面、两种宽度都不碰顶栏、标签栏、五档、逐笔和快捷下单）。 */
  toastPosition: ToastPosition
}

export type ToastPosition = 'bottom-center' | 'right-bottom' | 'right-top' | 'left-bottom'
export const TOAST_POSITIONS: readonly { value: ToastPosition; label: string }[] = [
  { value: 'bottom-center', label: '底部居中' }, { value: 'right-bottom', label: '右下' }, { value: 'right-top', label: '右上' }, { value: 'left-bottom', label: '左下' },
]
export const TOAST_MAX_MIN = 1
export const TOAST_MAX_MAX = 5

export const NEWS_PREFS_KEY = 'mt-news-prefs'
export const NEWS_PREFS_CHANGED = 'mt-news-prefs-changed'
export const defaultNewsPrefs: NewsPrefs = { autoRefresh: true, systemNotify: false, systemForeground: false, toastMax: 3, toastPosition: 'bottom-center' }

/** 读已存的偏好：缺的项（包括 N1 时存下、还没有 v7 N3 两项的旧值）用默认值补上，已有的项原样保留。 */
export function parseNewsPrefs(raw: unknown): NewsPrefs {
  const value = raw && typeof raw === 'object' ? raw as Partial<Record<keyof NewsPrefs, unknown>> : {}
  const pick = (key: 'autoRefresh' | 'systemNotify' | 'systemForeground') => typeof value[key] === 'boolean' ? value[key] as boolean : defaultNewsPrefs[key]
  const max = typeof value.toastMax === 'number' && Number.isFinite(value.toastMax) ? Math.round(value.toastMax) : defaultNewsPrefs.toastMax
  const position = TOAST_POSITIONS.some(p => p.value === value.toastPosition) ? value.toastPosition as ToastPosition : defaultNewsPrefs.toastPosition
  return {
    autoRefresh: pick('autoRefresh'), systemNotify: pick('systemNotify'), systemForeground: pick('systemForeground'),
    toastMax: Math.min(TOAST_MAX_MAX, Math.max(TOAST_MAX_MIN, max)), toastPosition: position,
  }
}

export function readNewsPrefs(storage?: StorageLike): NewsPrefs {
  return parseNewsPrefs(readStorageJSON(NEWS_PREFS_KEY, storage))
}

/** 写入并通知本页其他组件（别的标签页靠 storage 事件同步）。 */
export function writeNewsPrefs(next: NewsPrefs, storage?: StorageLike): NewsPrefs {
  const value = parseNewsPrefs(next)
  writeStorageJSON(NEWS_PREFS_KEY, value, storage)
  if (typeof window !== 'undefined' && typeof CustomEvent === 'function') window.dispatchEvent(new CustomEvent(NEWS_PREFS_CHANGED, { detail: value }))
  return value
}
