import { useEffect, useRef } from 'react'
import { prefetchStore } from '../api/prefetch'
import { newsDefaultCategory } from '../newsStore'
import { createLinkPlanner, firstApiFor, idleCandidates, pageFiles, pageFromHref, type LinkRel } from './prefetchCore'

/**
 * v4 P16：路由预取（方案 10.3 第 8 项，目标“首次切页 ≤0.8 秒”）。
 *
 * - 悬停或键盘聚焦到顶栏、子导航、窄屏菜单里的页面链接（停留 80ms，避免划过就算）：预取那一页的分块（modulepreload）
 *   和它的首个接口（结果放进请求层，点进去后页面直接取用，见 ../api/prefetch.ts）；
 * - 浏览器空闲时（首屏加载完 10 秒后、requestIdleCallback，最多 5 个入口页）：只预取顶栏各入口页的分块（rel=prefetch，低优先级，
 *   只进 HTTP 缓存），不预取接口，不和首屏抢带宽，也不增加首屏接口数；省流量模式下不做。
 * 分块清单来自构建时注入的预加载表（开发服务器没有这张表，此时只预取接口）。
 */

const HOVER_INTENT_MS = 80
// 空闲预取等首屏彻底安静之后再做：隧道 / 慢网下首屏接口要 4–5 秒，太早开始会和首屏抢连接（实测 2.5 秒时冷加载变慢）。
const IDLE_DELAY_MS = 10_000
const IDLE_PAGES = 5

const planner = createLinkPlanner()
let idleDone = false

function preloadTable(): unknown {
  return (globalThis as { __MT_PRELOAD_TABLE__?: unknown }).__MT_PRELOAD_TABLE__
}

function insertLinks(files: string[], rel: LinkRel) {
  if (typeof document === 'undefined') return
  for (const link of planner.plan(files, rel)) {
    const el = document.createElement('link')
    el.rel = link.rel
    if (link.as) el.as = link.as
    el.crossOrigin = '' // 与 Vite 插入的样式表、模块一致（见 index.html 的 mt-boot）
    el.href = link.href
    document.head.appendChild(el)
  }
}

/** 预取一页：分块 + 首个接口（悬停时用）。 */
export function prefetchPage(page: string) {
  insertLinks(pageFiles(preloadTable(), page), 'modulepreload')
  for (const path of firstApiFor(page, { newsCategory: newsDefaultCategory() })) prefetchStore.prefetch(path)
}

function saveData(): boolean {
  const conn = (navigator as { connection?: { saveData?: boolean } }).connection
  return conn?.saveData === true
}

/** 页面链接所在的导航区域：顶栏、子导航、窄屏菜单（正文里的链接不预取）。 */
function navLink(target: EventTarget | null): HTMLAnchorElement | null {
  if (!(target instanceof Element)) return null
  const a = target.closest('a[href^="#/"]')
  return a instanceof HTMLAnchorElement && a.closest('header, nav, #mobile-navigation') ? a : null
}

export function usePrefetch({ enabled, path, pages }: { enabled: boolean; path: string; pages: string[] }) {
  const current = useRef(path)
  useEffect(() => { current.current = path }, [path])
  const candidates = useRef(pages)
  useEffect(() => { candidates.current = pages }, [pages])

  // 悬停 / 聚焦：事件委托，导航里任何页面链接都适用（不用改各个导航组件）。
  useEffect(() => {
    if (!enabled || typeof document === 'undefined') return
    let timer: number | undefined
    let pending: string | null = null
    const start = (event: Event) => {
      const a = navLink(event.target)
      const page = a ? pageFromHref(a.getAttribute('href')) : null
      if (!page || page === current.current || page === pending) return
      window.clearTimeout(timer)
      pending = page
      timer = window.setTimeout(() => { pending = null; prefetchPage(page) }, event.type === 'focusin' ? 0 : HOVER_INTENT_MS)
    }
    const cancel = (event: Event) => {
      const a = navLink(event.target)
      if (!a) return
      const to = (event as PointerEvent).relatedTarget
      if (to instanceof Node && a.contains(to)) return // 在同一个链接里移动（图标与文字之间）
      window.clearTimeout(timer)
      pending = null
    }
    document.addEventListener('pointerover', start, { passive: true })
    document.addEventListener('focusin', start)
    document.addEventListener('pointerout', cancel, { passive: true })
    return () => {
      window.clearTimeout(timer)
      document.removeEventListener('pointerover', start)
      document.removeEventListener('focusin', start)
      document.removeEventListener('pointerout', cancel)
    }
  }, [enabled])

  // 空闲：首屏加载完之后，低优先级预取顶栏各入口页的分块（每个标签页只做一次）。
  useEffect(() => {
    if (!enabled || idleDone || typeof window === 'undefined' || saveData()) return
    let timer: number | undefined
    let idle: number | undefined
    const w = window as Window & { requestIdleCallback?: (cb: () => void, opt?: { timeout: number }) => number; cancelIdleCallback?: (id: number) => void }
    const run = () => {
      if (idleDone) return
      idleDone = true
      const table = preloadTable()
      for (const page of idleCandidates(candidates.current, current.current, IDLE_PAGES)) insertLinks(pageFiles(table, page), 'prefetch')
    }
    const schedule = () => {
      timer = window.setTimeout(() => {
        if (w.requestIdleCallback) idle = w.requestIdleCallback(run, { timeout: 5000 })
        else run()
      }, IDLE_DELAY_MS)
    }
    if (document.readyState === 'complete') schedule()
    else window.addEventListener('load', schedule, { once: true })
    return () => {
      window.removeEventListener('load', schedule)
      window.clearTimeout(timer)
      if (idle !== undefined) w.cancelIdleCallback?.(idle)
    }
  }, [enabled])
}
