// v7 K1：悬停信息框（同花顺式）：固定在图的左上或右上角（和鼠标分在两边），不挡鼠标，不接收指针事件。
// 页头大字一直是最新价；这里显示的是鼠标所在那一根，标题写明日期 / 时间，避免和最新价混淆。
import type { HoverRow as InfoRow } from './hoverBar'

export function HoverInfoBox({ side, leftInset, rightInset, title, rows, note, up, down }: {
  side: 'left' | 'right'
  /** 放左上角时离左边多远（分时图左边也有价格轴）。 */
  leftInset?: number
  /** 放右上角时离右边多远（让开价格轴）。 */
  rightInset?: number
  title: string
  rows: InfoRow[]
  note?: string
  up: string
  down: string
}) {
  const color = (tone?: InfoRow['tone']) => (tone === 'up' ? up : tone === 'down' ? down : undefined)
  return (
    <div className={`kline-hoverbox ${side === 'left' ? 'is-left' : 'is-right'}`} style={side === 'right' ? (rightInset !== undefined ? { right: rightInset } : undefined) : (leftInset !== undefined ? { left: leftInset } : undefined)} role="status" aria-live="off" data-testid="kline-hoverbox">
      <div className="kline-hoverbox-title">{title}</div>
      <dl>
        {rows.map((r) => (
          <div key={r.label}>
            <dt>{r.label}</dt>
            <dd style={{ color: color(r.tone) }}>{r.value}</dd>
          </div>
        ))}
      </dl>
      {note && <div className="kline-hoverbox-note">{note}</div>}
    </div>
  )
}
