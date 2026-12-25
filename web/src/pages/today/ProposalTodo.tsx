import { lazy, Suspense, useState } from 'react'
import { api } from '../../api'
import type { MyDayProposal } from '../../api/types'
import { simLiveApi } from '../../api/endpoints'
import { useToast } from '../../ui/Feedback'
import type { SourcedProposal } from '../portfolio/portfolioModel'
import { proposalTodoText } from './todayModel'

const ProposalPreview = lazy(() => import('../portfolio/ProposalPreview').then((m) => ({ default: m.ProposalPreview })))

type Opened = { accountId: number; proposal: SourcedProposal; names: Record<string, string>; matchDate?: string }

/**
 * v11-P2：等主人处理的调仓提案，一行，点了直接开预览（和持仓页“今日待办”同一个预览）。没有提案时什么都不渲染。
 * 预览开着时提案可能已从列表里消失（批准失败、作废），所以预览的状态放在这里，不跟着这一行走。
 */
export function ProposalTodo({ items, onChanged }: { items: MyDayProposal[]; onChanged: () => void }) {
  const [opened, setOpened] = useState<Opened | null>(null)
  const [loading, setLoading] = useState(false)
  const toast = useToast()
  const preview = async () => {
    const { id, accountId } = items[0]
    setLoading(true)
    try {
      const proposal = (await api.simProposals(accountId)).find((p) => p.id === id && p.status === 'pending')
      if (!proposal) {
        toast.info('这份提案已经处理过或失效了')
        onChanged()
        return
      }
      setOpened({ accountId, proposal, names: {} })
      // 证券名称和成交日随后补上，取不到时清单只写代码、成交日写“下一交易日”。
      const patch = (p: Partial<Opened>) => setOpened((o) => (o?.proposal.id === id ? { ...o, ...p } : o))
      api.simAccount(accountId).then((v) => patch({ names: v.names }), () => {})
      simLiveApi.get(accountId).then((v) => patch({ matchDate: v.nextMatchDate }), () => {})
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      setLoading(false)
    }
  }
  const text = proposalTodoText(items)
  return <>
    {text && (
      <button type="button" className="proposal-todo" data-ux-block="proposal-todo" aria-haspopup="dialog" disabled={loading} title={text.title} onClick={() => void preview()}>
        <b>{text.head}</b><span>{text.names}</span><em>{loading ? '正在打开…' : '预览 →'}</em>
      </button>
    )}
    {opened && <Suspense fallback={null}>
      <ProposalPreview {...opened} onChanged={onChanged} onClose={() => setOpened(null)} />
    </Suspense>}
  </>
}
