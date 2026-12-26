import type { SimJournalSale, SimOrder } from '../../api/types'
import { signedPct } from '../../fmt'

export function SaleSummary({ order, name, sale, loading }: { order: SimOrder; name: string; sale?: SimJournalSale; loading: boolean }) {
  if (order.side !== 'sell' || order.status !== 'filled') return null
  if (!sale) return <div className="muted">{loading ? '正在核对这笔卖出…' : '暂时无法核对这笔卖出'}</div>
  const { pnl, holdDays, move } = sale
  const money = Math.abs(pnl).toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
  const points = move?.stock != null && move.bench != null ? (move.stock - move.bench) * 100 : null
  return (
    <div aria-label="本笔卖出复盘" className="grid gap-2 rounded-md border border-[var(--line)] p-3 whitespace-normal">
      <div className="muted">{name} {order.code} · <span className="inline-block">{order.fillDate} 卖出 {order.qty.toLocaleString('zh-CN')} {order.kind === 'fund' ? '份' : '股'}</span></div>
      <div title="净盈亏按平均成本分摊，含买卖费用。持有天数按股数加权。">
        <strong className={pnl > 0 ? 'up' : pnl < 0 ? 'down' : ''}>{pnl > 0 ? '本笔净赚' : pnl < 0 ? '本笔净亏' : '本笔净盈亏'} {money} 元</strong>
        {' · '}平均持有 {holdDays.toLocaleString('zh-CN', { maximumFractionDigits: 2 })} 个交易日
      </div>
      {!move ? <div className="muted">暂时无法核对卖后走势</div> : <>
        {move.days < 5 && <div className="muted">卖后已过 {move.days}/5 个交易日</div>}
        {move.note && <div className="muted">{move.note}</div>}
        {move.days === 5 && !move.note && points != null && (
          <div title="从成交日收盘到第 5 个交易日收盘，标的按本地除权乘数计算。只看走势，不代表可成交收益。">
            <div>卖后 5 日（至 {move.to}） {signedPct(move.stock, 2)}</div>
            <div>沪深300 {signedPct(move.bench, 2)} · {Math.abs(points) < 0.005 ? '基本持平' : `${points > 0 ? '跑赢' : '跑输'} ${Math.abs(points).toFixed(2)} 个百分点`}</div>
          </div>
        )}
      </>}
    </div>
  )
}
