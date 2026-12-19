import { useLayoutEffect, useRef } from 'react'

/** main 的下内边距读不到时的兜底（与 App.tsx 里 main 的 py-4 一致）。 */
const FALLBACK_PAD = 16

/**
 * 三栏看盘页（A 股、美股、加密，方案 5.5）的根元素定高：把“自身顶部到视口底部”算进 --term-host-top，
 * 页面样式写 height: max(560px, calc(100vh - var(--term-host-top)))，TerminalLayout 填满它，三页的三栏从同一个 y 开始、到同一个底边结束。
 *
 * v5 W11：原来三页各写一份（W3、W5 只在挂载和窗口缩放时量一次、下内边距写死 16px，A 股看盘底部空出约 57px），
 * 统一用美股页（W4）的算法：
 * - 下内边距取所在 main 的实际值；
 * - 盯住页面上方的元素（各级祖先之前的兄弟元素，如顶栏、紧急资讯条、二级导航）和 body：顶栏首屏常常先高后矮（实测先 88px 再 48px），
 *   这时 main 的尺寸不变、只是位置上移，只看窗口尺寸捕捉不到。
 * - v5 W11b：盯住各级祖先的子节点增删。紧急资讯条（notify-bar-row，sticky 占位）是条件渲染的新节点，出现或收起时 ResizeObserver 看不到它，
 *   外壳根节点又是 min-h-screen，body 尺寸也不变；原来资讯条收起后三栏底部会多空出约 40px。
 */
export function useTerminalHost<T extends HTMLElement = HTMLDivElement>() {
  const ref = useRef<T>(null)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const set = () => {
      const main = el.closest('main')
      const pad = main ? parseFloat(getComputedStyle(main).paddingBottom) : NaN
      const top = Math.round(el.getBoundingClientRect().top + window.scrollY + (Number.isFinite(pad) ? pad : FALLBACK_PAD))
      if (el.style.getPropertyValue('--term-host-top') !== `${top}px`) el.style.setProperty('--term-host-top', `${top}px`)
    }
    set()
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(set)
    const watchSiblings = () => {
      for (let node: Element | null = el; node && node !== document.body; node = node.parentElement) {
        for (let sib = node.previousElementSibling; sib; sib = sib.previousElementSibling) observer?.observe(sib)
      }
    }
    observer?.observe(document.body)
    watchSiblings()
    // 上方新插入或移除的元素（只看各级祖先的直接子节点，不看整棵子树）：重算一次，并把新元素也盯上。
    const mutations = typeof MutationObserver === 'undefined' ? null : new MutationObserver(() => { set(); watchSiblings() })
    for (let node: Element | null = el.parentElement; node && node !== document.documentElement; node = node.parentElement) mutations?.observe(node, { childList: true })
    window.addEventListener('resize', set)
    return () => { observer?.disconnect(); mutations?.disconnect(); window.removeEventListener('resize', set) }
  }, [])
  return ref
}
