import { useEffect, useRef, type ReactNode } from 'react'
import { flashDirection } from './terminalModel'
import { cx } from './stateViewsModel'

/** 跳价闪烁时长（方案 4.3）：300ms，只闪单元格背景。 */
export const FLASH_MS = 300

/**
 * v5 跳价闪烁（方案 4.3、2.1）：value 变大时单元格背景闪 300ms 的 --up-soft，变小时闪 --down-soft，然后淡出。
 * 只改背景色，不改行高和列宽；第一次渲染和数值不变时不闪；系统开了“减少动态效果”时不闪。
 * 用浏览器的 Web Animations 实现，不触发 React 重渲染。纯 CSS 场景可以直接给元素加 .mt-flash-up / .mt-flash-down 类。
 */
export function FlashCell({ value, children, className, palette = 'cn', as: Tag = 'span' }: {
  /** 用来比较涨跌的数值（例如现价）；null 表示缺失，不闪。 */
  value: number | null | undefined
  children: ReactNode
  className?: string
  /** cn：涨闪红、跌闪绿（默认）；us：绿涨红跌开关打开时反过来。 */
  palette?: 'cn' | 'us'
  as?: 'span' | 'div' | 'td'
}) {
  const ref = useRef<HTMLElement | null>(null)
  const prev = useRef(value)

  useEffect(() => {
    const dir = flashDirection(prev.current, value)
    prev.current = value
    const el = ref.current
    if (!dir || !el || typeof el.animate !== 'function') return
    if (window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) return
    const up = dir === 'up'
    const token = (palette === 'us' ? !up : up) ? '--up-soft' : '--down-soft'
    const color = getComputedStyle(el).getPropertyValue(token).trim()
    if (!color) return
    el.animate([{ backgroundColor: color }, { backgroundColor: 'transparent' }], { duration: FLASH_MS, easing: 'cubic-bezier(0.2, 0, 0, 1)' })
  }, [value, palette])

  return <Tag ref={(el: HTMLElement | null) => { ref.current = el }} className={cx('mt-flash', className)}>{children}</Tag>
}

export default FlashCell
