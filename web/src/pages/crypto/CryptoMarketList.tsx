import { useEffect, useRef, useState, type ReactNode } from 'react'
import { api, type CryptoSymbolItem, type CryptoTick, type CryptoTickerSnapshot } from '../../api'
import { fmtPairPrice, fmtTurnover, normalizeQuery, pairLabel, pairQuote, quickAddCandidates, splitPair, submitTarget } from '../../cryptoListModel'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import type { Market } from '../../marketPalette'
import { EmptyQuickStart } from '../../ui/EmptyQuickStart'
import { MarketList, type MarketListRow } from '../../ui/MarketList'
import { MissingBlock } from '../../ui/StateViews'
import type { HashHref } from '../../ui/stateViewsModel'
import { pageHref } from '../../navigationModel'
import { PROXY_SETTING_QUERY } from '../../predictSetupModel'

// v5 W5：加密页左栏（方案 5.5、6.4，主人 v5 反馈第 1 条）。分类：已关注 / USDT / 其他计价；搜索全部交易对；
// ★ 收藏（加入或取消关注）；已关注可以拖动排序；底部是 24h 成交额前 8 的快捷加入。
// 交易对清单与 24h 行情来自 /api/crypto/symbols（交易所公共接口，缓存 24 小时）；它取不到时只显示已关注列表并提示。
// 关注变化由页面写回 crypto.symbols（PATCH /api/config）并触发同步，这里只发回调。

type Tab = 'followed' | 'usdt' | 'other'
const LIST_LIMIT = 50
const SEARCH_LIMIT = 30
export const EXCHANGE_LIST_DOWN = '交易所列表暂时取不到'

export function CryptoMarketList({ symbols, active, ticks, snapshots, followedItems, venue, listError, palette, controls, perp, onSelect, onFollow, onUnfollow, onReorder }: {
  /** 已关注（crypto.symbols，按主人排的顺序）。 */
  symbols: string[]
  active: string
  ticks: Record<string, CryptoTick>
  snapshots: Record<string, CryptoTickerSnapshot>
  /** 已关注交易对在交易所 24h 行情里的行（页面按 symbols 精确取）。 */
  followedItems: Record<string, CryptoSymbolItem>
  /** 交易所选择（auto / binance / okx），清单跟着它取。 */
  venue: string
  /** 页面取已关注行情时的错误（取不到交易所列表）。 */
  listError: string
  palette: Market
  /** 列表上方的交易所与现货 / 永续切换（页面传入）。 */
  controls?: ReactNode
  perp: boolean
  onSelect: (symbol: string) => void
  /** 加入关注并打开。 */
  onFollow: (symbol: string) => void
  onUnfollow: (symbol: string) => void
  onReorder: (id: string, target: string) => void
}) {
  const [tab, setTab] = useState<Tab>('followed')
  const [query, setQuery] = useState('')
  const [usdt, setUsdt] = useState<CryptoSymbolItem[]>([])
  const [other, setOther] = useState<CryptoSymbolItem[] | null>(null)
  const [hits, setHits] = useState<CryptoSymbolItem[] | null>(null)
  const [searching, setSearching] = useState(false)
  const [error, setError] = useState('')
  const code = normalizeQuery(query)

  // USDT 榜（左栏“USDT”分类与底部快捷加入共用），交易所 24h 行情缓存约 2 分钟，这里 2 分钟取一次。
  useVisibilityPoll(({ active: alive }) => api.cryptoSymbols({ venue, quote: 'USDT', limit: LIST_LIMIT }).then(
    (r) => { if (alive()) { setUsdt(r.items); setError('') } },
    () => { if (alive()) setError(EXCHANGE_LIST_DOWN) },
  ), 120_000, { immediate: true, key: venue })

  // 其他计价：切到这个分类时才取。
  useEffect(() => { setOther(null) }, [venue])
  useEffect(() => {
    if (tab !== 'other' || other) return
    const ctrl = new AbortController()
    api.cryptoSymbols({ venue, quote: 'other', limit: LIST_LIMIT }, ctrl.signal).then((r) => setOther(r.items), () => { if (!ctrl.signal.aborted) setError(EXCHANGE_LIST_DOWN) })
    return () => ctrl.abort()
  }, [tab, other, venue])

  // 搜索：停顿 250ms 再请求；交易所列表取不到时退回只在已关注里找。
  useEffect(() => {
    if (!code) { setHits(null); setSearching(false); return }
    const ctrl = new AbortController()
    setSearching(true)
    const timer = window.setTimeout(() => {
      api.cryptoSymbols({ venue, q: code, limit: SEARCH_LIMIT }, ctrl.signal).then(
        (r) => { setHits(r.items); setSearching(false); setError('') },
        () => { if (!ctrl.signal.aborted) { setHits(null); setSearching(false); setError(EXCHANGE_LIST_DOWN) } },
      )
    }, 250)
    return () => { window.clearTimeout(timer); ctrl.abort() }
  }, [code, venue])

  const down = error || listError
  const followedRow = (symbol: string): MarketListRow => {
    const q = pairQuote(ticks[symbol], followedItems[symbol], snapshots[symbol])
    const quote = splitPair(symbol)?.quote
    return {
      id: symbol, code: pairLabel(symbol), price: fmtPairPrice(q.price, quote) || '—', change: q.change, starred: true,
    }
  }
  const itemRow = (it: CryptoSymbolItem): MarketListRow => {
    const followed = symbols.includes(it.symbol)
    if (followed) return followedRow(it.symbol)
    return { id: it.symbol, code: pairLabel(it.symbol), price: fmtPairPrice(it.last, it.quote) || '—', change: it.pct24h, starred: false }
  }

  // 交易所列表取不到（或还在等）时，搜索只在已关注里找。
  const rows: MarketListRow[] = code
    ? (hits ? hits.map(itemRow) : symbols.filter((s) => s.includes(code)).map(followedRow))
    : tab === 'usdt' ? usdt.map(itemRow)
      : tab === 'other' ? (other ?? []).map(itemRow)
        : symbols.map(followedRow)

  // MarketList 的 ↑↓ / Home / End 也会调 onSelect：键盘浏览 USDT 榜或搜索结果时不能顺手把每一行都加进关注，
  // 所以键盘移到未关注的行只移焦点；点击、★、搜索框回车和快捷加入才加入。
  const keyNav = useRef(false)
  const pick = (row: MarketListRow) => {
    if (symbols.includes(row.id)) onSelect(row.id)
    else if (!keyNav.current) onFollow(row.id)
  }
  const star = (row: MarketListRow) => (symbols.includes(row.id) ? onUnfollow(row.id) : onFollow(row.id))
  const submit = () => {
    const target = submitTarget(hits ?? [], query)
    if (!target) return
    setQuery('')
    pick({ id: target.symbol, code: target.symbol })
  }

  const candidates = quickAddCandidates(usdt, symbols)
  const tabs = [
    { key: 'followed', label: '已关注', count: symbols.length },
    { key: 'usdt', label: 'USDT' },
    { key: 'other', label: '其他计价' },
  ]
  const exchangeTab = !code && tab !== 'followed'
  const empty = down && (exchangeTab || code)
    ? <MissingBlock reason={`${down}，只能在已关注里找`} action={{ label: '检查代理', href: pageHref('settings', PROXY_SETTING_QUERY) as HashHref }} />
    : code
      ? <p className="mlist-note" role="status">{searching ? '正在搜索…' : `没有找到 ${query.trim()}`}</p>
      : exchangeTab ? <p className="mlist-note" role="status">正在读取交易所列表…</p> : null

  return (
    <div className="crypto-list" data-ux-block="crypto-list"
      onKeyDownCapture={(e) => { keyNav.current = ['ArrowUp', 'ArrowDown', 'Home', 'End'].includes(e.key) }}
      onPointerDownCapture={() => { keyNav.current = false }}>
      <MarketList
        market="crypto"
        palette={palette === 'us' ? 'us' : 'cn'}
        aria-label="加密交易对"
        rows={rows}
        activeId={active}
        onSelect={pick}
        onStar={star}
        onReorder={!code && tab === 'followed' ? onReorder : undefined}
        tabs={tabs}
        tab={tab}
        onTabChange={(key) => setTab(key as Tab)}
        search={{ value: query, onChange: setQuery, onSubmit: submit, placeholder: '搜索或添加，如 DOGE', label: '搜索全部交易对' }}
        header={<>{controls}
          {perp && <span className="px-3 pt-1.5 text-xs text-[var(--ink-2)]">现货参考</span>}
          {down && !exchangeTab && !code && <p className="mlist-note crypto-list-down" role="status">{down}</p>}
        </>}
        empty={empty}
        footer={!code && candidates.length > 0
          ? <EmptyQuickStart label="快捷加入" items={candidates.map((it) => ({
            key: it.symbol, label: it.base, title: `${pairLabel(it.symbol)} · 24h 成交额 ${fmtTurnover(it.quoteVolume24h, it.quote)}`, onClick: () => onFollow(it.symbol),
          }))} />
          : undefined}
      />
    </div>
  )
}
