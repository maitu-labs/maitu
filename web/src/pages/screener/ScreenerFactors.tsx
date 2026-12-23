import { fmtNumber } from '../../fmt'
import type { FactorWeights } from '../../api'

export const FACTORS = [
  { key: 'value', label: '价值', detail: '低 PE、低 PB' },
  { key: 'quality', label: '质量', detail: '高 ROE、低负债率' },
  { key: 'dividend', label: '红利', detail: '高滚动股息率' },
  { key: 'growth', label: '成长', detail: '高净利润同比' },
  { key: 'momentum', label: '动量', detail: '高 20 日、60 日涨幅' },
  { key: 'lowVol', label: '低波', detail: '低 20 日年化波动' },
] as const

const templates: { name: string; weights: FactorWeights }[] = [
  { name: '红利低波', weights: { value: 10, quality: 10, dividend: 45, growth: 0, momentum: 0, lowVol: 35 } },
  { name: 'GARP 成长价值', weights: { value: 35, quality: 20, dividend: 0, growth: 35, momentum: 10, lowVol: 0 } },
  { name: '质量白马', weights: { value: 10, quality: 50, dividend: 10, growth: 20, momentum: 0, lowVol: 10 } },
  { name: '动量趋势', weights: { value: 0, quality: 10, dividend: 0, growth: 15, momentum: 65, lowVol: 10 } },
]
export const DEFAULT_FACTOR_WEIGHTS = templates[0].weights

export default function ScreenerFactors({ weights, onChange, count, topN, setTopN, onWatch, onPortfolio, pending, neutralFactors }: {
  weights: FactorWeights; onChange: (weights: FactorWeights) => void; count: number; topN: number; setTopN: (n: number) => void
  onWatch: () => void; onPortfolio: () => void; pending: boolean
  neutralFactors?: (keyof FactorWeights)[]
}) {
  const total = FACTORS.reduce((sum, item) => sum + (weights[item.key] ?? 0), 0)
  return <section className="panel min-w-0" aria-label="多因子综合打分">
    <div className="panel-head flex-wrap border-b border-[var(--line)]">
      <strong>多因子综合打分</strong><span className="muted text-xs">先按基础条件筛选，再按综合得分排序。缺项按 50 分计。</span>
      <div className="flex flex-wrap gap-1.5">
        {templates.map(item => <button key={item.name} type="button" className="btn btn-ghost" onClick={() => onChange(item.weights)}>{item.name}</button>)}
      </div>
    </div>
    <div className="grid grid-cols-2 gap-x-5 gap-y-3 px-4 py-3 md:grid-cols-3 xl:grid-cols-6">
      {FACTORS.map(({ key, label, detail }) => <label key={key} className="grid min-w-0 gap-1 text-xs" title={detail}>
        <span className="flex items-center justify-between gap-2"><strong>{label}</strong><output className="muted tabular-nums">{total ? `${fmtNumber(100 * (weights[key] ?? 0) / total,1)}%` : '0%'}</output></span>
        <input type="range" aria-label={`${label}权重`} min={0} max={100} step={1} value={weights[key] ?? 0} className="min-w-0 accent-[var(--accent)]" onChange={(e) => onChange({ ...weights, [key]: e.target.valueAsNumber })} />
        {neutralFactors?.includes(key) && <span className="muted">数据不足，已按中性处理</span>}
      </label>)}
    </div>
    <div className="flex flex-wrap items-center gap-2 border-t border-[var(--line)] px-4 py-2.5 text-xs">
      <label className="flex items-center gap-2">前 <input type="number" aria-label="前 N 只证券" min={1} max={100} value={topN} className="w-16" onChange={(e) => setTopN(Math.max(1, Math.min(100, Math.trunc(e.target.valueAsNumber || 1))))} /> 只</label>
      {count > 0 && count < topN && <span className="muted">当前结果有 {count} 只</span>}
      <button type="button" className="btn" disabled={pending || count === 0} onClick={onWatch}>加入自选</button>
      <button type="button" className="btn" disabled={pending || count === 0} onClick={onPortfolio}>创建等权组合</button>
    </div>
  </section>
}

