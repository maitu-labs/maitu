import { useEffect, useMemo, useState } from 'react'
import { quoteStatusApi } from '../api/endpoints'
import { fmtNumber } from '../fmt'
import { quoteKey, quoteStore, useQuoteFeed, useQuoteSnap } from '../hooks/quoteStore'
import { useStreamStatus } from '../hooks/streamHub'
import { useQuery } from '../hooks/useQuery'
import { FlashCell } from '../ui/FlashCell'
import { noTradeNote, quoteChange } from '../quoteChange'
import { beijingDate } from '../tdxView'
import { useMarketStatus } from '../ui/MarketStatus'
import { NO_QUOTE_AFTER_MS, liveBasisText, pricedBasisText, liveFeedCap, liveFeedItems, liveFeedState, closeBasisText, haltedToday, priceMode, stalledText, type PriceMode } from './liveModel'

// v7 W4（方案 5.5）：交易时段选股表当前页的“现价、今日涨跌”。取全站共享的实时推流（与看盘页同一份快照），
// 只订阅当前页前 25 只；不在交易时段时不订阅、也不显示这两列（换成“收盘价（日期）”）。
// 推流断开（重连中、降级）时两列变灰，表头口径后面写“推送中断，价格停在 hh:mm:ss”，恢复后自动变回。

/**
 * 价格列口径的开关。市场状态的钩子每秒走一次时钟，放在这个不渲染任何东西的小组件里，
 * 只在口径（盘中 / 收盘后 / 其他）或日期变了时通知选股页，整页不跟着每秒重绘。
 */
export function LiveGate({ historical, onChange }: { historical: boolean; onChange: (mode: PriceMode, today: string) => void }) {
  const { status } = useMarketStatus()
  const mode = priceMode(status, historical)
  const today = status?.date ?? ''
  useEffect(() => { onChange(mode, today) }, [mode, today, onChange])
  return null
}

/**
 * 当前页的订阅：keys 是实际订阅了哪些证券（kind:code）；settled 表示订阅已超过 8 秒，还没快照的写“无报价”。
 * closedDay：收盘后为今天的日期（价格已定格，推流断了也不算停住；快照不是今天的写“停牌”），盘中为空。
 */
export type LiveFeed = { keys: ReadonlySet<string>; settled: boolean; closedDay: string }

/** 订阅当前页的行情（翻页、改条件时退订旧的）。 */
export function useScreenerLiveFeed(rows: readonly { kind: string; code: string }[], mode: PriceMode, today: string): LiveFeed {
  const enabled = mode !== ''
  const closedDay = mode === 'close' ? today : ''
  const status = useQuery<{ enabled: boolean }>(enabled ? 'quote-engine-status' : null, () => quoteStatusApi.get(), { staleMs: 600_000 })
  // 引擎状态还没读到时先不订（避免没开引擎时一下订满，整条推流被拒）；读不到按没开引擎少订。
  const engine: boolean | null | undefined = status.data ? status.data.enabled : status.error ? null : undefined
  const items = useMemo(() => (enabled && engine !== undefined ? liveFeedItems(rows, liveFeedCap(engine === true)) : []), [enabled, engine, rows])
  useQuoteFeed(items, { fallbackMs: 15_000, fallbackLimit: 0 })
  const keys = useMemo(() => new Set(items.map((it) => quoteKey(it.kind, it.code))), [items])
  // 订阅集合变了重新计时；到点后没快照的格子改写“无报价”（停牌、长期无成交）。
  const [settledFor, setSettledFor] = useState<ReadonlySet<string> | null>(null)
  useEffect(() => {
    if (!keys.size) return
    const t = window.setTimeout(() => setSettledFor(keys), NO_QUOTE_AFTER_MS)
    return () => window.clearTimeout(t)
  }, [keys])
  return useMemo(() => ({ keys, settled: settledFor === keys, closedDay }), [keys, settledFor, closedDay])
}

/** 推流是否中断、价格停在哪一刻（按这一页订阅的快照取最新行情时间）。 */
function useFeedState(keys: ReadonlySet<string>) {
  const status = useStreamStatus()
  // 状态一变就重算；中断后快照不再更新，取到的就是停住的那一刻。
  return useMemo(() => liveFeedState(status, [...keys].map((k) => quoteStore.get(k)?.time)), [status, keys])
}

/** 结果表头旁常驻的口径句；推流中断时后面接“推送中断，价格停在 hh:mm:ss”。 */
export function LiveBasis({ asOf, feed, priceAt = '' }: { asOf: string | undefined; feed: LiveFeed; priceAt?: string }) {
  const state = useFeedState(feed.keys)
  if (feed.closedDay) {
    const text = priceAt ? pricedBasisText(asOf, priceAt) : closeBasisText(asOf, feed.closedDay)
    return text ? <span className="text-xs text-[var(--ink-2)]" data-close-basis="">{text}</span> : null
  }
  return (
    <span className="text-xs text-[var(--ink-2)]" data-live-basis="">
      {priceAt ? pricedBasisText(asOf, priceAt) : liveBasisText(asOf)}
      {state.stalled && <span className="ml-1.5 font-medium text-[var(--warn)]" role="status" data-live-stalled="">{stalledText(state)}</span>}
    </span>
  )
}

/** 停牌：行情源标明停牌，或收盘后报价的日期还不是今天。价格格写“停牌”，涨跌留空。 */
const isHalted = (snap: { halted?: boolean; date: string } | undefined, feed: LiveFeed): boolean => !!snap?.halted || (!!feed.closedDay && haltedToday(snap?.date, feed.closedDay))

const digits = (kind: string) => (kind === 'fund' ? 3 : 2)
const NOT_SUBSCRIBED = '超出当前页的实时订阅上限（开了行情引擎时每页前 25 只，没开时前 12 只）：翻到这一行所在的页，或把每页条数调回 25'
const STALE = 'text-[var(--ink-3)]'

/** 现价（跳价闪烁）。data-live-price 是数值、data-live-sec 是哪只证券（kind:code），供全站价格一致性检查（方案 7.2）。 */
export function LivePrice({ kind, code, feed }: { kind: string; code: string; feed: LiveFeed }) {
  const key = quoteKey(kind, code)
  const subscribed = feed.keys.has(key)
  const snap = useQuoteSnap(subscribed ? key : null)
  const stalled = liveFeedState(useStreamStatus(), []).stalled && !feed.closedDay
  if (!subscribed) return <span className="muted" title={NOT_SUBSCRIBED}>—</span>
  if (isHalted(snap, feed)) return <span className="muted text-[11px]" title="今天停牌，没有成交">停牌</span>
  if (!snap || !(snap.price > 0)) {
    return feed.settled
      ? <span className="muted text-[11px]" title="订阅后几秒内没有收到这只证券的行情：可能停牌或暂无成交">无报价</span>
      : <span className="muted text-[11px]">取价中</span>
  }
  const time = snap.time ? snap.time.slice(11, 19) : ''
  return (
    <FlashCell value={stalled ? null : snap.price} className={`mono ${stalled ? STALE : ''}`}>
      <span data-live-price={snap.price} data-live-sec={`${kind}:${code}`} data-live-stale={stalled ? '' : undefined}
        title={stalled ? `推送中断，这是 ${time} 的价格` : time ? `行情时间 ${time}` : undefined}>{fmtNumber(snap.price, digits(kind))}</span>
    </FlashCell>
  )
}

/** 今日涨跌：现价相对昨收（与看盘页自选列表同一算法）。推流中断时变灰、不再分红绿。 */
export function LiveChange({ kind, code, feed }: { kind: string; code: string; feed: LiveFeed }) {
  const key = quoteKey(kind, code)
  const subscribed = feed.keys.has(key)
  const snap = useQuoteSnap(subscribed ? key : null)
  const stalled = liveFeedState(useStreamStatus(), []).stalled && !feed.closedDay
  if (!subscribed || !snap || isHalted(snap, feed)) return null // 停牌写在价格格里
  const change = quoteChange(snap)
  if (change.state === 'noTrade') return <span className="muted text-[11px]" title={noTradeNote(snap, beijingDate(Date.now())).price}>{change.text}</span>
  if (change.state !== 'value') return null
  const v = change.pct
  const tone = stalled ? STALE : v > 0 ? 'up' : v < 0 ? 'down' : ''
  return <span className={`mono font-medium ${tone}`}>{`${v > 0 ? '+' : ''}${fmtNumber(v * 100, 2)}%`}</span>
}
