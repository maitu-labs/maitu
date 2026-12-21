// v7 N3：资讯弹出的位置（主人 12-21：“弹出的位置也做成可配置的，比如右上角、右下角”）。可被 node --test 直接导入。
//
// 四个位置：底部居中（默认）、右下、右上、左下。悬浮不占文档流（N1）。
// - 底部居中：N1 已在 5 个页面、1440 与 1280 两种宽度验过不碰受保护区域，不再挪；
// - 右下、左下：弹出的那一摞和“不能挡”的区域（顶栏、页头操作按钮、看盘标签栏与标签搜索框、五档、逐笔、两处快捷下单、
//   看盘下方面板页签栏、涨跌家数）相交时横向让开：靠右的往左挪到挡住它的那块左边，靠左的往右挪；挪到另一侧也放不下时
//   退回底部居中（fellBack）。
// - 右上：从顶栏下方开始（顶栏 48px + 8px），顶栏的下拉菜单、消息中心层级更高，盖在它上面；只让开页头操作按钮。
//   看盘页右上整片是五档和标签栏，横向挪到哪都会碰到，全量避让会让“右上”在看盘页永远退回底部居中、看上去像设置没生效；
//   所以选了右上就留在右上（会盖住五档上部几行，3 秒收起、悬停暂停、可关）。
// - 窄屏（< 640px）一律贴底整宽。

import type { ToastPosition } from '../newsPrefs.ts'

export type Box = { left: number; top: number; right: number; bottom: number }
export type Placement = { position: ToastPosition; inset: number; fellBack: boolean }

export const TOAST_EDGE = 16
export const TOAST_TOP = 56
export const TOAST_NARROW_PX = 640
/** 角上一摞的宽度（底部居中仍是 N1 的 480px）。 */
export const TOAST_CORNER_WIDTH = 400

/** 不能挡的区域（与 tools/ux-review 的 N1 验收、Fable 评审 #142 的清单一致）。 */
export const TOAST_AVOID_SELECTORS = [
  'header.topbar', '.mt-page-header-actions', '.wtabs', '.wtabs-search', '[data-ux-block="orderbook"]', '[data-ux-block="ticks"]',
  '[data-ux-block="quick-order"]', '.term-bottom-head', '[data-ux-block="breadth"]', '[data-notify-avoid]',
]

/** 各位置要让开的区域：右上只让顶栏和页头操作按钮（见文件头），其余位置让开全部“不能挡”的区域。 */
export function avoidSelectorsFor(position: ToastPosition): string[] {
  return position === 'right-top' ? ['header.topbar', '.mt-page-header-actions'] : TOAST_AVOID_SELECTORS
}

export function cornerWidth(viewportWidth: number): number {
  return Math.min(TOAST_CORNER_WIDTH, viewportWidth - 2 * TOAST_EDGE)
}

/** 这一摞在视口里占的矩形；inset 是从所在一侧边缘多让出的距离。 */
export function stackBox(position: ToastPosition, viewport: { width: number; height: number }, height: number, inset = 0): Box {
  const W = viewport.width
  const H = viewport.height
  if (W < TOAST_NARROW_PX) return { left: 8, right: W - 8, top: H - 8 - height, bottom: H - 8 }
  if (position === 'bottom-center') {
    const w = Math.min(480, W - 2 * TOAST_EDGE)
    const left = (W - w) / 2
    return { left, right: left + w, top: H - TOAST_EDGE - height, bottom: H - TOAST_EDGE }
  }
  const w = cornerWidth(W)
  const top = position === 'right-top' ? TOAST_TOP : H - TOAST_EDGE - height
  if (position === 'left-bottom') {
    const left = TOAST_EDGE + inset
    return { left, right: left + w, top, bottom: top + height }
  }
  const right = W - TOAST_EDGE - inset
  return { left: right - w, right, top, bottom: top + height }
}

export function overlaps(a: Box, b: Box): boolean {
  return a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom
}

/**
 * 算出这一摞放在哪：所选位置相交时横向让开（最多让 4 次，每次让到挡住它的那块外侧 8px），让不开退回底部居中。
 * avoid 只传视口里看得见的区域。
 */
export function placeStack(position: ToastPosition, viewport: { width: number; height: number }, height: number, avoid: readonly Box[]): Placement {
  if (position === 'bottom-center' || viewport.width < TOAST_NARROW_PX) return { position, inset: 0, fellBack: false }
  let inset = 0
  for (let i = 0; i < 4; i++) {
    const box = stackBox(position, viewport, height, inset)
    const hits = avoid.filter(a => overlaps(box, a))
    if (hits.length === 0) return { position, inset, fellBack: false }
    if (position === 'left-bottom') {
      const right = Math.max(...hits.map(h => h.right))
      inset = right + 8 - TOAST_EDGE
      if (TOAST_EDGE + inset + cornerWidth(viewport.width) > viewport.width - TOAST_EDGE) break
    } else {
      const left = Math.min(...hits.map(h => h.left))
      inset = viewport.width - TOAST_EDGE - (left - 8)
      if (viewport.width - TOAST_EDGE - inset - cornerWidth(viewport.width) < TOAST_EDGE) break
    }
  }
  return { position: 'bottom-center', inset: 0, fellBack: true }
}

/**
 * 同时显示几条（v7 N3，主人：“一个结束以后才出第二条，可以同时弹好几个”）：新的一条进来后，显示中的超过 max 条，
 * 最旧的先收进消息中心。返回要收起的那几条（按从旧到新）。
 */
export function overflowToFold<T>(visible: readonly T[], max: number): T[] {
  const n = visible.length - Math.max(1, max)
  return n > 0 ? visible.slice(0, n) : []
}

// ---- Fable 评审 #158：位置按“满摞”高度算，右上最多 3 条 ----

/** 单条通知条高 34px、条间距 6px（与 shell.css 的 .notify-bar、.notify-bar-row 一致）。 */
export const TOAST_BAR_HEIGHT = 34
export const TOAST_GAP = 6
/** 右上最多 3 条：5 条的一摞约 200px，放右上会把看盘页的五档整块盖住。 */
export const TOAST_TOP_MAX = 3

/** 实际同时显示的条数：右上封顶 3 条，其余按设置。 */
export function effectiveToastMax(position: ToastPosition, max: number): number {
  const n = Math.max(1, Math.round(max))
  return position === 'right-top' ? Math.min(TOAST_TOP_MAX, n) : n
}

/** 满摞的高度：按设置的条数算，不按当前显示的条数。 */
export function fullStackHeight(count: number): number {
  const n = Math.max(1, count)
  return n * TOAST_BAR_HEIGHT + (n - 1) * TOAST_GAP
}

/**
 * 这一摞放在哪：避让按“满摞”的高度算（Fable 评审 #158 必须改 1）。以前按当前实际高度算，第 3 条来时摞变高、碰到逐笔，
 * 整摞横移或退回底部居中，用户正要点的那条会跳开。按满摞算后，同一页面、同一窗口大小下位置只有一个结果，
 * 来几条都在同一个地方堆；窗口大小变化和换页时才重算。
 */
export function placeFullStack(position: ToastPosition, viewport: { width: number; height: number }, max: number, avoid: readonly Box[]): Placement {
  return placeStack(position, viewport, fullStackHeight(effectiveToastMax(position, max)), avoid)
}
