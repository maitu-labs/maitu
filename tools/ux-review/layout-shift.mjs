// v7：打开看盘页、换标的时图表有没有被上面晚到的内容推动（场景 X22 用；也可单独引用，录修复前后的数据）。
// installShiftLog 作为 initScript 注入，不能引用模块作用域；汇总与判断是纯函数，有单测。

/** 从页面第一帧开始，逐帧记下图表区上边、图表区上方各块的高度（有变化才记），并累计浏览器自己算的布局位移（layout-shift）。 */
export function installShiftLog() {
  if (window.__uxShift) return
  const log = []
  let cls = 0, last = '', t0 = performance.now()
  const AREA = '.watch-main > .wchart, .us-main > .us-chart, .crypto-main > .crypto-chart'
  try {
    new PerformanceObserver((list) => { for (const e of list.getEntries()) if (!e.hadRecentInput && e.startTime >= t0) cls += e.value }).observe({ type: 'layout-shift', buffered: true })
  } catch { /* 浏览器不支持时只看坐标 */ }
  const round = (v) => Math.round(v * 10) / 10
  const frame = () => {
    const area = document.querySelector(AREA)
    if (area) {
      const r = area.getBoundingClientRect()
      const above = []
      for (const el of area.parentElement.children) {
        if (el === area) break
        const h = round(el.getBoundingClientRect().height)
        if (h > 0) above.push([el.dataset.uxBlock || String(el.className).split(' ')[0], h])
      }
      const sig = `${round(r.top)}|${round(r.height)}|${round(r.left)}|${round(r.width)}|${JSON.stringify(above)}`
      if (sig !== last) { last = sig; log.push({ t: Math.round(performance.now() - t0), top: round(r.top), height: round(r.height), left: round(r.left), width: round(r.width), above }) }
    }
    requestAnimationFrame(frame)
  }
  requestAnimationFrame(frame)
  window.__uxShift = {
    read: () => ({ log: [...log], cls: Math.round(cls * 10000) / 10000 }),
    // 换标的前清零：以当前布局为起点，之后任何变化都算位移。
    reset: () => { const cur = log[log.length - 1]; log.length = 0; if (cur) log.push({ ...cur, t: 0 }); cls = 0; t0 = performance.now() },
  }
}

/** 图表区上边、左右两侧各最多动了多少像素，一共动了几次，以及上方哪几块的高度变过。 */
export function summarizeShift({ log, cls }) {
  const spread = (key) => { const v = log.map((x) => x[key]).filter(Number.isFinite); return v.length ? Math.round((Math.max(...v) - Math.min(...v)) * 10) / 10 : 0 }
  const moves = log.filter((x, i) => i > 0 && ['top', 'left', 'width'].some((k) => Math.abs(x[k] - log[i - 1][k]) > 0.5))
  // 某一块还没出现时高度算 0：晚到的块（报价统计行）才看得出来。
  const heights = new Map(log.flatMap((x) => x.above.map(([k]) => [k, new Set()])))
  for (const x of log) { const seen = new Map(x.above); for (const [k, v] of heights) v.add(seen.get(k) ?? 0) }
  return {
    frames: log.length, range: spread('top'), sideRange: Math.max(spread('left'), spread('width')), moves: moves.length, lastMoveAt: moves.at(-1)?.t ?? 0, cls,
    changed: [...heights].filter(([, v]) => v.size > 1).map(([k, v]) => `${k} ${[...v].join('→')}`),
  }
}
