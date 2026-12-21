import { useMemo } from 'react'
import { quoteStatusApi } from '../api/endpoints'
import { fmtNumber } from '../fmt'
import { quoteKey, useQuoteFeed, useQuoteSnap } from '../hooks/quoteStore'
import { useQuery } from '../hooks/useQuery'
import { FlashCell } from '../ui/FlashCell'
import { liveFeedCap, liveFeedItems } from './liveModel'

// v7 W4（方案 5.5）：交易时段选股表当前页的“现价、今日涨跌”。取全站共享的实时推流（与看盘页同一份快照），
// 只订阅当前页前 25 只；不在交易时段时不订阅、也不显示这两列（换成“收盘价（日期）”）。

/** 订阅当前页的行情；返回实际订阅了哪些证券（kind:code），没订阅的行显示“—”。 */
export function useScreenerLiveFeed(rows: readonly { kind: string; code: string }[], enabled: boolean): ReadonlySet<string> {
  const status = useQuery<{ enabled: boolean }>(enabled ? 'quote-engine-status' : null, () => quoteStatusApi.get(), { staleMs: 600_000 })
  // 引擎状态还没读到时先不订（避免没开引擎时一下订满，整条推流被拒）；读不到按没开引擎少订。
  const engine: boolean | null | undefined = status.data ? status.data.enabled : status.error ? null : undefined
  const items = useMemo(() => (enabled && engine !== undefined ? liveFeedItems(rows, liveFeedCap(engine === true)) : []), [enabled, engine, rows])
  useQuoteFeed(items, { fallbackMs: 15_000, fallbackLimit: 0 })
  return useMemo(() => new Set(items.map((it) => quoteKey(it.kind, it.code))), [items])
}

const digits = (kind: string) => (kind === 'fund' ? 3 : 2)

/** 现价（跳价闪烁）。data-live-price 标出是哪只证券，供全站价格一致性检查（方案 7.2）。 */
export function LivePrice({ kind, code, subscribed }: { kind: string; code: string; subscribed: boolean }) {
  const snap = useQuoteSnap(subscribed ? quoteKey(kind, code) : null)
  if (!subscribed) return <span className="muted" title="只订阅当前页前 25 只的实时行情">—</span>
  if (!snap || !(snap.price > 0)) return <span className="muted">—</span>
  return (
    <FlashCell value={snap.price} className="mono">
      <span data-live-price={`${kind}:${code}`} title={snap.time ? `行情时间 ${snap.time.slice(11, 19)}` : undefined}>{fmtNumber(snap.price, digits(kind))}</span>
    </FlashCell>
  )
}

/** 今日涨跌（相对昨收；快照里的 changePct 是小数）。 */
export function LiveChange({ kind, code, subscribed }: { kind: string; code: string; subscribed: boolean }) {
  const snap = useQuoteSnap(subscribed ? quoteKey(kind, code) : null)
  if (!subscribed || !snap || !(snap.price > 0) || !(snap.preClose > 0)) return <span className="muted">—</span>
  const v = snap.changePct
  return <span className={`mono font-medium ${v > 0 ? 'up' : v < 0 ? 'down' : ''}`}>{`${v > 0 ? '+' : ''}${fmtNumber(v * 100, 2)}%`}</span>
}
