// 风险地图卡（个股诊断弹窗与“K 线读盘”页签共用）：结论（可买 / 观望 / 放弃），价位与仓位表，涨跌停提示，
// 再加缺的条件、理由、顾虑、失效条件、可能失败、下一步。价位与仓位由服务端规则计算；文字部分配了 AI 时由模型写，
// 模型只能在规则结论基础上降级。评分没通过回测前不出“可买”，卡上写明“评分尚未经回测验证，仅作描述”。
import { BellPlus } from 'lucide-react'
import { useState } from 'react'
import { api, type AIInsight, type SecurityReadbar } from '../../api'
import { queryCache, useQuery } from '../../hooks/useQuery'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { CitedText } from '../../ui/AIInsight'
import { HelpTip } from '../../ui/HelpTip'
import { factMap, fallbackNote, shouldPoll } from '../../ui/aiInsightModel'
import { decisionTone, decisionWord, limitWarnings, planModeText, planSections, riskFootText, riskRows, riskUnit, type RiskAlert } from './planModel'
import { usDigits } from './usWatchModel'
import { priceDigits } from './watchModel'

/** 纯展示（单测直接渲染）。 */
export function RiskMapView({ data, plan, kind, busy = false, onRegenerate, onAlert }: {
  data: SecurityReadbar | null
  plan: AIInsight | null
  kind: string
  busy?: boolean
  onRegenerate?: () => void
  onAlert?: (alert: RiskAlert) => void
}) {
  if (!data) return null
  const isUS = data.currency === 'USD'
  const digits = isUS ? usDigits(data.risk?.entry ?? 0) : priceDigits(kind)
  const unit = riskUnit(data.currency)
  const rows = riskRows(data.risk, digits, unit)
  if (!data.reading || rows.length === 0) {
    return (
      <section className="rmap" data-ux-block="risk-map" aria-label="风险地图">
        <h4 className="rmap-title">风险地图 <HelpTip helpKey="risk-map" label="风险地图" /></h4>
        <p className="muted">日线不足，算不出 ATR，暂时给不出止损与目标。</p>
      </section>
    )
  }
  const ready = plan && !plan.empty ? plan : null
  const word = decisionWord(ready?.headline) || data.plan.label
  const facts = factMap(ready?.facts ?? [])
  const { sections, extra } = planSections(ready?.points)
  const warns = limitWarnings(data.risk, digits)
  const note = ready ? fallbackNote(ready) : ''
  return (
    <section className="rmap" data-ux-block="risk-map" aria-label="风险地图">
      <div className="rmap-head">
        <h4 className="rmap-title">风险地图 · 只做多 <HelpTip helpKey="risk-map" label="风险地图" /></h4>
        <span className={`rmap-badge ${decisionTone(word)}`} data-decision={word}>{word}</span>
        {ready && <span className="qtoday-badge" data-insight-mode={ready.mode}>{planModeText(ready)}</span>}
        {ready?.configured && onRegenerate && (
          <button type="button" className="btn btn-ghost ml-auto h-7 px-2 text-xs" disabled={busy || ready.pending} onClick={onRegenerate} title="重新生成会计入当日 AI 额度">重新生成</button>
        )}
      </div>
      {data.scoreStatusText && <p className="rmap-status" role="note">{data.scoreStatusText}：结论最多是“观望”，价位与仓位照常算出，供你自己下单时参考。</p>}
      {ready && <p className="rmap-headline"><CitedText text={ready.headline} facts={facts} /></p>}
      {ready?.pending && <p className="muted" role="status">AI 版生成中，先显示规则版…</p>}
      <dl className="rmap-grid">
        {rows.map((r) => {
          const alert = isUS && data.tradable && !data.stale && onAlert && r.alert
          const label = `按${r.label}设价格告警`
          return <div key={r.label} title={r.hint}><dt>{r.label}</dt><dd className={r.tone ?? ''}>
            {alert && onAlert
              ? <button type="button" className="inline-flex cursor-pointer items-center gap-1 border-0 bg-transparent p-0 text-inherit hover:underline" title={label} aria-label={`${label} ${r.value}`} onClick={() => onAlert(alert)}>
                {r.value}<BellPlus size={14} aria-hidden />
              </button>
              : r.value}
          </dd></div>
        })}
      </dl>
      {warns.length > 0 && <ul className="rmap-warn">{warns.map((w) => <li key={w}>{w}</li>)}</ul>}
      {sections.filter((s) => s.title !== '价位' && s.title !== '涨跌停').map((s) => (
        <p key={s.title} className="rmap-sec"><span className="k">{s.title}</span><span><CitedText text={s.text} facts={facts} /></span></p>
      ))}
      {extra.map((p, i) => <p key={i} className="rmap-sec"><span className="k">补充</span><span><CitedText text={p} facts={facts} /></span></p>)}
      <footer className="rmap-foot">
        <span>{riskFootText(data.risk!, unit)}{isUS ? '；美股没有涨跌停，价格单位美元' : ''}</span>
        <a href={`#/system/settings?tab=general&item=${isUS ? 'riskMap.accountUsd' : 'riskMap.account'}`} className="text-[var(--accent)] underline-offset-2 hover:underline">调整参数</a>
        {note && <span>{note}</span>}
      </footer>
    </section>
  )
}

/** 读盘接口与交易计划解读都走共享查询缓存（与“K 线读盘”页签、K 线图价位线共用同一个键）。 */
export function useReadbar(kind: string, code: string, enabled = true) {
  const q = useQuery<SecurityReadbar>(enabled ? `readbar:${kind}:${code}` : null, () => api.securityReadbar(kind, code), { staleMs: 60_000 })
  return { data: q.data && q.data.code === code ? q.data : null, error: q.error }
}

function usePlanInsight(code: string, enabled: boolean) {
  const key = `ai-insight:stock_plan:${code}`
  const q = useQuery<AIInsight>(enabled ? key : null, () => api.aiInsight('stock_plan', code), { staleMs: 60_000 })
  const [polls, setPolls] = useState(0)
  const [busy, setBusy] = useState(false)
  const insight = q.data ?? null
  useVisibilityPoll(() => { setPolls((n) => n + 1); return q.refetch() }, enabled && shouldPoll(insight, polls, 25) ? 4000 : null)
  const regenerate = async () => {
    setBusy(true)
    try {
      await queryCache.fetch(key, () => api.regenerateAIInsight('stock_plan', code), { force: true })
      setPolls(0)
    } catch { /* 失败时保留原结果 */ } finally {
      setBusy(false)
    }
  }
  return { insight, busy, regenerate }
}

export function RiskMapCard({ kind, code }: { kind: string; code: string }) {
  const { data } = useReadbar(kind, code)
  const isStock = kind === 'stock'
  const { insight, busy, regenerate } = usePlanInsight(code, isStock && !!data?.reading)
  return <RiskMapView data={data} plan={isStock ? insight : null} kind={kind} busy={busy} onRegenerate={() => void regenerate()} />
}
