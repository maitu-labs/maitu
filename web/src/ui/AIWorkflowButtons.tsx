import { lazy, Suspense, useState, type ReactNode } from 'react'
import { ShieldAlert, Sparkles, Stethoscope } from 'lucide-react'
import { buyCodes, compactMetrics, documentText } from '../aiWorkflow'
import type { ResearchDocument } from '../ResearchReport'
import type { AIWorkflowRequest } from './AIWorkflowModal'

// P10-C2：各业务页的一键 AI 入口（按钮本身很轻，弹窗按需懒加载）。
const AIWorkflowModal = lazy(() => import('./AIWorkflowModal'))

/** 打开一键 AI 工作流弹窗（流式对话或排雷检查）；返回 [打开函数, 需要渲染的弹窗节点]。 */
export function useAIWorkflow(): [(request: AIWorkflowRequest) => void, ReactNode] {
  const [request, setRequest] = useState<AIWorkflowRequest | null>(null)
  const node = request ? <Suspense fallback={null}><AIWorkflowModal request={request} onClose={() => setRequest(null)} /></Suspense> : null
  return [setRequest, node]
}
const useWorkflow = useAIWorkflow

const BTN = 'btn inline-flex items-center gap-1'

/** 个股体检的对话版请求（会话落库，可在 AI 工作台继续追问）。v4 P9：A 股个股由服务端先组事实包、一次性交给模型。 */
export function stockDiagnoseRequest(code: string, name?: string, kind = 'stock'): AIWorkflowRequest {
  const label = [code, name].filter(Boolean).join(' ')
  return { mode: 'stream', title: `AI 深度体检 · ${label}`, path: '/api/ai/diagnose/stock', body: { code }, prompt: `请对 ${label} 做一次 AI 深度体检。`, noteTarget: `${kind === 'fund' ? 'fund' : 'stock'}:${code}` }
}

/** 模拟盘 / 组合页「AI 复盘医生」。 */
export function AIDiagnosePortfolioButton({ accountId, portfolioId, className = '' }: { accountId?: number; portfolioId?: number; className?: string }) {
  const [open, modal] = useWorkflow()
  if (!accountId && !portfolioId) return null
  const body = accountId ? { accountId } : { portfolioId }
  const label = accountId ? `模拟盘账户 #${accountId}` : `组合 #${portfolioId}`
  return <>
    <button type="button" className={`${BTN} ${className}`} title="分析收益归因、持仓集中度、近期交易与持仓股风险事件"
      onClick={() => open({ mode: 'stream', title: `AI 复盘医生 · ${label}`, path: '/api/ai/diagnose/portfolio', body, prompt: `请为${label}做一次 AI 复盘诊断。`, noteTarget: portfolioId ? `portfolio:${portfolioId}` : 'general' })}>
      <Stethoscope className="h-3.5 w-3.5" />AI 复盘医生
    </button>
    {modal}
  </>
}

const REVIEW_LABEL = { temperature: '温度计择时', custom: '自定义策略', multifactor: '多因子截面' } as const

/** 回测页「AI 挑刺评审」。 */
export function AIBacktestReviewButton({ kind, report, metrics, warnings, className = '' }: { kind: keyof typeof REVIEW_LABEL; report: ResearchDocument; metrics?: unknown; warnings?: string[]; className?: string }) {
  const [open, modal] = useWorkflow()
  return <>
    <button type="button" className={`${BTN} ${className}`} title="批判性检查过拟合、样本内外衰减、换手成本、集中度与前视风险"
      onClick={() => open({ mode: 'stream', title: `AI 挑刺评审 · ${REVIEW_LABEL[kind]}回测`, path: '/api/ai/review/backtest',
        body: { kind, summary: documentText(report), metrics: compactMetrics(metrics) ?? undefined, warnings: (warnings ?? []).slice(0, 30).map((w) => w.slice(0, 300)) },
        prompt: `请对这次${REVIEW_LABEL[kind]}回测做一次「过拟合挑刺」评审。`, noteTarget: 'general' })}>
      <Sparkles className="h-3.5 w-3.5" />AI 挑刺评审
    </button>
    {modal}
  </>
}

/** 调仓提案「排雷检查」（规则版无需 AI）。 */
export function AIScreenButton({ orders, className = '' }: { orders: { code: string; side: string }[] | null | undefined; className?: string }) {
  const [open, modal] = useWorkflow()
  const codes = buyCodes(orders)
  if (!codes.length) return null
  return <>
    <button type="button" className={`${BTN} ${className}`} title="排查待买入标的的 ST、负面新闻公告、减持、解禁与业绩预亏；只提示，不修改委托"
      onClick={() => open({ mode: 'screen', title: `调仓提案排雷检查 · ${codes.length} 个待买入标的`, codes })}>
      <ShieldAlert className="h-3.5 w-3.5" />排雷检查
    </button>
    {modal}
  </>
}
