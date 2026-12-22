import { useEffect, type RefObject } from 'react'

/**
 * 左栏里看得见的行（MarketList 的 data-row-id）。只在 enabled 时观察（列表短、名额够用时不需要）；
 * 停下 250 毫秒后才回报，滚动过程中不改订阅。rowsKey 变化（换分类、加减行）时重新观察。
 */
export function useVisibleRows(root: RefObject<HTMLElement | null>, enabled: boolean, rowsKey: string, onChange: (ids: string[]) => void) {
  useEffect(() => {
    const el = root.current
    if (!enabled || !el || typeof IntersectionObserver === 'undefined') return
    const visible = new Set<string>()
    let timer = 0
    const io = new IntersectionObserver((entries) => {
      for (const e of entries) {
        const id = (e.target as HTMLElement).dataset.rowId ?? ''
        if (e.isIntersecting) visible.add(id)
        else visible.delete(id)
      }
      window.clearTimeout(timer)
      timer = window.setTimeout(() => onChange([...visible]), 250)
    })
    for (const row of el.querySelectorAll<HTMLElement>('[data-row-id]')) io.observe(row)
    return () => { window.clearTimeout(timer); io.disconnect() }
  }, [root, enabled, rowsKey, onChange])
}
