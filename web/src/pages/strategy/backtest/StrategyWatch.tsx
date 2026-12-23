import { useState } from 'react'
import { api, type CustomStrategyItem } from '../../../api'
import { useToast } from '../../../ui/Feedback'
import StrategyRebalance from './StrategyRebalance'
import { ChannelHint } from '../../../ui/ChannelHint'

const directions = { buy: '买入／加仓', sell: '卖出／减仓', rebalance: '轮动调仓' }

export function strategySignalLabel(item: CustomStrategyItem) {
  return item.lastSignalDate && item.lastSignalSide ? `${item.lastSignalDate} ${directions[item.lastSignalSide]}` : ''
}

export default function StrategyWatch({ item, onChanged }: { item: CustomStrategyItem; onChanged: () => void }) {
  const [busy, setBusy] = useState(false)
  const toast = useToast()
  const signal = strategySignalLabel(item)
  const change = async (enabled: boolean) => {
    setBusy(true)
    try { await api.setStrategyWatch(item.id, enabled); onChanged() }
    catch (e) { toast.error(e instanceof Error ? e.message : String(e)) }
    finally { setBusy(false) }
  }
  return <div className="mt-3 grid gap-1.5 text-xs" aria-label="每日收盘监控">
    <label className="flex items-center gap-2"><input type="checkbox" checked={item.watchEnabled} disabled={busy} onChange={(event) => void change(event.target.checked)} />开启每日收盘监控</label>
    <ChannelHint feature="strategy" active={item.watchEnabled} scope={String(item.id)} />
    {signal && <div className="muted" title={item.lastSignalSummary}>{signal}{item.lastSignalSummary ? ` · ${item.lastSignalSummary}` : ''}</div>}
    {signal && <StrategyRebalance key={item.id} input={{ strategyId: item.id }} />}
  </div>
}
