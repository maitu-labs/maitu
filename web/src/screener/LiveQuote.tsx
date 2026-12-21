import { useEffect, useMemo } from 'react'
import { quoteStatusApi } from '../api/endpoints'
import { fmtNumber } from '../fmt'
import { quoteKey, useQuoteFeed, useQuoteSnap } from '../hooks/quoteStore'
import { useQuery } from '../hooks/useQuery'
import { FlashCell } from '../ui/FlashCell'
import { useMarketStatus } from '../ui/MarketStatus'
import { liveFeedCap, liveFeedItems, showLiveColumns } from './liveModel'

// v7 W4（方案 5.5）：交易时段选股表当前页的“现价、今日涨跌”。取全站共享的实时推流（与看盘页同一份快照），
// 只订阅当前页前 25 只；不在交易时段时不订阅、也不显示这两列（换成“收盘价（日期）”）。

/**
 * 交易时段开关。市场状态的钩子每秒走一次时钟，放在这个不渲染任何东西的小组件里，
 * 只在“是否交易时段”变了时通知选股页，整页不跟着每秒重绘。
 */
export function LiveGate({ historical, onChange }: { historical: boolean; onChange: (live: boolean) => void }) {
  const { status } = useMarketStatus()
  const live = showLiveColumns(status, historical)
  useEffect(() => { onChange(live) }, [live, onChange])
  return null
}

/** 订阅当前页的行情；返回实际订阅了哪些证券（kind:code），没订阅的行写原因。 */
export function useScreenerLiveFeed(rows: readonly { kind: string; code: string }[], enabled: boolean): ReadonlySet<string> {
  const status = useQuery<{ enabled: boolean }>(enabled ? 'quote-engine-status' : null, () => quoteStatusApi.get(), { staleMs: 600_000 })
  // 引擎状态还没读到时先不订（避免没开引擎时一下订满，整条推流被拒）；读不到按没开引擎少订。
  const engine: boolean | null | undefined = status.data ? status.data.enabled : status.error ? null : undefined
  const items = useMemo(() => (enabled && engine !== undefined ? liveFeedItems(rows, liveFeedCap(engine === true)) : []), [enabled, engine, rows])
  useQuoteFeed(items, { fallbackMs: 15_000, fallbackLimit: 0 })
  return useMemo(() => new Set(items.map((it) => quoteKey(it.kind, it.code))), [items])
}

const digits = (kind: string) => (kind === 'fund' ? 3 : 2)
const NOT_SUBSCRIBED = '超出当前页的实时订阅上限（开了行情引擎时每页前 25 只，没开时前 12 只）：翻到这一行所在的页，或把每页条数调回 25'

/** 现价（跳价闪烁）。data-live-price 是数值、data-live-sec 是哪只证券（kind:code），供全站价格一致性检查（方案 7.2）。 */
export function LivePrice({ kind, code, subscribed }: { kind: string; code: string; subscribed: boolean }) {
  const snap = useQuoteSnap(subscribed ? quoteKey(kind, code) : null)
  if (!subscribed) return <span className="muted text-[11px]" title={NOT_SUBSCRIBED}>未订阅</span>
  if (!snap || !(snap.price > 0)) return <span className="muted text-[11px]">取价中</span>
  return (
    <FlashCell value={snap.price} className="mono">
      <span data-live-price={snap.price} data-live-sec={`${kind}:${code}`} title={snap.time ? `行情时间 ${snap.time.slice(11, 19)}` : undefined}>{fmtNumber(snap.price, digits(kind))}</span>
    </FlashCell>
  )
}

/** 今日涨跌：现价相对昨收（与看盘页自选列表同一算法）。 */
export function LiveChange({ kind, code, subscribed }: { kind: string; code: string; subscribed: boolean }) {
  const snap = useQuoteSnap(subscribed ? quoteKey(kind, code) : null)
  if (!subscribed || !snap || !(snap.price > 0) || !(snap.preClose > 0)) return null
  const v = snap.price / snap.preClose - 1
  return <span className={`mono font-medium ${v > 0 ? 'up' : v < 0 ? 'down' : ''}`}>{`${v > 0 ? '+' : ''}${fmtNumber(v * 100, 2)}%`}</span>
}
