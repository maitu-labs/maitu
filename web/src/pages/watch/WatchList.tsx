// v5 W3 左栏（方案 5.5、6.2）：自选 / 持仓 / 最近 / 指数 / ETF / 基金（场外），用共享的 MarketList 两行行项。
// 现价与涨跌按行订阅快照（只重绘那一格并闪 300ms）；有情况的行右侧 ●，原因来自 /api/home/my-day（悬停看）。
// ↑↓ 在当前分类里切换并直接打开（焦点不在输入框、分隔条、对话框时全页生效）；自选与持仓底部是汇总行。
import { lazy, memo, Suspense, useEffect, useRef, useState } from 'react'
import { quoteKey, quoteStore, useNow, useQuoteSnap } from '../../hooks/quoteStore'
import { fmtNumber } from '../../fmt'
import { pageHref } from '../../navigationModel'
import type { FundInfo, WatchedFund, WatchPreviewItem } from '../../api/types'
import { FlashCell } from '../../ui/FlashCell'
import { MarketList, type MarketListRow } from '../../ui/MarketList'
import { SecShortName } from '../../ui/SecName'
import { EmptyState, type StateAction } from '../../ui/StateViews'
import { hashHref } from '../../ui/stateViewsModel'
import { cleanSecName } from '../../ui/secNameModel'
import { pctText } from '../../ui/terminalModel'
import { engineCode, hasRealtime } from './liveModel'
import type { OtcFunds } from './otcFunds'
import { priceDigits, stepIndex, watchSummary, type SecRef, type SummaryItem } from './watchModel'
import { rowId, WATCH_CATS, type RowFlag, type WatchCat } from './watchTerminalModel'

/** qty：持仓数量（kind:code → 股数），有它时汇总行按持仓市值加权。 */
export type WatchGroup = { key: WatchCat; items: SecRef[]; qty?: Record<string, number> }

// v4 P14：粘贴代码批量加自选的弹窗只在点开时加载。
const PasteWatchDialog = lazy(() => import('../../onboarding/PasteWatchDialog'))

const signedPct = (v: number) => `${v > 0 ? '+' : v < 0 ? '−' : ''}${Math.abs(v * 100).toFixed(2)}%`

const LivePrice = memo(function LivePrice({ kind, code }: { kind: string; code: string }) {
  const realtime = hasRealtime(kind, code)
  const snap = useQuoteSnap(realtime ? quoteKey(kind, engineCode(kind, code)) : null)
  if (!realtime) return <span className="wait">无实时</span>
  if (snap?.feed === 'suspect') return <span className="wait" title="各行情源给出的价格都偏离本地收盘过大（疑似单位错误），暂不显示">报价待核</span>
  if (!snap || !(snap.price > 0)) return <span className="wait">取价中</span>
  return <FlashCell value={snap.price}>{snap.price.toFixed(priceDigits(kind))}</FlashCell>
})

const LiveChange = memo(function LiveChange({ kind, code }: { kind: string; code: string }) {
  const snap = useQuoteSnap(hasRealtime(kind, code) ? quoteKey(kind, engineCode(kind, code)) : null)
  if (!snap || !(snap.price > 0) || !(snap.preClose > 0)) return null
  const chg = (snap.price / snap.preClose - 1) * 100
  return <span className={chg > 0 ? 'up' : chg < 0 ? 'down' : ''}>{pctText(chg)}</span>
})

const contribText = (v: number) => `${v > 0 ? '+' : v < 0 ? '−' : ''}${Math.abs(v * 100).toFixed(2)}`

/** v4 P9：列表汇总行——当日加权涨跌（自选等权、持仓按市值加权）与贡献最大的 3 只；每 3 秒按最新快照重算。 */
function SummaryRow({ group, onOpen }: { group: WatchGroup; onOpen: (item: SecRef) => void }) {
  useNow(3000)
  const items: SummaryItem[] = group.items.map((it) => {
    const snap = hasRealtime(it.kind, it.code) ? quoteStore.get(quoteKey(it.kind, engineCode(it.kind, it.code))) : undefined
    const pct = snap && snap.preClose > 0 && snap.price > 0 ? snap.price / snap.preClose - 1 : null
    const qty = group.qty?.[`${it.kind}:${it.code}`]
    return { kind: it.kind, code: it.code, name: cleanSecName(it.code, snap?.name || it.name), pct, weight: qty && snap && snap.price > 0 ? qty * snap.price : null }
  })
  const s = watchSummary(items, !!group.qty)
  const tone = s.pct === null ? '' : s.pct > 0 ? 'up' : s.pct < 0 ? 'down' : ''
  return (
    <div className="wl-sum" data-ux-block="watchlist-summary" aria-label="列表汇总">
      <div className="wl-sum-main">
        <span className="k" title={s.weighted ? '按持仓数量 × 现价加权' : '自选没有仓位，按每只同等权重平均'}>{s.weighted ? '今日加权' : '今日等权'}</span>
        <b className={`mono ${tone}`}>{s.pct === null ? '等待行情' : signedPct(s.pct)}</b>
        <span className="k mono">{s.quoted}/{s.total}</span>
      </div>
      {s.top.length > 0 && (
        <div className="wl-sum-top" title="对汇总涨跌的贡献（百分点）：权重 × 当日涨跌，几只相加等于汇总涨跌">
          <span className="k">贡献</span>
          {s.top.map((t) => (
            <button key={`${t.kind}:${t.code}`} type="button" onClick={() => onOpen({ kind: t.kind, code: t.code, name: t.name })} title={`${t.name || t.code} ${t.code}：今日 ${signedPct(t.pct)}，贡献 ${contribText(t.contrib)} 个百分点`}>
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

export function WatchList({ groups, cat, onCat, current, onOpen, flags, funds, watchedReady, holdOff, onWatchAdded }: {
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
}) {
  useNow(5000) // 名称同步中的行，等快照带回名称后补上
  const group = groups.find((g) => g.key === cat) ?? groups[0]
  const items = group?.items ?? []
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
  // ↑↓ 切换并打开：焦点在输入框、下拉、对话框、分隔条（↑↓ 调面板高度）里时不抢键；MarketList 自己处理过的键（defaultPrevented）不再处理。
  // 分类、周期、页签这些标签栏只用 ←→，点过之后焦点留在那里 ↑↓ 仍然切股票（和旧版一致）。
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey || (e.key !== 'ArrowUp' && e.key !== 'ArrowDown')) return
      const t = e.target as HTMLElement | null
      if (t && (t.isContentEditable || t.closest('input, textarea, select, [contenteditable="true"], [role="dialog"], dialog, [role="listbox"], [role="separator"], [role="slider"]'))) return
      const { items: list, current: cur, onOpen: open } = latest.current
      if (!list.length) return
      e.preventDefault()
      const at = cur ? list.findIndex((it) => it.kind === cur.kind && it.code === cur.code) : -1
      open(list[stepIndex(list.length, at, e.key === 'ArrowDown' ? 1 : -1)])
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
      price: otc ? (fund?.count ? <span title="单位净值">{fmtNumber(fund.nav, 4)}</span> : <span className="wait">未同步</span>) : <LivePrice kind={it.kind} code={it.code} />,
      changeText: otc ? (fund?.count ? <span title="最新净值日期">{fund.last.slice(5)}</span> : '') : <LiveChange kind={it.kind} code={it.code} />,
      flag: flags.get(id) ?? null,
    }
  })
  const byId = new Map(items.map((it) => [rowId(it), it]))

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
    <div className="wl-side" data-ux-block="watchlist">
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
        header={cat === 'fund' ? <FundTools funds={funds} query={fq} hits={hits} onAdd={addFund} /> : undefined}
        footer={(cat === 'watch' || cat === 'hold') && items.length > 0 ? <SummaryRow group={group} onOpen={onOpen} /> : undefined}
        empty={empty}
      />
      {pasting && <Suspense fallback={null}><PasteWatchDialog onClose={() => setPasting(false)} onAdded={onWatchAdded} /></Suspense>}
    </div>
  )
}
