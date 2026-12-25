import { lazy, Suspense, useState } from 'react'
import type { StrategyItem, StrategyPendingInfo } from '../../api/types'
import { strategyVerdict } from '../../strategyVerdict'

const VerdictDialog = lazy(() => import('../strategy/library/VerdictDialog').then((m) => ({ default: m.VerdictDialog })))

/** v11-P2：仓位建议的依据一句话。结论和理由原样用 strategyVerdict，和策略库里这条策略的卡片一字不差；点开看逐条判断（含最大回撤、上线样本）。 */
export function AdviceVerdict({ item }: { item: StrategyItem & StrategyPendingInfo }) {
  const [open, setOpen] = useState(false)
  const verdict = strategyVerdict(item)
  return <>
    <button type="button" className="advice-verdict" data-ux-block="advice-verdict" data-verdict={verdict.level} aria-haspopup="dialog" title={`${item.name}：点开看怎么判断的`} onClick={() => setOpen(true)}>
      <b>{verdict.label}</b>{verdict.text}
    </button>
    {open && <Suspense fallback={null}><VerdictDialog name={item.name} verdict={verdict} onClose={() => setOpen(false)} /></Suspense>}
  </>
}
