import type { MinuteResp } from '../../api'
import type { TsDay } from '../../charts/TimeShareChart'
import { minuteLabel, minuteMap, type MeasuredRange } from '../../charts/minuteRange.ts'
import { beijingSeconds, engineCode, hasRealtime, type MinutePoint } from './liveModel.ts'
import { hasMinuteChart, type SecRef } from './watchModel.ts'

const id = (s: SecRef) => s.kind + ':' + engineCode(s.kind, s.code)
export function comparisonChoices(sec: SecRef, sources: SecRef[]) {
  const seen = new Set([id(sec)])
  return sources.filter(s => {
    if (!s.name || !hasRealtime(s.kind, s.code) || !hasMinuteChart(s.kind, s.code) || seen.has(id(s))) return false
    seen.add(id(s))
    return true
  })
}

export type ComparisonSnapshot = { data: MinuteResp; startedAt: number }
export type ComparisonPoint = { time: string; main: number | null; peer: number | null }
export type Comparison = {
  points: ComparisonPoint[]
  a: number
  b: number
  pct: number
  delta: number
  through: string
}

// 没有成交的槽可能是前收占位。不把前值填成一段水平线，也不让一个缺点把另一条线截断。
function traded(p?: MinutePoint) {
  return p && p.vol > 0 && Number.isFinite(p.vol) ? p.price : null
}

export function compareMinutes(day: TsDay, range: MeasuredRange, snapTime: string, target: SecRef, snapshot: ComparisonSnapshot):
  { error: string; result?: never } | { result: Comparison; error?: never } {
  const { data, startedAt } = snapshot
  const { a, b, date } = range
  if (data.kind !== target.kind || data.code !== engineCode(target.kind, target.code)) return { error: '对比证券不匹配' }
  if (data.date !== date || day.date !== date) return { error: '两边的交易日不同' }
  const snap = beijingSeconds(snapTime)
  if (range.preview || (snap != null && snap < b.t)) return { error: '主图终点分钟尚未收完' }
  const main = minuteMap(day)
  const peer = minuteMap(data)
  // 以发起请求的时刻封存可用范围。请求跨分返回，或之后移动端点，都不能把当时的半根变成收盘价。
  let last = -1
  for (const p of peer.values()) if (p.t <= startedAt && traded(p) != null) last = Math.max(last, p.i)
  if (last < 0) return { error: '对比暂无已收完的成交分钟' }
  const through = minuteLabel(date, last)
  if (last < b.i) return { error: '对比数据到 ' + through + '，请刷新或前移终点' }
  const from = traded(peer.get(a.i)), to = traded(peer.get(b.i))
  if (!from || !to || !traded(main.get(a.i)) || !traded(main.get(b.i))) return { error: '端点缺成交，无法对比' }
  const pct = (to / from - 1) * 100
  const points: ComparisonPoint[] = []
  for (let i = a.i; i <= b.i; i++) {
    const x = traded(main.get(i)), y = traded(peer.get(i))
    points.push({ time: minuteLabel(date, i), main: x == null ? null : (x / a.price - 1) * 100, peer: y == null ? null : (y / from - 1) * 100 })
  }
  return { result: { points, a: from, b: to, pct, delta: range.pct - pct, through } }
}

export function comparisonPath(values: (number | null)[], y: (v: number) => number) {
  return values.map((v, i) => v == null ? '' : (values[i - 1] == null ? 'M' : 'L') + i + ' ' + y(v)).join(' ')
}
