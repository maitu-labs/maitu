// 方案 U2：美股看盘页（装了美股插件后的 #/watch/us/<代码>）。
//   左：自选美股 / 指数 / 中概股 / ETF 列表（实时报价）｜中：搜索、报价头（名称 + 代码、数据角标）、分时 / 5 分 / 日 K ｜右：今天的开市情况与美股规则。
// 实时：报价走推流主题 us:quote:{代码}（插件按常规时段轮询）；断线时焦点证券 15 秒 REST 兜底。分钟 K 盘中每 30 秒补拉，最后一根随报价更新。
// 时间：分钟 K 按北京时间显示、悬停附美东时间；日 K 日期是美东当地日期。美股不进 A 股的自选、最近、选股与行情引擎。
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Search, Star } from 'lucide-react'
import { api, type USDaily, type USHit, type USIntraday, type USQuote, type USSecurityStatus, type USWatchItem } from '../../api'
import { useLiveStream } from '../../hooks/useLiveStream'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import LwcKline from '../../kline/LwcKline'
import type { KlineData } from '../../kline/kline'
import { TechnicalControls, useTechnicalSettings, withTechnicalIndicators } from '../../kline/TechnicalControls'
import { marketPalette, useUSStockPalette } from '../../marketPalette'
import { pageHref } from '../../navigationModel'
import { quoteHash } from '../../quoteTargets'
import { readStorage, writeStorage } from '../../safeStorage'
import { useToast } from '../../ui/Feedback'
import { HelpTip } from '../../ui/HelpTip'
import { cleanSecName, NAME_PENDING } from '../../ui/secNameModel'
import {
  bjEtLabel, fmtSignedPct, fmtUSPrice, mergeQuoteIntoBars, mergeQuoteIntoDaily, toneOf, US_CHINA, US_ETFS, US_INDICES, usDigits, usDisplayName, usQuoteStatus, type USBar, type USRef,
} from './usWatchModel'
import { rememberUSCode } from './usTarget'

type Period = '1m' | '5m' | '1d'
const PERIODS: { id: Period; label: string }[] = [{ id: '1m', label: '分时（1 分）' }, { id: '5m', label: '5 分（五日）' }, { id: '1d', label: '日 K' }]
const PERIOD_KEY = 'mt-us-watch-period'
const GROUP_KEY = 'mt-us-watch-group'
const parsePeriod = (v: string | null): Period => (v === '5m' || v === '1d' ? v : '1m')

type Group = { key: string; label: string; items: USRef[]; empty?: string }

export function USWatchView({ code, initial }: { code: string; initial: USSecurityStatus }) {
  const toast = useToast()
  const palette = useUSStockPalette()
  const pal = marketPalette(palette)
  const toneClass = (v: number | undefined | null) => { const t = toneOf(v); return t === 'up' ? pal.upClass : t === 'down' ? pal.downClass : '' }

  // 自选美股（kind=us，与 A 股自选分开存取）
  const [watch, setWatch] = useState<USWatchItem[] | null>(null)
  useEffect(() => {
    let alive = true
    api.usWatch().then((r) => { if (alive) setWatch(r.items ?? []) }, () => { if (alive) setWatch([]) })
    return () => { alive = false }
  }, [])
  const groups = useMemo<Group[]>(() => [
    { key: 'watch', label: '自选', items: (watch ?? []).map((w) => ({ code: w.code, name: w.name })), empty: watch === null ? '正在读取美股自选…' : '还没有美股自选。在上方搜索代码或名称（如 AAPL、苹果）打开后点“加自选”。' },
    { key: 'index', label: '指数', items: US_INDICES },
    { key: 'china', label: '中概股', items: US_CHINA },
    { key: 'etf', label: 'ETF', items: US_ETFS },
  ], [watch])
  const [groupKey, setGroupKey] = useState(() => readStorage(GROUP_KEY) || '')
  const group = groups.find((g) => g.key === groupKey) ?? (watch?.length ? groups[0] : groups[1])
  const pickGroup = (key: string) => { setGroupKey(key); writeStorage(GROUP_KEY, key) }

  // 实时报价：可见分组 + 焦点证券，一条推流连接里的 us:quote:{代码}
  const [quotes, setQuotes] = useState<Record<string, USQuote>>(() => (initial.quote ? { [code]: initial.quote } : {}))
  useEffect(() => { if (initial.quote) setQuotes((prev) => ({ ...prev, [code]: initial.quote! })) }, [code, initial.quote])
  const topics = useMemo(() => [...new Set([code, ...group.items.map((it) => it.code)])].map((c) => `us:quote:${c}`).join(','), [code, group])
  useLiveStream<{ us_quote: USQuote }>(topics, {
    us_quote: (q) => setQuotes((prev) => (prev[q.symbol]?.ts === q.ts && prev[q.symbol]?.price === q.price ? prev : { ...prev, [q.symbol]: q })),
  }, async () => {
    const r = await api.securityUS(code)
    return r.quote ? { us_quote: r.quote } : {}
  }, { fallbackMs: 15_000 })
  const quote = quotes[code] ?? null
  useEffect(() => { rememberUSCode(code) }, [code])

  const info = initial.security
  const isIndex = info?.type === 'index' // 指数是点数，不写 $、不显示成交股数
  const name = cleanSecName(code, usDisplayName(code, info?.name), 'us')
  const nameEn = info?.nameEn && info.nameEn !== info.name ? cleanSecName(code, info.nameEn, 'us') : ''
  const status = usQuoteStatus(quote)
  const badge = initial.badge
  const liveBadge = quote?.delayed ? { kind: 'delayed', text: '延迟', title: '插件比对发现这个源落后，报价可能不是最新的' } : badge

  // 自选开关
  const [watchBusy, setWatchBusy] = useState(false)
  const isWatched = watch ? watch.some((w) => w.code === code) : initial.watched ?? false
  const toggleWatch = () => {
    if (watchBusy) return
    setWatchBusy(true)
    const label = `${name || code} ${code}`
    const op = isWatched ? api.usWatchRemove(code) : api.usWatchAdd(code)
    op.then(() => {
      setWatch((prev) => (isWatched ? (prev ?? []).filter((w) => w.code !== code) : [{ kind: 'us', code, name: info?.name ?? '', nameEn: info?.nameEn ?? '', addedAt: '' }, ...(prev ?? [])]))
      toast.success(isWatched ? `已将 ${label} 移出美股自选` : `已将 ${label} 加入美股自选`)
    }, (e: Error) => toast.error(e.message)).finally(() => setWatchBusy(false))
  }

  // 搜索（只搜美股）
  const [q, setQ] = useState('')
  const [hits, setHits] = useState<USHit[]>([])
  const [hitIdx, setHitIdx] = useState(0)
  const searchRef = useRef<HTMLInputElement>(null)
  const [hitPos, setHitPos] = useState<{ left: number; top: number } | null>(null)
  useEffect(() => {
    if (!q.trim()) { setHits([]); return }
    const ctrl = new AbortController()
    const t = window.setTimeout(() => api.usSearch(q, ctrl.signal).then((r) => { setHits((r.items ?? []).slice(0, 12)); setHitIdx(0) }, () => {}), 200)
    return () => { window.clearTimeout(t); ctrl.abort() }
  }, [q])
  useLayoutEffect(() => {
    const el = searchRef.current
    if (!el || !hits.length) { setHitPos(null); return }
    const r = el.getBoundingClientRect()
    setHitPos({ left: Math.max(8, r.right - 300), top: r.bottom + 4 })
  }, [hits])
  const openCode = useCallback((c: string) => { setQ(''); setHits([]); location.hash = quoteHash({ kind: 'us', code: c }) }, [])

  // 周期与图表
  const [period, setPeriodState] = useState<Period>(() => parsePeriod(readStorage(PERIOD_KEY)))
  const setPeriod = (p: Period) => { setPeriodState(p); writeStorage(PERIOD_KEY, p) }
  const [technical, setTechnical] = useTechnicalSettings()
  const trading = !!initial.today.trading || quote?.session === 'regular'

  // 一屏高度：从网格顶部算到视口底部（与 A 股看盘页同一套布局）
  const gridRef = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const el = gridRef.current
    if (!el) return
    const set = () => el.style.setProperty('--watch-top', `${Math.round(el.getBoundingClientRect().top + window.scrollY) + 16}px`)
    set()
    window.addEventListener('resize', set)
    return () => window.removeEventListener('resize', set)
  }, [])

  const price = quote?.price
  return (
    <div className="page gap-0">
      <div ref={gridRef} className="watch" data-ux-block="us-watch">
        <aside className="watch-col left">
          <section className="panel wl" aria-label="美股列表">
            <div className="panel-head border-b border-[var(--line)]">
              <span className="inline-flex items-center gap-1"><strong>美股 · {group.label}</strong><HelpTip helpKey="us-watch" label="美股看盘" /></span>
              <a className="watch-meta" href={pageHref('quote')} title="回到 A 股看盘">A 股看盘 →</a>
            </div>
            <div className="wl-groups" role="tablist" aria-label="美股分组">
              {groups.map((g) => (
                <button key={g.key} type="button" aria-pressed={g.key === group.key} onClick={() => pickGroup(g.key)} title={`${g.label}（${g.items.length}）`}>{g.label}</button>
              ))}
            </div>
            {group.items.length ? (
              <ul className="wl-list" role="listbox" aria-label={`美股${group.label}`}>
                {group.items.map((it) => {
                  const qq = quotes[it.code]
                  const n = cleanSecName(it.code, usDisplayName(it.code, it.name), 'us')
                  return (
                    <li key={it.code} role="option" aria-selected={it.code === code} className="wl-row" onClick={() => { location.hash = quoteHash({ kind: 'us', code: it.code }) }} title={`${n || it.code} ${it.code}`}>
                      <span className="n">{n || <span className="wait">{NAME_PENDING}</span>}</span>
                      <span className={`p ${toneClass(qq?.change)}`}>{qq ? fmtUSPrice(qq.price) : <span className="wait">取价中</span>}</span>
                      <span className="c">{it.code}</span>
                      <span className={`r ${toneClass(qq?.change)}`}>{qq?.prevClose ? fmtSignedPct(qq.pct) : ''}</span>
                    </li>
                  )
                })}
              </ul>
            ) : <div className="wl-empty">{group.empty}</div>}
            <div className="wl-foot">{badge?.kind === 'license' ? badge.text : '非交易所授权数据'} · 美元</div>
          </section>
        </aside>

        <section className="watch-col" style={{ minWidth: 0 }}>
          <div className="panel watch-main">
            <div className="wtabs" role="tablist" aria-label="美股">
              <a className="wtab" href={quoteHash({ kind: 'us', code: code })} aria-current="page" title={`${name || code} ${code}`}>
                <span>{name || NAME_PENDING}</span><span className="mono text-[11px] text-[var(--ink-3)]">{code}</span>
              </a>
              <div className="wtabs-search">
                <Search className="ico" aria-hidden />
                <input ref={searchRef} value={q} placeholder="美股代码 / 中英文名，回车打开" aria-label="搜索并打开美股"
                  onChange={(e) => setQ(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Escape') { setQ(''); setHits([]); e.currentTarget.blur() }
                    else if (e.key === 'ArrowDown' && hits.length) { e.preventDefault(); setHitIdx((i) => (i + 1) % hits.length) }
                    else if (e.key === 'ArrowUp' && hits.length) { e.preventDefault(); setHitIdx((i) => (i - 1 + hits.length) % hits.length) }
                    else if (e.key === 'Enter' && hits[hitIdx]) { e.preventDefault(); openCode(hits[hitIdx].code) }
                  }} />
              </div>
            </div>
            {hits.length > 0 && hitPos && (
              <ul className="wtabs-hits" role="listbox" aria-label="美股搜索结果" style={{ left: hitPos.left, top: hitPos.top, width: 300 }}>
                {hits.map((h, i) => (
                  <li key={h.code}>
                    <a href={quoteHash({ kind: 'us', code: h.code })} aria-selected={i === hitIdx} onClick={(e) => { e.preventDefault(); openCode(h.code) }}>
                      <span className="min-w-0 truncate">{cleanSecName(h.code, h.name, 'us') || NAME_PENDING} <span className="mono text-[var(--ink-3)]">{h.code}</span></span>
                      <span className="tag tag-muted">{h.type === 'index' ? '指数' : h.type === 'etf' ? 'ETF' : '美股'}</span>
                    </a>
                  </li>
                ))}
              </ul>
            )}

            <div className="qhead" data-ux-block="us-quote">
              <div>
                <div className="qhead-name">
                  <span className="nm">{name || NAME_PENDING}</span><span className="cd">{code}</span>
                  {nameEn && <span className="cd" title="英文名">{nameEn}</span>}
                  {liveBadge && <span className={`tag ${liveBadge.kind === 'delayed' ? 'tag-warn' : 'tag-muted'}`} title={liveBadge.title}>{liveBadge.text}</span>}
                </div>
                {price ? (
                  <div className="qhead-px">
                    <span className={`qprice ${toneClass(quote?.change)}`}>{isIndex ? '' : '
                    {quote?.prevClose ? <span className={`qchg ${toneClass(quote.change)}`}>{quote.change > 0 ? '+' : quote.change < 0 ? '−' : ''}{Math.abs(quote.change).toFixed(usDigits(price))} {fmtSignedPct(quote.pct)}</span> : null}
                    {status.text && <span className="qstatus" data-tone={status.tone === 'live' ? 'live' : undefined}><span className="dot" />{status.text}</span>}
                  </div>
                ) : (
                  <div className="qhead-px"><span className="qstatus" data-tone="warn"><span className="dot" />{initial.quoteError || '正在取报价…'}</span></div>
                )}
              </div>
              <div className="qhead-act">
                <button type="button" className={`btn ${isWatched ? 'btn-ghost' : 'btn-primary'}`} onClick={toggleWatch} disabled={watchBusy} aria-pressed={isWatched}>
                  <Star className="h-3.5 w-3.5" aria-hidden fill={isWatched ? 'currentColor' : 'none'} />{isWatched ? '已自选' : '加自选'}
                </button>
              </div>
            </div>
            {quote && (quote.open || quote.high || quote.low) ? (
              <div className="qstats">
                <div><span className="k">开盘</span><span className="v">{fmtUSPrice(quote.open)}</span></div>
                <div><span className="k">最高</span><span className="v">{fmtUSPrice(quote.high)}</span></div>
                <div><span className="k">最低</span><span className="v">{fmtUSPrice(quote.low)}</span></div>
                <div><span className="k">昨收</span><span className="v">{fmtUSPrice(quote.prevClose)}</span></div>
                <div><span className="k">成交量</span><span className="v">{quote.volume && !isIndex ? `${(quote.volume / 1e4).toFixed(0)} 万股` : ''}</span></div>
                <div><span className="k">来源</span><span className="v" title="插件内部的上游">{quote.source || initial.source || ''}</span></div>
              </div>
            ) : null}

            <div className="wtools" data-ux-block="chart-tools">
              <div className="seg" role="tablist" aria-label="图表周期">
                {PERIODS.map((p) => (
                  <button key={p.id} type="button" role="tab" aria-selected={p.id === period} className={p.id === period ? 'on' : ''} onClick={() => setPeriod(p.id)}>{p.label}</button>
                ))}
              </div>
              {/* relative（对比沪深300）是 A 股基准，美股不提供 */}
              <TechnicalControls settings={technical} onChange={setTechnical} relative={false} />
              <span className="hint">{period === '1d' ? '日期为美东当地日期 · 按拆股前复权' : '横轴北京时间，悬停看美东时间'}</span>
            </div>
            {period === '1d'
              ? <USDailyChart code={code} quote={quote} technical={technical} palette={palette} />
              : <USIntradayChart code={code} period={period} quote={quote} trading={trading} technical={technical} palette={palette} />}
          </div>
        </section>

        <aside className="watch-col">
          <USRulesPanel status={initial} />
        </aside>
      </div>
    </div>
  )
}

const Message = ({ children }: { children: React.ReactNode }) => <div className="wchart"><div className="wchart-box"><div className="wchart-msg">{children}</div></div></div>

type ChartProps = { code: string; quote: USQuote | null; technical: ReturnType<typeof useTechnicalSettings>[0]; palette: 'cn' | 'us' }

function USIntradayChart({ code, period, quote, trading, technical, palette }: ChartProps & { period: '1m' | '5m'; trading: boolean }) {
  const [res, setRes] = useState<USIntraday | null>(null)
  const [error, setError] = useState('')
  const req = useRef(0)
  const load = useCallback((first: boolean) => {
    const id = ++req.current
    if (first) { setRes(null); setError('') }
    api.usIntraday(code, period).then((r) => { if (id === req.current) { setRes(r); setError('') } }, (e: Error) => { if (id === req.current && first) setError(e.message) })
  }, [code, period])
  useEffect(() => { load(true) }, [load])
  useVisibilityPoll(() => load(false), trading ? 30_000 : null)
  const periodMs = period === '1m' ? 60_000 : 300_000
  const bars = useMemo<USBar[]>(() => mergeQuoteIntoBars(res?.code === code && res.period === period ? res.bars : [], quote, periodMs), [res, code, period, quote, periodMs])
  const data = useMemo<KlineData | null>(() => {
    if (!bars.length) return null
    const last = bars[bars.length - 1].c
    return withTechnicalIndicators({
      dates: bars.map((b) => bjEtLabel(b.t)), times: bars.map((b) => Math.floor(b.t / 1000)), tz: 28_800,
      open: bars.map((b) => b.o), high: bars.map((b) => b.h), low: bars.map((b) => b.l), close: bars.map((b) => b.c), volume: bars.map((b) => b.v),
      title: period === '1m' ? `1 分钟 K 线（美东 ${res?.date ?? ''}）${trading ? ' · 盘中更新' : ''}` : '5 分钟 K 线（最近 5 个交易日）', digits: usDigits(last),
    }, technical, undefined, palette)
  }, [bars, technical, palette, period, res?.date, trading])
  if (error) return <Message>分钟 K 暂时取不到：{error}</Message>
  if (!res) return <Message>正在取美股分钟 K…</Message>
  if (!data) return <Message>这个时段还没有分钟 K（美股常规时段北京时间夏令时 21:30、冬令时 22:30 开盘）。</Message>
  return <div className="wchart"><LwcKline data={data} height={0} seriesKey={`us:${code}:${period}`} palette={palette} fill /></div>
}

function USDailyChart({ code, quote, technical, palette }: ChartProps) {
  const [res, setRes] = useState<USDaily | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    let alive = true
    setRes(null)
    setError('')
    api.usDaily(code).then((r) => { if (alive) setRes(r) }, (e: Error) => { if (alive) setError(e.message) })
    return () => { alive = false }
  }, [code])
  const rows = useMemo(() => (res && res.code === code ? mergeQuoteIntoDaily(res, quote) : null), [res, code, quote])
  const data = useMemo<KlineData | null>(() => {
    if (!rows || !rows.dates.length) return null
    const last = rows.close[rows.close.length - 1]
    return withTechnicalIndicators({
      dates: rows.dates, open: rows.open, high: rows.high, low: rows.low, close: rows.close, volume: rows.volume,
      title: '日 K（按拆股前复权）', digits: usDigits(last),
    }, technical, undefined, palette)
  }, [rows, technical, palette])
  if (error) return <Message>日线暂时取不到：{error}</Message>
  if (!res) return <Message>正在取美股日线…</Message>
  if (!data) return <Message>还没有 {code} 的日线。{res.note ?? ''}</Message>
  return (
    <>
      {res.note && <div className="qnote">{res.note}</div>}
      <div className="wchart"><LwcKline data={data} height={0} seriesKey={`us:${code}:1d`} palette={palette} fill /></div>
    </>
  )
}

function USRulesPanel({ status }: { status: USSecurityStatus }) {
  const t = status.today
  const today = !t.open
    ? `休市${t.reason ? `（${t.reason}）` : ''}`
    : `${t.earlyClose ? `美东 ${t.earlyClose} 提前收盘${t.reason ? `（${t.reason}）` : ''}` : '开市'}${t.openAt && t.closeAt ? `，北京时间 ${t.openAt.slice(5)} 开盘、${t.closeAt.slice(5)} 收盘` : ''}`
  return (
    <section className="panel" aria-label="美股规则" data-ux-block="us-security">
      <div className="panel-head border-b border-[var(--line)]"><strong>今天与规则</strong><HelpTip helpKey="us-security" label="美股规则" /></div>
      <dl className="wpad m-0 grid gap-x-3 gap-y-2 text-xs">
        <dt className="text-[var(--ink-3)]">今天（美东 {t.date}）</dt>
        <dd className="m-0">{today}{t.trading ? ' · 正在交易' : ''}</dd>
        <dt className="text-[var(--ink-3)]">交易时段</dt>
        <dd className="m-0">{status.rules.session}</dd>
        <dt className="text-[var(--ink-3)]">交易规则</dt>
        <dd className="m-0">{`${status.rules.lotSize} 股起买；${status.rules.priceLimit ? '有涨跌停' : '没有涨跌停'}；${status.rules.sameDaySell ? '当天买入当天可卖' : '当天买入次日才能卖'}；价格单位 ${status.rules.currency}`}</dd>
        {status.rules.notes?.length ? (
          <>
            <dt className="text-[var(--ink-3)]">提醒</dt>
            <dd className="m-0"><ul className="m-0 grid gap-1 pl-4">{status.rules.notes.map((n) => <li key={n}>{n}</li>)}</ul></dd>
          </>
        ) : null}
        <dt className="text-[var(--ink-3)]">数据</dt>
        <dd className="m-0 grid gap-1">
          <span>由插件「{status.source}」提供；{status.badge?.title ?? '免费公开源，非交易所授权'}。读盘与风险地图的美股规则另行接入。</span>
          {status.syncError && <span className="text-[var(--warn)]">最近一次同步：{status.syncError}</span>}
          {status.metaDiffs?.length ? <span className="text-[var(--ink-3)]">插件的市场规则与本机不一致（以本机为准）：{status.metaDiffs.join('；')}</span> : null}
        </dd>
      </dl>
    </section>
  )
}
}{fmtUSPrice(price)}</span>
                    {quote?.prevClose ? <span className={`qchg ${toneClass(quote.change)}`}>{quote.change > 0 ? '+' : quote.change < 0 ? '−' : ''}{Math.abs(quote.change).toFixed(usDigits(price))} {fmtSignedPct(quote.pct)}</span> : null}
                    {status.text && <span className="qstatus" data-tone={status.tone === 'live' ? 'live' : undefined}><span className="dot" />{status.text}</span>}
                  </div>
                ) : (
                  <div className="qhead-px"><span className="qstatus" data-tone="warn"><span className="dot" />{initial.quoteError || '正在取报价…'}</span></div>
                )}
              </div>
              <div className="qhead-act">
                <button type="button" className={`btn ${isWatched ? 'btn-ghost' : 'btn-primary'}`} onClick={toggleWatch} disabled={watchBusy} aria-pressed={isWatched}>
                  <Star className="h-3.5 w-3.5" aria-hidden fill={isWatched ? 'currentColor' : 'none'} />{isWatched ? '已自选' : '加自选'}
                </button>
              </div>
            </div>
            {quote && (quote.open || quote.high || quote.low) ? (
              <div className="qstats">
                <div><span className="k">开盘</span><span className="v">{fmtUSPrice(quote.open)}</span></div>
                <div><span className="k">最高</span><span className="v">{fmtUSPrice(quote.high)}</span></div>
                <div><span className="k">最低</span><span className="v">{fmtUSPrice(quote.low)}</span></div>
                <div><span className="k">昨收</span><span className="v">{fmtUSPrice(quote.prevClose)}</span></div>
                <div><span className="k">成交量</span><span className="v">{quote.volume ? `${(quote.volume / 1e4).toFixed(0)} 万股` : ''}</span></div>
                <div><span className="k">来源</span><span className="v" title="插件内部的上游">{quote.source || initial.source || ''}</span></div>
              </div>
            ) : null}

            <div className="wtools" data-ux-block="chart-tools">
              <div className="seg" role="tablist" aria-label="图表周期">
                {PERIODS.map((p) => (
                  <button key={p.id} type="button" role="tab" aria-selected={p.id === period} className={p.id === period ? 'on' : ''} onClick={() => setPeriod(p.id)}>{p.label}</button>
                ))}
              </div>
              {/* relative（对比沪深300）是 A 股基准，美股不提供 */}
              <TechnicalControls settings={technical} onChange={setTechnical} relative={false} />
              <span className="hint">{period === '1d' ? '日期为美东当地日期 · 按拆股前复权' : '横轴北京时间，悬停看美东时间'}</span>
            </div>
            {period === '1d'
              ? <USDailyChart code={code} quote={quote} technical={technical} palette={palette} />
              : <USIntradayChart code={code} period={period} quote={quote} trading={trading} technical={technical} palette={palette} />}
          </div>
        </section>

        <aside className="watch-col">
          <USRulesPanel status={initial} />
        </aside>
      </div>
    </div>
  )
}

const Message = ({ children }: { children: React.ReactNode }) => <div className="wchart"><div className="wchart-box"><div className="wchart-msg">{children}</div></div></div>

type ChartProps = { code: string; quote: USQuote | null; technical: ReturnType<typeof useTechnicalSettings>[0]; palette: 'cn' | 'us' }

function USIntradayChart({ code, period, quote, trading, technical, palette }: ChartProps & { period: '1m' | '5m'; trading: boolean }) {
  const [res, setRes] = useState<USIntraday | null>(null)
  const [error, setError] = useState('')
  const req = useRef(0)
  const load = useCallback((first: boolean) => {
    const id = ++req.current
    if (first) { setRes(null); setError('') }
    api.usIntraday(code, period).then((r) => { if (id === req.current) { setRes(r); setError('') } }, (e: Error) => { if (id === req.current && first) setError(e.message) })
  }, [code, period])
  useEffect(() => { load(true) }, [load])
  useVisibilityPoll(() => load(false), trading ? 30_000 : null)
  const periodMs = period === '1m' ? 60_000 : 300_000
  const bars = useMemo<USBar[]>(() => mergeQuoteIntoBars(res?.code === code && res.period === period ? res.bars : [], quote, periodMs), [res, code, period, quote, periodMs])
  const data = useMemo<KlineData | null>(() => {
    if (!bars.length) return null
    const last = bars[bars.length - 1].c
    return withTechnicalIndicators({
      dates: bars.map((b) => bjEtLabel(b.t)), times: bars.map((b) => Math.floor(b.t / 1000)), tz: 28_800,
      open: bars.map((b) => b.o), high: bars.map((b) => b.h), low: bars.map((b) => b.l), close: bars.map((b) => b.c), volume: bars.map((b) => b.v),
      title: period === '1m' ? `1 分钟 K 线（美东 ${res?.date ?? ''}）${trading ? ' · 盘中更新' : ''}` : '5 分钟 K 线（最近 5 个交易日）', digits: usDigits(last),
    }, technical, undefined, palette)
  }, [bars, technical, palette, period, res?.date, trading])
  if (error) return <Message>分钟 K 暂时取不到：{error}</Message>
  if (!res) return <Message>正在取美股分钟 K…</Message>
  if (!data) return <Message>这个时段还没有分钟 K（美股常规时段北京时间夏令时 21:30、冬令时 22:30 开盘）。</Message>
  return <div className="wchart"><LwcKline data={data} height={0} seriesKey={`us:${code}:${period}`} palette={palette} fill /></div>
}

function USDailyChart({ code, quote, technical, palette }: ChartProps) {
  const [res, setRes] = useState<USDaily | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    let alive = true
    setRes(null)
    setError('')
    api.usDaily(code).then((r) => { if (alive) setRes(r) }, (e: Error) => { if (alive) setError(e.message) })
    return () => { alive = false }
  }, [code])
  const rows = useMemo(() => (res && res.code === code ? mergeQuoteIntoDaily(res, quote) : null), [res, code, quote])
  const data = useMemo<KlineData | null>(() => {
    if (!rows || !rows.dates.length) return null
    const last = rows.close[rows.close.length - 1]
    return withTechnicalIndicators({
      dates: rows.dates, open: rows.open, high: rows.high, low: rows.low, close: rows.close, volume: rows.volume,
      title: '日 K（按拆股前复权）', digits: usDigits(last),
    }, technical, undefined, palette)
  }, [rows, technical, palette])
  if (error) return <Message>日线暂时取不到：{error}</Message>
  if (!res) return <Message>正在取美股日线…</Message>
  if (!data) return <Message>还没有 {code} 的日线。{res.note ?? ''}</Message>
  return (
    <>
      {res.note && <div className="qnote">{res.note}</div>}
      <div className="wchart"><LwcKline data={data} height={0} seriesKey={`us:${code}:1d`} palette={palette} fill /></div>
    </>
  )
}

function USRulesPanel({ status }: { status: USSecurityStatus }) {
  const t = status.today
  const today = !t.open
    ? `休市${t.reason ? `（${t.reason}）` : ''}`
    : `${t.earlyClose ? `美东 ${t.earlyClose} 提前收盘${t.reason ? `（${t.reason}）` : ''}` : '开市'}${t.openAt && t.closeAt ? `，北京时间 ${t.openAt.slice(5)} 开盘、${t.closeAt.slice(5)} 收盘` : ''}`
  return (
    <section className="panel" aria-label="美股规则" data-ux-block="us-security">
      <div className="panel-head border-b border-[var(--line)]"><strong>今天与规则</strong><HelpTip helpKey="us-security" label="美股规则" /></div>
      <dl className="wpad m-0 grid gap-x-3 gap-y-2 text-xs">
        <dt className="text-[var(--ink-3)]">今天（美东 {t.date}）</dt>
        <dd className="m-0">{today}{t.trading ? ' · 正在交易' : ''}</dd>
        <dt className="text-[var(--ink-3)]">交易时段</dt>
        <dd className="m-0">{status.rules.session}</dd>
        <dt className="text-[var(--ink-3)]">交易规则</dt>
        <dd className="m-0">{`${status.rules.lotSize} 股起买；${status.rules.priceLimit ? '有涨跌停' : '没有涨跌停'}；${status.rules.sameDaySell ? '当天买入当天可卖' : '当天买入次日才能卖'}；价格单位 ${status.rules.currency}`}</dd>
        {status.rules.notes?.length ? (
          <>
            <dt className="text-[var(--ink-3)]">提醒</dt>
            <dd className="m-0"><ul className="m-0 grid gap-1 pl-4">{status.rules.notes.map((n) => <li key={n}>{n}</li>)}</ul></dd>
          </>
        ) : null}
        <dt className="text-[var(--ink-3)]">数据</dt>
        <dd className="m-0 grid gap-1">
          <span>由插件「{status.source}」提供；{status.badge?.title ?? '免费公开源，非交易所授权'}。读盘与风险地图的美股规则另行接入。</span>
          {status.syncError && <span className="text-[var(--warn)]">最近一次同步：{status.syncError}</span>}
          {status.metaDiffs?.length ? <span className="text-[var(--ink-3)]">插件的市场规则与本机不一致（以本机为准）：{status.metaDiffs.join('；')}</span> : null}
        </dd>
      </dl>
    </section>
  )
}
