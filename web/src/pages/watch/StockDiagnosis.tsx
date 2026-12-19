// v4 P9：个股 AI 诊断（方案 7.3、8.4）。看盘头部“个股诊断”按钮打开右侧抽屉里的结构化卡片：一句话结论 + 估值位置、财报与分红、
// 资金与筹码、K 线与结构、近期事件、风险 6 节，每节注明数据日期；数字带 [F#] 引用，悬停看原值与来源。
// 服务端先组好个股事实包一次性交给模型；同一数据日缓存，再次打开直接读缓存（前端走 P1 共享查询缓存）；右上角“重新生成”计入当日额度。
// 没配模型时是规则版（估值分位、财报增速、事件列表，不写结论句）。“在对话中追问”打开对话版体检（同一份事实包）。
import { useState } from 'react'
import { ChevronDown, MessagesSquare, RotateCw, Stethoscope } from 'lucide-react'
import { api } from '../../api'
import type { AIInsight } from '../../api/types'
import { queryCache, useQuery } from '../../hooks/useQuery'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { Basis, CitedText } from '../../ui/AIInsight'
import { factMap, fallbackNote, insightBadge, shouldPoll } from '../../ui/aiInsightModel'
import { stockDiagnoseRequest, useAIWorkflow } from '../../ui/AIWorkflowButtons'
import { ErrorState } from '../../ui/StateViews'
import { diagSections } from './stockAIModel'
import { RiskMapCard } from './RiskMapCard'
import { SideDrawer } from './SideDrawer'

/** 纯展示（单测直接渲染）。 */
export function StockDiagnosisView({ insight, error, busy = false, basisOpen = false, onToggleBasis, onRegenerate, onRetry, onFollowUp, now }: {
  insight: AIInsight | null
  error?: unknown
  busy?: boolean
  basisOpen?: boolean
  onToggleBasis?: () => void
  onRegenerate?: () => void
  onRetry?: () => void
  onFollowUp?: () => void
  now?: Date
}) {
  if (error && !insight) return <ErrorState error={error} title="诊断加载失败" onRetry={onRetry} />
  if (!insight) {
    return (
      <div className="space-y-2" aria-busy="true">
        <p className="text-xs text-[var(--ink-3)]" role="status">正在整理估值、财报、资金与事件…</p>
        {[0, 1, 2].map((i) => <div key={i} className="h-14 animate-pulse rounded-lg bg-[var(--panel-2)]" />)}
      </div>
    )
  }
  if (insight.empty) return <p className="text-[13px] text-[var(--ink-3)]" role="status">{insight.reason || '数据还在准备中'}</p>
  const facts = factMap(insight.facts)
  const { sections, extra } = diagSections(insight)
  const note = fallbackNote(insight)
  return (
    <div className="sdiag" data-ux-block="stock-diag">
      <div className="sdiag-meta">
        <span className={`qtoday-badge ${insight.mode === 'ai' ? 'ai' : ''}`} data-insight-mode={insight.mode}>{insightBadge(insight, now)}</span>
        {insight.pending && <span role="status">AI 诊断生成中（约半分钟），先显示规则摘要…</span>}
        {insight.asOf && <span>数据截至 {insight.asOf}</span>}
        <span className="ml-auto flex items-center gap-1.5">
          {insight.configured && onFollowUp && (
            <button type="button" className="btn btn-ghost h-7 gap-1 px-2 text-xs" onClick={onFollowUp} title="在 AI 对话里打开同一份事实包，可以继续追问（计入对话额度）">
              <MessagesSquare className="h-3.5 w-3.5" aria-hidden />在对话中追问
            </button>
          )}
          {insight.configured && (
            <button type="button" className="btn btn-ghost h-7 gap-1 px-2 text-xs" disabled={busy || insight.pending} onClick={onRegenerate} title="重新生成会计入当日 AI 额度">
              <RotateCw className={`h-3.5 w-3.5 ${busy ? 'animate-spin' : ''}`} aria-hidden />重新生成
            </button>
          )}
        </span>
      </div>
      <p className="sdiag-head"><span className="k">结论</span><span><CitedText text={insight.headline} facts={facts} /></span></p>
      <div className="sdiag-grid">
        {sections.map((s) => (
          <section key={s.title} className="sdiag-sec" aria-label={s.title}>
            <h4>{s.title}<span className="d">{s.asOf ? `数据日期 ${s.asOf}` : '暂无数据日期'}</span></h4>
            {s.text ? <p><CitedText text={s.text} facts={facts} /></p> : <p className="text-[var(--ink-3)]">这一节没有写出来（数据不足或被核对器删掉），可展开“依据”看原始数据。</p>}
          </section>
        ))}
      </div>
      {extra.length > 0 && (
        <ul className="sdiag-extra">{extra.map((p, i) => <li key={i}><CitedText text={p} facts={facts} /></li>)}</ul>
      )}
      {insight.factsChanged && <p className="sdiag-note">诊断里的数字截至生成时；之后数据有更新，点“重新生成”可按最新数据再写一次。</p>}
      <footer className="sdiag-foot">
        {note && <span>{note}</span>}
        {error != null && <span className="text-[var(--bad)]" role="alert">重新生成失败：{error instanceof Error ? error.message : String(error)}</span>}
        {!insight.configured && <a href="#/system/settings?tab=ai" className="text-[var(--accent)] underline-offset-2 hover:underline">配置 AI 后可得到一句话判断与归纳 →</a>}
        <button type="button" className="btn btn-ghost ml-auto h-7 gap-1 px-2 text-xs" aria-expanded={basisOpen} onClick={onToggleBasis}>
          依据<ChevronDown className={`h-3.5 w-3.5 transition-transform ${basisOpen ? 'rotate-180' : ''}`} aria-hidden />
        </button>
      </footer>
      {basisOpen && <Basis insight={insight} />}
    </div>
  )
}

/** 诊断走 P1 的共享查询缓存：1 分钟内再次打开同一只股票直接用缓存（不发请求），后台生成中时 4 秒轮询。 */
function useStockDiagnosis(code: string) {
  const key = `ai-insight:stock_diag:${code}`
  const q = useQuery<AIInsight>(key, () => api.aiInsight('stock_diag', code), { staleMs: 60_000 })
  const insight = q.data ?? null
  const [busy, setBusy] = useState(false)
  const [regenError, setRegenError] = useState<unknown>(null)
  const [polls, setPolls] = useState(0)
  useVisibilityPoll(() => {
    setPolls((n) => n + 1)
    return q.refetch()
  }, shouldPoll(insight, polls, 25) ? 4000 : null)
  const regenerate = async () => {
    setBusy(true)
    try {
      await queryCache.fetch(key, () => api.regenerateAIInsight('stock_diag', code), { force: true })
      setRegenError(null)
      setPolls(0)
    } catch (err) {
      setRegenError(err)
    } finally {
      setBusy(false)
    }
  }
  return { insight, error: regenError ?? q.error, busy, load: q.refetch, regenerate }
}

function StockDiagnosisPanel({ code, onFollowUp }: { code: string; onFollowUp: () => void }) {
  const { insight, error, busy, load, regenerate } = useStockDiagnosis(code)
  const [basisOpen, setBasisOpen] = useState(false)
  return (
    <StockDiagnosisView insight={insight} error={error} busy={busy} basisOpen={basisOpen} onToggleBasis={() => setBasisOpen((v) => !v)}
      onRegenerate={() => void regenerate()} onRetry={() => void load()} onFollowUp={onFollowUp} />
  )
}

/**
 * 看盘头部“个股诊断”按钮：个股与场内基金同名、同形式，都是右侧抽屉（方案 6.2，评审 2.3）。
 * 按钮文字不写 AI：没配模型时打开的是规则摘要（v4 P18，复评 P2-11）。
 * 个股：结构化诊断卡（估值、财报、资金筹码、K 线结构、事件、风险）+ 风险地图；
 * 场内基金：服务端的诊断事实包只覆盖个股，抽屉里是风险地图和“AI 深度体检”（对话版，同一套只读工具）。
 */
export function StockDiagnosisButton({ code, name, kind = 'stock', className = '' }: { code: string; name: string; kind?: string; className?: string }) {
  const [open, setOpen] = useState(false)
  const [openWorkflow, workflow] = useAIWorkflow()
  const followUp = () => { setOpen(false); openWorkflow(stockDiagnoseRequest(code, name, kind)) }
  return (
    <>
      <button type="button" className={`btn inline-flex items-center gap-1 ${className}`} onClick={() => setOpen(true)} aria-haspopup="dialog"
        title={kind === 'stock' ? '估值位置、财报与分红、资金与筹码、K 线与结构、近期事件、风险，一张卡看全' : '风险地图与 AI 深度体检'}>
        <Stethoscope className="h-3.5 w-3.5" aria-hidden />个股诊断
      </button>
      {open && (
        <SideDrawer className="wdiag-drawer" title={`个股诊断 · ${[name, code].filter(Boolean).join(' ')}`} onClose={() => setOpen(false)}
          icon={<Stethoscope className="h-4 w-4 shrink-0 text-[var(--accent)]" aria-hidden />}>
          <div className="grid gap-3">
            {kind === 'stock'
              ? <StockDiagnosisPanel code={code} onFollowUp={followUp} />
              : (
                <div className="flex flex-wrap items-center gap-2">
                  <button type="button" className="btn btn-primary" onClick={followUp}>AI 深度体检</button>
                  <span className="muted text-xs">在对话里调用估值、资金流、公告等只读工具</span>
                </div>
              )}
            <RiskMapCard kind={kind} code={code} />
            <p className="m-0 text-xs text-[var(--ink-3)]">不构成投资建议</p>
          </div>
        </SideDrawer>
      )}
      {workflow}
    </>
  )
}
