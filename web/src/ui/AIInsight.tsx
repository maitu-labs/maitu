import { useCallback, useEffect, useRef, useState } from 'react'
import { RotateCw, Sparkles } from 'lucide-react'
import { api } from '../api'
import type { AIInsight, AIInsightFact } from '../api/types'
import { useVisibilityPoll } from '../hooks/useVisibilityPoll'
import { ErrorState } from './StateViews'
import { HelpTip } from './HelpTip'
import { EvidenceBasis, EvidenceInline, EvidenceToggle } from './EvidenceText'
import { factMap, fallbackNote, insightBadge, shouldPoll, shouldReloadEmpty, insightTitle } from './aiInsightModel'

// v4 P2：统一的 AI 解读卡（方案 8.3）。结论 + 要点；v5 起 [F#] 引用走 EvidenceText：前面的数字加淡虚线，悬停或聚焦显示原值、日期与来源，不再显示角标；
// “规则摘要 / AI 解读 · 模型 · 生成于 14:32”；“依据”展开整份事实包；“重新生成”（计入当日额度）；没配模型时给“去配置”。
// 外部文本与模型输出一律按纯文本或安全行内 Markdown 渲染，不使用 dangerouslySetInnerHTML。

/**
 * 带 [F#] 引用的一段文字（v5 起走 EvidenceText：数字淡虚线 + 悬停出处，正文不再显示 F 角标）。
 * 保留旧的导出名与参数，今日页、看盘页等直接引用它的页面不用改就会去掉角标。
 */
export function CitedText({ text, facts }: { text: string; facts: Map<string, AIInsightFact> }) {
  return <EvidenceInline text={text} facts={facts} />
}

/** “依据”展开后的证据表（v5 起由 EvidenceText 的 EvidenceBasis 渲染，保留旧导出名）。 */
export function Basis({ insight }: { insight: AIInsight }) {
  return <EvidenceBasis facts={insight.facts} cites={insight.cites} notes={insight.notes} external={insight.external} mode={insight.mode} removed={insight.removed} />
}

export type AIInsightViewProps = {
  title: string
  /** 没配模型（规则摘要）时的标题；标题里写了“AI”的卡片要给（复评 P2-11）。 */
  ruleTitle?: string
  insight: AIInsight | null
  error?: unknown
  busy?: boolean
  basisOpen?: boolean
  onToggleBasis?: () => void
  onRegenerate?: () => void
  onRetry?: () => void
  /** 外层样式；默认独立面板，嵌在其他面板里时传浅底卡片样式。 */
  className?: string
  now?: Date
}

/** 纯展示（单测直接渲染）。 */
export function AIInsightView({ title: aiTitle, ruleTitle, insight, error, busy = false, basisOpen = false, onToggleBasis, onRegenerate, onRetry, now, className = 'panel p-4' }: AIInsightViewProps) {
  const facts = factMap(insight?.facts ?? [])
  const note = insight ? fallbackNote(insight) : ''
  const title = insightTitle(aiTitle, ruleTitle, insight)
  return (
    <section className={className} data-ux-block="ai-insight" aria-busy={!insight && !error} aria-label={title}>
      <header className="mb-2 flex flex-wrap items-center gap-x-2 gap-y-1">
        <Sparkles className="h-4 w-4 shrink-0 text-[var(--accent)]" aria-hidden />
        <h3 className="text-[13px] font-semibold text-[var(--ink)]">{title}</h3>
        <HelpTip helpKey="ai-insight" label={title} />
        {insight && !insight.empty && (
          <span data-insight-mode={insight.mode}
            className={`rounded-full px-2 py-0.5 text-[11px] ${insight.mode === 'ai' ? 'bg-[var(--accent-soft)] text-[var(--accent)]' : 'bg-[var(--panel-2)] text-[var(--ink-3)]'}`}>
            {insightBadge(insight, now)}
          </span>
        )}
        {insight?.pending && <span className="text-[11px] text-[var(--ink-3)]" role="status">AI 解读生成中…</span>}
      </header>

      {error && !insight ? (
        <ErrorState error={error} title="解读加载失败" onRetry={onRetry} />
      ) : !insight ? (
        <div className="space-y-2" aria-hidden>
          <div className="h-4 w-4/5 animate-pulse rounded bg-[var(--panel-2)]" />
          <div className="h-3 w-3/5 animate-pulse rounded bg-[var(--panel-2)]" />
          <div className="h-3 w-2/3 animate-pulse rounded bg-[var(--panel-2)]" />
        </div>
      ) : insight.empty ? (
        <p className="text-[13px] text-[var(--ink-3)]" role="status">{insight.reason || '数据还在准备中'}</p>
      ) : (
        <>
          <p className="text-[14px] leading-relaxed font-medium text-[var(--ink)]"><CitedText text={insight.headline} facts={facts} /></p>
          {insight.points.length > 0 && (
            <ul className="mt-1.5 list-disc space-y-1 pl-5 text-[13px] leading-relaxed text-[var(--ink-2)]">
              {insight.points.map((p, i) => <li key={i}><CitedText text={p} facts={facts} /></li>)}
            </ul>
          )}
          {insight.factsChanged && (
            <p className="mt-1.5 text-[11px] text-[var(--ink-3)]">这段解读里的数字截至生成时，行情之后有变化；点“重新生成”可按最新数据再写一次。</p>
          )}
          <footer className="mt-3 flex flex-wrap items-center gap-x-3 gap-y-1.5 text-xs text-[var(--ink-3)]">
            {note && <span>{note}</span>}
            {error != null && <span className="text-[var(--bad)]" role="alert">重新生成失败：{error instanceof Error ? error.message : String(error)}</span>}
            {!insight.configured && (
              <a href="#/system/settings?tab=ai" className="text-[var(--accent)] underline-offset-2 hover:underline">配置 AI 后可得到更完整的解读 →</a>
            )}
            <span className="ml-auto flex items-center gap-1.5">
              <EvidenceToggle open={basisOpen} onToggle={onToggleBasis} />
              {insight.configured && (
                <button type="button" className="btn btn-ghost h-7 gap-1 px-2 text-xs" disabled={busy || insight.pending} onClick={onRegenerate} title="重新生成会计入当日 AI 额度">
                  <RotateCw className={`h-3.5 w-3.5 ${busy ? 'animate-spin' : ''}`} aria-hidden />重新生成
                </button>
              )}
            </span>
          </footer>
          {basisOpen && <Basis insight={insight} />}
        </>
      )}
    </section>
  )
}

/**
 * 带数据加载的解读卡：GET 读缓存（没有就先给规则摘要，后台生成时自动轮询）；“重新生成”走 POST。
 * dataKey：页面数据的标识，见 shouldReloadEmpty。
 */
export function AIInsightCard({ kind, subject, title, ruleTitle, className, dataKey = '' }: { kind: string; subject: string; title: string; ruleTitle?: string; className?: string; dataKey?: string }) {
  const [insight, setInsight] = useState<AIInsight | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const [basisOpen, setBasisOpen] = useState(false)
  const [polls, setPolls] = useState(0)
  const seq = useRef(0)
  const loadedKey = useRef('')
  const latestKey = useRef(dataKey)
  useEffect(() => { latestKey.current = dataKey })

  const load = useCallback(async () => {
    const my = ++seq.current
    loadedKey.current = latestKey.current
    try {
      const data = await api.aiInsight(kind, subject)
      if (my === seq.current) { setInsight(data); setError(null) }
    } catch (err) {
      if (my === seq.current) setError(err)
    }
  }, [kind, subject])

  useEffect(() => {
    setInsight(null)
    setPolls(0)
    void load()
  }, [load])

  useEffect(() => { if (shouldReloadEmpty(insight, loadedKey.current, dataKey)) void load() }, [insight, dataKey, load])

  useVisibilityPoll(() => {
    setPolls((n) => n + 1)
    return load()
  }, shouldPoll(insight, polls) ? 4000 : null)

  const regenerate = async () => {
    setBusy(true)
    const my = ++seq.current
    try {
      const data = await api.regenerateAIInsight(kind, subject)
      if (my === seq.current) { setInsight(data); setError(null) }
    } catch (err) {
      if (my === seq.current) setError(err)
    } finally {
      setBusy(false)
    }
  }

  return (
    <AIInsightView title={title} ruleTitle={ruleTitle} insight={insight} error={error} busy={busy} basisOpen={basisOpen} className={className}
      onToggleBasis={() => setBasisOpen((v) => !v)} onRegenerate={() => void regenerate()} onRetry={() => void load()} />
  )
}

export default AIInsightCard
