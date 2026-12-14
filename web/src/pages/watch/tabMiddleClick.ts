// 标签栏中键关闭：行为与点 × 一致。
// mousedown 上拦掉默认动作，浏览器就不会出现中键自动滚动图标；
// auxclick 上拦掉默认动作，标签是 <a href> 也不会被中键新开浏览器页。
// 只认中键（button === 1），左键切换、右键菜单照旧。

/** 只用到的事件字段，React 合成事件与原生 MouseEvent 都满足。 */
export type MiddleClickEvent = { button: number; preventDefault(): void; stopPropagation(): void }

export const MIDDLE_BUTTON = 1

export function middleClickClose(onClose: () => void) {
  return {
    onMouseDown(e: MiddleClickEvent) {
      if (e.button === MIDDLE_BUTTON) e.preventDefault()
    },
    onAuxClick(e: MiddleClickEvent) {
      if (e.button !== MIDDLE_BUTTON) return
      e.preventDefault()
      e.stopPropagation()
      onClose()
    },
  }
}
