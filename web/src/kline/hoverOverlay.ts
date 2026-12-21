// v7 K1：悬停某根 K 线时，在价格轴上标出这根的高低价（或折线的收盘价），并从这根画细虚线到价格轴。
// 只在悬停时有内容；离开图表时 set(null) 清掉。价格轴标签的上下错位交给 Lightweight Charts 自己的标签对齐（与最新价标签互相让开）。
import type { IPrimitivePaneView, ISeriesPrimitive, ISeriesPrimitiveAxisView, SeriesAttachedParameter, Time } from 'lightweight-charts'
import { nudgeLabel, type AxisMark } from './hoverBar'

export type HoverMarks = { x: number; marks: AxisMark[] }

export type HoverOverlay = ISeriesPrimitive<Time> & { set: (next: HoverMarks | null) => void }

export function hoverOverlay(opts: { color: string; text: string; format: (price: number) => string }): HoverOverlay {
  let state: HoverMarks | null = null
  let attached: SeriesAttachedParameter<Time> | null = null
  let ys: (number | null)[] = []

  const recompute = () => {
    ys = state && attached ? state.marks.map((m) => attached!.series.priceToCoordinate(m.price)) : []
  }

  const axisViews: ISeriesPrimitiveAxisView[] = [0, 1].map((k) => ({
    coordinate: () => ys[k] ?? -1000,
    text: () => (state?.marks[k] ? opts.format(state.marks[k].price) : ''),
    textColor: () => opts.text,
    backColor: () => opts.color,
    visible: () => !!state?.marks[k] && ys[k] != null,
    tickVisible: () => true,
  }))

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

export type AxisLabel = ISeriesPrimitive<Time> & { set: (next: { price: number; avoidY: number | null } | null) => void }

/**
 * 分时图悬停时在价格轴上标一个价位（均价）。十字线吸附在价格线上、它的价格标签总在最上层，
 * 均价离价格太近时按 nudgeLabel 贴着挪开，免得被盖住。
 */
export function axisLabel(opts: { color: string; text: string; format: (price: number) => string; gap?: number }): AxisLabel {
  let state: { price: number; avoidY: number | null } | null = null
  let attached: SeriesAttachedParameter<Time> | null = null
  let y: number | null = null
  const recompute = () => {
    const raw = state && attached ? attached.series.priceToCoordinate(state.price) : null
    const h = attached?.chart.panes()[0]?.getHeight() ?? 0
    const gap = opts.gap ?? 19
    y = raw === null || !state ? null : nudgeLabel(raw, state.avoidY, gap, gap / 2, Math.max(gap / 2, h - gap / 2))
  }
  const view: ISeriesPrimitiveAxisView = {
    coordinate: () => y ?? -1000,
    fixedCoordinate: () => y ?? undefined,
    text: () => (state ? opts.format(state.price) : ''),
    textColor: () => opts.text,
    backColor: () => opts.color,
    visible: () => !!state && y !== null,
    tickVisible: () => false,
  }
  return {
    attached(param) { attached = param; recompute() },
    detached() { attached = null },
    updateAllViews: recompute,
    priceAxisViews: () => [view],
    set(next) {
      state = next
      recompute()
      attached?.requestUpdate()
    },
  }
}
