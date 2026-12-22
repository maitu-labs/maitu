// 把价格轴的最小宽度（priceScale.minimumWidth）设成能放下 texts 里最宽的一条，悬停标签出现、消失都不会再改变轴宽。
import type { IChartApi } from 'lightweight-charts'

let ctx: CanvasRenderingContext2D | null = null

/**
 * Lightweight Charts 5.3 的轴宽 = 边线 1 + 刻度线 5 + 左右内边距（各 5 × 字号 / 12）+ 标签偏移 5 + 文字宽，再凑成偶数。
 * 这里按同一口径算；升级图表库时核对 PriceAxisWidget 的 optimalWidth（评审场景 X20 会检查轴宽不变）。
 */
function axisWidth(texts: string[], fontSize: number, fontFamily: string): number {
  ctx ??= document.createElement('canvas').getContext('2d')
  if (!ctx || !texts.length) return 0
  ctx.font = `${fontSize}px ${fontFamily}`
  const text = Math.max(...texts.map((t) => ctx!.measureText(t).width))
  const width = Math.ceil(11 + (fontSize / 12) * 10 + text)
  return width + (width % 2)
}

export function reserveAxisWidth(chart: IChartApi, side: 'left' | 'right', texts: string[]) {
  const { layout, leftPriceScale, rightPriceScale } = chart.options()
  const width = axisWidth(texts, layout.fontSize, layout.fontFamily)
  const scale = side === 'left' ? leftPriceScale : rightPriceScale
  if (width === scale.minimumWidth) return // 没变就不动：applyOptions 会让图表整体重画
  chart.applyOptions({ [side === 'left' ? 'leftPriceScale' : 'rightPriceScale']: { minimumWidth: width } })
}
