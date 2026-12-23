// v8-G3b（方案 4.2 末段、4.4）：美股下方“财务”页签。第一行是一致预期（Yahoo），下面是近 4–8 个单季的小表（东财），不画图。
// 数据由每周任务与新加自选时的补取写库；不在自选里的，停留 800 毫秒后让服务端在后台取一次，取的过程中页签先在、写“正在取”。金额按返回的币种写单位（中概股可能是人民币），不默认美元。
import { useEffect, useState } from 'react'
import type { USFinancialsResp } from '../../api/types'
import { usResearchApi } from '../../api/endpoints'
import { epsHiddenNote, estimateLine, estimateStatusLine, estimateTitle, finCaption, finCell, finColumns, finEmptyLine, finNextAsk, finStaleLine } from './usResearchModel'

/** 页签里的数据；waiting：还在等后台取（决定没有季度表时写“正在取”还是“没取到”）。 */
export type USFinancialsView = USFinancialsResp & { waiting?: boolean }

/**
 * 取季度财务：undefined 表示还没读到，null 表示没有（页签不出现），否则是数据。
 * 页签稳定：第一次读到时有数据或正在取就出现，这次停留期间不再消失（取完确实没有时在页签里写一句，下次打开才不出现）。
 */
export function useUSFinancials(code: string, skip = false): USFinancialsView | null | undefined {
  const [state, setState] = useState<{ code: string; data: USFinancialsView | null } | null>(null)
  useEffect(() => {
    if (skip) return
    const ctrl = new AbortController()
    let timer = 0
    let polls = 0
    let asked = false
    let shown = false
    const ask = (ensure: boolean) => {
      usResearchApi.financials(code, ctrl.signal, ensure).then((r) => {
        if (ctrl.signal.aborted) return
        const next = finNextAsk(r, polls, asked)
        shown = shown || r.available
        setState({ code, data: shown ? { ...r, waiting: !!next } : null })
        if (!next) return
        polls++
        asked = asked || next.ensure
        timer = window.setTimeout(() => ask(next.ensure), next.delay)
      }, () => {
        if (ctrl.signal.aborted) return
        setState((cur) => (shown && cur?.data ? { code, data: { ...cur.data, waiting: false } } : { code, data: null }))
      })
    }
    ask(false)
    return () => { window.clearTimeout(timer); ctrl.abort() }
  }, [code, skip])
  if (skip) return null
  return state && state.code === code ? state.data : undefined
}

export function USFinancialsPanel({ data }: { data: USFinancialsView }) {
  const ads = !!data.estimateAds
  const est = estimateLine(data.estimate, ads)
  const estState = estimateStatusLine(data.estimateState)
  const epsNote = data.quarters.length > 0 ? epsHiddenNote(data.epsHidden) : ''
  const cols = finColumns(data.quarters)
  const same = !!data.currency
  const stale = finStaleLine(data)
  const empty = finEmptyLine(data, !!data.waiting)
  return (
    <section className="text-sm" data-ux-block="us-financials" aria-label="财务">
      {est && <p className="m-0 px-3 pt-2 pb-1.5 text-base text-[var(--ink-2)]" data-cell="estimate" data-asof={data.estimate?.asOf || data.estimate?.fetchedAt} title={estimateTitle(data.estimate, ads)}>{est}</p>}
      {estState && (
        <p className={`m-0 px-3 ${est ? 'pb-1.5' : 'pt-2 pb-1.5'} text-xs ${estState.warn ? 'text-[var(--warn)]' : 'text-[var(--ink-3)]'}`} data-cell="estimate-state" title={estState.title || undefined} role={estState.warn ? 'status' : undefined}>{estState.text}</p>
      )}
      {empty && <p className={`m-0 px-3 ${est || estState ? 'pb-2' : 'py-2'} text-xs text-[var(--ink-3)]`} role="status" data-cell="fin-empty">{empty}</p>}
      {data.quarters.length > 0 && cols.length > 0 && (
        <div className="px-3 pt-1.5 pb-2" data-asof={data.fetchedAt}>
          {stale && <p className="m-0 mb-1 text-xs text-[var(--warn)]" role="status" data-cell="fin-state" title={data.state?.status === 'unsupported' ? data.state.reason : undefined}>{stale}</p>}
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
