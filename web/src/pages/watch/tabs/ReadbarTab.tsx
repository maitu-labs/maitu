// K 线读盘页签：最近一根已收盘日 K 的解剖、形态、量能、收破前高前低、摆动结构、行情状态与周线位置。
// 规则摘要每个数字带 [F#]，悬停看原值与来源；最近 5 根列成小表，缺数据的格子留空。
// 规则参照开源 GPT-6.3 Astra 指标规格（MIT）用 Go 重写，只描述形状与位置，不构成买卖建议。
import type { SecurityReadbar } from '../../../api'
import { CitedText } from '../../../ui/AIInsight'
import { factMap } from '../../../ui/aiInsightModel'
import { NoBeijingDaily } from '../../../ui/NoBeijingDaily'
import { isBeijingShare } from '../../../dailySource'
import { readbarAsOfText, recentRows, scoreChips } from '../readbarModel'
import { RiskMapCard, useReadbar } from '../RiskMapCard'

/** 纯展示（单测直接渲染）。 */
export function ReadbarView({ data, error }: { data: SecurityReadbar | null; error?: unknown }) {
  if (error && !data) return <div className="wpad muted">K 线读盘暂时读不到，稍后再试。</div>
  if (!data) return <div className="wpad muted">正在读最近一根已收盘的日 K…</div>
  if (!data.reading || data.lines.length === 0) {
    if (data.kind === 'stock' && isBeijingShare(data.code)) return <div className="wpad muted">K 线读盘暂缺：<NoBeijingDaily />。</div>
    return <div className="wpad muted">本地还没有这只证券的日线（或只有收盘价），K 线读盘暂缺；打开日 K 会自动向行情源补齐。</div>
  }
  const facts = factMap(data.facts)
  const rows = recentRows(data.reading.recent.candles)
  const chips = scoreChips(data.reading.score)
  const [head, ...rest] = data.lines
  return (
    <div data-ux-block="readbar">
      <p className="wconcl"><b><CitedText text={head} facts={facts} /></b>（{readbarAsOfText(data)}）</p>
      {rest.length > 0 && (
        <ul className="wlist">{rest.map((line, i) => <li key={i}><CitedText text={line} facts={facts} /></li>)}</ul>
      )}
      {chips.length === 5 && (
        <div className="wpad rscore" data-ux-block="readbar-score">
          <span className="rscore-total" title="趋势、动量、力度、量能、大周期（周线）各 0–20 分，合计 0–100；规则参照 Astra 指标规格">
            五因子 <b>{data.reading.score.total}</b><span className="muted"> / 100{data.reading.score.complete ? '' : '（有缺项）'}</span>
          </span>
          {chips.map((c) => (
            <span key={c.key} className={`rscore-chip ${c.tone}`} data-tip={c.tip} tabIndex={0} aria-label={c.tip}>
              {c.name}<b>{c.score}</b>
            </span>
          ))}
          {data.scoreStatusText && <span className="muted">{data.scoreStatusText}</span>}
        </div>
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
      {/* 规则来源（Astra 指标规格）与口径细节在页签 ⓘ 里（help/watch.ts 的 watch-tab-readbar）；这里只留口径与免责（方案 4.5 常驻白名单）。 */}
      <div className="wpad pt-0 muted">{data.market === 'US' ? '已收盘日 K · 美东日期 · 拆股前复权' : '已收盘日 K · 前复权'} · 不构成买卖建议</div>
    </div>
  )
}

export function ReadbarTab({ kind, code }: { kind: string; code: string }) {
  const { data, error } = useReadbar(kind, code)
  return (
    <>
      <ReadbarView data={data} error={error} />
      {data?.reading && data.tradable !== false && <div className="wpad pt-0"><RiskMapCard kind={kind} code={code} /></div>}
      {data?.reading && data.tradable === false && <div className="wpad pt-0 muted">指数不能直接买卖，不给风险地图；要算止损和仓位，看跟踪它的 ETF（如 SPY、QQQ）。</div>}
    </>
  )
}
