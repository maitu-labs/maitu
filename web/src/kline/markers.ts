// K 线事件标记（成交、策略买卖、新闻、涨跌停异动）防挤：同一天同一方向合并成一个，
// 再按当前每根 K 线的像素宽度稀疏文字——最右边（最新）的标记优先写字，左边挨得太近的只留箭头。
// 截图巡检：日 K 最右端的“新闻 N / 涨停 / 异动”等叠成一团看不清。
import type { KlineMarker } from './kline'

/** 标记文字的大致像素宽（12px 字号：汉字约 12px，数字字母约 7px）。 */
export function markerTextWidth(text: string): number {
  let w = 0
  for (const ch of text) w += /[\u2e80-\uffff]/.test(ch) ? 12 : 7
  return w
}

/** 同一天同一方向的文字合并：去重后最多写两段，更多的用“…”。 */
function mergeText(texts: string[]): string {
  const uniq = [...new Set(texts.filter(Boolean))]
  return uniq.length > 2 ? `${uniq.slice(0, 2).join('·')}…` : uniq.join('·')
}

/**
 * 合并、稀疏后的标记（按日期升序）。barSpacing 是当前一根 K 线占的像素宽；
 * 同一方向上两段文字的中心距放不下（各自半宽之和 + 4px）时，左边那个只留箭头（text 为空），明细仍保留。
 * 不在 dates 里的标记丢掉（与原先一致）。
 */
export function declutterMarkers(markers: readonly KlineMarker[], dates: readonly string[], barSpacing: number): KlineMarker[] {
  const index = new Map(dates.map((d, i) => [d, i]))
  const groups = new Map<string, { idx: number; side: KlineMarker['side']; items: KlineMarker[] }>()
  for (const m of markers) {
    const idx = index.get(m.date)
    if (idx === undefined) continue
    const key = `${m.date}|${m.side}`
    const g = groups.get(key) ?? { idx, side: m.side, items: [] }
    g.items.push(m)
    groups.set(key, g)
  }
  const merged = [...groups.values()].map((g) => {
    const first = g.items[0]
    const details = g.items.map((m) => m.detail).filter((x): x is string => !!x)
    return {
      idx: g.idx,
      marker: {
        ...first,
        text: mergeText(g.items.map((m) => m.text)),
        detail: details.length ? details.join('\n') : first.detail,
      } as KlineMarker,
    }
  })
  const spacing = Number.isFinite(barSpacing) && barSpacing > 0 ? barSpacing : 6
  for (const side of ['buy', 'sell'] as const) {
    const list = merged.filter((x) => x.marker.side === side).sort((a, b) => b.idx - a.idx)
    let keptIdx = -1, keptW = 0
    for (const x of list) {
      const w = markerTextWidth(x.marker.text)
      if (keptIdx >= 0 && (keptIdx - x.idx) * spacing < (keptW + w) / 2 + 4) {
        x.marker = { ...x.marker, text: '' }
        continue
      }
      if (w > 0) { keptIdx = x.idx; keptW = w }
    }
  }
  return merged.sort((a, b) => a.idx - b.idx || (a.marker.side === b.marker.side ? 0 : a.marker.side === 'buy' ? -1 : 1)).map((x) => x.marker)
}
