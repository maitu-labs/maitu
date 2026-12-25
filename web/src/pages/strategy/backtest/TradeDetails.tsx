import { fmtNumber, signedPct } from '../../../fmt'
import { useMemo, useState } from 'react'
import { CandlestickChart, Download } from 'lucide-react'
import type { CustomTarget, CustomTrade } from '../../../api'

type Trade = CustomTrade & { code?: string }
type Filter = 'all' | 'profit' | 'loss' | 'open'
type Order = 'recent' | 'ret-desc' | 'ret-asc' | 'hold-desc' | 'hold-asc'
const filters: { value: Filter; label: string }[] = [
  { value: 'all', label: '全部' }, { value: 'profit', label: '盈利' }, { value: 'loss', label: '亏损' }, { value: 'open', label: '持仓中' },
]

function compareTrades(a: Trade, b: Trade, order: Order) {
  switch (order) {
    case 'ret-desc': return b.ret - a.ret
    case 'ret-asc': return a.ret - b.ret
    case 'hold-desc': return b.holdDays - a.holdDays
    case 'hold-asc': return a.holdDays - b.holdDays
    default: return b.sellDate.localeCompare(a.sellDate)
  }
}

function csvCell(value: string | number) {
  if (typeof value === 'number') return String(value)
  const text = /^\s*[=+@-]/.test(value) ? `'${value}` : value
  return `"${text.replaceAll('"', '""')}"`
}

function downloadTrades(rows: readonly Trade[], target: CustomTarget | undefined, filename: string) {
  const header = ['标的', '首次买入', '建仓均价', '分批', '买入原因', '清仓或估值日期', '清仓或估值价', '离场原因', '持有交易日', '收益率 (%)', '状态']
  const body = rows.map((tr) => [target ? `${target.code} ${target.name}` : `证券 ${tr.code ?? ''}`, tr.buyDate, tr.buyPrice, tr.tranches ?? 1,
    tr.buyWhy, tr.sellDate, tr.sellPrice, tr.sellWhy, tr.holdDays, Number(fmtNumber(tr.ret * 100,4)), tr.open ? '持仓中' : tr.crossSplit ? '已平仓（跨样本）' : '已平仓'])
  const url = URL.createObjectURL(new Blob(['\uFEFF', [header, ...body].map(row => row.map(csvCell).join(',')).join('\r\n')], { type: 'text/csv;charset=utf-8' }))
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  link.click()
  window.setTimeout(() => URL.revokeObjectURL(url), 1000)
}

export default function TradeDetails({ trades, target, filename }: { trades: readonly Trade[]; target?: CustomTarget; filename: string }) {
  const [filter, setFilter] = useState<Filter>('all')
  const [order, setOrder] = useState<Order>('recent')
  const rows = useMemo(() => trades.filter((tr) => {
    switch (filter) {
      case 'profit': return !tr.open && tr.ret > 0
      case 'loss': return !tr.open && tr.ret < 0
      case 'open': return tr.open
      default: return true
    }
  }).sort((a, b) => compareTrades(a, b, order)), [trades, filter, order])

  return <section className="panel min-w-0 overflow-hidden" aria-label="交易明细">
    <div className="panel-head flex-wrap gap-2 border-b border-[var(--line)]">
      <strong>逐轮交易明细</strong><span className="muted text-xs tabular-nums">{rows.length} / {trades.length} 轮</span>
      <div className="seg" role="group" aria-label="筛选交易">
        {filters.map(item => <button key={item.value} type="button" aria-pressed={filter === item.value} className={filter === item.value ? 'on' : ''} onClick={() => setFilter(item.value)}>{item.label}</button>)}
      </div>
      <div className="ml-auto flex flex-wrap items-center gap-2">
        <select aria-label="交易排序" value={order} onChange={(e) => setOrder(e.target.value as Order)}>
          <option value="recent">最近交易优先</option><option value="ret-desc">收益率从高到低</option><option value="ret-asc">收益率从低到高</option>
          <option value="hold-desc">持有天数从长到短</option><option value="hold-asc">持有天数从短到长</option>
        </select>
        <button type="button" className="btn" disabled={rows.length === 0} onClick={() => downloadTrades(rows, target, filename)}><Download className="h-3.5 w-3.5" />导出 CSV</button>
      </div>
    </div>
    {!rows.length ? <p className="empty">{trades.length ? '当前筛选没有匹配的交易。' : '所选回测区间没有交易。'}</p> :
      <div className="table-scroll max-h-96 overflow-y-auto">
        <table className="table static">
          <thead><tr>{!target && <th scope="col">标的</th>}<th scope="col">首次买入</th><th className="num" scope="col">建仓均价</th>
            <th className="num" scope="col">分批</th><th scope="col">买入原因</th><th scope="col">清仓或估值日期</th>
            <th className="num" scope="col">清仓或估值价</th><th scope="col">离场原因</th><th className="num" scope="col">持有</th>
            <th className="num" scope="col">本轮收益</th>{target && <th scope="col">看盘</th>}</tr></thead>
          <tbody>{rows.map((tr, i) => <tr key={`${tr.code ?? ''}:${tr.buyDate}:${tr.sellDate}:${i}`}>
            {!target && <td className="mono small nowrap">{tr.code}</td>}
            <td className="mono small nowrap">{tr.buyDate}</td><td className="num mono small">{fmtNumber(tr.buyPrice,2)}</td>
            <td className="num nowrap">{tr.tranches ?? 1} 批</td><td className="small">{tr.buyWhy}</td>
            <td className="mono small nowrap">{tr.sellDate}{tr.crossSplit && <span className="tag ml-1" title="样本内买入，按平仓日计入样本外">跨样本</span>}{tr.open && <span className="tag tag-cold ml-1">持仓中</span>}</td>
            <td className="num mono small">{fmtNumber(tr.sellPrice,2)}</td><td className="small">{tr.sellWhy}</td>
            <td className="num mono small nowrap">{tr.holdDays} 天</td><td className={`num mono small font-semibold ${tr.ret >= 0 ? 'up' : 'down'}`}>{signedPct(tr.ret, 2)}</td>
            {target && <td className="nowrap"><a className="btn btn-ghost" href={`#/quote?${new URLSearchParams({
              kind: target.kind, code: target.code, date: tr.buyDate, end: tr.sellDate, ...(tr.open ? { open: '1' } : {}),
            })}`}><CandlestickChart className="h-3.5 w-3.5" aria-hidden />定位 K 线</a></td>}
          </tr>)}</tbody>
        </table>
      </div>}
  </section>
}
