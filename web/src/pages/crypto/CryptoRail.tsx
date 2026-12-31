import { useEffect, useState } from 'react'
import { api, type CryptoDirection, type CryptoFunding, type CryptoResonance, type CryptoSymbolItem } from '../../api'
import { DerivativesBadges } from './CryptoPerpPanel'
import { PerpEnableButton } from './CryptoPerpView'
import { perpViewState } from './cryptoPerp'
import { keyLevels } from '../../cryptoListModel'
import { resonancePick } from './cryptoKeys'
import { venueLabel } from './cryptoVenue'
import { beijingStamp, signedPct } from '../../fmt'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import type { Market } from '../../marketPalette'
import { Panel } from '../../ui/Panel'
import { MissingBlock } from '../../ui/StateViews'

// v5 W5：加密页右栏（方案 5.5、6.4）——多周期共振、资金费率卡（替代原来单独的永续页）、24h 关键位。
// 数据全部来自接口：/api/crypto/resonance、/api/crypto/funding、/api/crypto/symbols（交易所 24h 行情）。
// v7-W2：多周期共振点一行，主图切到那个周期（主图没同步的周期不可点，悬停写原因）。

const RAIL_PANEL = 'rounded-none border-0 border-b border-[var(--line)] shadow-none'
const dirLabel: Record<CryptoDirection, string> = { up: '多', down: '空', flat: '震荡', unavailable: '—' }

export function CryptoRail({ symbol, perpVenue, intervals, interval, chartIntervals, onPickInterval, syncing, market, perpEnabled, perpSymbols, item, itemVenue, itemAt, itemError, onChanged, onOpenPerp }: {
  symbol: string; perpVenue?: string; intervals: Record<string, string>; syncing: boolean; market: Market
  /** 主图当前周期、主图可选的周期（state.intervals）与切换；共振行据此可点。 */
  interval: string; chartIntervals: readonly string[]; onPickInterval: (interval: string) => void
  perpEnabled: boolean; perpSymbols: string[]
  /** 当前交易对在交易所 24h 行情里的一行（/api/crypto/symbols）；取不到时为 null。 */
  item: CryptoSymbolItem | null; itemVenue: string; itemAt: number; itemError: string
  onChanged: () => void
  /** 打开下方面板的“合约指标”。 */
  onOpenPerp: () => void
}) {
  const [signals, setSignals] = useState<CryptoResonance | null | undefined>(undefined)
  const perp = perpVenue !== undefined
  const [funding, setFunding] = useState<CryptoFunding | null | undefined>(undefined)
  useVisibilityPoll(({ active }) => api.cryptoResonance(symbol).then((r) => { if (active()) setSignals(r) }, () => { if (active()) setSignals(null) }), 60_000, { immediate: true, key: `${symbol}|${syncing}` })
  useEffect(() => { if (perp) setFunding(undefined) }, [perp])
  useVisibilityPoll(({ active }) => api.cryptoFunding(symbol).then((r) => { if (active()) setFunding(r.funding) }, () => { if (active()) setFunding(null) }), perp ? null : 5 * 60_000, { immediate: true, key: symbol })

  const up = market === 'cn' ? 'up' : 'us-up'
  const down = market === 'cn' ? 'down' : 'us-down'
  const dirClass = (d: CryptoDirection) => (d === 'up' ? up : d === 'down' ? down : 'text-[var(--ink-3)]')
  const alignment = !signals?.ready ? '' : signals.up === signals.down ? '方向分化' : `${signals.up > signals.down ? '偏多' : '偏空'} ${Math.max(signals.up, signals.down)}/${signals.ready}`
  const perpState = perpViewState(symbol, perpEnabled, perpSymbols)
  const levels = keyLevels(item)

  const resonance = (
    <Panel title={perp ? '默认现货 · 多周期共振' : '多周期共振'} meta={alignment} helpKey="crypto-resonance" data-ux-block="crypto-resonance" className={RAIL_PANEL}
      loading={signals === undefined} loadingLabel="读取本地指标…">
      {signals === null && <MissingBlock reason="本地周期指标暂时算不出来" action={null} />}
      {/* 刚加入的交易对本地还没有 K 线：一行原因，不画四格“—”。 */}
      {signals && !signals.ready && <MissingBlock reason="本地 K 线还在回填，回填后出现各周期方向" action={null} />}
      {signals && signals.ready > 0 && <ul className="crypto-reso">
        {signals?.periods.map((p) => {
          const name = intervals[p.interval] ?? p.interval
          const tip = p.trend === 'unavailable' ? '本地 K 线还不够算这个周期（回填后出现）' : p.asOf ? `截至 ${beijingStamp(new Date(p.asOf).getTime())}（北京时间）` : ''
          const pick = resonancePick(p.interval, chartIntervals)
          const body = <>
            <span className="crypto-reso-iv">{name}</span>
            <strong className={dirClass(p.trend)}>{dirLabel[p.trend]}</strong>
            <span className="mono">RSI {p.rsi == null ? '—' : Math.round(p.rsi)}</span>
            <span>MACD <span className={dirClass(p.macd)}>{dirLabel[p.macd]}</span></span>
          </>
          return (
            <li key={p.interval}>
              {pick.ok
                ? <button type="button" className="crypto-reso-row" aria-pressed={p.interval === interval} onClick={() => onPickInterval(p.interval)}
                  title={[tip, p.interval === interval ? '主图正在看这个周期' : `点一下主图切到${name}`].filter(Boolean).join('；')}>{body}</button>
                : <div className="crypto-reso-row" data-disabled="" title={[tip, pick.reason].filter(Boolean).join('；')}>{body}</div>}
            </li>
          )
        })}
      </ul>}
    </Panel>
  )
  const keyLevelsPanel = (
    <Panel title={perp ? '现货 24h 关键位' : '24h 关键位'} meta={item && itemAt ? `${venueLabel(itemVenue)} · ${beijingStamp(itemAt).slice(11)}` : undefined} helpKey="crypto-keylevels" data-ux-block="crypto-keylevels" className={RAIL_PANEL}>
      {levels.length > 0
        ? <dl className="crypto-levels">
          {levels.map((l) => (
            <div key={l.key}>
              <dt>{l.label}</dt>
              <dd className={`mono ${l.tone === 'up' ? up : l.tone === 'down' ? down : ''}`}>{l.value}</dd>
            </div>
          ))}
        </dl>
        : <MissingBlock reason={itemError || '交易所 24h 行情暂时取不到'} action={null} />}
    </Panel>
  )

  if (perp) return (
    <div className="crypto-rail">
      <button type="button" className="hidden border-b border-[var(--line)] px-3 py-3 text-left text-xs text-[var(--accent)] lg:block" onClick={onOpenPerp}>
        {perpVenue && venueLabel(perpVenue)} 永续 · 查看最近结算 ›
      </button>
      <details>
        <summary className="cursor-pointer px-3 py-3 text-xs text-[var(--ink-2)]">现货参考 · 共振与关键位</summary>
        {resonance}
        {keyLevelsPanel}
      </details>
    </div>
  )

  return (
    <div className="crypto-rail">
      {resonance}
      <Panel title="资金费率" meta={funding ? `${venueLabel(funding.source)} · 接口报价` : undefined} helpKey="crypto-funding" data-ux-block="crypto-funding" className={RAIL_PANEL}
        loading={funding === undefined}>
        <div className="grid gap-2 px-3 py-2.5 text-xs">
          {funding
            ? <div className="flex flex-wrap items-baseline justify-between gap-2">
              <span className={`mono font-semibold ${funding.rate > 0 ? up : funding.rate < 0 ? down : ''}`} style={{ fontSize: 'var(--text-xl)' }}>{signedPct(funding.rate, 4)}</span>
              <span className="text-[var(--ink-2)]">年化 <span className="mono">{signedPct(funding.annual, 2)}</span></span>
              {funding.hours > 0 && <span className="w-full text-[var(--ink-3)]">{funding.hours} 小时结算一次</span>}
            </div>
            : <MissingBlock reason="交易所资金费率暂时取不到" action={null} />}
          {perpState === 'ready'
            ? <div className="flex flex-wrap items-center gap-2">
              <DerivativesBadges signals={signals?.derivatives?.signals} />
              <button type="button" className="btn h-7 px-2.5 text-xs" onClick={onOpenPerp}>持仓量与多空比 →</button>
            </div>
            : <div className="grid gap-1.5 border-t border-dashed border-[var(--line)] pt-2 text-[var(--ink-2)]" data-ux-block="crypto-perp-setup">
              <span>{perpState === 'off' ? '永续行情还没开启' : '这个币还不在永续品种里'}</span>
              <span>开启后同步持仓量、多空比与基差</span>
              <span>默认用 OKX 公共行情，只看不下单</span>
              <PerpEnableButton symbol={symbol} perpEnabled={perpEnabled} perpSymbols={perpSymbols} onChanged={onChanged} className="btn btn-primary h-7 justify-self-start px-2.5 text-xs" />
            </div>}
        </div>
      </Panel>
      {keyLevelsPanel}
    </div>
  )
}
