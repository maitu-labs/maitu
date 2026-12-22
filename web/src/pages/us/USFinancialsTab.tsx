// v8-G3b（方案 4.2 末段、4.4）：美股下方“财务”页签。第一行是一致预期（Yahoo），下面是近 4–8 个单季的小表（东财），不画图。
// 数据由每周任务与新加自选时的补取写库，页面只读库（不打上游）。金额按返回的币种写单位（中概股可能是人民币），不默认美元。
import { useEffect, useState } from 'react'
import type { USFinancialsResp } from '../../api/types'
import { usResearchApi } from '../../api/endpoints'
import { epsHiddenNote, estimateLine, estimateStatusLine, estimateTitle, finCaption, finCell, finColumns, finStaleLine } from './usResearchModel'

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
  const ads = !!data.estimateAds
  const est = estimateLine(data.estimate, ads)
  const estState = estimateStatusLine(data.estimateState)
  const epsNote = data.quarters.length > 0 ? epsHiddenNote(data.epsHidden) : ''
  const cols = finColumns(data.quarters)
  const same = !!data.currency
  const stale = finStaleLine(data)
  return (
    <section className="text-sm" data-ux-block="us-financials" aria-label="财务">
      {est && <p className="m-0 px-3 pt-2 pb-1.5 text-base text-[var(--ink-2)]" data-cell="estimate" data-asof={data.estimate?.asOf || data.estimate?.fetchedAt} title={estimateTitle(data.estimate, ads)}>{est}</p>}
      {estState && (
        <p className={`m-0 px-3 ${est ? 'pb-1.5' : 'pt-2 pb-1.5'} text-xs ${estState.warn ? 'text-[var(--warn)]' : 'text-[var(--ink-3)]'}`} data-cell="estimate-state" title={estState.title || undefined} role={estState.warn ? 'status' : undefined}>{estState.text}</p>
      )}
      {data.quarters.length > 0 && cols.length > 0 && (
        <div className="px-3 pt-1.5 pb-2" data-asof={data.fetchedAt}>
          {stale && <p className="m-0 mb-1 text-xs text-[var(--warn)]" role="status">{stale}</p>}
          <table className="table static" aria-label="近几个单季的财务">
            <caption className="caption-top pb-1 text-left text-xs text-[var(--ink-3)]">单季 · {finCaption(data)}</caption>
            <thead>
              <tr>
                <th scope="col">报告期</th>
                {cols.map((c) => <th key={c.key} className="text-right" scope="col" title={c.title}>{c.label}</th>)}
              </tr>
            </thead>
            <tbody>
              {data.quarters.map((q) => (
                <tr key={q.periodEnd}>
                  <th className="mono" scope="row">{q.periodEnd}</th>
                  {cols.map((c) => <td key={c.key} className="mono text-right">{finCell(q, c, same)}</td>)}
                </tr>
              ))}
            </tbody>
          </table>
          {epsNote && <p className="m-0 mt-1 text-xs text-[var(--ink-3)]" data-cell="eps-note">{epsNote}</p>}
        </div>
      )}
    </section>
  )
}
