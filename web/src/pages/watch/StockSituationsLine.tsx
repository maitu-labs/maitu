// T2：看盘头部“异动原因”一行（装了专题数据插件且这只股票近 30 天上过涨停 / 跌停 / 炸板池或有异动原因时才出现）。
// 原因是第三方文本，只按纯文本渲染；署名文字来自接口。
import { useState } from 'react'
import { ChevronDown } from 'lucide-react'
import type { StockSituations } from '../../api/types'
import { stockSituationLines } from '../today/situationsModel'

export function StockSituationsLine({ data }: { data: StockSituations | null }) {
  const [open, setOpen] = useState(false)
  const lines = stockSituationLines(data)
  if (!data || lines.length === 0) return null
  const first = lines[0]
  const all = lines.map((l) => `${l.date} ${l.label}${l.text ? `：${l.text}` : ''}`)
  return (
    <div className="qtoday" data-ux-block="stock-situations">
      <div className="qtoday-line">
        <strong className="shrink-0">异动原因</strong>
        <span className="qtoday-badge">近 30 天 {lines.length} 条</span>
        <span className="qtoday-text" title={all.join('\n')}>
          <span className="mono">{first.date.slice(5)}</span> {first.label}{first.text ? `：${first.text}` : ''}
        </span>
        {lines.length > 1 && (
          <button type="button" className="qtoday-more" aria-expanded={open} onClick={() => setOpen((v) => !v)}>
            {open ? '收起' : '展开'}<ChevronDown className={`h-3.5 w-3.5 transition-transform ${open ? 'rotate-180' : ''}`} aria-hidden />
          </button>
        )}
      </div>
      {open && (
        <ul className="m-0 list-none space-y-1 px-3 pb-2 text-xs text-[var(--ink-2)]">
          {lines.map((l, i) => <li key={i}><span className="mono text-[var(--ink-3)]">{l.date.slice(5)}</span> {l.label}{l.text ? `：${l.text}` : ''}</li>)}
        </ul>
      )}
      <p className="m-0 px-3 pb-1.5 text-[11px] text-[var(--ink-3)]">{data.attribution}；原因来自第三方，只作参考。</p>
    </div>
  )
}
