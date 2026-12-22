// 十字线回调里更新悬停状态：在本轮事件结束时立即同步提交，让浮窗、图例和画布上的十字线在同一帧画出来。
// 直接 setState 时，React 把鼠标移动里的更新排到下一个任务，画布却在这一帧就画了，两边差一帧（快速移动时日期对不上）。
// 用微任务而不是当场 flushSync：setData、applyOptions 会在 React 的 effect 里同步触发十字线回调，那里不允许 flushSync。
import { flushSync } from 'react-dom'

export function frameCommitter<T>(apply: (next: T) => void): { push: (next: T) => void; cancel: () => void } {
  let pending: { value: T } | null = null
  let alive = true
  return {
    push(value) {
      if (pending) { pending.value = value; return }
      pending = { value }
      queueMicrotask(() => {
        const p = pending
        pending = null
        if (p && alive) flushSync(() => apply(p.value))
      })
    },
    cancel() { alive = false },
  }
}
