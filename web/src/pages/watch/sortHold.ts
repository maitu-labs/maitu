// 左栏涨跌排序的暂停（v7-W7、H4 P1-3；v7 终审 P2-15 改成有时限）。纯逻辑，便于 node --test。
// 正在看行、点行或用 ↑↓ 切换时先不重排，免得看准的一行被挪走；最后一次按键、点击或在行上移动鼠标 10 秒后恢复，
// 焦点还留在那一行、鼠标还停在那里也照样恢复——以前点过一行后列表会一直冻结。

export const SORT_HOLD_MS = 10_000

export type SortHoldEnv = { setTimeout: (fn: () => void, ms: number) => unknown; clearTimeout: (id: unknown) => void }
export type SortHold = {
  /** 在行上按键、点击，或 ↑↓ 切换。 */
  act(): void
  /** 鼠标在行上移动；坐标没变的（列表重排后浏览器补发的事件）不算。 */
  hover(x: number, y: number): void
  /** 鼠标离开列表行：不再因为悬停而暂停；刚点过、按过键的仍等满 10 秒。 */
  leave(): void
  stop(): void
}

export function createSortHold(onChange: (held: boolean) => void, env: SortHoldEnv, ms: number = SORT_HOLD_MS): SortHold {
  const timers: { act: unknown; hover: unknown } = { act: null, hover: null }
  let last: { x: number; y: number } | null = null
  const emit = () => onChange(timers.act !== null || timers.hover !== null)
  const clear = (kind: 'act' | 'hover') => {
    if (timers[kind] !== null) env.clearTimeout(timers[kind])
    timers[kind] = null
  }
  const start = (kind: 'act' | 'hover') => {
    clear(kind)
    timers[kind] = env.setTimeout(() => { timers[kind] = null; emit() }, ms)
    emit()
  }
  return {
    act: () => start('act'),
    hover(x, y) {
      if (last && last.x === x && last.y === y) return
      last = { x, y }
      start('hover')
    },
    leave() {
      last = null
      if (timers.hover === null) return
      clear('hover')
      emit()
    },
    stop() { clear('act'); clear('hover') },
  }
}
