// K 线读盘页签：最近一根已收盘日 K 的解剖、形态、量能、收破前高前低、摆动结构、行情状态与周线位置。
// 规则摘要每个数字带 [F#]，悬停看原值与来源；最近 5 根列成小表，缺数据的格子留空。
// 规则参照开源 GPT-6.3 Astra 指标规格（MIT）用 Go 重写，只描述形状与位置，不构成买卖建议。
import { api, type SecurityReadbar } from '../../../api'
import { useQuery } from '../../../hooks/useQuery'
import { CitedText } from '../../../ui/AIInsight'
import { factMap } from '../../../ui/aiInsightModel'
import { readbarAsOfText, recentRows } from '../readbarModel'

/** 纯展示（单测直接渲染）。 */
export function ReadbarView({ data, error }: { data: SecurityReadbar | null; error?: unknown }) {
  if (error && !data) return <div className="wpad muted">K 线读盘暂时读不到，稍后再试。</div>
  if (!data) return <div className="wpad muted">正在读最近一根已收盘的日 K…</div>
  if (!data.reading || data.lines.length === 0) {
    return <div className="wpad muted">本地还没有这只证券的日线（或只有收盘价），K 线读盘暂缺；打开日 K 会自动向行情源补齐。</div>
  }
  const facts = factMap(data.facts)
  const rows = recentRows(data.reading.recent.candles)
  const [head, ...rest] = data.lines
  return (
    <div data-ux-block="readbar">
      <p className="wconcl"><b><CitedText text={head} facts={facts} /></b>（{readbarAsOfText(data)}）</p>
      {rest.length > 0 && (
        <ul className="wlist">{rest.map((line, i) => <li key={i}><CitedText text={line} facts={facts} /></li>)}</ul>
      )}
      {rows.length > 0 && (
        <div className="wpad">
          <div className="muted mb-1">最近 {rows.length} 个交易日</div>
          <table className="table w-full text-xs">
            <thead>
              <tr className="text-left text-[var(--ink-3)]"><th>日期</th><th>阴阳</th><th>涨跌</th><th>形态</th><th>收盘位置</th><th>量比 20 日</th><th>备注</th></tr>
            </thead>
            <tbody className="font-mono tabular-nums">
              {rows.map((r) => (
                <tr key={r.date}>
                  <td>{r.date}</td><td className={r.tone}>{r.dir}</td><td className={r.tone}>{r.change}</td>
                  <td className="font-sans">{r.pattern}</td><td>{r.closePos}</td><td>{r.relVol}</td><td className="font-sans">{r.note}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {data.notes.length > 0 && <div className="wpad pt-0 muted">{data.notes.join('；')}</div>}
      <div className="wpad pt-0 muted">只用已收盘的日 K（前复权）；形态、摆动结构与行情状态的规则参照开源 GPT-6.3 Astra 指标规格改写，只描述形状与位置，不构成买卖建议。</div>
    </div>
  )
}

export function ReadbarTab({ kind, code }: { kind: string; code: string }) {
  const q = useQuery<SecurityReadbar>(`readbar:${kind}:${code}`, () => api.securityReadbar(kind, code), { staleMs: 60_000 })
  const data = q.data && q.data.code === code ? q.data : null
  return <ReadbarView data={data} error={q.error} />
}
