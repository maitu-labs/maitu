// V10 报价头：名称 代码 市场标签；现价大字与涨跌；状态“交易中 · 10:42:15 · 1.2 秒前 · 通达信”或“已收盘 15:00:03”；
// 指标网格（量比、换手等挂术语解释）；操作：自选 / 告警 / 模拟下单 / 个股诊断（v4 P9）；个股在网格下方显示“今天发生了什么”（v4 P9）。
// v5 W3（方案 4.4、6.2）：名称走 XD 等前缀小标签、不截断；缺的指标显示“—”并悬停说明原因（不再另起一行小字）；
// 近 30 天的异动原因并进“今天发生了什么”的展开里；个股和场内基金都是“个股诊断”（右侧抽屉）。
import { memo, useEffect, useRef, useState } from 'react'
import { Star } from 'lucide-react'
import { SECURITY_KIND_TEXT } from '../../fmt'
import { useNow, type QuoteSnap } from '../../hooks/quoteStore'
import { useStreamStatus } from '../../hooks/streamHub'
import { SetAlertButton } from '../../PriceAlerts'
import { StockBoardTags } from './StockBoardTags'
import { Term } from '../../ui/Term'
import { StockDiagnosisButton } from './StockDiagnosis'
import { FundGap } from './FundGap'
import { StockToday } from './StockToday'
import type { StockSituations } from '../../api/types'
import { cleanSecName, NAME_PENDING, splitSecPrefix } from '../../ui/secNameModel'
import { isPreOpenQuote } from '../../preOpenQuote'
import { useMarketStatus } from '../../ui/MarketStatus'
import { MissingValue } from '../../ui/StateViews'
import { flashDir, noTrade, priceDigits, rangePosition, statCells, statusView, type StatCell } from './watchModel'

export type HeaderExtra = {
  lastClose?: { date: string; close: number; prev: number } | null
  hi52?: number | null
  lo52?: number | null
  pastVols?: (number | null)[]
  peTtm?: number | null
  peDate?: string
  lastDate?: string
  totalMv?: number | null
  floatMv?: number | null
}

const PREFIX_TITLE: Record<string, string> = { XD: '除息日（XD）', XR: '除权日（XR）', DR: '除权除息日（DR）', N: '上市首日（N）', C: '上市后前 5 个交易日（C）' }
const shanghaiToday = () => new Date(Date.now() + 8 * 3600_000).toISOString().slice(0, 10)
const sign = (v: number) => (v > 0 ? '+' : v < 0 ? '−' : '')
const MARKET_TAG = (kind: string, code: string) => {
  if (kind === 'index') return '指数'
  if (kind === 'ofund') return '场外基金'
  if (/^(4|8|92)/.test(code)) return '北交所'
  if (/^(5|6|9)/.test(code)) return kind === 'fund' ? '沪市基金' : code.startsWith('688') || code.startsWith('689') ? '科创板' : '沪 A'
  return kind === 'fund' ? '深市基金' : code.startsWith('30') ? '创业板' : '深 A'
}

/** 价格旁的状态（自己每 0.5 秒刷新“N 秒前”，不带动整个报价头重绘）。 */
const QuoteStatus = memo(function QuoteStatus({ snap, realtime, closeDay }: { snap: QuoteSnap | undefined; realtime: boolean; closeDay?: string }) {
  const now = useNow(500)
  const stream = useStreamStatus()
  const { status: market } = useMarketStatus()
  if (!realtime) return <span className="qstatus" data-tone="closed" data-ux-block="quote-status"><span className="dot" />没有盘中实时行情，显示最近收盘</span>
  const view = statusView(snap, stream, now, shanghaiToday(), market, closeDay)
  return (
    <span className="qstatus" data-tone={view.tone} data-ux-block="quote-status" title={[view.text, view.detail].filter(Boolean).join(' · ')} role="status">
      <span className="dot" aria-hidden />{view.text}{view.detail && view.tone !== 'live' ? <span className="sub">· {view.detail}</span> : null}
    </span>
  )
})

/** 等行情这么久还没有快照，就在统计行的位置说明“只有日线”。 */
const NO_QUOTE_AFTER_MS = 8000

/** 当日统计：格子数由品种固定，行情晚到只填值、不改高度，下面的图表不被推动。 */
function QuoteStats({ secKey, cells, waiting, note, range52, fundCode, lastDate }: { fundCode?: string; lastDate?: string; secKey: string; cells: StatCell[]; waiting: boolean; note: string; range52: string }) {
  const [gaveUp, setGaveUp] = useState('')
  useEffect(() => {
    if (!waiting) return
    const t = window.setTimeout(() => setGaveUp(secKey), NO_QUOTE_AFTER_MS)
    return () => window.clearTimeout(t)
  }, [waiting, secKey])
  const showNote = waiting && gaveUp === secKey && note !== ''
  return (
    <div className="qstats" data-ux-block="quote-stats" aria-busy={(waiting && !showNote) || undefined}>
      {cells.map((c) => fundCode && c.label === '收盘差'
        ? <FundGap key={secKey} code={fundCode} range52={range52} lastDate={lastDate} />
        : (
        <div key={c.label} className={`${c.state === 'range' ? 'r52' : ''}${c.state === 'pad' || showNote ? ' is-pad' : ''}`.trim() || undefined} aria-hidden={c.state === 'pad' || showNote || undefined}
          title={c.metric?.hint ?? (c.state === 'range' ? range52 : undefined)}>
          <span className="k">{c.state === 'pad' ? '\u00a0' : c.metric?.term ? <Term k={c.metric.term}>{c.label}</Term> : c.label}</span>
          {c.metric && <span className={`v ${c.metric.tone ?? ''}`}>{c.metric.value}</span>}
          {c.range !== undefined && <span className="bar52" aria-label={`处于 52 周收盘区间 ${Math.round(c.range)}% 位置`}><i style={{ left: `${c.range}%` }} /></span>}
          {c.state === 'missing' && <span className="v"><MissingValue reason={c.reason} /></span>}
        </div>
      ))}
      {showNote && <p className="qstats-note" role="status">{note}</p>}
    </div>
  )
}

export function QuoteHeader({ sec, snap, realtime, extra, extraPending = false, watched, onToggleWatch, onQuickOrder, fills, accountName, situations, onAlertSaved }: {
  sec: { kind: string; code: string; name: string }
  snap: QuoteSnap | undefined
  realtime: boolean
  extra: HeaderExtra
  /** 本地日线还在加载：依赖它的格子（量比、估值、52 周）先留空，不当成缺失。 */
  extraPending?: boolean
  watched: boolean | null
  onToggleWatch: () => void
  onQuickOrder?: () => void
  fills: number
  accountName?: string
  /** T2：近 30 天的涨跌停与异动原因（专题数据插件）；不可用时不显示。 */
  situations?: StockSituations | null
  /** v7-W7：在这里设了告警后回调（K 线上的告警线立即重画）。 */
  onAlertSaved?: () => void
}) {
  const d = priceDigits(sec.kind)
  const name = cleanSecName(sec.code, snap?.name || sec.name)
  const { prefix, name: shown } = splitSecPrefix(name)
  const live = snap && snap.price > 0 ? snap : undefined
  const price = live?.price ?? extra.lastClose?.close ?? 0
  const pre = live ? live.preClose : extra.lastClose?.prev ?? 0
  const change = price > 0 && pre > 0 && !live?.halted && !isPreOpenQuote(live?.time) && !noTrade(live) ? price - pre : null // 停牌、开盘前的空报价、当天没有成交都不写 0.00%
  const pct = change !== null && pre > 0 ? change / pre : null
  const tone = change === null ? '' : change > 0 ? 'up' : change < 0 ? 'down' : ''
  const priceRef = useRef<HTMLSpanElement>(null)
  const lastPrice = useRef<{ key: string; price: number } | undefined>(undefined)
  const secKey = `${sec.kind}:${sec.code}`
  useEffect(() => {
    const prev = lastPrice.current
    const dir = prev && prev.key === secKey ? flashDir(prev.price, price) : '' // 换标的不闪
    lastPrice.current = { key: secKey, price }
    const el = priceRef.current
    if (!dir || !el) return
    el.classList.remove('flash-up', 'flash-down')
    void el.offsetWidth
    el.classList.add(dir === 'up' ? 'flash-up' : 'flash-down')
  }, [price, secKey])
  const pos = rangePosition(price, extra.lo52 ?? 0, extra.hi52 ?? 0)
  const tradable = sec.kind === 'stock' || sec.kind === 'fund'
  const dailyNote = extra.lastClose ? `${SECURITY_KIND_TEXT[sec.kind] ?? ''}${sec.kind === 'ofund' ? '按日公布净值' : '只有日线'} · 最近 ${extra.lastClose.date}` : ''
  return (
    <>
      {/* 外层是容器查询的容器：按钮在右侧还是第二行，看中间这一栏的宽度，不看窗口 */}
      <div className="qhead-box" data-ux-block="quote-head"><div className="qhead">
        <div className="qhead-l">
          <div className="qhead-name">
            {prefix && <span className="sec-prefix" data-ux-block="sec-prefix" title={PREFIX_TITLE[prefix]}>{prefix}</span>}
            <span className="nm">{shown || <span className="muted text-base font-medium">{NAME_PENDING}</span>}</span>
            <span className="cd">{sec.code}</span>
            <span className="tag tag-muted">{MARKET_TAG(sec.kind, sec.code)}</span>
            {sec.kind === 'stock' && <StockBoardTags code={sec.code} />}
            {fills > 0 && <span className="tag tag-cold max-w-full truncate" title={`${accountName ?? '模拟盘'}的买卖点已标在日 K 上`}>模拟成交 {fills} 笔{accountName && ` · ${accountName}`}</span>}
          </div>
          <div className="qhead-px">
            <span ref={priceRef} className={`qprice ${tone}`} data-ux-block="last-price" aria-label="现价">{price > 0 ? price.toFixed(d) : '取价中'}</span>
            {change !== null && pct !== null && (
              <span className={`qchg ${tone}`}>{change > 0 ? '▲' : change < 0 ? '▼' : ''} {sign(change)}{Math.abs(change).toFixed(d)} {sign(pct)}{Math.abs(pct * 100).toFixed(2)}%</span>
            )}
            <QuoteStatus snap={snap} realtime={realtime} closeDay={extra.lastClose?.date} />
          </div>
        </div>
        {sec.kind !== 'index' && <div className="qhead-act">
          <button type="button" className="btn btn-ghost" onClick={onToggleWatch} disabled={watched === null} aria-pressed={watched === true}
            title={watched ? '已在自选中，点击移出自选' : '加入自选'}>
            <Star className={`h-3.5 w-3.5 text-[var(--warn)] ${watched ? 'fill-[var(--warn)]' : ''}`} aria-hidden />{watched ? '已自选' : '加自选'}
          </button>
          {tradable && <span className="inline-flex" data-ux-block="price-alert"><SetAlertButton target={{ kind: sec.kind as 'stock' | 'fund', code: sec.code, name: name || sec.code }} className="btn btn-ghost" onSaved={onAlertSaved} /></span>}
          {tradable && onQuickOrder && <button type="button" className="btn btn-ghost" onClick={onQuickOrder} title="右侧快捷下单（只下模拟单，经核心风控校验）">模拟下单</button>}
          {tradable && <StockDiagnosisButton code={sec.code} name={name} kind={sec.kind} className="btn btn-ghost" />}
        </div>}
      </div></div>
      {realtime
        ? <QuoteStats secKey={secKey} cells={statCells(sec.kind, live, extra, pos, extraPending)} waiting={!live} note={dailyNote || (extraPending ? '' : '暂时没有行情，本地也没有日线')}
            fundCode={sec.kind === 'fund' ? sec.code : undefined} lastDate={extraPending ? undefined : extra.lastClose?.date ?? ''}
            range52={extra.lo52 != null && extra.hi52 != null ? `52 周收盘区间 ${extra.lo52?.toFixed(d)} – ${extra.hi52?.toFixed(d)}（前复权，按本地日线；与概况同一口径）` : ''} />
        // 日线还在取时先占一行；取完仍没有（本地一根日线都没有的场外基金）就收掉，不留空行
        : (dailyNote || extraPending) && <div className="qnote">{dailyNote || '\u00a0'}</div>}
      {sec.kind === 'stock' && <StockToday code={sec.code} situations={situations} />}
    </>
  )
}
