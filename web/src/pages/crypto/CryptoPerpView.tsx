import { useState } from 'react'
import { Power } from 'lucide-react'
import { api } from '../../api'
import { CryptoPerpPanel } from './CryptoPerpPanel'
import { panelVenue, perpEnableValue, perpInsightSubject, perpViewState } from './cryptoPerp'
import { venueLabel } from './cryptoVenue'
import { pairLabel } from '../../cryptoListModel'
import { useConfigPatch } from '../../hooks/useConfigPatch'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import type { Market } from '../../marketPalette'
import { AIInsightCard } from '../../ui/AIInsight'
import { useToast } from '../../ui/Feedback'

// v4 P15 → v5 W5：永续不再是单独一页（方案 5.3、6.4）。这里提供三样东西给加密页：
//   - requestCryptoSync / useCryptoSyncQueue：改了关注或永续配置后同步一轮（正在同步时排队等这一轮结束）；
//   - usePerpEnable + PerpEnableButton：右栏资金费率卡里的“开启永续”（PATCH /api/config，即时生效、5 秒可撤销）；
//   - CryptoPerpView：下方面板“合约指标”标签的正文（一句话解读 + 合约指标面板）。

/**
 * 请求同步一轮加密行情：正在同步时不重复请求（避免 409），返回 running，由调用方等这一轮结束再请求——
 * 正在跑的这一轮是改配置之前拍下的，不含新品种。
 */
export async function requestCryptoSync(): Promise<'started' | 'running'> {
  const st = await api.crypto()
  if (st.configured && st.status.running) return 'running'
  try { await api.syncCrypto() } catch { return 'running' } // 极少数情况下两次请求之间刚好开始了一轮
  return 'started'
}

/** 同步一轮；正在同步时排队，每 5 秒看一次，等上一轮结束再请求。queued 为 true 表示还在排队。 */
export function useCryptoSyncQueue(onStarted: () => void) {
  const [queued, setQueued] = useState(false)
  useVisibilityPoll(async () => {
    try { if (await requestCryptoSync() === 'started') { setQueued(false); onStarted() } } catch { /* 下次再试 */ }
  }, queued ? 5000 : null)
  const request = async () => {
    try {
      if (await requestCryptoSync() === 'running') setQueued(true)
      else onStarted()
    } catch { setQueued(true) }
  }
  return { queued, request }
}

/** 开启永续 / 把当前币种加进永续品种。 */
export function usePerpEnable(symbol: string, perpSymbols: string[], onChanged: () => void) {
  const [busy, setBusy] = useState(false)
  const toast = useToast()
  const apply = useConfigPatch(() => onChanged())
  const sync = useCryptoSyncQueue(onChanged)

  const enable = async () => {
    setBusy(true)
    try {
      const cfg = (await api.appConfig()).config
      const raw = cfg.crypto?.perp
      if (await apply({ path: 'crypto.perp', value: perpEnableValue(raw), previous: { enabled: false }, undoValue: () => ({ enabled: false }), label: '加密永续合约行情' })) {
        await sync.request()
      }
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
      onChanged()
    }
  }
  const addSymbol = async () => {
    setBusy(true)
    try {
      const next = [...perpSymbols, symbol]
      if (await apply({ path: 'crypto.perp.symbols', value: next, previous: perpSymbols, label: '永续监控品种', valueText: next.join('、') })) {
        await sync.request()
      }
    } finally {
      setBusy(false)
      onChanged()
    }
  }
  return { busy, enable, addSymbol }
}

/** 永续没开（或当前币种不在永续品种里）时的按钮：开启永续 / 把它加到永续品种。 */
export function PerpEnableButton({ symbol, perpEnabled, perpSymbols, onChanged, className = 'btn btn-primary' }: {
  symbol: string; perpEnabled: boolean; perpSymbols: string[]; onChanged: () => void; className?: string
}) {
  const state = perpViewState(symbol, perpEnabled, perpSymbols)
  const { busy, enable, addSymbol } = usePerpEnable(symbol, perpSymbols, onChanged)
  if (state === 'ready') return null
  return (
    <button type="button" className={className} disabled={busy || !symbol} onClick={() => { void (state === 'off' ? enable() : addSymbol()) }}>
      <Power className="h-3.5 w-3.5" aria-hidden="true" />
      {busy ? '正在开启…' : state === 'off' ? '开启永续' : `把 ${pairLabel(symbol)} 加到永续`}
    </button>
  )
}

/** 下方面板“合约指标”：永续可用时显示一句话解读与合约指标面板；否则一行原因 + 开启按钮。 */
export function CryptoPerpView({ symbol, perpEnabled, perpSymbols, perpVenues, pageVenue, perpVenue, comparison, onCompare, market, onChanged }: {
  symbol: string; perpEnabled: boolean; perpSymbols: string[]; perpVenues: string[]; pageVenue: string; market: Market
  perpVenue?: string; comparison: string; onCompare: (venue: string) => void; onChanged: () => void
}) {
  const state = perpViewState(symbol, perpEnabled, perpSymbols)
  if (state !== 'ready') {
    return (
      <div className="flex flex-wrap items-center gap-3 px-3 py-3 text-xs text-[var(--ink-2)]" data-ux-block="crypto-perp-setup" data-empty="">
        <span>{state === 'off' ? '永续合约行情还没开启：开了才有持仓量、多空比与基差。' : `${pairLabel(symbol)} 还不在永续监控品种里。`}</span>
        <PerpEnableButton symbol={symbol} perpEnabled={perpEnabled} perpSymbols={perpSymbols} onChanged={onChanged} className="btn h-7 px-2.5 text-xs" />
      </div>
    )
  }

  const primary = panelVenue(pageVenue, perpVenues, perpVenue)
  if (!primary) {
    const source = perpVenue || (pageVenue !== 'auto' ? pageVenue : '')
    return <p className="p-3 text-xs text-[var(--ink-2)]" role="status">
      {source ? `暂无 ${venueLabel(source)} · ${pairLabel(symbol)} 永续合约数据` : '主图交易所尚未确定，暂无合约数据'}
    </p>
  }
  const venue = perpVenues.includes(comparison) ? comparison : primary
  const subject = perpInsightSubject(symbol, venue)
  return (
    <div className="grid gap-2 p-2">
      {!perpVenue && <div className="overflow-x-clip">
        <AIInsightCard key={subject} kind="crypto_derivatives" subject={subject} title="资金费率与多空比说明了什么" />
      </div>}
      <CryptoPerpPanel key={`${perpVenue ?? 'spot'}:${subject}`} symbol={symbol} venue={venue} perpVenue={perpVenue}
        perpVenues={perpVenues} onVenue={onCompare} market={market} />
      {perpVenue && <PerpInsight key={subject} subject={subject} />}
    </div>
  )
}

// 解读会引用生成时的费率，收起时不加载，避免与最新结算并列。
function PerpInsight({ subject }: { subject: string }) {
  const [requested, setRequested] = useState(false)
  return <details className="overflow-x-clip" onToggle={e => { if (e.currentTarget.open) setRequested(true) }}>
    <summary className="cursor-pointer px-2 py-1 text-xs text-[var(--ink-2)]">资金费率与多空比解读</summary>
    {requested && <AIInsightCard kind="crypto_derivatives" subject={subject} title="资金费率与多空比说明了什么" />}
  </details>
}
