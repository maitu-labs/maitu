// v7-W2（方案 D8）：把 A 股看盘的键盘习惯带到美股、加密页。纯函数，node --test 见 terminalKeys.test.mjs。
//   ↑ ↓ / PageUp PageDown：左栏当前列表里切上一只 / 下一只（到头回绕，和 A 股 stepIndex 一致）；
//   [ ]：图表周期往短 / 往长切一档（到头停住）；F5：分时与日 K 之间切换（页面自己决定切到哪）。
// 守卫照抄 A 股（pages/watch/WatchList.tsx）：焦点在输入框、下拉、对话框、列表框、分隔条、滑块里不抢键；
// 别的组件处理过的键（defaultPrevented，比如 MarketList 自己的 ↑↓）不再处理；带 Ctrl / ⌘ / Alt 的不处理。

export type TerminalKey = { type: 'step'; delta: 1 | -1 } | { type: 'period'; delta: 1 | -1 } | { type: 'toggle' }

export type TerminalKeyEvent = {
  key: string; ctrlKey: boolean; metaKey: boolean; altKey: boolean; shiftKey: boolean; defaultPrevented: boolean; isComposing?: boolean
}

/** 焦点在这些元素里时不抢键（与 A 股看盘相同）。 */
export const TERMINAL_KEY_BLOCKERS = 'input, textarea, select, [contenteditable="true"], [role="dialog"], dialog, [role="listbox"], [role="separator"], [role="slider"]'

/** 只用到 DOM 元素的这两样，单测里可以用假对象。 */
export type KeyFocusTarget = { closest(selector: string): unknown; isContentEditable?: boolean }
type Container = { contains(node: never): boolean }

/** 焦点在 TERMINAL_KEY_BLOCKERS 里（或可编辑区域）时页面快捷键不抢键。各页守卫都用这一条。 */
export function terminalKeyBlocked(target: KeyFocusTarget | null): boolean {
  return !!target && (!!target.isContentEditable || !!target.closest(TERMINAL_KEY_BLOCKERS))
}

/** 空格 / 回车会激活的控件。 */
export const KEY_ACTIVATABLE = 'button, a, summary'

/**
 * v7（12-21 反馈“从别的页点进云图后按空格不能固定浮窗”）：空格 / 回车只在焦点停在“本页里的”按钮、链接上时留给它们
 * （键盘用户在左栏、表格视图、浮窗里按按钮）。页面外的控件（点导航进来后焦点停在顶栏导航链接上）不吃页面快捷键。
 */
export function focusOwnsActivation(key: string, target: KeyFocusTarget | null, page: Container | null): boolean {
  if (key !== ' ' && key !== 'Spacebar' && key !== 'Enter') return false
  if (!target || !target.closest(KEY_ACTIVATABLE)) return false
  return !!page && page.contains(target as never)
}

/**
 * 切页后是否把焦点移到主内容区：只在焦点停在顶栏的链接、按钮上（点导航进来）时移；
 * 焦点在输入框、对话框等处（TERMINAL_KEY_BLOCKERS），或已经在页面里（页面自己聚焦了搜索框）时不动。
 */
export function shouldFocusMainAfterNav(active: KeyFocusTarget | null, header: Container | null): boolean {
  if (!active || !header || !header.contains(active as never)) return false
  if (terminalKeyBlocked(active)) return false
  return !!active.closest(KEY_ACTIVATABLE)
}

/**
 * 按键 → 动作。blocked：焦点在 TERMINAL_KEY_BLOCKERS 里；allow 限定页面支持哪几类（加密页不开 step、toggle）。
 * F5 和 A 股一样不看焦点（否则在输入框里按 F5 会整页刷新），但 Shift / Ctrl + F5 留给浏览器。
 */
export function terminalKey(e: TerminalKeyEvent, blocked: boolean, allow: { step?: boolean; period?: boolean; toggle?: boolean }): TerminalKey | null {
  if (e.defaultPrevented || e.isComposing || e.ctrlKey || e.metaKey || e.altKey) return null
  if (e.key === 'F5') return allow.toggle && !e.shiftKey ? { type: 'toggle' } : null
  if (blocked) return null
  if (allow.step && (e.key === 'ArrowUp' || e.key === 'PageUp')) return { type: 'step', delta: -1 }
  if (allow.step && (e.key === 'ArrowDown' || e.key === 'PageDown')) return { type: 'step', delta: 1 }
  if (allow.period && e.key === '[') return { type: 'period', delta: -1 }
  if (allow.period && e.key === ']') return { type: 'period', delta: 1 }
  return null
}

/** 列表里的上一只 / 下一只（回绕）；当前不在列表里时 ↓ 到第一只、↑ 到最后一只；空列表返回 null。 */
export function stepItem<T>(list: readonly T[], current: T, delta: 1 | -1): T | null {
  if (!list.length) return null
  const at = list.indexOf(current)
  if (at < 0) return delta > 0 ? list[0] : list[list.length - 1]
  return list[(at + delta + list.length) % list.length]
}

/** 周期往短（-1）/ 往长（+1）切一档，到头停住；已经在头上或当前周期不在列表里时返回 null。list 按从短到长排。 */
export function stepPeriod<T>(list: readonly T[], current: T, delta: 1 | -1): T | null {
  const at = list.indexOf(current)
  if (at < 0) return null
  const next = at + delta
  return next >= 0 && next < list.length ? list[next] : null
}
