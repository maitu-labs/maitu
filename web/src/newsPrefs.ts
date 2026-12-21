// v7 N1：资讯的本机偏好（只保存在这个浏览器）：资讯页自动并入新资讯、浏览器系统通知、前台时也弹系统通知。
// 系统通知的权限本来就按浏览器给，所以这三项不进 /api/config。可被 node --test 直接导入（只用可擦除的类型语法）。
import { readStorageJSON, writeStorageJSON, type StorageLike } from './safeStorage.ts'

export type NewsPrefs = {
  /** 资讯页的新资讯自动并入列表（默认开）；关掉时列表上方浮出“有 N 条新资讯 · 点击刷新”。 */
  autoRefresh: boolean
  /** 用浏览器的系统通知弹出资讯（默认关，打开时请求通知权限）。 */
  systemNotify: boolean
  /** 页面在前台时也弹系统通知（默认关：只在所有本站标签页都在后台或最小化时弹，前台用站内一行通知）。 */
  systemForeground: boolean
}

export const NEWS_PREFS_KEY = 'mt-news-prefs'
export const NEWS_PREFS_CHANGED = 'mt-news-prefs-changed'
export const defaultNewsPrefs: NewsPrefs = { autoRefresh: true, systemNotify: false, systemForeground: false }

export function parseNewsPrefs(raw: unknown): NewsPrefs {
  const value = raw && typeof raw === 'object' ? raw as Partial<Record<keyof NewsPrefs, unknown>> : {}
  const pick = (key: keyof NewsPrefs) => typeof value[key] === 'boolean' ? value[key] as boolean : defaultNewsPrefs[key]
  return { autoRefresh: pick('autoRefresh'), systemNotify: pick('systemNotify'), systemForeground: pick('systemForeground') }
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
