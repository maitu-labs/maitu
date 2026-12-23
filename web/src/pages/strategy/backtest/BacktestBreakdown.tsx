import type { BtBreakdown } from '../../../api/types'
import { breakdownSummary, noRebalanceText, rebalanceText, yearCells } from './backtestBreakdownModel'
import { HelpTip } from '../../../ui/HelpTip'

const TONE: Record<'beat' | 'lag' | 'tie', string> = { beat: 'up', lag: 'down', tie: 'text-[var(--ink-3)]' }

/**
 * v4 P12：回测结论卡下的“收益从哪来”（规则拆解，不是 AI）：按年收益对比基准，贡献最大的 3 次调仓与拖累最大的一次。
 * 数字来自后端 backtest.Decompose；AI 解释（如有）在它下面，用的是同一份拆解。
 */
export function BacktestBreakdown({ breakdown, strategyLabel }: { breakdown: BtBreakdown | undefined; strategyLabel: string }) {
  if (!breakdown) return null
  const cells = yearCells(breakdown.years)
  const bench = breakdown.benchName ?? '基准'
  return (
    <section className="panel overflow-hidden" aria-label="收益从哪来" data-ux-block="backtest-breakdown" data-help-key="backtest-breakdown">
      <div className="panel-head flex-wrap gap-x-2 gap-y-1 border-b border-[var(--line)]">
        <strong className="flex items-center gap-1">收益从哪来<HelpTip helpKey="backtest-breakdown" label="收益从哪来" /></strong>
        <span className="muted text-xs">{strategyLabel} · 按年拆收益、找出贡献最大的调仓（规则计算）</span>
      </div>
      <div className="space-y-3 p-3">
        <p className="m-0 text-sm text-[var(--ink-2)]">{breakdownSummary(breakdown)}。</p>
        {cells.length > 0 && (
          <div className="table-scroll">
            <table className="table static backtest-years text-xs">
              <thead>
                <tr>
                  <th scope="row" className="text-left">年份</th>
                  {cells.map((c) => (
                    <th key={c.year} className="num" title={c.partial ? '区间首末，不满一整年' : undefined}>
                      {c.year}{c.partial && <span className="text-[var(--ink-3)]">*</span>}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                <tr>
                  <th scope="row" className="text-left font-medium">策略</th>
                  {cells.map((c) => (
                    <td key={c.year} className={`num mono ${c.best || c.worst ? 'font-semibold' : ''}`} title={c.best ? '整年里最好的一年' : c.worst ? '整年里最差的一年' : undefined}>
                      {c.ret}
                    </td>
                  ))}
                </tr>
                <tr>
                  <th scope="row" className="text-left font-medium">{bench}</th>
                  {cells.map((c) => <td key={c.year} className="num mono text-[var(--ink-3)]">{c.bench}</td>)}
                </tr>
                <tr>
                  <th scope="row" className="text-left font-medium" title="策略减基准，单位：百分点">差（百分点）</th>
                  {cells.map((c) => <td key={c.year} className={`num mono ${TONE[c.tone]}`}>{c.diff}</td>)}
                </tr>
              </tbody>
            </table>
            {cells.some((c) => c.partial) && <p className="m-0 mt-1 text-[11px] text-[var(--ink-3)]">* 区间首末两年不满一整年，不参与“最好 / 最差”。</p>}
          </div>
        )}
        <div>
          <div className="mb-1 text-xs font-semibold text-[var(--ink-2)]">贡献最大的调仓（共调仓 {breakdown.rebalances} 次：目标仓位变动 ≥5 个百分点才算，含首日建仓）</div>
          {breakdown.top.length > 0 ? (
            <ol className="m-0 list-decimal space-y-0.5 pl-5 text-xs text-[var(--ink-2)]">
              {breakdown.top.map((r) => <li key={r.date}>{rebalanceText(r, bench)}</li>)}
            </ol>
          ) : (
            <p className="m-0 text-xs text-[var(--ink-3)]">{noRebalanceText(breakdown)}</p>
          )}
          {breakdown.worst && (
            <p className="m-0 mt-1.5 text-xs text-[var(--ink-2)]">
              <span className="font-semibold">拖累最大的一次：</span>{rebalanceText(breakdown.worst, bench)}
            </p>
          )}
        </div>
      </div>
    </section>
  )
}

export default BacktestBreakdown
