import type { MultiFactorRebalance } from '../../../api'
import { pct } from '../../../fmt'
import DataTable, { type DataColumn } from '../../../ui/DataTable'

// blockedText 汇总一次调仓中停牌与涨跌停导致的未成交标的。
function blockedText(r: MultiFactorRebalance) {
  const parts = [
    r.blockedBuys.length ? `停牌买不进 ${r.blockedBuys.join('、')}` : '',
    r.blockedSells.length ? `停牌卖不出 ${r.blockedSells.join('、')}` : '',
    r.limitBuys?.length ? `涨停买不进 ${r.limitBuys.join('、')}` : '',
    r.limitSells?.length ? `跌停卖不出 ${r.limitSells.join('、')}` : '',
  ].filter(Boolean)
  return parts.length ? parts.join('；') : '—'
}

type Props = {
  rows: MultiFactorRebalance[]
  preset: boolean
  open: string
  onOpen: (decision: string) => void
}

export function RebalanceTable({ rows, preset, open, onOpen }: Props) {
  const columns: DataColumn<MultiFactorRebalance>[] = [
    { key: 'decision', label: '决策日', className: 'mono nowrap', render: r => r.decision, alwaysVisible: true },
    { key: 'exec', label: '成交日', className: 'mono nowrap', render: r => r.exec },
    { key: 'universe', label: '候选', className: 'num', render: r => r.universe },
    { key: 'turnover', label: '单边换手', className: 'num', render: r => pct(r.turnover) },
    { key: 'cost', label: '成本', className: 'num', render: r => pct(r.cost, 2) },
    { key: 'blocked', label: '未成交', className: 'text-xs', render: blockedText },
    { key: 'picks', label: '入选', alwaysVisible: true, className: 'text-xs', render: r => (
      <button type="button" className="btn btn-ghost" aria-expanded={open === r.decision}
        onClick={() => onOpen(open === r.decision ? '' : r.decision)}>
        {r.picks.length} 只{r.neutral?.length ? `（无数据因子：${r.neutral.join('、')}）` : ''}
      </button>
    ) },
  ]
  return <div className="mf-rebalances">
    <DataTable rows={[...rows].reverse()} columns={columns.map(c => ({ ...c, sortable: false }))}
      rowKey={r => r.decision} storageKey="mf-rebalances" expanded={open ? {
        key: open,
        render: r => <div className="mf-picks text-xs">
          <strong>决策日 {r.decision} · 成交日 {r.exec}</strong>
          <ul className="m-0 mt-1 grid list-none gap-1 p-0">
            {r.picks.map((p, i) => <li key={p.code}>
              <a href={`#/quote/stock/${p.code}`}>{p.name} <span className="mono">{p.code}</span></a>
              {' · '}{preset ? `第 ${i + 1} 名` : `得分 ${p.score.toFixed(1)}`} · {p.industry || '未分类'} · {pct(p.weight)}
            </li>)}
          </ul>
        </div>,
      } : undefined} />
  </div>
}
