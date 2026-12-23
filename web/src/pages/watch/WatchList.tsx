// v5 W3 左栏（方案 5.5、6.2）：自选 / 持仓 / 最近 / 指数 / ETF / 基金（场外），用共享的 MarketList 两行行项。
// 现价与涨跌按行订阅快照（只重绘那一格并闪 300ms）；有情况的行右侧 ●，原因来自 /api/home/my-day（悬停看）。
// ↑↓ 在当前分类里切换并直接打开（焦点不在输入框、分隔条、对话框时全页生效）；自选与持仓底部是汇总行。
// v7-W7：列表头“默认 / 涨幅 / 跌幅”排序（记在本地，每 5 秒按最新涨跌重排一次，↑↓ 按显示顺序走）；
// PageUp / PageDown 等同 ↑↓（按键与守卫复用 ui/terminalKeys）；没有推送名额的行约 30 秒批量取一次价（WatchPage 的 useQuotePoll）。
// P2-15：最后一次按键、点击或在行上移动鼠标 10 秒后恢复重排（sortHold.ts）。
import { lazy, memo, Suspense, useEffect, useMemo, useRef, useState } from 'react'
import { quoteKey, quoteStore, useNow, useQuoteSnap } from '../../hooks/quoteStore'
import { useStreamStatus } from '../../hooks/streamHub'
import { stalledNote } from '../../alertTargetModel'
import { fmtNumber } from '../../fmt'
import { isPreOpenQuote } from '../../preOpenQuote'
import { beijingDate } from '../../tdxView'
import { pageHref } from '../../navigationModel'
import type { FundInfo, WatchedFund, WatchPreviewItem } from '../../api/types'
import { FlashCell } from '../../ui/FlashCell'
import { MarketList, type MarketListRow } from '../../ui/MarketList'
import { SecShortName } from '../../ui/SecName'
import { EmptyState, type StateAction } from '../../ui/StateViews'
import { hashHref } from '../../ui/stateViewsModel'
import { cleanSecName } from '../../ui/secNameModel'
import { pctText } from '../../ui/terminalModel'
import { stepItem, TERMINAL_KEY_BLOCKERS, terminalKey } from '../../ui/terminalKeys'
import { readStorage, writeStorage } from '../../safeStorage'
import { engineCode, hasRealtime } from './liveModel'
import type { OtcFunds } from './otcFunds'
import { createSortHold, type SortHold } from './sortHold'
import { useVisibleRows } from './useVisibleRows'
import { isWatchRowTarget, keepOrder, latestQuoteDay, nextSortFreeze, noTrade, noTradeNote, parseWatchSort, priceDigits, sortFreezeApplies, sortWatchItems, WATCH_SORTS, summaryDay, summaryPct, watchSummary, type SecRef, type SortFreeze, type SummaryItem, type WatchSort } from './watchModel'
import { rowId, WATCH_CATS, type RowFlag, type WatchCat } from './watchTerminalModel'

/** qty：持仓数量（kind:code → 股数），有它时汇总行按持仓市值加权。 */
export type WatchGroup = { key: WatchCat; items: SecRef[]; qty?: Record<string, number> }

// v4 P14：粘贴代码批量加自选的弹窗只在点开时加载。
const PasteWatchDialog = lazy(() => import('../../onboarding/PasteWatchDialog'))

const signedPct = (v: number) => `${v > 0 ? '+' : v < 0 ? '−' : ''}${Math.abs(v * 100).toFixed(2)}%`

const SORT_KEY = 'mt-watch-sort'
const noVisible = () => {}
const LivePrice = memo(function LivePrice({ kind, code, fed }: { kind: string; code: string; fed: boolean }) {
  const realtime = hasRealtime(kind, code)
  const snap = useQuoteSnap(realtime ? quoteKey(kind, engineCode(kind, code)) : null)
  if (!realtime) return <span className="wait">无实时</span>
  if (snap?.feed === 'suspect') return <span className="wait" title="各行情源给出的价格都偏离本地收盘过大（疑似单位错误），暂不显示">报价待核</span>
  if (!snap || !(snap.price > 0)) return <span className="wait">取价中</span>
  if (!fed) return <span data-live-price={snap.price} data-live-sec={`${kind}:${code}`} data-live-from="poll" title={`行情时间 ${snap.time.slice(11, 19)}，约 30 秒更新一次`}>{snap.price.toFixed(priceDigits(kind))}</span>
  return <StreamPrice kind={kind} code={code} price={snap.price} time={snap.time} />
})

/** v7-W7：现价带 data-live-price（全站价格一致性检查）；推流中断时变灰，悬停写“推送中断，价格停在 hh:mm:ss”。 */
function StreamPrice({ kind, code, price, time }: { kind: string; code: string; price: number; time: string }) {
  const stalled = stalledNote(useStreamStatus(), time)
  return (
    <span data-live-price={price} data-live-sec={`${kind}:${code}`} data-live-stale={stalled ? '' : undefined} title={stalled || undefined} className={stalled ? 'text-[var(--ink-3)]' : undefined}>
      <FlashCell value={price}>{price.toFixed(priceDigits(kind))}</FlashCell>
    </span>
  )
}

const LiveChange = memo(function LiveChange({ kind, code }: { kind: string; code: string }) {
  const snap = useQuoteSnap(hasRealtime(kind, code) ? quoteKey(kind, engineCode(kind, code)) : null)
  if (snap?.halted) return <span className="wait">停牌</span>
  if (snap && noTrade(snap)) return <span className="wait" title={noTradeNote(snap, beijingDate(Date.now())).price}>无成交</span>
  if (!snap || !(snap.price > 0) || !(snap.preClose > 0) || isPreOpenQuote(snap.time)) return null
  const chg = (snap.price / snap.preClose - 1) * 100
  return <span className={chg > 0 ? 'up' : chg < 0 ? 'down' : ''}>{pctText(chg)}</span>
})

const contribText = (v: number) => `${v > 0 ? '+' : v < 0 ? '−' : ''}${Math.abs(v * 100).toFixed(2)}`

/** v4 P9：列表汇总行——当日加权涨跌（自选等权、持仓按市值加权）与贡献最大的 3 只；每 3 秒按最新快照重算。 */
function SummaryRow({ group, onOpen }: { group: WatchGroup; onOpen: (item: SecRef) => void }) {
  const now = useNow(3000)
  const snaps = group.items.map((it) => (hasRealtime(it.kind, it.code) ? quoteStore.get(quoteKey(it.kind, engineCode(it.kind, it.code))) : undefined))
  const quoteDay = latestQuoteDay(snaps.map((q) => q?.date))
  const items: SummaryItem[] = group.items.map((it, i) => {
    const snap = snaps[i]
    const pct = summaryPct(snap, quoteDay)
    const qty = group.qty?.[`${it.kind}:${it.code}`]
    return { kind: it.kind, code: it.code, name: cleanSecName(it.code, snap?.name || it.name), pct, weight: qty && snap && snap.price > 0 ? qty * snap.price : null }
  })
  const s = watchSummary(items, !!group.qty)
  const day = summaryDay(quoteDay, beijingDate(now))
  const tone = s.pct === null ? '' : s.pct > 0 ? 'up' : s.pct < 0 ? 'down' : ''
  return (
    <div className="wl-sum" data-ux-block="watchlist-summary" aria-label="列表汇总">
      <div className="wl-sum-main">
        <span className="k" title={s.weighted ? '按持仓数量 × 现价加权' : '自选没有仓位，按每只同等权重平均'}>{day === '今日' ? day : `${day} `}{s.weighted ? '加权' : '等权'}</span>
        <b className={`mono ${tone}`}>{s.pct === null ? '等待行情' : signedPct(s.pct)}</b>
        <span className="k mono">{s.quoted}/{s.total}</span>
      </div>
      {s.top.length > 0 && (
        <div className="wl-sum-top" title="对汇总涨跌的贡献（百分点）：权重 × 当日涨跌，几只相加等于汇总涨跌">
          <span className="k">贡献</span>
          {s.top.map((t) => (
            <button key={`${t.kind}:${t.code}`} type="button" onClick={() => onOpen({ kind: t.kind, code: t.code, name: t.name })} title={`${t.name || t.code} ${t.code}：${day} ${signedPct(t.pct)}，贡献 ${contribText(t.contrib)} 个百分点`}>
              <SecShortName code={t.code} name={t.name} className="n" /><span className={`mono ${t.contrib > 0 ? 'up' : 'down'}`}>{contribText(t.contrib)}</span>
            </button>
          ))}
        </div>
      )}
    </div>
  )
}

/** 基金分类上方：搜索场外基金添加、同步净值。取数与场外基金页相同。 */
function FundTools({ funds, query, hits, onAdd }: { funds: OtcFunds; query: string; hits: FundInfo[]; onAdd: (code: string) => void }) {
  const watched = funds.watched ?? []
  return (
    <div className="wl-fund" data-ux-block="otc-funds">
      {query.trim() && hits.length > 0 && (
        <ul className="wl-fund-hits" aria-label="基金搜索结果">
          {hits.slice(0, 6).map((f) => {
            const exists = watched.some((w) => w.code === f.code)
            return (
              <li key={f.code}>
                <span className="min-w-0 truncate" title={`${f.name} ${f.code}${f.type ? ` · ${f.type}` : ''}`}>{f.name} <span className="mono text-[var(--ink-3)]">{f.code}</span></span>
                <button type="button" className="btn btn-ghost h-6 px-2 text-xs" disabled={exists} onClick={() => onAdd(f.code)}>{exists ? '已添加' : '添加'}</button>
              </li>
            )
          })}
        </ul>
      )}
      {funds.configured && watched.length > 0 && (
        <div className="wl-fund-bar">
          <span className="k">场外 {watched.length} 只</span>
          <button type="button" className="btn btn-ghost h-6 px-2 text-xs" disabled={funds.running} onClick={funds.sync}>
            {funds.running ? '同步中…' : funds.infoCount === 0 ? '下载清单并同步' : '同步净值'}
          </button>
        </div>
      )}
      {funds.error && <p className="wl-fund-err" role="alert">{funds.error}</p>}
    </div>
  )
}

/** 今日涨跌（比率），排序用；没有快照、停牌或当天没有成交时为 null（排在最后）。 */
function pctOf(it: SecRef): number | null {
  if (!hasRealtime(it.kind, it.code)) return null
  const snap = quoteStore.get(quoteKey(it.kind, engineCode(it.kind, it.code)))
  return snap && !snap.halted && !isPreOpenQuote(snap.time) && !noTrade(snap) && snap.price > 0 && snap.preClose > 0 ? snap.price / snap.preClose - 1 : null
}

/** 列表头：排序切换；推流中断时写价格停在哪一刻（v7-W7）。 */
function ListHead({ sort, onSort, note }: { sort: WatchSort; onSort: (s: WatchSort) => void; note: string }) {
  return (
    <div className="wl-head" data-watch-part="list-sort">
      <div className="seg" role="group" aria-label="排序">
        {WATCH_SORTS.map((s) => (
          <button key={s.key} type="button" className={sort === s.key ? 'on' : ''} aria-pressed={sort === s.key} title={s.key === 'default' ? '按自选的顺序' : `今日${s.key === 'up' ? '涨幅从高到低' : '跌幅从深到浅'}（每 5 秒重排；在列表里点选、按键或移动鼠标时暂停，停下 10 秒后再排）`} onClick={() => onSort(s.key)}>{s.label}</button>
        ))}
      </div>
      {note && <span className="wl-feed-note" role="status">{note}</span>}
    </div>
  )
}

export function WatchList({ groups, cat, onCat, current, onOpen, flags, funds, watchedReady, holdOff, onWatchAdded, liveKeys = null, watchVisible = false, onVisible }: {
  groups: WatchGroup[]
  cat: WatchCat
  onCat: (key: WatchCat) => void
  current: { kind: string; code: string } | null
  onOpen: (item: SecRef) => void
  /** ● 标记（kind:code → 原因），来自 /api/home/my-day。 */
  flags: Map<string, RowFlag>
  funds: OtcFunds
  /** 自选是否已读到（没读到时显示“正在读取”）。 */
  watchedReady: boolean
  /** 模拟盘模块关闭（持仓分类按模拟盘计算）。 */
  holdOff: boolean
  /** v4 P14：空自选时粘贴代码批量添加，成功后把新证券放进列表。 */
  onWatchAdded: (items: WatchPreviewItem[]) => void
  /** v7-W7：在实时推送里的证券（quoteKey）；null 表示不限（全部按推送显示）。 */
  liveKeys?: Set<string> | null
  /** 列表比推送名额长时为 true：观察看得见的行并回报（rowId），名额优先给它们。 */
  watchVisible?: boolean
  onVisible?: (ids: string[]) => void
}) {
  const now = useNow(5000) // 名称同步中的行，等快照带回名称后补上；排序每 5 秒按最新涨跌重排
  const group = groups.find((g) => g.key === cat) ?? groups[0]
  const [sort, setSortState] = useState<WatchSort>(() => parseWatchSort(readStorage(SORT_KEY)))
  const setSort = (next: WatchSort) => { setSortState(next); writeStorage(SORT_KEY, next) }
  const sortable = cat !== 'fund'
  const fed = (it: SecRef) => !liveKeys || liveKeys.has(quoteKey(it.kind, engineCode(it.kind, it.code)))
  const raw = group?.items
  // ready：有行情的只数（切分类后行情陆续到齐时据此重排，H4 P1-3）
  const { sorted, ready } = useMemo(() => {
    const list = raw ?? []
    if (!sortable) return { sorted: list as SecRef[], ready: 0 }
    return { sorted: sortWatchItems(list, pctOf, sort) as SecRef[], ready: list.filter((it) => pctOf(it) != null).length }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- now：每 5 秒按 quoteStore 里的最新涨跌重排一次（行内价格各自订阅，不随之重绘）
  }, [raw, sort, sortable, now])
  // v7-W7 跟进（Fable 评审建议 1）：鼠标停在列表行上或键盘焦点在列表行上时暂停重排，按停下那一刻的顺序摆；离开后再按最新涨跌排。
  // H4 P1-3：只认列表行（分类标签、排序按钮上的焦点和悬停不算），否则点了分类后焦点留在标签上，冻结的是行情还没到时的顺序；
  // 换排序方式、换分类、有行情的只数变了（行情陆续到齐）时立即按新的顺序排一次，再接着暂停。
  // P2-15：暂停有时限，见 sortHold.ts（点过一行后焦点一直留在那里，以前会一直冻结）。
  const [holding, setHolding] = useState(false)
  const holdRef = useRef<SortHold | null>(null)
  useEffect(() => {
    const hold = createSortHold(setHolding, { setTimeout: (fn, ms) => window.setTimeout(fn, ms), clearTimeout: (id) => window.clearTimeout(id as number) })
    holdRef.current = hold
    return () => { hold.stop(); holdRef.current = null }
  }, [])
  const held = holding && sortable && sort !== 'default'
  const [frozen, setFrozen] = useState<SortFreeze | null>(null)
  useEffect(() => {
    setFrozen((f) => nextSortFreeze(f, held, { sort, cat, ready }, () => sorted.map(rowId)))
  }, [held, sort, cat, ready, sorted])
  const items = useMemo(() => (sortFreezeApplies(frozen, { sort, cat, ready }) ? keepOrder(sorted, frozen.ids, rowId) : sorted), [frozen, sort, cat, ready, sorted])
  const [pasting, setPasting] = useState(false)
  const [fq, setFq] = useState('')
  const [hits, setHits] = useState<FundInfo[]>([])
  const fundByCode = new Map<string, WatchedFund>((funds.watched ?? []).map((f) => [f.code, f]))

  // 基金搜索（与场外基金页相同的接口与节奏）
  const searchFunds = funds.search
  useEffect(() => {
    if (cat !== 'fund' || !fq.trim()) { setHits([]); return }
    let alive = true
    const t = window.setTimeout(() => { searchFunds(fq).then((r) => { if (alive) setHits(r) }, () => {}) }, 220)
    return () => { alive = false; window.clearTimeout(t) }
  }, [fq, cat, searchFunds])
  const addFund = (code: string) => { void funds.add(code).then((ok) => { if (ok) { setFq(''); setHits([]); onOpen({ kind: 'ofund', code, name: '' }) } }) }

  const latest = useRef({ items, current, onOpen })
  latest.current = { items, current, onOpen }
  // ↑↓ / PageUp PageDown 切换并打开（v7-W7 复用 ui/terminalKeys，与美股一致）：焦点在输入框、下拉、对话框、分隔条（↑↓ 调面板高度）里时不抢键；
  // MarketList 自己处理过的键（defaultPrevented）不再处理。分类、周期、页签这些标签栏只用 ←→，点过之后焦点留在那里 ↑↓ 仍然切股票。
  // 按显示顺序走（排序后的顺序）。
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement | null
      const blocked = !!t && (t.isContentEditable || !!t.closest(TERMINAL_KEY_BLOCKERS))
      const action = terminalKey(e, blocked, { step: true })
      if (action?.type !== 'step') return
      const { items: list, current: cur, onOpen: open } = latest.current
      const at = cur ? list.find((it) => it.kind === cur.kind && it.code === cur.code) : undefined
      const next = stepItem(list, at ?? (null as unknown as SecRef), action.delta)
      if (!next) return
      e.preventDefault()
      holdRef.current?.act()
      open(next)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  const rows: MarketListRow[] = items.map((it) => {
    const id = rowId(it)
    const snapName = hasRealtime(it.kind, it.code) ? quoteStore.get(quoteKey(it.kind, engineCode(it.kind, it.code)))?.name : ''
    const fund = it.kind === 'ofund' ? fundByCode.get(it.code) : undefined
    const otc = it.kind === 'ofund'
    return {
      id, code: it.code, name: cleanSecName(it.code, it.name || fund?.name || snapName),
      price: otc ? (fund?.count ? <span title="单位净值">{fmtNumber(fund.nav, 4)}</span> : <span className="wait">未同步</span>) : <LivePrice kind={it.kind} code={it.code} fed={fed(it)} />,
      changeText: otc ? (fund?.count ? <span title="最新净值日期">{fund.last.slice(5)}</span> : '') : <LiveChange kind={it.kind} code={it.code} />,
      flag: flags.get(id) ?? null,
    }
  })
  const byId = new Map(items.map((it) => [rowId(it), it]))
  // v7-W7：推流中断时列表头写“推送中断，价格停在 hh:mm:ss”（取列表里最新的一笔行情时间），行内价格变灰。
  const stream = useStreamStatus()
  const lastTime = stream === 'reconnecting' || stream === 'offline'
    ? items.reduce((t, it) => { const q = fed(it) && hasRealtime(it.kind, it.code) ? quoteStore.get(quoteKey(it.kind, engineCode(it.kind, it.code)))?.time ?? '' : ''; return q > t ? q : t }, '')
    : ''
  const headNote = stalledNote(stream, lastTime)
  const rootRef = useRef<HTMLDivElement>(null)
  useVisibleRows(rootRef, watchVisible && !!onVisible, items.map(rowId).join(','), onVisible ?? noVisible)

  const empty = (() => {
    const act = (label: string, href: string): StateAction => ({ label, href: hashHref(href) })
    switch (cat) {
      case 'watch':
        return watchedReady
          ? <EmptyState className="wl-empty" title="还没有自选" action={act('从选股方案添加', pageHref('screener'))} secondary={{ label: '粘贴代码添加', onClick: () => setPasting(true) }} />
          : <p className="mlist-note" role="status">正在读取自选…</p>
      case 'hold':
        return <EmptyState className="wl-empty" title={holdOff ? '模拟盘未启用' : '模拟盘里还没有持仓'} action={act(holdOff ? '去启用模拟盘' : '去模拟盘', pageHref('sim'))} />
      case 'recent':
        return <EmptyState className="wl-empty" title="还没有看过的证券" action={null} />
      case 'fund':
        if (funds.watched === null) return <p className="mlist-note" role="status">正在读取场外基金…</p>
        if (!funds.configured) return <EmptyState className="wl-empty" title="场外基金数据源未启用" action={act('去插件页启用', pageHref('plugins'))} />
        return <EmptyState className="wl-empty" title="还没有场外基金" action={{ label: '搜索基金添加', onClick: () => document.querySelector<HTMLInputElement>('.wl-side .mlist-input')?.focus() }} />
      default:
        return null
    }
  })()

  return (
    <div ref={rootRef} className="wl-side" data-ux-block="watchlist" data-sort-paused={held || undefined}
      onMouseMove={(e) => { if (isWatchRowTarget(e.target)) holdRef.current?.hover(e.clientX, e.clientY); else holdRef.current?.leave() }} onMouseLeave={() => holdRef.current?.leave()}
      onClickCapture={(e) => { if (isWatchRowTarget(e.target)) holdRef.current?.act() }} onKeyDownCapture={(e) => { if (isWatchRowTarget(e.target)) holdRef.current?.act() }}>
      <MarketList
        aria-label="自选列表"
        rows={rows}
        activeId={current ? rowId(current) : null}
        onSelect={(row) => { const it = byId.get(row.id); if (it) onOpen(it) }}
        tabs={WATCH_CATS.map((c) => ({ key: c.key, label: c.label }))}
        tab={cat}
        onTabChange={(key) => onCat(key as WatchCat)}
        search={cat === 'fund' && funds.configured ? {
          value: fq, onChange: setFq, placeholder: funds.infoCount > 0 ? '搜索场外基金代码或名称' : '输入 6 位基金代码回车添加', label: '搜索场外基金添加',
          onSubmit: (v) => { if (/^\d{6}$/.test(v.trim())) addFund(v.trim()) },
        } : undefined}
        header={cat === 'fund' ? <FundTools funds={funds} query={fq} hits={hits} onAdd={addFund} /> : items.length > 1 || headNote ? <ListHead sort={sort} onSort={setSort} note={headNote} /> : undefined}
        footer={(cat === 'watch' || cat === 'hold') && items.length > 0 ? <SummaryRow group={group} onOpen={onOpen} /> : undefined}
        empty={empty}
      />
      {pasting && <Suspense fallback={null}><PasteWatchDialog onClose={() => setPasting(false)} onAdded={onWatchAdded} /></Suspense>}
    </div>
  )
}
