// v7 K1：悬停某根 K 线时，在价格轴上标出这根的高低价（或折线的收盘价），并从这根画细虚线到价格轴。
// 只在悬停时有内容；离开图表时 set(null) 清掉。价格轴标签的上下错位交给 Lightweight Charts 自己的标签对齐（与最新价标签互相让开）。
// 主图上十字线横线自带的价格标签总画在最上层、会盖住挨着的高低价标签，所以主图上关掉它，光标价也由这里作为第三个标签给出，一起参与对齐。
import type { IPrimitivePaneView, ISeriesPrimitive, ISeriesPrimitiveAxisView, SeriesAttachedParameter, Time } from 'lightweight-charts'
import type { AxisMark } from './hoverBar'

/** cursor：光标所在高度的价格（鼠标在主图上时），null 表示不标。 */
export type HoverMarks = { x: number; marks: AxisMark[]; cursor: number | null }

export type HoverOverlay = ISeriesPrimitive<Time> & { set: (next: HoverMarks | null) => void }

export function hoverOverlay(opts: { color: string; text: string; cursorColor: string; cursorText: string; format: (price: number) => string }): HoverOverlay {
  let state: HoverMarks | null = null
  let attached: SeriesAttachedParameter<Time> | null = null
  let ys: (number | null)[] = []

  const recompute = () => {
    ys = state && attached ? state.marks.map((m) => attached!.series.priceToCoordinate(m.price)) : []
    cursorY = state && attached && state.cursor !== null ? attached.series.priceToCoordinate(state.cursor) : null
  }
  let cursorY: number | null = null

  const axisViews: ISeriesPrimitiveAxisView[] = [0, 1].map((k) => ({
    coordinate: () => ys[k] ?? -1000,
    text: () => (state?.marks[k] ? opts.format(state.marks[k].price) : ''),
    textColor: () => opts.text,
    backColor: () => opts.color,
    visible: () => !!state?.marks[k] && ys[k] != null,
    tickVisible: () => true,
  }))
  axisViews.push({
    coordinate: () => cursorY ?? -1000,
    text: () => (state?.cursor != null ? opts.format(state.cursor) : ''),
    textColor: () => opts.cursorText,
    backColor: () => opts.cursorColor,
    visible: () => state?.cursor != null && cursorY !== null,
    tickVisible: () => true,
  })

  const paneView: IPrimitivePaneView = {
    zOrder: () => 'top',
    renderer: () => ({
      draw(target) {
        if (!state) return
        const { x, marks } = state
        target.useMediaCoordinateSpace(({ context: ctx, mediaSize }) => {
          ctx.save()
          ctx.strokeStyle = opts.color
          ctx.fillStyle = opts.color
          ctx.lineWidth = 1
          ctx.setLineDash([4, 3])
          ctx.font = '11px sans-serif'
          ctx.textAlign = 'right'
          marks.forEach((m, k) => {
            const y = ys[k]
            if (y == null) return
            const yy = Math.round(y) + 0.5
            ctx.beginPath()
            ctx.moveTo(Math.round(x), yy)
            ctx.lineTo(mediaSize.width, yy)
            ctx.stroke()
            // 线尾贴着价格轴写“高 / 低”：高在线上方、低在线下方，两个标签不会互相压住。
            const below = m.key === 'low'
            ctx.textBaseline = below ? 'top' : 'bottom'
            ctx.fillText(m.tag, mediaSize.width - 4, below ? yy + 2 : yy - 2)
          })
          ctx.restore()
        })
      },
    }),
  }

  return {
    attached(param) { attached = param; recompute() },
    detached() { attached = null },
    updateAllViews: recompute,
    paneViews: () => (state ? [paneView] : []),
    priceAxisViews: () => axisViews,
    set(next) {
      state = next
      recompute()
      attached?.requestUpdate()
    },
  }
}

export type AxisLabelItem = { price: number; text: string; color: string }
export type AxisLabels = ISeriesPrimitive<Time> & { set: (items: AxisLabelItem[] | null) => void }

/**
 * 分时图悬停时在序列所在的价格轴上标几个价位（左轴的分钟价与均价、右轴的涨跌幅）。
 * 不设固定坐标：几个标签与最新价、昨收标签互相靠近时由图表库的标签对齐上下错开。
 */
export function axisLabels(max = 2, textColor = '#ffffff'): AxisLabels {
  let items: AxisLabelItem[] = []
  let attached: SeriesAttachedParameter<Time> | null = null
  let ys: (number | null)[] = []
  const recompute = () => { ys = attached ? items.map((it) => attached!.series.priceToCoordinate(it.price)) : [] }
  const views: ISeriesPrimitiveAxisView[] = Array.from({ length: max }, (_, k) => ({
    coordinate: () => ys[k] ?? -1000,
    text: () => items[k]?.text ?? '',
    textColor: () => textColor,
    backColor: () => items[k]?.color ?? 'transparent',
    visible: () => !!items[k] && ys[k] != null,
    tickVisible: () => true,
  }))
  return {
    attached(param) { attached = param; recompute() },
    detached() { attached = null },
    updateAllViews: recompute,
    priceAxisViews: () => views,
    set(next) {
      items = (next ?? []).slice(0, max)
      recompute()
      attached?.requestUpdate()
    },
  }
}
