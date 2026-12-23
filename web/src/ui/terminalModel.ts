// v5 看盘三栏骨架（TerminalLayout）、左栏列表（MarketList）与跳价闪烁（FlashCell）的纯函数（方案 4.3、4.6、5.5）。
// 组件只负责接线；高度夹取、216↔440 切换、按键、存储解析、列表键盘导航与排序都在这里，单测见 terminalModel.test.mjs。
// 本文件需能被 node --test 直接导入（只用可擦除的类型语法）。

/** 三栏宽度（px）：左 240、右 268（方案 2.1、5.5）。 */
export const LEFT_WIDTH = 240
export const RIGHT_WIDTH = 268

/** 下方面板：默认 216、一键切到 440；拖拽范围 120–640（另受容器高度限制，中间主图至少留 MAIN_MIN）。 */
export const BOTTOM_DEFAULT = 216
export const BOTTOM_EXPANDED = 440
export const BOTTOM_MIN = 120
export const BOTTOM_MAX = 640
export const MAIN_MIN = 160
/** 键盘调整步长：方向键 8px，Shift + 方向键或 PageUp / PageDown 40px。 */
export const BOTTOM_STEP = 8
export const BOTTOM_STEP_LARGE = 40

/** localStorage 键：每个看盘页各记各的（storageKey 由调用方给，例如 watch、us、crypto）。 */
export const bottomStorageKey = (id: string) => `mt-terminal-bottom:${id}`
export const rightStorageKey = (id: string) => `mt-terminal-right:${id}`

/**
 * 可用的最大高度：不超过 BOTTOM_MAX，也不把中间主区挤到 mainMin 以下；容器高度未知（0）时只按 BOTTOM_MAX。
 * mainMin 由页面给（主区里除了图还有报价头、周期栏，各页不一样），默认 MAIN_MIN。
 */
export function bottomMax(containerHeight: number, mainMin = MAIN_MIN): number {
  if (!Number.isFinite(containerHeight) || containerHeight <= 0) return BOTTOM_MAX
  return Math.max(BOTTOM_MIN, Math.min(BOTTOM_MAX, Math.floor(containerHeight - Math.max(MAIN_MIN, mainMin))))
}

export function clampBottom(height: number, max = BOTTOM_MAX): number {
  if (!Number.isFinite(height)) return BOTTOM_DEFAULT
  return Math.round(Math.min(Math.max(height, BOTTOM_MIN), Math.max(BOTTOM_MIN, max)))
}

/** 读存储里的高度：缺失、非法或越界时用默认 216。 */
export function parseStoredBottom(raw: string | null | undefined): number {
  if (raw == null || raw.trim() === '') return BOTTOM_DEFAULT
  const n = Number(raw)
  if (!Number.isFinite(n)) return BOTTOM_DEFAULT
  return clampBottom(n)
}

/**
 * 当前是不是“展开”档：比 216 和展开目标的中点高就算展开。展开目标是 440，容器不够高时是能放下的最高值
 * （所以矮容器里也能在两档之间来回切）；目标不高于 216 时没有展开档。
 */
export function isBottomExpanded(height: number, max = BOTTOM_MAX): boolean {
  const target = clampBottom(BOTTOM_EXPANDED, max)
  if (target <= BOTTOM_DEFAULT) return false
  return height > (BOTTOM_DEFAULT + target) / 2
}

/** 一键切换：展开档 → 216，否则 → 440（再受容器高度限制）。 */
export function toggleBottom(height: number, max = BOTTOM_MAX): number {
  return clampBottom(isBottomExpanded(height, max) ? BOTTOM_DEFAULT : BOTTOM_EXPANDED, max)
}

/** 拖拽：手柄往上拖，下方面板变高。 */
export function dragBottom(startHeight: number, startY: number, currentY: number, max = BOTTOM_MAX): number {
  return clampBottom(startHeight + (startY - currentY), max)
}

/**
 * 分隔条的键盘操作（WAI-ARIA window splitter）：↑ 变高、↓ 变矮（Shift 或 PageUp/PageDown 一次 40px），
 * Home 最矮、End 最高，Enter 在 216 和 440 之间切换。返回新的高度；不处理的键返回 null。
 */
export function bottomKeyHeight(key: string, shift: boolean, height: number, max = BOTTOM_MAX): number | null {
  const step = shift ? BOTTOM_STEP_LARGE : BOTTOM_STEP
  switch (key) {
    case 'ArrowUp': return clampBottom(height + step, max)
    case 'ArrowDown': return clampBottom(height - step, max)
    case 'PageUp': return clampBottom(height + BOTTOM_STEP_LARGE, max)
    case 'PageDown': return clampBottom(height - BOTTOM_STEP_LARGE, max)
    case 'Home': return clampBottom(BOTTOM_MIN, max)
    case 'End': return clampBottom(max, max)
    case 'Enter': return toggleBottom(height, max)
    default: return null
  }
}

/** 右栏折叠状态：只认明确存下的 '1'。 */
export const parseStoredCollapsed = (raw: string | null | undefined): boolean => raw === '1'

// ---- MarketList ----

/** 列表键盘导航：↑↓ 上下一行（到头不循环），Home / End 到首尾；不处理的键返回 null。 */
export function listKeyIndex(key: string, index: number, length: number): number | null {
  if (length <= 0) return null
  const at = index < 0 ? -1 : Math.min(index, length - 1)
  switch (key) {
    case 'ArrowDown': return at < 0 ? 0 : Math.min(at + 1, length - 1)
    case 'ArrowUp': return at < 0 ? length - 1 : Math.max(at - 1, 0)
    case 'Home': return 0
    case 'End': return length - 1
    default: return null
  }
}

/** 把 id 从原位置挪到 target 所在的位置（拖动排序的结果）；任一 id 不在列表里时原样返回。 */
export function moveId(ids: readonly string[], id: string, target: string): string[] {
  const from = ids.indexOf(id)
  const to = ids.indexOf(target)
  if (from < 0 || to < 0 || from === to) return [...ids]
  const out = [...ids]
  out.splice(from, 1)
  out.splice(to, 0, id)
  return out
}

/** Alt + ↑ / ↓ 键盘排序：返回要和哪个 id 交换位置；到头或不处理时返回 null。 */
export function reorderTarget(key: string, ids: readonly string[], id: string): string | null {
  const at = ids.indexOf(id)
  if (at < 0) return null
  if (key === 'ArrowUp') return at > 0 ? ids[at - 1] : null
  if (key === 'ArrowDown') return at < ids.length - 1 ? ids[at + 1] : null
  return null
}

/** 涨跌幅（百分数，例如 3.22 表示 +3.22%）的文字：带正负号，负号用 U+2212；缺失返回空串（调用方显示带原因的“—”）。 */
export function pctText(change: number | null | undefined, digits = 2): string {
  if (change == null || !Number.isFinite(change)) return ''
  const abs = Math.abs(change).toFixed(digits)
  if (Number(abs) === 0) return `${(0).toFixed(digits)}%`
  return `${change > 0 ? '+' : '−'}${abs}%`
}

/** 涨跌着色方向：>0 涨、<0 跌、0 或缺失为平。 */
export function changeDirection(change: number | null | undefined): 'up' | 'down' | 'flat' {
  if (change == null || !Number.isFinite(change) || change === 0) return 'flat'
  return change > 0 ? 'up' : 'down'
}

// ---- FlashCell ----

/** 跳价方向：新值比旧值高闪“涨”，低闪“跌”；第一次出现、相等或任一边缺失时不闪。 */
export function flashDirection(prev: number | null | undefined, next: number | null | undefined): 'up' | 'down' | null {
  if (prev == null || next == null || !Number.isFinite(prev) || !Number.isFinite(next) || prev === next) return null
  return next > prev ? 'up' : 'down'
}

/**
 * 这次点击是不是换了标的：点在列表行或右栏的站内链接上，而且不是当前这一只。行里的收藏星标与行按钮并列（见 MarketList），不算。
 */
export function switchesSecurity(target: Pick<Element, 'closest'>): boolean {
  const row = target.closest('.mlist-row, .term-right a[href^="#/"]')
  return !!row && !row.getAttribute('aria-current')
}
