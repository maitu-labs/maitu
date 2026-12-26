import { Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Pin, X } from 'lucide-react'
import { api } from '../../api'
import type { CloudKline, MarketCloudSector } from '../../api/types'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { NO_BEIJING_DAILY, isBeijingShare } from '../../dailySource'
import { JOB_FINISHED_EVENT, jobFinishShouldReload, type JobFinishedDetail } from '../../jobEvents'
import { dailyJobs, dailyTTL, tooltipCache } from './tooltipCache'
import { sma } from '../../kline/indicators'
import type { KlineData } from '../../kline/kline'
import { HelpTip } from '../../ui/HelpTip'
import {
  SORT_LABEL, SORT_ORDER, exchangePrefixNote, headText, moneyText, pctText, priceText, sectorMembers, sortMembers, sparkPaths, toneOf, tooltipParts,
  type CloudData, type SortKey,
} from './cloudModel'

// v4 P6 悬停浮窗（方案 7.1）：头部（名称 代码 现价 涨跌 总市值）→ 日 K 120 根 + MA5/10/30 + 成交量（复用看盘页的 LwcKline 渲染器，懒加载）
// → 所属子行业涨跌家数 → 子行业成分排行（6 种排序，带每分钟一点的迷你分时，当前个股置顶高亮）→ 快捷键提示。
// 头部与排行先用内存里的云图数据立即画出；迷你分时（/api/market/cloud/sector）与日 K（/api/market/cloud/kline）随后补上，按代码缓存。
// v5 W6（方案 6.9）：悬停时默认紧凑——只有头部（名称 代码 现价 涨跌）和一行市值成交；按 Space（触屏点一下）固定后才展开日 K、
// 子行业排行与快捷键，并且固定后才去取日 K 与迷你分时（悬停扫过一片格子不再每格发两个请求）。
// v7（12-21 反馈“云图悬浮 K 线没了”）：日 K 恢复为悬停就取、就显示（v4 行为；浮窗停留 0.15 秒才出现，扫过的格子不取）；
// 子行业排行、迷你分时与快捷键仍按 6.9 固定后才展开、才取数。哪些部分在悬停时显示由 cloudModel.tooltipParts 决定。

const LwcKline = lazy(() => import('../../kline/LwcKline'))

const KLINE_BARS = 120
// 图例（窄，折成 2–3 行）、图、署名一共这么高：图表区用 fill 吃掉剩下的高度，不会画到下面的提示与成分排行上。
const KLINE_HEIGHT = 272

/** 云图页挂载后空闲时预取 K 线渲染器分块，第一次悬停不用再等它下载。 */
export function preloadKlineRenderer() {
  void import('../../kline/LwcKline').catch(() => undefined)
}
const klineCache = tooltipCache(dailyTTL)
const sectorCache = tooltipCache<MarketCloudSector>(() => Infinity)
// 浮窗已关时也要作废旧日线。打开的浮窗同步重取。
const refreshers = new Set<() => void>()
if (typeof window !== 'undefined') window.addEventListener(JOB_FINISHED_EVENT, event => {
  const detail = (event as CustomEvent<JobFinishedDetail>).detail
  if (!jobFinishShouldReload(detail) || !dailyJobs.has(detail.kind)) return
  klineCache.clear()
  for (const refresh of refreshers) refresh()
})

const cssVar = (name: string) => getComputedStyle(document.documentElement).getPropertyValue(name).trim()

/** 本地日线 → K 线数据：用 150 根算 MA5/10/30，画最近 120 根（前 30 根只给均线热身）。 */
export function klineData(k: CloudKline): KlineData | null {
  const n = k.dates.length
  if (n < 2) return null
  const from = Math.max(0, n - KLINE_BARS)
  // 列缺失或和日期对不齐时按“只有收盘价”画（渲染器画收盘线），不画半截 K 线。
  const cut = <T,>(xs: T[] | null | undefined) => (xs && xs.length === n ? xs.slice(from) : null)
  const volume = cut(k.volume)
  const open = cut(k.open)
  const close = k.close.slice(from)
  const up = cssVar('--cn-up')
  const down = cssVar('--cn-down')
  // 成交量柱按当天涨跌上色（收 ≥ 开为红，否则绿；没有开盘价时和前一天收盘比）。
  const volColors = close.map((c, i) => ((open?.[i] ?? close[i - 1] ?? c) <= c ? up : down))
  const ma = (p: number, color: string) => ({ name: `MA${p}`, color, data: sma(k.close, p).slice(from) })
  return {
    dates: k.dates.slice(from), close: k.close.slice(from),
    open: cut(k.open), high: cut(k.high), low: cut(k.low), volume: cut(k.volume),
    lines: [ma(5, cssVar('--ma5')), ma(10, cssVar('--ma10')), ma(30, cssVar('--ma30'))],
    pane: volume ? { name: 'VOL', lines: [], bars: { name: 'VOL', values: volume, colors: volColors } } : undefined,
    title: '日 K（不复权）', digits: 2, currency: '元',
  }
}

function Spark({ series, slots, tone }: { series: (number | null)[]; slots: number; tone: string }) {
  const w = 64
  const h = 18
  const { segments } = sparkPaths(series, slots, w, h)
  if (!segments.length) return <svg width={w} height={h} aria-hidden className="cloud-spark" />
  return (
    <svg width={w} height={h} viewBox={`0 0 ${w} ${h}`} aria-hidden className={`cloud-spark ${tone}`}>
      <line x1={0} x2={w} y1={h / 2} y2={h / 2} className="cloud-spark-base" />
      {segments.map((seg, i) => <polyline key={i} points={seg.map(([x, y]) => `${x.toFixed(1)},${y.toFixed(1)}`).join(' ')} />)}
    </svg>
  )
}

export type CloudTooltipProps = {
  data: CloudData
  code: string
  asOf: string
  sort: SortKey
  onSort: (key: SortKey) => void
  pinned: boolean
  /** 交易时段：迷你分时还在长。 */
  live: boolean
  onOpen: (code: string) => void
  focusRow: string | null
  onFocused: () => void
  onPin: () => void
  onClose: () => void
}

export function CloudTooltip({ data, code, asOf, sort, onSort, pinned, live, onOpen, focusRow, onFocused, onPin, onClose }: CloudTooltipProps) {
  const stock = data.stocks.get(code)
  const sector = stock ? data.sectors.get(stock.l2) : undefined
  const group = stock ? data.groups.find((g) => g.code === stock.l1) : undefined
  const [kline, setKline] = useState<{ code: string; data: CloudKline | null; error: boolean } | null>(null)
  const [members, setMembers] = useState<{ key: string; data: MarketCloudSector | null } | null>(null)
  const sectorKey = sector ? `${sector.code}|${asOf}` : ''
  const parts = tooltipParts(pinned)

  const day = asOf.slice(0, 10)
  const [revision, setRevision] = useState(0)
  const refresh = useCallback(() => setRevision(n => n + 1), [])
  useVisibilityPoll(refresh, parts.kline ? 10_000 : null)
  useEffect(() => {
    if (!parts.kline) return
    let alive = true
    refreshers.add(refresh)
    // 内存命中时不发请求。过期或任务结束后同步绕开旧的 HTTP 缓存（最长 60 秒）。
    klineCache.get(code, day, () => api.marketCloudKline(code, undefined, Date.now())).then(
      (data) => { if (alive) setKline(prev => prev?.data === data ? prev : { code, data, error: false }) },
      () => { if (alive) setKline({ code, data: null, error: true }) },
    )
    return () => { alive = false; refreshers.delete(refresh) }
  }, [code, day, parts.kline, revision, refresh])

  useEffect(() => {
    if (!sector || !parts.sector) return
    let alive = true
    sectorCache.get(sector.code, asOf, () => api.marketCloudSector(sector.code)).then(
      (s) => { if (alive) setMembers({ key: sectorKey, data: s }) },
      () => { if (alive) setMembers({ key: sectorKey, data: null }) },
    )
    return () => { alive = false }
  }, [sector, sectorKey, asOf, parts.sector])

  const k = kline?.code === code ? kline : null
  const kd = useMemo(() => (k?.data ? klineData(k.data) : null), [k])
  const sec = members?.key === sectorKey ? members.data : null
  const rows = useMemo(() => {
    if (sec?.available) return sortMembers(sectorMembers(sec), sort, code)
    const fallback = (sector?.stocks ?? []).map((s) => ({ ...s, spark: [] as (number | null)[] }))
    return sortMembers(fallback, sort, code)
  }, [sec, sector, sort, code])
  // 先画出的本地成分和完整同行榜次序可能不同。等请求结束，再找当前前 40 里的原股。
  const returnButton = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    if (!focusRow || !pinned || members?.key !== sectorKey) return
    const button = returnButton.current
    button?.focus({ preventScroll: true })
    button?.scrollIntoView({ block: 'center', inline: 'nearest' })
    onFocused()
  }, [focusRow, pinned, members, sectorKey, onFocused])
  if (!stock) return null
  const slots = sec?.minutes?.slots ?? 240
  const hasSpark = rows.some((r) => r.spark.some((v) => v != null))
  const lastDate = k?.data?.dates.at(-1)

  return (
    <section className={`cloud-tip ${pinned ? 'is-pinned' : 'is-compact'}`} data-ux-block="cloud-tooltip" data-sort={sort} data-pinned={pinned ? 'true' : 'false'} aria-label={`${stock.name} ${stock.code} 浮窗`}>
      {/* 工具行固定显示、文字不随固定状态变化（固定与否看边框和图钉颜色）；没固定时头部 + 日 K，固定后再展开排行。 */}
      <div className="cloud-tip-bar">
        <button type="button" className={`cloud-tip-pin ${pinned ? 'is-on' : ''}`} aria-pressed={pinned} aria-label={pinned ? '取消固定浮窗（Space）' : '固定浮窗（Space）'} title={pinned ? '已固定：移开鼠标也不会变（Space 取消）' : '按 Space 固定'} onClick={onPin}>
          <Pin size={12} aria-hidden />
        </button>
        <button type="button" className="btn btn-ghost ml-auto h-6 px-2 text-[11px]" onClick={() => onOpen(code)}>进看盘 →</button>
        <HelpTip helpKey="cloud-tooltip" label="云图浮窗" />
        <button type="button" className="btn btn-ghost h-6 w-6 justify-center px-0" aria-label="关闭浮窗" onClick={onClose}><X size={14} aria-hidden /></button>
      </div>
      <header className="cloud-tip-head">
        <div className="min-w-0">
          <div className="flex items-baseline gap-2">
            <strong className="whitespace-nowrap text-[15px]">{stock.name}</strong>
            <span className="mono text-xs text-[var(--ink-3)]">{stock.code}</span>
          </div>
          <div className="mt-0.5 text-[11px] text-[var(--ink-3)]">
            {group?.name ?? ''}{sector && sector.code !== 'other' ? ` · ${sector.name}` : ''}
          </div>
          {stock.prefix && <div className="mt-0.5 text-[11px] text-[var(--ink-2)]" data-exchange-prefix={stock.prefix}>{exchangePrefixNote(stock)}</div>}
        </div>
        <div className="ml-auto text-right">
          <div className={`mono whitespace-nowrap text-[17px] font-semibold ${toneOf(stock.pct)}`}>{priceText(stock.price)} <span className="text-[13px]">{pctText(stock.pct)}</span></div>
        </div>
      </header>
      <div className="cloud-tip-meta">
        总市值 {stock.mv != null ? moneyText(stock.mv) : stock.sharesPending ? '股本待核' : '缺估值'} · 成交额 {moneyText(stock.amount)}{stock.amp != null ? ` · 振幅 ${(stock.amp * 100).toFixed(2)}%` : ''}
      </div>
      {stock.approx && <p className="cloud-tip-note">{stock.sharesPending ? '昨收与历史收盘价差异较大' : stock.mv == null ? '缺总市值' : '缺所选口径的数值'}，面积按成交额折算</p>}
      {parts.kline && (
      <div className="cloud-tip-k" data-cloud-tip-kline="">
        <div className="cloud-tip-cap">日 K · MA5 / MA10 / MA30 · 成交量{lastDate ? ` · 截至 ${lastDate.slice(5)}` : ''}<span className="text-[var(--ink-3)]"> · 本地日线，不复权</span></div>
        {kd ? (
          <Suspense fallback={<div className="cloud-tip-kph" role="status">正在加载日 K…</div>}>
            <div className="flex flex-col" style={{ height: KLINE_HEIGHT }}>
              <LwcKline data={kd} height={KLINE_HEIGHT} fill seriesKey={`cloud:${code}`} hoverInfo={false} />
            </div>
          </Suspense>
        ) : (
          <div className="cloud-tip-kph" role="status">
            {!k ? '正在加载日 K…' : k.error ? '日 K 暂时取不到，稍后再悬停一次' : isBeijingShare(code) && !k.data?.dates.length ? NO_BEIJING_DAILY : k.data?.needsRefresh ? '本地还没有这只股票的日线，进看盘页会自动补齐' : '本地日线太少，画不出日 K'}
          </div>
        )}
      </div>
      )}
      {!parts.sector && <div className="cloud-tip-more">按 Space 固定，展开同行业排行与迷你分时</div>}

      {parts.sector && <>
      {sector && (
        <div className="cloud-tip-sector">
          <div className="flex items-center gap-2 text-[12px]">
            <span className="text-[var(--ink-3)]">所属子行业：</span>
            <strong className="truncate">{sector.code === 'other' ? '其他（没有主行业分类）' : headText(sector, true)}</strong>
          </div>
          <div className="cloud-tip-sorts" role="group" aria-label="成分排序（S / Shift+S 切换）">
            <span className="text-[11px] text-[var(--ink-3)]">排序</span>
            {SORT_ORDER.map((key) => (
              <button key={key} type="button" aria-pressed={sort === key} onClick={() => onSort(key)}>{SORT_LABEL[key]}</button>
            ))}
          </div>
          <ol className="cloud-tip-list" aria-label={`${sector.name}成分，按${SORT_LABEL[sort]}排序`}>
            {rows.slice(0, 40).map((r) => (
              <li key={r.code} className={r.code === code ? 'is-current' : ''}>
                <button type="button" ref={r.code === focusRow ? returnButton : null}
                  onClick={() => onOpen(r.code)} title={`${r.name} ${r.code}：进看盘`} tabIndex={pinned ? 0 : -1}>
                  <span className="min-w-0 truncate">{r.name} <span className="mono text-[10px] text-[var(--ink-3)]">{r.code}</span></span>
                  <Spark series={r.spark} slots={slots} tone={toneOf(r.pct)} />
                  <span className="mono text-right">{priceText(r.price)}</span>
                  <span className={`mono text-right ${toneOf(r.pct)}`}>{sort === 'amp' ? (r.amp != null ? `${(r.amp * 100).toFixed(2)}%` : '—') : sort === 'amount' ? moneyText(r.amount) : sort === 'mv' ? moneyText(r.mv) : sort === 'float' ? moneyText(r.floatMv) : pctText(r.pct)}</span>
                </button>
              </li>
            ))}
          </ol>
          {rows.length > 40 && <div className="text-[11px] text-[var(--ink-3)]">共 {rows.length} 只，只列前 40 只</div>}
        </div>
      )}
      <footer className="cloud-tip-foot">
        Space 固定 / 取消固定 · S / Shift+S 切排序 · Enter 进看盘 · Esc 关闭
        <span className="ml-auto">{!sec ? '迷你分时加载中…' : !sec.available ? '迷你分时暂不可用' : !hasSpark ? '今天的迷你分时还没有记录（服务启动后从下一个交易分钟开始记）' : `迷你分时每分钟一点${live ? '' : '（已收盘）'}`}</span>
      </footer>
      </>}
    </section>
  )
}
