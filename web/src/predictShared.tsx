import { bjDateTime, fmtNumber } from './fmt'
import type { PMEvent, PMMarket, BookSnap, PricePoint } from './api'
import { SpinnerBlock } from './ui/StateViews'

export const pad = (n: number) => String(n).padStart(2, '0')
export function when(iso: string | number) {
  const d = typeof iso === 'number' ? new Date(iso * 1000) : new Date(iso)
  if (isNaN(d.getTime()) || d.getFullYear() < 2000) return '—'
  return bjDateTime(d, { year: false, seconds: false })
}
export const usd = (x: number) => (x >= 1e6 ? `$${fmtNumber(x / 1e6,2)}M` : x >= 1e3 ? `$${fmtNumber(x / 1e3,1)}K` : `$${fmtNumber(x,0)}`)
export const cents = (p: number) => `${fmtNumber(p * 100,1)}¢`
export const secs = (iso: string) => Math.floor(new Date(iso).getTime() / 1000)
export const noPrices: PricePoint[] = []
export const noSnaps: BookSnap[] = []
export function Outcome({ m }: { m: PMMarket }) {
  if (m.winner >= 0) return <span className={m.winner === 0 ? 'tag tag-hot' : 'tag tag-cold'}>{m.outcomes[m.winner]}</span>
  if (m.closed) return <span className="tag tag-muted">待结算</span>
  return <span className="mono text-xs font-medium text-[var(--ink)]">{m.outcomes[0]} <span className="text-[var(--accent)]">{cents(m.prices[0] ?? 0)}</span></span>
}
export function EventRow({ e }: { e: PMEvent }) {
  const m = e.markets[0]
  return <tr data-ux-block="predict-event" onClick={() => { location.hash = `#/predict/${e.slug}` }}><td className="mono nowrap text-xs">{m ? `${when(m.start)} → ${when(m.end).slice(6)}` : when(e.end)}</td><td>{m ? <Outcome m={m} /> : '—'}</td><td className="num mono text-xs text-[var(--ink-2)]">{usd(e.volume)}</td></tr>
}

/** 懒加载面板的占位（Predict 子页 / Tab 面板共用）。 */
export function PanelFallback() {
  return <SpinnerBlock className="min-h-[200px]" size="sm" />
}
