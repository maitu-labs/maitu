import { lazy, Suspense, useRef, useState } from 'react'
import { api } from '../../api'
import type { MyDayProposal, SimView } from '../../api/types'
import { simLiveApi } from '../../api/endpoints'
import { useToast } from '../../ui/Feedback'
import type { SourcedProposal } from '../portfolio/portfolioModel'
import { proposalLabel, proposalTodoText } from './todayModel'

const ProposalPreview = lazy(() => import('../../ProposalPreview').then((m) => ({ default: m.ProposalPreview })))

type Opened = { item: MyDayProposal; proposal: SourcedProposal; view?: SimView | null; matchDate?: string }

/**
 * v11-P2：等主人处理的调仓提案，一行，点了直接开预览（和持仓页“今日待办”同一个预览）。没有提案时什么都不渲染。
 * 不止一份时在预览里选要看哪一份，批准和忽略按正在看的那份的账户和提案号走，处理完关掉，不自动跳到下一份（免得连点批错）。
 * 预览开着时提案可能已从列表里消失（批准失败、作废），所以预览的状态放在这里，不跟着这一行走。
 */
export function ProposalTodo({ items, onChanged }: { items: MyDayProposal[]; onChanged: () => void }) {
  const [opened, setOpened] = useState<Opened | null>(null)
  const [loading, setLoading] = useState(false)
  const seq = useRef(0) // 只认最后一次选的那份
  const toast = useToast()
  const open = async (item: MyDayProposal) => {
    const n = ++seq.current
    setLoading(true)
    try {
      const proposal = (await api.simProposals(item.accountId)).find((p) => p.id === item.id && p.status === 'pending')
      if (n !== seq.current) return
      if (!proposal) {
        toast.info('这份提案已经处理过或失效了')
        onChanged()
        return
      }
      setOpened({ item, proposal })
      // 名称、全账户占比和成交日随后补上，切换时不复用上一份的回放。
      const patch = (p: Partial<Opened>) => { if (n === seq.current) setOpened((o) => (o ? { ...o, ...p } : o)) }
      api.simAccount(item.accountId).then((v) => patch({ view: v.account.id === item.accountId ? v : null }), () => patch({ view: null }))
      simLiveApi.get(item.accountId).then((v) => patch({ matchDate: v.nextMatchDate }), () => {})
    } catch (e) {
      if (n === seq.current) toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      if (n === seq.current) setLoading(false)
    }
  }
  const close = () => { seq.current++; setLoading(false); setOpened(null) }
  const text = proposalTodoText(items)
  const choices = !opened || items.some((p) => p.id === opened.item.id) ? items : [opened.item, ...items]
  return <>
    {text && (
      <button type="button" className="proposal-todo" aria-haspopup="dialog" disabled={loading} title={text.title} onClick={() => void open(items[0])}>
        <b>{text.head}</b><span>{text.names}</span><em>{loading ? '正在打开…' : '预览 →'}</em>
      </button>
    )}
    {opened && <Suspense fallback={null}>
      <ProposalPreview account={{ id: opened.item.accountId, name: opened.item.accountName }} proposal={opened.proposal} view={opened.view} matchDate={opened.matchDate}
        loading={loading} onChanged={onChanged} onClose={close}
        switcher={choices.length > 1 ? (busy) => (
          <label className="flex min-w-0 items-center gap-2 text-xs text-[var(--ink-2)]">
            <span className="shrink-0">共 {choices.length} 份，正在看</span>
            <select className="sim-select min-w-0 flex-1" value={opened.item.id} disabled={busy}
              onChange={(e) => { const next = choices.find((p) => p.id === Number(e.target.value)); if (next) void open(next) }}>
              {choices.map((p) => <option key={p.id} value={p.id}>{proposalLabel(p, choices)} · {p.signalDate.slice(5)}</option>)}
            </select>
          </label>
        ) : undefined} />
    </Suspense>}
  </>
}
