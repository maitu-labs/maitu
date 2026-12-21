import { useCallback, useEffect, useState } from 'react'
import { NEWS_PREFS_CHANGED, NEWS_PREFS_KEY, readNewsPrefs, writeNewsPrefs, type NewsPrefs } from '../newsPrefs'

/** v7 N1：资讯的本机偏好（自动并入、系统通知）。同一页面内靠自定义事件同步，别的标签页靠 storage 事件同步。 */
export function useNewsPrefs(): [NewsPrefs, (patch: Partial<NewsPrefs>) => NewsPrefs] {
  const [prefs, setPrefs] = useState<NewsPrefs>(() => readNewsPrefs())
  useEffect(() => {
    const onLocal = (event: Event) => { const detail = (event as CustomEvent<NewsPrefs>).detail; if (detail) setPrefs(detail) }
    const onStorage = (event: StorageEvent) => { if (event.key === NEWS_PREFS_KEY || event.key === null) setPrefs(readNewsPrefs()) }
    window.addEventListener(NEWS_PREFS_CHANGED, onLocal)
    window.addEventListener('storage', onStorage)
    return () => { window.removeEventListener(NEWS_PREFS_CHANGED, onLocal); window.removeEventListener('storage', onStorage) }
  }, [])
  const update = useCallback((patch: Partial<NewsPrefs>) => writeNewsPrefs({ ...readNewsPrefs(), ...patch }), [])
  return [prefs, update]
}
