import { useState, type ReactNode } from 'react'
import { ChevronDown } from 'lucide-react'
import type { AIInsight, AIInsightFact } from '../api/types'
import { SafeInline } from './SafeMarkdown'
import { HoverTip, SourceTip } from './Term'
import { factMap, factValue } from './aiInsightModel'
import { evidenceSegments } from './evidenceModel'
import { cx } from './stateViewsModel'

// v5 EvidenceText（方案 4.6、D2a）：规则摘要 / AI 摘要里的 [F#] 不再显示成蓝底角标。
// 有出处的数字加淡虚线，悬停（或键盘聚焦）看“名称 · 原值 · 时间 · 来源”；块底的“依据”开关打开后列出完整证据表。
// 证据一项不少，只是不常驻。外部文本与模型输出一律按纯文本或安全行内 Markdown 渲染，不使用 dangerouslySetInnerHTML。

type Facts = Map<string, AIInsightFact> | AIInsightFact[]
const asMap = (facts: Facts): Map<string, AIInsightFact> => facts instanceof Map ? facts : factMap(facts)

function EvidenceTip({ ids, facts }: { ids: string[]; facts: Map<string, AIInsightFact> }) {
  return (
    <>
      {ids.map((id) => {
        const fact = facts.get(id)
        return (
          <span key={id} className="mt-tip-row">
            {fact
              ? <SourceTip label={fact.label} value={factValue(fact)} asOf={fact.asOf} source={fact.source} />
              : <span className="mt-tip-label">找不到这条依据</span>}
          </span>
        )
      })}
    </>
  )
}

/** 一段带 [F#] 引用的行内文本：引用挂到前面的数字上（淡虚线 + 悬停出处），不渲染角标。 */
export function EvidenceInline({ text, facts }: { text: string; facts: Facts }) {
  const map = asMap(facts)
  return (
    <>
      {evidenceSegments(text).map((seg, i) => {
        if (seg.type === 'text') return <SafeInline key={i} text={seg.text} />
        const tip = <EvidenceTip ids={seg.ids} facts={map} />
        if (seg.type === 'marker') {
          return <HoverTip key={i} tip={tip} className="mt-evidence-marker" data-evidence={seg.ids.join(' ')}><span aria-hidden="true">※</span><span className="sr-only">出处</span></HoverTip>
        }
        return <HoverTip key={i} tip={tip} className="mt-evidence" data-evidence={seg.ids.join(' ')}><SafeInline text={seg.text} /></HoverTip>
      })}
    </>
  )
}

export type EvidenceBasisProps = Pick<AIInsight, 'facts'> & Partial<Pick<AIInsight, 'cites' | 'notes' | 'external' | 'mode' | 'removed'>>

/** “依据”展开后的完整证据表：编号 · 事实 · 原值 · 日期与来源；没引用到的事实用浅色。主人主动展开的内容（白名单第 5 条）。 */
export function EvidenceBasis({ facts, cites = [], notes = [], external = [], mode, removed }: EvidenceBasisProps) {
  return (
    <div className="mt-3 space-y-2 border-t border-[var(--line)] pt-3 text-xs text-[var(--ink-2)]" data-evidence-basis="">
      <table className="table w-full">
        <thead>
          <tr className="text-left text-[var(--ink-3)]">
            <th className="w-12 font-medium whitespace-nowrap">编号</th>
            <th className="font-medium">事实</th>
            <th className="text-right font-medium">原值</th>
            <th className="hidden font-medium sm:table-cell">日期 · 来源</th>
          </tr>
        </thead>
        <tbody>
          {facts.map((f) => (
            <tr key={f.id} className={`border-t border-[var(--line)] ${cites.length === 0 || cites.includes(f.id) ? '' : 'text-[var(--ink-3)]'}`}>
              <td className="mono">{f.id}</td>
              <td>{f.label}</td>
              <td className="mono text-right whitespace-nowrap">{factValue(f)}</td>
              <td className="hidden text-[var(--ink-3)] sm:table-cell">{[f.asOf, f.source].filter(Boolean).join(' · ')}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {notes.length > 0 && (
        <ul className="list-disc space-y-0.5 pl-4 text-[var(--ink-3)]">
          {notes.map((n, i) => <li key={i}>{n}</li>)}
        </ul>
      )}
      {external.length > 0 && (
        <div>
          <div className="text-[var(--ink-3)]">外部资讯（未经核实，只作参考）</div>
          <ul className="list-disc space-y-0.5 pl-4">{external.map((n, i) => <li key={i}>{n}</li>)}</ul>
        </div>
      )}
      {mode && (
        <p className="text-[var(--ink-3)]">
          {mode === 'ai'
            ? `AI 解读里的每个数字都已和上表核对${removed ? `，核对时删掉了 ${removed} 句对不上的话` : ''}。不构成投资建议。`
            : '规则摘要由上表数字按固定模板生成。不构成投资建议。'}
        </p>
      )}
    </div>
  )
}

/** “依据”开关按钮（展开 / 收起证据表）。 */
export function EvidenceToggle({ open, onToggle, className }: { open: boolean; onToggle?: () => void; className?: string }) {
  return (
    <button type="button" className={cx('btn btn-ghost h-7 gap-1 px-2 text-xs', className)} aria-expanded={open} onClick={onToggle} data-evidence-toggle="">
      依据<ChevronDown className={`h-3.5 w-3.5 transition-transform ${open ? 'rotate-180' : ''}`} aria-hidden />
    </button>
  )
}

export type EvidenceTextProps = {
  /** 一句结论（加粗显示），可选。 */
  headline?: string
  /** 要点（列表显示）。 */
  points?: string[]
  /** 不分结论和要点的一段或几段文字。 */
  lines?: string[]
  facts: AIInsightFact[]
  /** 依据表里的补充（引用到的编号、说明、外部资讯、生成方式）。 */
  basis?: Omit<EvidenceBasisProps, 'facts'>
  /** 受控的“依据”开关；不传时组件自己记。 */
  basisOpen?: boolean
  onToggleBasis?: () => void
  /** 块底“依据”左边的内容（例如生成时间、重新生成按钮）。 */
  footer?: ReactNode
  className?: string
}

/**
 * 摘要块：结论 + 要点 / 若干行，数字带淡虚线悬停出处；块底右侧“依据”开关，打开后在块底列出完整证据表。
 * 没有事实时不显示“依据”开关。
 */
export function EvidenceText({ headline, points = [], lines = [], facts, basis, basisOpen, onToggleBasis, footer, className }: EvidenceTextProps) {
  const [ownOpen, setOwnOpen] = useState(false)
  const open = basisOpen ?? ownOpen
  const toggle = onToggleBasis ?? (() => setOwnOpen((v) => !v))
  const map = factMap(facts)
  return (
    <div className={cx('mt-evidence-block', className)} data-ux-evidence="">
      {headline && <p className="m-0 text-[14px] leading-relaxed font-medium text-[var(--ink)]"><EvidenceInline text={headline} facts={map} /></p>}
      {lines.map((line, i) => <p key={i} className="m-0 text-[13px] leading-relaxed text-[var(--ink-2)]"><EvidenceInline text={line} facts={map} /></p>)}
      {points.length > 0 && (
        <ul className="mt-1.5 list-disc space-y-1 pl-5 text-[13px] leading-relaxed text-[var(--ink-2)]">
          {points.map((p, i) => <li key={i}><EvidenceInline text={p} facts={map} /></li>)}
        </ul>
      )}
      {(footer || facts.length > 0) && (
        <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1.5 text-xs text-[var(--ink-3)]">
          {footer}
          {facts.length > 0 && <EvidenceToggle open={open} onToggle={toggle} className="ml-auto" />}
        </div>
      )}
      {open && facts.length > 0 && <EvidenceBasis facts={facts} {...basis} />}
    </div>
  )
}

export default EvidenceText
