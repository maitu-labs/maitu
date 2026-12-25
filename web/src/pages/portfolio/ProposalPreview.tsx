import { useState } from 'react'
import { api } from '../../api'
import { useToast } from '../../ui/Feedback'
import { proposalTitle, type SourcedProposal } from './portfolioModel'
import { ProposalDrawer } from './RebalanceDrawer'
import './portfolio.css'

/** 一份提案的预览和批准 / 忽略，持仓页“今日待办”和今日页“仓位建议”共用。批准走原来的接口，照常经过核心风控。 */
export function ProposalPreview({ accountId, proposal, names, matchDate, strategyNames, onChanged, onClose }: {
  accountId: number; proposal: SourcedProposal; names: Record<string, string>; matchDate?: string
  strategyNames?: Record<number, string>; onChanged: () => void; onClose: () => void
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const toast = useToast()
  const title = proposalTitle(proposal, strategyNames)
  const resolve = async (approve: boolean) => {
    setBusy(true); setError('')
    try {
      if (approve) {
        const result = await api.approveSimProposal(accountId, proposal.id)
        toast.success(`已提交 ${result.ids.length} 笔模拟委托`)
      } else {
        await api.dismissSimProposal(accountId, proposal.id)
        toast.info('已忽略调仓提案')
      }
      onClose()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
      // 批准失败多半是提案已作废（策略或账户设置变了、过了期）：也刷新一次，作废的提案立刻离开待办，抽屉里仍显示原因。
      onChanged()
    }
  }
  return <ProposalDrawer
    title={`调仓提案 · ${title}`}
    source={<>来自{title} · 信号日 {proposal.signalDate} · {proposal.plan.orders.length} 笔</>}
    proposal={proposal} names={names} matchDate={matchDate}
    busy={busy} error={error} onApprove={() => void resolve(true)} onDismiss={() => void resolve(false)} onClose={onClose} />
}
