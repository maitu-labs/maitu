import type { SimAttribution } from '../../api'
import { simQuoteHash } from '../../quoteTargets'
import { signedMoney } from '../../fmt'
import { SecName } from '../../ui/SecName'
import { attributionDifference } from './reviewRange'

export function ReviewTotals({ result, accountId, detailsRef }: { result: SimAttribution; accountId: number; detailsRef?: (node: HTMLDetailsElement | null) => void }) {
  const pnl = result.equity - result.baseEquity
  const difference = attributionDifference(result.items, pnl)
  return <>
    {difference !== 0 && <div className="px-4 py-1 text-xs text-[var(--warn)]" role="status">
      账户盈亏与逐票合计相差 {signedMoney(difference)} 元（账户减逐票）
    </div>}
    {result.items.length > 0 && <details ref={detailsRef} className="px-4 pb-3 text-sm">
      <summary className="cursor-pointer">逐票贡献（{result.items.length} 只）</summary>
      <ul className="m-0 max-h-72 list-none divide-y divide-[var(--line)] overflow-auto p-0">
        {[...result.items].sort((a, b) => (a.realized + a.unrealized) - (b.realized + b.unrealized)).map(row => (
          <li key={row.code} className="flex flex-wrap justify-between gap-1 py-2">
            <SecName code={row.code} name={row.name} kind={row.kind} href={simQuoteHash(row, accountId)} />
            <span className="mono">{signedMoney(row.realized + row.unrealized)} 元</span>
          </li>
        ))}
      </ul>
    </details>}
  </>
}
