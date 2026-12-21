// v8-G3b（方案 4.2 末段、4.4）：美股下方“财务”页签。第一行是一致预期（Yahoo），下面是近 4–8 个单季的小表（东财），不画图。
// 数据由每周任务与新加自选时的补取写库，页面只读库（不打上游）。金额按返回的币种写单位（中概股可能是人民币），不默认美元。
import { useEffect, useState } from 'react'
import type { USFinancialsResp } from '../../api/types'
import { usResearchApi } from '../../api/endpoints'
import { estimateLine, finCaption, finCell, finColumns, finStaleLine } from './usResearchModel'

/** 取季度财务：undefined 表示还在取，null 表示没有（页签不出现），否则是数据（available=true）。 */
export function useUSFinancials(code: string, skip = false): USFinancialsResp | null | undefined {
  const [state, setState] = useState<{ code: string; data: USFinancialsResp | null } | null>(null)
  useEffect(() => {
    if (skip) return
    const ctrl = new AbortController()
    usResearchApi.financials(code, ctrl.signal).then(
      (r) => setState({ code, data: r.available ? r : null }),
      () => { if (!ctrl.signal.aborted) setState({ code, data: null }) },
    )
    return () => ctrl.abort()
  }, [code, skip])
  if (skip) return null
  return state && state.code === code ? state.data : undefined
}

export function USFinancialsPanel({ data }: { data: USFinancialsResp }) {
  const est = estimateLine(data.estimate)
  const cols = finColumns(data.quarters)
  const same = !!data.currency
  const stale = finStaleLine(data)
  return (
    <section className="text-sm" data-ux-block="us-financials" aria-label="财务">
      {est && <p className="m-0 px-3 pt-2 pb-1.5 text-base text-[var(--ink-2)]" data-cell="estimate" data-asof={data.estimate?.asOf || data.estimate?.fetchedAt}>{est}</p>}
      {data.quarters.length > 0 && cols.length > 0 && (
        <div className="px-3 pt-1.5 pb-2" data-asof={data.fetchedAt}>
          {stale && <p className="m-0 mb-1 text-xs text-[var(--warn)]" role="status">{stale}</p>}
          <table className="w-full border-collapse text-sm" aria-label="近几个单季的财务">
            <caption className="caption-top pb-1 text-left text-xs text-[var(--ink-3)]">单季 · {finCaption(data)}</caption>
            <thead>
              <tr className="text-xs text-[var(--ink-3)]">
                <th className="py-1 pr-3 text-left font-normal" scope="col">报告期</th>
                {cols.map((c) => <th key={c.key} className="py-1 pl-3 text-right font-normal" scope="col">{c.label}</th>)}
              </tr>
            </thead>
            <tbody>
              {data.quarters.map((q) => (
                <tr key={q.periodEnd} className="border-t border-[var(--line)]">
                  <th className="mono py-1 pr-3 text-left font-normal text-[var(--ink-2)]" scope="row">{q.periodEnd}</th>
                  {cols.map((c) => <td key={c.key} className="mono py-1 pl-3 text-right">{finCell(q, c, same)}</td>)}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}
