import { fmtNumber } from '../../fmt'
import type { FactorResearchResp } from '../../api'
import { FACTOR_RESEARCH_IMPACT } from '../../insufficientCopy'
import { InsufficientState, MissingBlock } from '../../ui/StateViews'
import { HelpTip } from '../../ui/HelpTip'
import { Term } from '../../ui/Term'
import { isInsufficient, lacksData } from '../../ui/stateViewsModel'
import { useFullMarketBackfill } from '../../useFullMarketBackfill'
import { factorConclusion, tierText, type FactorSummary } from './factorResearchModel'

type Factor = FactorResearchResp['factors'][number]

/**
 * 因子研究是否给不出结论：以后端 sufficient:false 为准；
 * 兜底守卫——即使后端没给标志，月数、Rank IC、IR 全为 0 的结果也按数据不足处理，不渲染“0 墙”。
 */
export function factorResearchInsufficient(research: FactorResearchResp): boolean {
  if (isInsufficient(research)) return true
  return lacksData<Factor>(research.factors, [(f) => f.months, (f) => f.rankIc, (f) => f.ir])
}

/** 各因子依赖的数据：价值与 PB 要个股 PE/PB，质量、红利、成长要财报（红利缺财报时用现金分红兜底）。 */
const FACTOR_NEEDS: Record<string, string> = {
  value: '个股估值（PE/PB）', pb: '个股估值（PE/PB）', quality: '财报', dividend: '财报与现金分红', growth: '财报',
}

/**
 * 整体样本够、但个别因子一个月都算不出（月数 0，通常是没回填个股估值或财报）时，
 * 这些因子不再逐行显示 0.000，而是合并成一句“缺什么”。
 */
export function missingFactorSentence(factors: readonly Factor[]): string {
  const missing = factors.filter((f) => f.months === 0)
  if (missing.length === 0) return ''
  const needs = [...new Set(missing.map((f) => FACTOR_NEEDS[f.key] ?? '相关数据'))]
  return `${missing.map((f) => f.label).join('、')} 暂时算不出：缺${needs.join('、')}`
}

/** 因子强弱图：每个因子一根横条，长度是“前 20% 比后 20% 每年多赚多少”，向左表示反着用才有效。 */
export function FactorSpreadChart({ bars, focus }: { bars: readonly FactorSummary[]; focus?: string }) {
  const scale = Math.max(0.01, ...bars.map((b) => Math.abs(b.spreadAnnual)))
  return <figure className="m-0 grid gap-1.5" aria-label="各因子前 20% 与后 20% 股票的年化收益差">
    <figcaption className="muted text-xs">前 20% 比后 20% 年化多赚</figcaption>
    {bars.map((b) => {
      const width = `${(50 * Math.abs(b.spreadAnnual)) / scale}%`
      const positive = b.spreadAnnual >= 0
      const color = b.tier === 'reverse' ? 'var(--warn)' : b.tier === 'weak' ? 'var(--ink-3)' : 'var(--accent)'
      const hint = `${b.label}：Rank IC ${fmtNumber(b.rankIc, 3)} · ${b.months} 个月${b.hitMonths != null ? `（${b.hitMonths} 个月有效）` : ''} · 效果持续约 ${b.persistMonths} 个月`
      return <div key={b.key} aria-current={focus === b.key || undefined} data-factor={b.key} className="aria-[current=true]:bg-[var(--accent-soft)] rounded grid grid-cols-[3.5rem_minmax(0,1fr)_5.5rem_2.5rem] items-center gap-2 text-xs" title={hint}>
        <span className="truncate text-[var(--ink-2)]">{b.label}</span>
        <span className="relative h-3.5" aria-hidden="true">
          <span className="absolute inset-y-0 left-1/2 w-px bg-[var(--line-strong)]" />
          <span className={`absolute inset-y-0.5 ${positive ? 'left-1/2 rounded-r' : 'right-1/2 rounded-l'}`} style={{ width, background: color }} />
        </span>
        <span className="mono text-right tabular-nums text-[var(--ink)]">{positive ? '+' : '−'}{fmtNumber(Math.abs(b.spreadAnnual) * 100, 1)}%/年</span>
        <span className={b.tier === 'reverse' ? 'text-[var(--warn)]' : b.tier === 'weak' ? 'text-[var(--ink-3)]' : 'text-[var(--ink-2)]'}>{tierText(b.tier)}</span>
      </div>
    })}
  </figure>
}

/** 月度因子研究结果：先给一句话结论和强弱图，原始统计表折叠为“明细”；样本不足时写清缺什么 · 影响什么 · 怎么补 · 预计多久，并给一键回填。 */
export default function FactorResearchPanel({ research, focus }: { research: FactorResearchResp; focus?: string }) {
  const backfill = useFullMarketBackfill()
  const insufficient = factorResearchInsufficient(research)
  const readyFactors = research.factors.filter((f) => f.months > 0)
  const missingSentence = missingFactorSentence(research.factors)
  const conclusion = factorConclusion(research.factors)
  return <section className="panel overflow-hidden" aria-label="因子研究">
    <div className="panel-head"><strong>月度因子研究</strong><HelpTip helpKey="factor-research" label="月度因子研究" /><span className="muted mono text-xs">{research.from} 至 {research.to}{!insufficient && ` · 样本 ${research.samples.toLocaleString()} 行`}</span></div>
    {insufficient ? <div className="grid gap-2 p-3">
      <InsufficientState
        title="样本不足，因子研究暂时给不出结论"
        missing={research.reason || `样本只有 ${research.samples.toLocaleString()} 行，各因子的统计全部为 0`}
        impact={FACTOR_RESEARCH_IMPACT}
        remedy={backfill.remedy}
        eta={backfill.eta}
        action={backfill.action}
        secondary={{ label: '查看同步进度', href: '#/data' }}
      />
      {backfill.notice && <p className="muted m-0 text-xs" role="status">{backfill.notice}</p>}
    </div> : <>
      {conclusion.headline && <div className="grid gap-3 border-b border-[var(--line)] px-4 py-3 lg:grid-cols-[minmax(0,1fr)_minmax(0,26rem)]" data-ux-block="factor-conclusion">
        <div className="grid content-start gap-1.5">
          <p className="m-0 text-sm font-semibold leading-6 text-[var(--ink)]">{conclusion.headline}</p>
          {conclusion.detail && <p className="m-0 text-xs leading-5 text-[var(--ink-2)]">{conclusion.detail}</p>}
          <p className="muted m-0 text-xs leading-5">历史统计，不保证以后有效 · <a href="#/screener">去选股调高有效因子的权重</a></p>
        </div>
        <FactorSpreadChart bars={conclusion.bars} focus={focus} />
      </div>}
      <details className="group">
        <summary className="cursor-pointer px-4 py-2 text-xs text-[var(--ink-2)] hover:text-[var(--ink)]">明细：每个因子的 Rank IC、五分位收益与有效期</summary>
        <div className="table-scroll"><table className="table static"><thead><tr><th>因子</th><th className="num">月数</th><th className="num"><Term k="rankIc">Rank IC</Term></th><th className="num"><Term k="factorIr">IR</Term></th><th className="num" title="前 20% 组合每月换掉的比例">换手</th><th><Term k="factorQuintile">五分位组合月均收益</Term></th><th><Term k="factorDecay">1–12 月衰减</Term></th><th className="num">样本数</th></tr></thead><tbody>{readyFactors.map((factor) => <tr key={factor.key}><th scope="row">{factor.label}</th><td className="num mono">{factor.months}</td><td className="num mono">{fmtNumber(factor.rankIc, 3)}</td><td className="num mono">{fmtNumber(factor.ir, 2)}</td><td className="num mono">{fmtNumber(factor.turnover, 2)}</td><td className="mono text-xs">{factor.quintiles.map((value, index) => <span key={index} className="mr-2">Q{index + 1} {fmtNumber(value * 100, 1)}%</span>)}</td><td className="mono text-xs">{factor.decay.map((value, index) => <span key={index} className="mr-1">{index + 1}M:{fmtNumber(value * 100, 1)}%</span>)}</td><td className="num mono">{factor.sampleCount.toLocaleString()}</td></tr>)}</tbody></table></div>
      </details>
    </>}
    {!insufficient && missingSentence && <MissingBlock className="border-t border-[var(--line)] px-4 py-2" reason={missingSentence} action={{ label: '去数据同步', href: '#/data' }} />}
  </section>
}
