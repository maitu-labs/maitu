import { useState } from 'react'
import type { CustomTarget } from '../../../api'
import { cryptoTarget } from './cryptoTarget'

// 自定义策略的加密标的选择：交易对 + 交易所 + 现货 / 永续，只读本地已同步的 1d K 线回测。
export default function CryptoTargetPicker({ current, onPick }: { current: CustomTarget; onPick: (t: CustomTarget) => void }) {
  const isCrypto = current.kind === 'crypto'
  const [symbol, setSymbol] = useState(isCrypto ? current.code : 'BTCUSDT')
  const [venue, setVenue] = useState(isCrypto ? current.venue ?? '' : '')
  const [market, setMarket] = useState<'spot' | 'perp'>(isCrypto && current.market === 'perp' ? 'perp' : 'spot')
  const target = cryptoTarget(symbol, venue, market)
  return (
    <div className="inline-flex flex-wrap items-center gap-1.5" role="group" aria-label="加密标的">
      <input aria-label="加密交易对" list="crypto-symbol-options" value={symbol} onChange={(e) => setSymbol(e.target.value)}
        className="mono h-7 w-24 rounded-lg border border-[var(--line-strong)] bg-[var(--bg-subtle)] px-2 text-xs text-[var(--ink)]" />
      <datalist id="crypto-symbol-options">
        {['BTCUSDT', 'ETHUSDT', 'SOLUSDT', 'XRPUSDT'].map((s) => <option key={s} value={s} />)}
      </datalist>
      <select aria-label="加密交易所" value={venue} onChange={(e) => setVenue(e.target.value)}>
        <option value="">自动选交易所</option>
        <option value="okx">OKX</option>
        <option value="binance">币安</option>
      </select>
      <select aria-label="现货或永续" value={market} onChange={(e) => setMarket(e.target.value === 'perp' ? 'perp' : 'spot')}>
        <option value="spot">现货</option>
        <option value="perp">永续</option>
      </select>
      <button type="button" className="btn h-7 px-2 text-xs" disabled={!target} title={target ? undefined : '交易对格式如 BTCUSDT'} onClick={() => target && onPick(target)}>用加密标的</button>
    </div>
  )
}
