import { useEffect, useRef, useState } from 'react'
import { X } from 'lucide-react'
import { api } from '../../api'
import type { TsDay } from '../../charts/TimeShareChart'
import type { MeasuredRange } from '../../charts/minuteRange'
import { engineCode } from './liveModel'
import { priceDigits, type SecRef } from './watchModel'
import { comparisonChoices, comparisonPath, compareMinutes, type Comparison, type ComparisonSnapshot } from './minuteCompare'

type Props = {
  sec: SecRef
  sources: SecRef[]
  day: TsDay
  range: MeasuredRange | null
  snapTime: string
  synthetic: boolean
}

function signed(n: number) { return (n >= 0.005 ? '+' : '') + (Math.abs(n) < 0.005 ? 0 : n).toFixed(2) }
function pct(n: number | null) { return n == null ? '缺' : signed(n) + '%' }

function Lines({ result, sec, target }: { result: Comparison; sec: SecRef; target: SecRef }) {
  const [hover, setHover] = useState<number | null>(null)
  const { points } = result
  const low = Math.min(0, ...points.flatMap(p => [p.main ?? 0, p.peer ?? 0]))
  const high = Math.max(0, ...points.flatMap(p => [p.main ?? 0, p.peer ?? 0]))
  const last = points.length - 1
  const y = (n: number) => high === low ? 32 : 59 - (n - low) / (high - low) * 54
  const point = hover == null ? null : points[hover]
  return (
    <div className="w-compare-lines">
      <div>{point ? <>{point.time}　{sec.name} {pct(point.main)}　{target.name} {pct(point.peer)}</>
        : <>相差 <b>{signed(result.delta)}</b> 个百分点（主图 − 对比）</>}</div>
      <svg role="img" aria-label="区间涨跌幅，以起点为零" viewBox={`0 0 ${last} 64`} preserveAspectRatio="none"
        onPointerMove={e => {
          const r = e.currentTarget.getBoundingClientRect()
          setHover(Math.max(0, Math.min(last, Math.round((e.clientX - r.left) * last / r.width))))
        }}
        onPointerLeave={() => setHover(null)}>
        <path d={`M0 ${y(0)} H${last}`} stroke="var(--line)" />
        <path d={comparisonPath(points.map(p => p.main), y)} stroke="var(--accent)" />
        <path d={comparisonPath(points.map(p => p.peer), y)} stroke="var(--avg-line)" strokeDasharray="5 3" />
        {point && <path d={`M${hover} 0 V64`} stroke="var(--ink-3)" />}
      </svg>
    </div>
  )
}

function row(s: SecRef, from: number, to: number, change: number, synthetic: boolean) {
  const digits = priceDigits(s.kind)
  return (
    <div className="w-compare-row">
      <span title={s.name}>{s.name}</span><span>{s.code}</span>
      <span>{synthetic && '合成 '}{from.toFixed(digits)} → {to.toFixed(digits)}</span>
      <b className={change > 0 ? 'up' : change < 0 ? 'down' : ''}>{pct(change)}</b>
    </div>
  )
}

export function MinuteCompare({ sec, sources, day, range, snapTime, synthetic }: Props) {
  const [selecting, setSelecting] = useState(false)
  const [query, setQuery] = useState('')
  const [target, setTarget] = useState<SecRef | null>(null)
  const [snapshot, setSnapshot] = useState<ComparisonSnapshot | null>(null)
  const [failed, setFailed] = useState(false)
  const request = useRef<AbortController | null>(null)
  useEffect(() => () => request.current?.abort(), [])

  // 只在选择证券或手动刷新时取一次。不跟随主图的推送、选区或鼠标重新取数。
  function load(s: SecRef) {
    request.current?.abort()
    const ctrl = new AbortController()
    request.current = ctrl
    setTarget(s)
    setSelecting(false)
    setFailed(false)
    setSnapshot(null)
    const startedAt = Date.now() / 1000
    api.securityMinute(s.kind, engineCode(s.kind, s.code), ctrl.signal).then(data => {
      if (!ctrl.signal.aborted) setSnapshot({ data, startedAt })
    }, () => { if (!ctrl.signal.aborted) setFailed(true) })
  }

  function close() {
    request.current?.abort()
    setTarget(null)
    setSnapshot(null)
    setSelecting(false)
  }

  if (!target && (!range || range.preview)) return null
  const choices = selecting ? comparisonChoices(sec, sources).filter(s =>
    (s.code + s.name).toLowerCase().includes(query.trim().toLowerCase())) : []
  const comparison = range && target && snapshot && compareMinutes(day, range, snapTime, target, snapshot)
  const result = comparison?.result
  return (
    <>
      <button type="button" className="w-compare-toggle" aria-expanded={selecting}
        onClick={() => { setQuery(''); setSelecting(!selecting) }}>{selecting ? '取消' : target ? '换对比' : '＋对比'}</button>
      {selecting ? (
        <div className="w-compare-picker" onKeyDown={e => {
          if (e.key === 'Escape') setSelecting(false)
          e.stopPropagation()
        }}>
          <input aria-label="筛选对比证券" placeholder="指数、已开标签和自选 · 名称或代码" value={query} onChange={e => setQuery(e.target.value)}
            onKeyDown={e => { if (e.key === 'Enter' && !e.nativeEvent.isComposing && choices[0]) load(choices[0]) }} />
          <div>{choices.map(s => <button type="button" key={s.kind + s.code} onClick={() => load(s)}>{s.name} {s.code}</button>)}
            {!choices.length && '没有匹配的分时证券'}</div>
        </div>
      ) : target && (
        <div className="w-compare">
          <div className="w-compare-numbers">
            <div className="w-compare-actions">
              <span>{result ? '对比数据到 ' + result.through : target.name + ' ' + target.code}</span>
              <button type="button" disabled={!snapshot && !failed} onClick={() => load(target)}>刷新</button>
              <button type="button" aria-label="关闭对比" onClick={close}><X size={15} /></button>
            </div>
            {result && range && snapshot ? <>
              {row(sec, range.a.price, range.b.price, range.pct, synthetic)}
              {row(target, result.a, result.b, result.pct, snapshot.data.synthetic)}
            </> : <span role="status">{failed ? '对比暂时取不到，请刷新' : !range ? '请选择有成交的区间' : comparison?.error || '正在取分时…'}</span>}
          </div>
          {result && <Lines key={range?.a.i + '-' + range?.b.i} result={result} sec={sec} target={target} />}
        </div>
      )}
    </>
  )
}
