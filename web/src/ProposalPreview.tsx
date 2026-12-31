import { useState, type ReactNode } from 'react'
import { Scale } from 'lucide-react'
import { api, type SimView } from './api'
import { proposalWeights } from './proposalWeights'
import { matchDateText, planScopeInfo, proposalCheckNote, proposalTitle, type SourcedProposal } from './pages/portfolio/portfolioModel'
import { AIScreenButton } from './ui/AIWorkflowButtons'
import { useToast } from './ui/Feedback'
import { Modal } from './ui/Modal'
import { RebalancePreview } from './ui/RebalancePreview'

/**
 * 一份调仓提案的预览和批准 / 忽略，持仓页“今日待办”和今日页共用。
 * 标题固定写明是哪个账户；批准和忽略按 account.id 和 proposal.id 走。清单与范围来自已经生成的提案（plan_json 里的 protected / strategyName）；批准走原来的接口，照常经过核心风控。
 */
export function ProposalPreview({ account, proposal, view, matchDate, strategyNames, loading = false, switcher, onChanged, onClose }: {
  account: { id: number; name: string }; proposal: SourcedProposal; view?: SimView | null; matchDate?: string
  strategyNames?: Record<number, string>
  /** 正在换到另一份：换好之前不能批准或忽略。 */
  loading?: boolean
  /** 不止一份提案时选看哪一份；busy 时正在提交，不能换。 */
  switcher?: (busy: boolean) => ReactNode
  onChanged: () => void; onClose: () => void
}) {
  const [busy, setBusy] = useState(false)
  const [failed, setFailed] = useState<{ id: number; text: string } | null>(null)
  const error = failed?.id === proposal.id ? failed.text : ''
  const toast = useToast()
  const title = proposalTitle(proposal, strategyNames)
  const orders = proposal.plan.orders ?? []
  const info = planScopeInfo({ plan: proposal.plan })
  const checkNote = proposal.reason?.includes('体检') ? '' : proposalCheckNote(proposal.checkStatus)
  const resolve = async (approve: boolean) => {
    setBusy(true); setFailed(null)
    try {
      if (approve) {
        const result = await api.approveSimProposal(account.id, proposal.id)
        toast.success(`${account.name}：已提交 ${result.ids.length} 笔模拟委托`)
      } else {
        await api.dismissSimProposal(account.id, proposal.id)
        toast.info(`${account.name}：已忽略调仓提案`)
      }
      onClose()
    } catch (e) {
      setFailed({ id: proposal.id, text: e instanceof Error ? e.message : String(e) })
    } finally {
      setBusy(false)
      // 批准失败多半是提案已作废（策略或账户设置变了、过了期）：也刷新一次，作废的提案立刻离开待办，弹窗里仍显示原因。
      onChanged()
    }
  }
  return (
    <Modal title={`${account.name} #${account.id} 的调仓提案 · ${title}`} description={`提案在收盘同步后生成；批准后照常经过核心风控，${matchDateText(matchDate) || '下一交易日'}按收盘价撮合`} icon={<Scale className="h-4 w-4" />} size="3xl" onClose={onClose}
      footer={<>
        <AIScreenButton orders={orders} />
        <button type="button" className="btn btn-ghost" disabled={busy || loading} onClick={() => void resolve(false)}>忽略</button>
        <button type="button" className="btn btn-primary" disabled={busy || loading || orders.length === 0} onClick={() => void resolve(true)}>{busy ? '提交中…' : '批准并提交模拟委托'}</button>
      </>}>
      <div className="grid gap-3">
        {switcher?.(busy)}
        {!info.strategyName && <p className="muted m-0 text-xs">来自{title} · 信号日 {proposal.signalDate} · {orders.length} 笔</p>}
        {proposal.reason && <p className="muted m-0 whitespace-pre-line text-xs">{proposal.reason}</p>}
        {checkNote && <p className="m-0 text-xs text-[var(--warn)]">{checkNote}</p>}
        {error && <div className="error" role="alert" data-ux-block="order-feedback">{error}</div>}
        {view === null && <p className="muted m-0 text-xs">账户回放读取失败，暂时算不出全账户占比。</p>}
        <RebalancePreview orders={orders} info={info} names={view?.names} prices={proposal.plan.prices} note={proposal.plan.note} date={proposal.signalDate} busy={busy}
          weights={!loading && view?.account.id === account.id ? proposalWeights(proposal, view) : null} />
      </div>
    </Modal>
  )
}
