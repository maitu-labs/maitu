// v7-W7（方案 5.2）：持仓成本线、告警线超出当前价格轴范围时，不把轴撑开（成本离现价很远时会把 K 线压扁），
// 改在主图的上沿或下沿画一个带箭头的小标签（“↑ 成本 120.00（−22.3%）”）。在范围内的线由 createPriceLine 画，这里不画。
// 标签贴主图左侧：右侧是价格轴与 K1 悬停的高低价标签，左侧不和它们重叠。只画，不接管鼠标，不改图表的坐标与悬停逻辑。
import type { IPrimitivePaneView, ISeriesPrimitive, SeriesAttachedParameter, Time } from 'lightweight-charts'

export type EdgeLevel = { price: number; text: string; color: string }
export type EdgePlacement = { edge: 'top' | 'bottom'; slot: number; text: string; color: string }
export type LevelEdges = ISeriesPrimitive<Time> & { set: (levels: EdgeLevel[]) => void }

const PILL_H = 18
const GAP = 3
const INSET = 6

/**
 * 哪些线要画成边缘标签、画在哪一边、第几格（同一边多个时从边往里排）。y 为 null（价格轴还没准备好）的不画。
 * 在 [0, height] 之内的线已经由价格线画出，返回里没有它。
 */
export function edgePlacements(levels: readonly { y: number | null; text: string; color: string }[], height: number): EdgePlacement[] {
  const out: EdgePlacement[] = []
  let top = 0, bottom = 0
  for (const l of levels) {
    if (l.y === null || !Number.isFinite(l.y) || !(height > 0)) continue
    if (l.y < 0) out.push({ edge: 'top', slot: top++, text: `↑ ${l.text}`, color: l.color })
    else if (l.y > height) out.push({ edge: 'bottom', slot: bottom++, text: `↓ ${l.text}`, color: l.color })
  }
  return out
}

/** textColor：标签字色（用面板底色：深色主题里底是浅灰、浅色主题里底是深灰，字都看得清）。 */
export function levelEdges(textColor: string): LevelEdges {
  let levels: EdgeLevel[] = []
  let attached: SeriesAttachedParameter<Time> | null = null
  let ys: (number | null)[] = []
  const recompute = () => { ys = attached ? levels.map((l) => attached!.series.priceToCoordinate(l.price)) : [] }

  const view: IPrimitivePaneView = {
    zOrder: () => 'top',
    renderer: () => ({
      draw(target) {
        if (!levels.length) return
        target.useMediaCoordinateSpace(({ context: ctx, mediaSize }) => {
          const placed = edgePlacements(levels.map((l, i) => ({ y: ys[i] ?? null, text: l.text, color: l.color })), mediaSize.height)
          if (!placed.length) return
          ctx.save()
          ctx.font = '11px sans-serif'
          ctx.textBaseline = 'middle'
          ctx.textAlign = 'left'
          for (const p of placed) {
            const w = Math.ceil(ctx.measureText(p.text).width) + 12
            const offset = INSET + p.slot * (PILL_H + GAP)
            const y = p.edge === 'top' ? offset : mediaSize.height - offset - PILL_H
            ctx.globalAlpha = 0.92
            ctx.fillStyle = p.color
            ctx.beginPath()
            ctx.roundRect(INSET, y, w, PILL_H, 4)
            ctx.fill()
            ctx.globalAlpha = 1
            ctx.fillStyle = textColor
            ctx.fillText(p.text, INSET + 6, y + PILL_H / 2 + 0.5)
          }
          ctx.restore()
        })
      },
    }),
  }

  return {
    attached(param) { attached = param; recompute() },
    detached() { attached = null },
    updateAllViews: recompute,
    paneViews: () => (levels.length ? [view] : []),
    set(next) {
      levels = next
      recompute()
      attached?.requestUpdate()
    },
  }
}
