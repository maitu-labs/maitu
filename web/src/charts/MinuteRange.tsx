import { useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import type { IChartApi, Logical } from 'lightweight-charts'
import { ChevronLeft, ChevronRight, X } from 'lucide-react'
import { SESSION_MINUTES } from '../pages/watch/liveModel'
import { measureMinutes, minuteLabel, pickMinute, type MeasuredRange, type MinuteSelection } from './minuteRange'
import type { TsDay, TsVolume } from './TimeShareChart'

export type RangeOptions = {
  synthetic?: boolean
  compare?: (range: MeasuredRange | null) => ReactNode
}

type Props = RangeOptions & {
  chart: IChartApi
  host: HTMLElement
  days: TsDay[]
  digits: number
  volume: TsVolume
  slotLabel?: (t: number) => string | null
  close: () => void
}

const signed = (x: number, digits: number) => (x > 0 ? '+' : '') + x.toFixed(digits)
const clamp = (i: number) => Math.max(0, Math.min(SESSION_MINUTES - 1, i))

export function MinuteRange({ chart, host, days, digits, volume, synthetic, compare, slotLabel, close }: Props) {
  const [selection, setSelection] = useState<MinuteSelection | null>(null)
  const [cursor, setCursor] = useState(days.at(-1)?.points[0]?.i ?? 0)
  const [warning, setWarning] = useState('')
  const [bounds, setBounds] = useState({ left: 0, width: 0, bottom: 0 })
  const plot = useRef<HTMLDivElement>(null)
  const date = selection?.date ?? days.at(-1)!.date
  const dayIndex = days.findIndex(d => d.date === date)
  const day = days[dayIndex]
  const scale = chart.timeScale()
  const active = selection?.active ?? 'a'
  const a = selection?.a ?? cursor, b = selection?.b
  const result = selection && day && measureMinutes(day, selection, Date.now() / 1000, slotLabel)
  const range = result?.range

  useLayoutEffect(() => {
    plot.current?.focus({ preventScroll: true })
    const resize = () => setBounds({ left: host.offsetLeft + chart.priceScale('left').width(), width: scale.width(), bottom: scale.height() })
    resize()
    scale.subscribeSizeChange(resize)
    return () => scale.unsubscribeSizeChange(resize)
  }, [chart, host, scale])

  function choose(d: string, i: number) {
    plot.current?.focus({ preventScroll: true })
    if (selection && selection.date !== d) { setWarning('仅支持同日区间，请重选'); return }
    setWarning('')
    setSelection(pickMinute(selection, d, i))
    setCursor(clamp(i + 1))
  }

  function move(delta: number) {
    setWarning('')
    if (!selection || (active === 'b' && b == null)) { setCursor(clamp(cursor + delta)); return }
    const next = clamp((selection[active] ?? cursor) + delta)
    if (b == null) setSelection({ ...selection, a: next })
    else setSelection(pickMinute(selection, date, next))
  }

  function key(e: KeyboardEvent) {
    if (e.altKey || e.ctrlKey || e.metaKey) return
    if (e.key === 'Escape') close()
    else if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') move(e.key === 'ArrowLeft' ? -1 : 1)
    else if (e.key === 'Enter' && e.target === plot.current) {
      if (!selection || (b == null && active === 'b')) choose(date, cursor)
      else setSelection({ ...selection, active: active === 'a' ? 'b' : 'a' })
    } else return
    e.preventDefault()
    e.stopPropagation()
  }

  // 画线和选点共用图表实际绘出的槽中心。五日图一像素可能跨好几分钟，不能先把横坐标取整。
  const center = (i: number) => scale.logicalToCoordinate(i as Logical) ?? 0
  const x = (i: number) => center(dayIndex * SESSION_MINUTES + i)
  const info = warning || (!day ? '日期已变化，请重选' : result?.error || '点图选起点，或用方向键移动、按回车确认')
  const time = (side: 'a' | 'b', i: number) => (
    <button type="button" aria-pressed={side === active} disabled={!selection}
      onClick={() => { if (selection) setSelection({ ...selection, active: side }); plot.current?.focus() }}>
      {side.toUpperCase()} {minuteLabel(date, i)}
    </button>
  )
  return (
    <div className="w-range" role="group" aria-label="量区间" onKeyDown={key}>
      <div className="w-range-tools">
        <span>{date.slice(5)}{synthetic && date === days.at(-1)?.date && ' 合成'}</span>
        {time('a', a)}
        {selection && time('b', b ?? cursor)}
        <button type="button" aria-label="前一分钟" onClick={() => move(-1)}><ChevronLeft size={16} /></button>
        <button type="button" aria-label="后一分钟" onClick={() => move(1)}><ChevronRight size={16} /></button>
        <button type="button" onClick={() => { setSelection(null); setWarning(''); plot.current?.focus() }}>重选</button>
        <button type="button" aria-label="退出量区间" title="退出量区间 (Esc)" onClick={close}><X size={16} /></button>
      </div>
      <div className="w-range-result" aria-live="polite">
        {!range || warning ? info : <>
          <span>{range.preview && '预览 '}{range.a.price.toFixed(digits)} → {range.b.price.toFixed(digits)}</span>
          <b className={range.change > 0 ? 'up' : range.change < 0 ? 'down' : ''}>{signed(range.change, digits)} {signed(range.pct, 2)}%</b>
          <span>{range.b.i - range.a.i} 分钟</span>
          <span title="起点之后至终点（含）的成交合计">{range.volume == null ? volume.label + '缺失' :
            (range.volume * volume.scale).toLocaleString('zh-CN', { maximumFractionDigits: 4 }) + ' ' + volume.unit}</span>
        </>}
      </div>
      {b != null && compare?.(warning ? null : range ?? null)}
      {createPortal(
        <div ref={plot} tabIndex={0} role="group" aria-label="点击分时图选择起点和终点" className="w-range-plot"
          style={bounds} onClick={e => {
            const last = days.length * SESSION_MINUTES - 1
            const span = center(last) - center(0)
            if (span <= 0) return
            const offset = e.clientX - e.currentTarget.getBoundingClientRect().left - center(0)
            const i = Math.max(0, Math.min(last, Math.round(offset * last / span)))
            choose(days[Math.floor(i / SESSION_MINUTES)].date, i % SESSION_MINUTES)
          }}>
          {day && b != null && <i style={{ left: x(a), width: x(b) - x(a) }} />}
          {day && <b style={{ left: x(a) }} data-active={active === 'a'} />}
          {day && selection && <b style={{ left: x(b ?? cursor) }} data-active={active === 'b'} />}
        </div>, host.parentElement!)}
    </div>
  )
}
