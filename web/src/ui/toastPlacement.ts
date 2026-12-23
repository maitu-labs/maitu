// v7 N3：资讯弹出的位置（主人 12-21：“弹出的位置也做成可配置的，比如右上角、右下角”）。可被 node --test 直接导入。
//
// 四个位置：底部居中（默认）、右下、右上、左下。悬浮不占文档流（N1）。
// - 底部居中：N1 已在 5 个页面、1440 与 1280 两种宽度验过不碰受保护区域，不左右挪；只有今日页最下面的“涨跌榜”折叠条
//   （TOAST_LIFT_SELECTORS）会被盖住，碰到时整摞往上挪到它上面（v9 L13-A，v7 终审 P2-10）；
// - 三个角（v7 N3 修复，主人 12-21 晚：“已经调整成右下了，但在看盘页看加密货币时它在正下方弹出来了”）：
//   用户选的角一定被尊重，任何页面都不再退回底部居中。在所选的角里按顺序找位置：
//     1. 原位；2. 同一侧半屏内横向让开（靠右的往左、靠左的往右）；3. 同一角纵向让开（底部的往上挪到挡住它的区域之上，
//     右上的往下挪）；4. 横纵组合。
//   先按全部受保护区域找；找不到就只避开“关键”区域（顶栏、报价头里的现价、五档、逐笔、快捷下单），允许盖住次要区域
//   （页头操作、看盘标签栏与搜索框、下方面板页签栏、涨跌家数等）；仍找不到就留在原角（可能盖住关键区域；每条 3 秒收起、
//   悬停暂停、可关）。
//   位置按“满摞”高度算（Fable 评审 #158），同一页面同一窗口下只有一个结果。
// - 窄屏（< 640px）一律贴底整宽。

import type { ToastPosition } from '../newsPrefs.ts'

export type Box = { left: number; top: number; right: number; bottom: number }
/** inset：从所在一侧边缘横向多让出的距离；lift：底部的往上、右上的往下多让出的距离；covers：最终盖住了哪一级受保护区域。 */
export type Placement = { position: ToastPosition; inset: number; lift: number; covers: 'none' | 'soft' | 'critical' }

export const TOAST_EDGE = 16
export const TOAST_TOP = 56
export const TOAST_NARROW_PX = 640
/** 角上一摞的宽度（底部居中仍是 N1 的 480px）。 */
export const TOAST_CORNER_WIDTH = 400

/** 关键区域：顶栏、首页市场概况那一排（指数、沪深成交额、涨跌家数）、报价头里的现价（A 股、加密、美股）与 A 股的今开 / 最高 / 最低 / 昨收一行、五档、逐笔、快捷下单。角上的弹出尽量不盖，实在找不到位置才盖。 */
export const TOAST_CRITICAL_SELECTORS = [
  'header.topbar', '[data-ux-block="market-strip"]', '.qhead-px', '[data-ux-block="quote-stats"]', '.crypto-price', '.us-qhead-px', '[data-ux-block="orderbook"]', '[data-ux-block="ticks"]', '[data-ux-block="quick-order"]',
]
/** 次要区域：能让开就让开，让不开时可以盖。 */
export const TOAST_SOFT_SELECTORS = [
  '.mt-page-header-actions', '.wtabs', '.wtabs-search', '.term-bottom-head', '[data-ux-block="breadth"]', '[data-notify-avoid]',
]
/** 底部居中也要让开的（只往上挪）：今日页“涨跌榜”折叠条那一行，不含展开后的榜单。 */
export const TOAST_LIFT_SELECTORS = ['.today-rank > .panel-head']
/** 全部受保护区域（关键 + 次要）。 */
export const TOAST_AVOID_SELECTORS = [...TOAST_CRITICAL_SELECTORS, ...TOAST_SOFT_SELECTORS]

export function cornerWidth(viewportWidth: number): number {
  return Math.min(TOAST_CORNER_WIDTH, viewportWidth - 2 * TOAST_EDGE)
}

/** 这一摞在视口里占的矩形；inset 是从所在一侧边缘多让出的距离。 */
export function stackBox(position: ToastPosition, viewport: { width: number; height: number }, height: number, inset = 0, lift = 0): Box {
  const W = viewport.width
  const H = viewport.height
  if (W < TOAST_NARROW_PX) return { left: 8, right: W - 8, top: H - 8 - height, bottom: H - 8 }
  if (position === 'bottom-center') {
    const w = Math.min(480, W - 2 * TOAST_EDGE)
    const left = (W - w) / 2
    return { left, right: left + w, top: H - TOAST_EDGE - height - lift, bottom: H - TOAST_EDGE - lift }
  }
  const w = cornerWidth(W)
  const top = position === 'right-top' ? TOAST_TOP + lift : H - TOAST_EDGE - height - lift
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

/** 在所选的角里，避开 avoid 找一个位置；找不到返回 null。候选顺序：原位 → 横向（不越过屏幕中线）→ 纵向 → 横纵组合。 */
function findSpot(position: ToastPosition, viewport: { width: number; height: number }, height: number, avoid: readonly Box[]): { inset: number; lift: number } | null {
  const W = viewport.width
  const H = viewport.height
  const w = cornerWidth(W)
  const hitsAt = (inset: number, lift: number) => avoid.filter(a => overlaps(stackBox(position, viewport, height, inset, lift), a))
  // 横向候选：每次让到挡住它的那块外侧 8px，这一摞的中心不越过屏幕中线（还在所选的那一侧）
  const insets = [0]
  for (let i = 0; i < 4; i++) {
    const hits = hitsAt(insets[insets.length - 1], 0)
    if (hits.length === 0) break
    const next = position === 'left-bottom'
      ? Math.max(...hits.map(h => h.right)) + 8 - TOAST_EDGE
      : W - TOAST_EDGE - (Math.min(...hits.map(h => h.left)) - 8)
    const box = stackBox(position, viewport, height, next, 0)
    const center = (box.left + box.right) / 2
    if (position === 'left-bottom' ? center > W / 2 : center < W / 2) break
    if (box.left < TOAST_EDGE || box.right > W - TOAST_EDGE || box.right - box.left < w - 1) break
    insets.push(next)
  }
  // 纵向候选：底部的往上挪到挡住它的区域之上，右上的往下挪到其下；不进顶栏、不出屏幕
  const liftsFor = (inset: number) => {
    const lifts = [0]
    for (let i = 0; i < 4; i++) {
      const hits = hitsAt(inset, lifts[lifts.length - 1])
      if (hits.length === 0) break
      const next = position === 'right-top'
        ? Math.max(...hits.map(h => h.bottom)) + 8 - TOAST_TOP
        : (H - TOAST_EDGE) - (Math.min(...hits.map(h => h.top)) - 8)
      const box = stackBox(position, viewport, height, inset, next)
      if (box.top < TOAST_TOP || box.bottom > H - TOAST_EDGE) break
      lifts.push(next)
    }
    return lifts
  }
  for (const inset of insets) if (hitsAt(inset, 0).length === 0) return { inset, lift: 0 }
  for (const inset of insets) for (const lift of liftsFor(inset)) if (hitsAt(inset, lift).length === 0) return { inset, lift }
  return null
}

/** 底部居中往上挪多少才不碰 under；挪到屏幕上半边就不挪了（折叠条已经滚到中间，盖不住多久）。 */
function liftAbove(viewport: { width: number; height: number }, height: number, under: readonly Box[]): number {
  const hits = under.filter(b => overlaps(stackBox('bottom-center', viewport, height), b))
  if (hits.length === 0) return 0
  const lift = viewport.height - TOAST_EDGE - (Math.min(...hits.map(b => b.top)) - 8)
  return stackBox('bottom-center', viewport, height, 0, lift).top >= viewport.height / 2 ? lift : 0
}

/**
 * 算出这一摞放在哪（三个角不再退回底部居中）：先避开全部受保护区域（critical + soft）找；找不到只避开关键区域找；
 * 还找不到就留在原角（covers = 'critical'）。avoid 只传视口里看得见的区域。
 */
export function placeStack(position: ToastPosition, viewport: { width: number; height: number }, height: number, critical: readonly Box[], soft: readonly Box[] = [], under: readonly Box[] = []): Placement {
  if (viewport.width < TOAST_NARROW_PX) return { position, inset: 0, lift: 0, covers: 'none' }
  if (position === 'bottom-center') return { position, inset: 0, lift: liftAbove(viewport, height, under), covers: 'none' }
  const all = findSpot(position, viewport, height, [...critical, ...soft])
  if (all) return { position, ...all, covers: 'none' }
  const keyOnly = findSpot(position, viewport, height, critical)
  if (keyOnly) return { position, ...keyOnly, covers: 'soft' }
  return { position, inset: 0, lift: 0, covers: 'critical' }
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
export function placeFullStack(position: ToastPosition, viewport: { width: number; height: number }, max: number, critical: readonly Box[], soft: readonly Box[] = [], under: readonly Box[] = []): Placement {
  return placeStack(position, viewport, fullStackHeight(effectiveToastMax(position, max)), critical, soft, under)
}

/**
 * 现在这个位置（按满摞高度）有没有盖住 boxes 里的任何一块。页面内容是陆续画出来的：弹出时还没有的数据横幅、市场概况后来把关键数字推到这一摞下面，
 * 显示期间要复查；只有真盖住了才重新找位置，没盖住就不动，免得用户正要点的那条跳开。
 */
export function coversAny(at: Placement, viewport: { width: number; height: number }, max: number, boxes: readonly Box[]): boolean {
  const box = stackBox(at.position, viewport, fullStackHeight(effectiveToastMax(at.position, max)), at.inset, at.lift)
  return boxes.some(b => overlaps(box, b))
}
