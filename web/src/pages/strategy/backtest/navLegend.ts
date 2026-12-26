import type { GridComponentOption } from 'echarts/components'
import type { echarts } from '../../../echarts'

// 单行图例保留原布局。换行时仅下移净值图的上沿，底边不动，避免挤到下面的回撤图。
export function navGrid(legendHeight: number, chartHeight: number) {
  const top = Math.max(30, Math.ceil(legendHeight) + 6)
  return { top, height: top === 30 ? '58%' : chartHeight * 0.58 - (top - 30) }
}

// 在 ECharts 布局后读取图例实际高度。只处理净值图，跟随参数栏收放、字体重绘和横竖屏切换。
const layouts = new WeakMap<HTMLElement, (height: number, top: GridComponentOption['top']) => void>()
let registered = false

export function fitNavLegend(chart: echarts.ECharts, lib: typeof echarts) {
  if (!registered) {
    lib.registerPostUpdate((model, api) => {
      const fit = layouts.get(api.getDom())
      if (!fit) return
      const legend = model.getComponent('legend')
      const grid = model.getComponent('grid').option as GridComponentOption
      if (legend) fit(api.getViewOfComponentModel(legend).group.getBoundingRect().height, grid.top)
    })
    registered = true
  }
  const node = chart.getDom()
  let frame = 0
  layouts.set(node, (height, top) => {
    cancelAnimationFrame(frame)
    const grid = navGrid(height, chart.getHeight())
    if (top === grid.top) return
    frame = requestAnimationFrame(() => {
      chart.setOption({ grid: [grid] })
    })
  })
  return () => {
    layouts.delete(node)
    cancelAnimationFrame(frame)
  }
}
