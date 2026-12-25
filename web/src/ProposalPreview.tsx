import { useState } from 'react'
import { Scale } from 'lucide-react'
import { api } from './api'
import { matchDateText, planScopeInfo, proposalTitle, type SourcedProposal } from './pages/portfolio/portfolioModel'
import { AIScreenButton } from './ui/AIWorkflowButtons'
import { useToast } from './ui/Feedback'
import { Modal } from './ui/Modal'
import { RebalancePreview } from './ui/RebalancePreview'

/**
 * 一份调仓提案的预览和批准 / 忽略，持仓页“今日待办”和今日页共用。
 * 清单与范围来自已经生成的提案（plan_json 里的 protected / strategyName）；批准走原来的接口，照常经过核心风控。
 */
export function ProposalPreview({ accountId, proposal, names, matchDate, strategyNames, onChanged, onClose }: {
  accountId: number; proposal: SourcedProposal; names: Record<string, string>; matchDate?: string
  strategyNames?: Record<number, string>; onChanged: () => void; onClose: () => void
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const toast = useToast()
  const title = proposalTitle(proposal, strategyNames)
  const orders = proposal.plan.orders ?? []
  const info = planScopeInfo({ plan: proposal.plan })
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
      // 批准失败多半是提案已作废（策略或账户设置变了、过了期）：也刷新一次，作废的提案立刻离开待办，弹窗里仍显示原因。
      onChanged()
    }
  }
  return (
    <Modal title={`调仓提案 · ${title}`} description={`提案在收盘同步后生成；批准后照常经过核心风控，${matchDateText(matchDate) || '下一交易日'}按收盘价撮合`} icon={<Scale className="h-4 w-4" />} size="3xl" onClose={onClose}
      footer={<>
        <AIScreenButton orders={orders} />
        <button type="button" className="btn btn-ghost" disabled={busy} onClick={() => void resolve(false)}>忽略</button>
        <button type="button" className="btn btn-primary" disabled={busy || orders.length === 0} onClick={() => void resolve(true)}>{busy ? '提交中…' : '批准并提交模拟委托'}</button>
      </>}>
      <div className="grid gap-3">
        {!info.strategyName && <p className="muted m-0 text-xs">来自{title} · 信号日 {proposal.signalDate} · {orders.length} 笔</p>}
        {proposal.reason && <p className="muted m-0 whitespace-pre-line text-xs">{proposal.reason}</p>}
        {error && <div className="error" role="alert" data-ux-block="order-feedback">{error}</div>}
        <RebalancePreview orders={orders} info={info} names={names} prices={(proposal.plan as { prices?: Record<string, number> }).prices} note={proposal.plan.note} date={proposal.signalDate} busy={busy} />
      </div>
    </Modal>
  )
}
