// v5 W4：美股 K 线读盘（下方面板，设计稿 04）：四张结论卡 + 两行规则摘要（数字悬停看出处，EvidenceText）+ 五因子 + 风险地图。
// 数据来自 K 线读盘接口（与 A 股同一个接口，kind=us），卡片只挑接口字段，缺的卡不出现；口径说明在区块 ⓘ（help/us.ts），不常驻。
import { useState } from 'react'
import { PriceAlertDialog } from '../../PriceAlerts'
import type { RiskAlert } from '../watch/planModel'
import type { SecurityReadbar } from '../../api'
import { EvidenceText } from '../../ui/EvidenceText'
import { HoverTip } from '../../ui/Term'
import { readbarAsOfText, scoreChips } from '../watch/readbarModel'
import { RiskMapView, useReadbar } from '../watch/RiskMapCard'
import { usReadbarCards } from './usPageModel'
import { USEarningsRiskNote } from './USEarningsBadge'

type Tone = (v: number | null | undefined) => string

/** 纯展示（单测直接渲染）。 */
export function USReadbarView({ data, error, tone, digits = 2 }: { data: SecurityReadbar | null; error?: unknown; tone: Tone; digits?: number }) {
  if (error && !data) return <p className="us-pad muted" role="status">K 线读盘暂时读不到，稍后再试。</p>
  if (!data) return <p className="us-pad muted" role="status">正在读最近一根已收盘的日 K…</p>
  if (!data.reading || data.lines.length === 0) {
    return <p className="us-pad muted" role="status">本地还没有这只的日线，K 线读盘暂缺；切到日 K 会自动向插件补齐。</p>
  }
  const cards = usReadbarCards(data.reading, digits)
  const chips = scoreChips(data.reading.score)
  const [head, ...rest] = data.lines
  const asOf = readbarAsOfText(data)
  return (
    <div className="us-readbar" data-ux-block="us-readbar">
      {asOf && <p className="us-readbar-asof mono">{asOf}</p>}
      {cards.length > 0 && (
        <div className="us-cards">
          {cards.map((c) => (
            <div key={c.key} className="us-card-cell" data-card={c.key}>
              <span className="us-card-label">{c.label}</span>
              <span className={`us-card-value ${c.tone === 'up' ? tone(1) : c.tone === 'down' ? tone(-1) : ''}`}>{c.value}</span>
            </div>
          ))}
        </div>
      )}
      <EvidenceText headline={head} lines={rest.slice(0, 1)} points={rest.slice(1)} facts={data.facts} className="us-readbar-text" footer={<span>只描述形状与位置，不构成买卖建议</span>} />
      {chips.length === 5 && (
        <div className="us-score" aria-label="五因子评分">
          <span>五因子 <b className="mono">{data.reading.score.total}</b><span className="muted"> / 100{data.reading.score.complete ? '' : '（有缺项）'}</span></span>
          {chips.map((c) => (
            <HoverTip key={c.key} tip={c.tip} className={`us-score-chip ${c.tone}`}>{c.name}<b className="mono">{c.score}</b></HoverTip>
          ))}
          {data.scoreStatusText && <span className="muted">{data.scoreStatusText}</span>}
        </div>
      )}
      {data.notes.length > 0 && <p className="us-pad muted">{data.notes.join('；')}</p>}
    </div>
  )
}

export function USReadbar({ code, tone, digits }: { code: string; tone: Tone; digits?: number }) {
  const { data, error } = useReadbar('us', code)
  const [alert, setAlert] = useState<RiskAlert | null>(null)
  return (
    <>
      <USReadbarView data={data} error={error} tone={tone} digits={digits} />
      {data?.reading && data.tradable !== false && (
        <>
          {/* v8-G3：财报在 7 天以内时风险地图上面加一行提示（只是提示，不改止损和仓位的算法） */}
          <USEarningsRiskNote code={code} />
          {alert && <PriceAlertDialog target={{ kind: 'us', code, name: data.name || code }} {...alert} onClose={() => setAlert(null)} />}
          <div className="us-pad"><RiskMapView kind="us" data={data} plan={null} onAlert={setAlert} /></div>
        </>
      )}
      {data?.reading && data.tradable === false && <p className="us-pad muted">指数不能直接买卖，不给风险地图；要算止损和股数，看跟踪它的 ETF（如 SPY、QQQ）。</p>}
    </>
  )
}
