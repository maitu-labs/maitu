// v5 W4：美股看盘三栏（方案 5.5、6.3；设计稿 04 只借样子）。和 A 股看盘共用 TerminalLayout + MarketList：
//   左：自选 / 指数 / 中概 / ETF（/api/us/watch；分类代码与宿主同步、首页“隔夜美股”同一组）；搜索走 /api/us/search，★ 直接加入自选。
//   中：报价头（字段按插件报价的有无显示）+ 分时 / 5 分 / 日 K；下方：K 线读盘 / 笔记。
//   右：核心指数 + 热门中概（实时报价优先，没有时用 /api/us/overnight 的收盘）+ 两行交易时段条；规则在 L3 抽屉。
// 实时：一条推流连接订阅焦点证券、左栏当前分类、右栏两组的 us:quote:{代码}；断线时焦点证券 15 秒 REST 兜底。
// v7-W2（方案 D8）键盘与 A 股看盘一致：F5 分钟图 / 日 K，↑↓ 与 PageUp / PageDown 在左栏当前分类里切换，[ ] 切周期。
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Info, Star } from 'lucide-react'
import { api, type PriceAlert, type USHit, type USOvernight, type USQuote, type USSecurityStatus, type USWatchItem } from '../../api'
import { publishAIContext, technicalIndicatorTags } from '../../aiChat'
import { useLiveStream } from '../../hooks/useLiveStream'
import { queryCache, useQuery } from '../../hooks/useQuery'
import { alertLevels, PRICE_ALERTS_KEY } from '../../kline/alertLevels'
import { TechnicalControls, useTechnicalSettings } from '../../kline/TechnicalControls'
import { marketPalette, useUSStockPalette } from '../../marketPalette'
import { normalizeUSCode } from '../../quoteTargets'
import { NotesBox } from '../../NotesBox'
import { readStorage, writeStorage } from '../../safeStorage'
import { EmptyQuickStart } from '../../ui/EmptyQuickStart'
import { useToast } from '../../ui/Feedback'
import { FlashCell } from '../../ui/FlashCell'
import { MarketList, type MarketListRow } from '../../ui/MarketList'
import { SecName } from '../../ui/SecName'
import { cleanSecName } from '../../ui/secNameModel'
import { HelpTip } from '../../ui/HelpTip'
import { HoverTip } from '../../ui/Term'
import { TerminalLayout } from '../../ui/TerminalLayout'
import { stepItem, stepPeriod, TERMINAL_KEY_BLOCKERS, terminalKey } from '../../ui/terminalKeys'
import { US_CHINA, US_ETFS, US_INDICES, mergeUSQuote, usDigits, usQuoteStatus, usSourceLabel, usTrading, type USRef } from '../watch/usWatchModel'
import { rememberUSCode } from '../watch/usTarget'
import { parseUSPeriod, US_PERIODS, USChart, type USPeriod } from './USCharts'
import { USReadbar } from './USReadbar'
import { toneClass, USRightRail } from './USRightRail'
import { USRulesDrawer } from './USRulesDrawer'
import {
  fmtSignedChange, fmtSignedPct, fmtUSPrice, overnightItems, parseUSGroup, pickUSGroup, US_GROUPS,
  usQuoteStats, usQuoteTopics, usRefName, usRows, type USGroupKey,
} from './usPageModel'
import { OverviewPanel, useUSOverview } from '../../ui/OverviewPanel'
import { overviewAvailable } from '../../ui/overviewModel'
import { parseUSBottomKey, usBottomTabs, type USBottomKey } from '../../ui/bottomTabsModel'
import { USFinancialsPanel } from './USFinancialsTab' // v8-G3b：财务、资讯页签
import { USNewsNote, USNewsPanel } from './USNewsTab'
import { parseUSResearchKey, withUSResearchTabs, type USResearchKey } from './usResearchModel'
import { useStickyTab, useUSResearch } from './useUSResearch'
import { useUSValuation } from './USValuation'
import { usValuationRowReserved } from './usValuationModel'
import { USEarningsBadge } from './USEarningsBadge' // v8-G3
import { usPageHref } from './usPageRoute'
import { usTogglePeriod } from './usKeys'
import { USAlertButton } from './USAlertButton' // v8-G4
import { PERIOD_KEY, type USLoad } from './usInitial'
import { USQuoteWait, USStatusRetry } from './USUnavailable'

const GROUP_KEY = 'mt-us-watch-group'
const BOTTOM_KEY = 'mt-us-bottom-tab'
const TYPE_LABEL: Record<string, string> = { index: '指数', etf: 'ETF', stock: '美股' }
const RAIL_CODES = [...US_INDICES, ...US_CHINA].map((r) => r.code)

const openUS = (code: string) => { location.hash = usPageHref(code) }

export function USTerminal({ code, initial, load, onRetry }: { code: string; initial: USSecurityStatus; load: USLoad | null; onRetry?: () => void }) {
  const toast = useToast()
  const palette = useUSStockPalette()
  const tone = toneClass(marketPalette(palette))

  // 美股自选（kind=us，与 A 股自选分开存取）
  const [watch, setWatch] = useState<USWatchItem[] | null>(null)
  useEffect(() => {
    const ctrl = new AbortController()
    api.usWatch(ctrl.signal).then((r) => setWatch(r.items ?? []), () => { if (!ctrl.signal.aborted) setWatch([]) })
    return () => ctrl.abort()
  }, [])
  const watched = useMemo(() => new Set((watch ?? []).map((w) => w.code)), [watch])

  // 隔夜收盘（只在美股收盘到 A 股开盘之间 show=true）：右栏和左栏在实时报价到来前先用它
  const [overnight, setOvernight] = useState<USOvernight | null>(null)
  useEffect(() => {
    const ctrl = new AbortController()
    api.usOvernight(ctrl.signal).then(setOvernight, () => {})
    return () => ctrl.abort()
  }, [])

  // 左栏分类
  const [storedGroup, setStoredGroup] = useState<USGroupKey | null>(() => parseUSGroup(readStorage(GROUP_KEY)))
  const group = pickUSGroup(storedGroup, watch ? watch.length : null)
  const pickGroup = (key: string) => { const g = parseUSGroup(key); if (g) { setStoredGroup(g); writeStorage(GROUP_KEY, g) } }
  const groupRefs = useMemo<USRef[]>(() => (group === 'watch'
    ? (watch ?? []).map((w) => ({ code: w.code, name: w.name || w.nameEn }))
    : US_GROUPS.find((g) => g.key === group)?.items ?? []), [group, watch])

  // 搜索（只搜美股）：有输入时左栏列出搜索结果，★ 直接加入自选，点行打开
  const [q, setQ] = useState('')
  const [hits, setHits] = useState<USHit[] | null>(null)
  useEffect(() => {
    if (!q.trim()) { setHits(null); return }
    const ctrl = new AbortController()
    setHits(null)
    const t = window.setTimeout(() => api.usSearch(q, ctrl.signal).then((r) => setHits((r.items ?? []).slice(0, 12)), () => { if (!ctrl.signal.aborted) setHits([]) }), 200)
    return () => { window.clearTimeout(t); ctrl.abort() }
  }, [q])
  const searching = q.trim() !== ''

  // 实时报价：一条推流连接里的 us:quote:{代码}
  const initialQuote = initial.quote?.symbol === code ? initial.quote : undefined
  const [quotes, setQuotes] = useState<Record<string, USQuote>>(() => mergeUSQuote({}, initialQuote))
  useEffect(() => { setQuotes(prev => mergeUSQuote(prev, initialQuote)) }, [initialQuote])
  const topics = useMemo(() => usQuoteTopics(code, groupRefs.map((r) => r.code), RAIL_CODES), [code, groupRefs])
  useLiveStream<{ us_quote: USQuote }>(topics, {
    us_quote: (u) => setQuotes(prev => mergeUSQuote(prev, u)),
  }, async () => {
    const r = await api.securityUS(code)
    return r.quote?.symbol === code ? { us_quote: r.quote } : {}
  }, { fallbackMs: 15_000 })
  // 换股票后第一帧 quotes 里还没有新代码（下面的副作用才写进去）：先用状态接口带回来的报价，报价统计那一行不会闪掉一帧
  const quote = quotes[code] ?? initialQuote ?? null
  useEffect(() => { rememberUSCode(code) }, [code])

  // 自选增删
  const [busy, setBusy] = useState('')
  const setWatched = useCallback((c: string, name: string, on: boolean) => {
    if (busy) return
    setBusy(c)
    const label = `${name || c} ${c}`
    ;(on ? api.usWatchAdd(c) : api.usWatchRemove(c)).then(() => {
      setWatch((prev) => (on ? [{ kind: 'us', code: c, name, nameEn: '', addedAt: '' }, ...(prev ?? []).filter((w) => w.code !== c)] : (prev ?? []).filter((w) => w.code !== c)))
      toast.success(on ? `已将 ${label} 加入美股自选` : `已将 ${label} 移出美股自选`)
    }, (e: Error) => toast.error(e.message)).finally(() => setBusy(''))
  }, [busy, toast])

  // 左栏行
  const rows = useMemo<MarketListRow[]>(() => {
    if (searching) {
      return (hits ?? []).map((h) => ({
        id: h.code, code: h.code, name: h.name || h.nameEn, kind: 'us', starred: watched.has(h.code),
        changeText: <span className="us-type">{TYPE_LABEL[h.type ?? ''] ?? '美股'}</span>,
      }))
    }
    return usRows(groupRefs, quotes, overnightItems(overnight, group)).map((r) => ({
      id: r.code, code: r.code, name: r.name, kind: 'us', change: r.pct, starred: watched.has(r.code),
      price: r.price ? <FlashCell value={r.value} palette={palette}>{r.price}</FlashCell> : <span className="us-wait">取价中</span>,
      changeText: r.pct == null ? '' : undefined,
    }))
  }, [searching, hits, groupRefs, quotes, overnight, group, watched, palette])

  const quickAdd = [...US_CHINA, ...US_ETFS].filter((r) => !watched.has(r.code)).map((r) => {
    const name = usRefName(r.code, r.name)
    return { key: r.code, label: `${name} ${r.code}`, onClick: () => setWatched(r.code, name, true), disabled: busy !== '' }
  })
  const listEmpty = searching
    ? <p className="mlist-note" role="status">没有找到“{q.trim()}”。美股代码是字母（如 AAPL），也可以输中英文名。</p>
    : group === 'watch'
      ? <div className="us-watch-empty"><p className="mlist-note">还没有美股自选</p><EmptyQuickStart items={quickAdd} /></div>
      : null

  const left = (
    <MarketList market="us" palette={palette} aria-label="美股列表" rows={rows} activeId={code}
      loading={searching ? hits === null : group === 'watch' && watch === null}
      onSelect={(row) => { if (searching) setQ(''); openUS(row.code) }}
      onStar={(row) => setWatched(row.code, cleanSecName(row.code, row.name, 'us'), !watched.has(row.code))}
      tabs={US_GROUPS.map((g) => ({ key: g.key, label: g.label, count: g.key === 'watch' ? watch?.length : undefined }))}
      tab={group} onTabChange={(k) => { setQ(''); pickGroup(k) }}
      search={{
        value: q, onChange: setQ, placeholder: '美股代码 / 中英文名', label: '搜索美股（★ 加入自选）',
        onSubmit: (v) => { const first = hits?.[0]?.code ?? normalizeUSCode(v); if (first) { setQ(''); openUS(first) } },
      }}
      empty={listEmpty} footer={<span>价格单位：美元</span>} />
  )

  // 报价头
  // 状态没回来之前（pendingUSStatus）先用自选里存的名称与类型
  const info = initial.security ?? watch?.find((w) => w.code === code)
  const isIndex = info?.type === 'index' // 指数是点数，不写 $、没有成交量
  const name = usRefName(code, info?.name, info?.nameEn)
  const nameEn = info?.nameEn && info.nameEn !== info.name ? cleanSecName(code, info.nameEn, 'us') : ''
  const status = usQuoteStatus(quote)
  const valuation = useUSValuation(code, isIndex) // v8-G2：市值、PE(TTM)、PB、股息率，报价统计下面单独一行（指数不问）
  const stats = usQuoteStats(quote, isIndex)
  // v8-G2：估值一行先占好高度（ETF、指数在腾讯口径下本来没有估值，不占），估值晚到半秒也不把下面的图表往下挤
  const valRow = usValuationRowReserved(info?.type) || valuation.length > 0
  // 报价还在路上时，统计一行同样先占一行高度
  const statsRow = stats.length > 0 || (!quote && !initial.quoteError)
  const price = quote?.price
  const digits = usDigits(price ?? 0)
  // 先复用看盘页的告警。首图完成（含空态、错误）才订阅，避免冷启动抢占图表请求。
  const [cachedAlerts] = useState(() => queryCache.get<PriceAlert[]>(PRICE_ALERTS_KEY).data)
  const [chartReady, setChartReady] = useState(false)
  const onChartReady = useCallback(() => setChartReady(true), [])
  const alerts = useQuery(chartReady ? PRICE_ALERTS_KEY : null, () => api.priceAlerts(), { staleMs: 60_000, intervalMs: 120_000 })
  const currentAlerts = chartReady ? alerts.data : cachedAlerts
  const levels = useMemo(() => alertLevels(currentAlerts, 'us', code, usDigits), [currentAlerts, code])
  const [showAlerts, setShowAlerts] = useState(true)
  const isWatched = watch ? watched.has(code) : initial.watched ?? false
  const srcLabel = usSourceLabel(quote?.source) || initial.source || ''
  const license = initial.badge?.kind === 'license' ? initial.badge : null
  const [rulesOpen, setRulesOpen] = useState(false)

  // 周期与图表
  const [period, setPeriodState] = useState<USPeriod>(() => parseUSPeriod(readStorage(PERIOD_KEY)))
  const lastIntraday = useRef<USPeriod | null>(period === '1d' ? null : period)
  const setPeriod = useCallback((p: USPeriod) => {
    setPeriodState(p)
    writeStorage(PERIOD_KEY, p)
    if (p !== '1d') lastIntraday.current = p
  }, [])

  // 键盘（v7-W2）：守卫与 A 股相同（ui/terminalKeys）；左栏自己处理过的 ↑↓（焦点在列表行上）不会再切一次。
  const keyState = useRef({ code, period, codes: groupRefs.map((r) => r.code), setPeriod })
  keyState.current = { code, period, codes: groupRefs.map((r) => r.code), setPeriod }
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement | null
      const blocked = !!t && (t.isContentEditable || !!t.closest(TERMINAL_KEY_BLOCKERS))
      const action = terminalKey(e, blocked, { step: true, period: true, toggle: true })
      if (!action) return
      const cur = keyState.current
      if (action.type === 'toggle') {
        e.preventDefault()
        cur.setPeriod(usTogglePeriod(cur.period, lastIntraday.current))
      } else if (action.type === 'period') {
        const next = stepPeriod(US_PERIODS.map((p) => p.id), cur.period, action.delta)
        e.preventDefault()
        if (next) cur.setPeriod(next)
      } else {
        const next = stepItem(cur.codes, cur.code, action.delta)
        if (!next) return
        e.preventDefault()
        if (next !== cur.code) openUS(next)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])
  const [technical, setTechnical] = useTechnicalSettings()
  const trading = usTrading(initial.today, quote)

  // v7（12-21 主人反馈）：告诉 AI 副驾当前是哪只美股、看的周期和图上开着的指标；名称、现价由服务端自己查。
  const indicatorKey = technicalIndicatorTags(technical).join(',')
  useEffect(() => {
    publishAIContext('us', { kind: 'us', code, period, ...(indicatorKey ? { indicators: indicatorKey.split(',') } : {}) })
    return () => publishAIContext('us', null)
  }, [code, period, indicatorKey])

  const main = (
    // data-ux-block=us-watch：沿用旧看盘视图的标记，体验评审 v4 场景（S21、S22）据此认出美股看盘页。
    <div className="us-main" data-ux-block="us-watch">
      <header className="us-qhead" data-ux-block="us-quote">
        <div className="us-qhead-l">
          <div className="us-qhead-name">
            <SecName code={code} name={name} kind="us" className="us-qname" />
            {nameEn && <span className="us-name-en" title="英文名">{nameEn}</span>}
            {info?.type && TYPE_LABEL[info.type] && info.type !== 'stock' && <span className="tag tag-muted">{TYPE_LABEL[info.type]}</span>}
            {/* v8-G3：财报日（14 天以内或取不到时才有这一格；指数、ETF 没有） */}
            <USEarningsBadge code={code} enabled={!isIndex && info?.type !== 'etf'} />
          </div>
          {price ? (
            <div className="us-qhead-px">
              <FlashCell value={price} palette={palette} className={`us-price mono ${tone(quote?.change)}`}>{isIndex ? '' : '$'}{fmtUSPrice(price)}</FlashCell>
              {quote?.prevClose ? <span className={`us-chg mono ${tone(quote.change)}`}>{fmtSignedChange(quote.change, digits)} {fmtSignedPct(quote.pct)}</span> : null}
              {status.text && <span className="us-status" data-tone={status.tone}><span className="dot" aria-hidden="true" />{status.text}</span>}
              {quote?.delayed
                ? <HoverTip tip="插件比对发现这个源落后，报价可能不是最新的" className="tag tag-warn">{quote.delaySec && quote.delaySec >= 60 ? `延迟约 ${Math.floor(quote.delaySec / 60)} 分钟` : '延迟'}</HoverTip>
                : srcLabel && (
                  <HoverTip tip={`${license?.text ?? '非交易所授权数据'}${license?.title ? `：${license.title}` : ''}`} className="us-src">
                    {srcLabel}<Info size={11} aria-hidden="true" /><span className="sr-only">数据授权说明</span>
                  </HoverTip>
                )}
              {onRetry && <USStatusRetry onRetry={onRetry} />}
            </div>
          ) : onRetry ? (
            <div className="us-qhead-px"><USStatusRetry onRetry={onRetry} /></div>
          ) : (
            <div className="us-qhead-px">
              <span className="us-status" data-tone="warn"><span className="dot" aria-hidden="true" />{initial.quoteError || <USQuoteWait key={code} />}</span>
              {initial.quoteError && <a className="us-link-btn" href="#/system/plugins">去插件页</a>}
            </div>
          )}
        </div>
        <div className="us-qhead-act">
          <button type="button" className={`btn ${isWatched ? 'btn-ghost' : 'btn-primary'}`} onClick={() => setWatched(code, name, !isWatched)} disabled={busy !== ''} aria-pressed={isWatched}>
            <Star className="h-3.5 w-3.5" aria-hidden fill={isWatched ? 'currentColor' : 'none'} />{isWatched ? '已自选' : '加自选'}
          </button>
          <USAlertButton code={code} name={name} />
          <button type="button" className="btn btn-ghost" onClick={() => setRulesOpen(true)} aria-haspopup="dialog">
            交易规则<Info className="h-3.5 w-3.5 text-[var(--ink-3)]" aria-hidden />
          </button>
        </div>
      </header>
      {(statsRow || valRow) && (
        <div className="us-statsbox">
          {statsRow && (
            <dl className="us-stats us-quote-stats" aria-label="报价统计">
              {stats.map((s) => <div key={s.key}><dt>{s.label}</dt><dd className="mono">{s.value}</dd></div>)}
            </dl>
          )}
          {valRow && (
            <dl className="us-stats us-val" aria-label="估值（腾讯口径）">
              {valuation.map((s) => <div key={s.key} title={s.title}><dt>{s.label}</dt><dd className="mono">{s.value}</dd></div>)}
            </dl>
          )}
        </div>
      )}
      <div className="us-tools" data-ux-block="chart-tools">
        <div className="seg" role="tablist" aria-label="图表周期" title="F5 在分钟图与日 K 之间切换；[ ] 切周期；↑↓ 或 PageUp / PageDown 切换左栏">
          {US_PERIODS.map((p) => (
            <button key={p.id} type="button" role="tab" aria-selected={p.id === period} className={p.id === period ? 'on' : ''} onClick={() => setPeriod(p.id)}>{p.label}</button>
          ))}
        </div>
        {/* relative（对比沪深300）是 A 股基准，美股不提供 */}
        {levels.length > 0 && <button type="button" className="btn h-6 px-2 text-xs" aria-pressed={showAlerts} title={levels.map(l => l.title).join('\n')} onClick={() => setShowAlerts(!showAlerts)}>
          {showAlerts ? '隐藏告警线' : '显示告警线'} {levels.length}
        </button>}
        <TechnicalControls settings={technical} onChange={setTechnical} relative={false} />
        {period === '1d'
          ? <HoverTip tip="日 K 的日期是美东当地日期，按拆股前复权（分红不调价）" className="us-tz">美东日期</HoverTip>
          : <HoverTip tip="横轴是北京时间，悬停 K 线看对应的美东时间" className="us-tz">北京时间</HoverTip>}
      </div>
      {load && <USChart onReady={onChartReady} priceLevels={showAlerts ? levels : undefined} load={load} code={code} period={period} quote={quote} trading={trading} technical={technical} palette={palette} />}
    </div>
  )

  // 下方面板：概况 / K 线读盘 / 笔记（v8-G2 加“概况”，没有数据时不出现；上次停留的这次不出现时退到第一个，退的结果不写回）
  const overview = useUSOverview(code)
  const research = useUSResearch(code, info?.type) // v8-G3b：财务、资讯（概况、K 线读盘、财务、资讯、笔记；晚到的页签不抢选中）
  const bottomTabs = withUSResearchTabs(usBottomTabs({ overview: overviewAvailable(overview) }), research.avail)
  const [chosenTab, setChosenTab] = useState<USBottomKey | USResearchKey | null>(() => { const v = readStorage(BOTTOM_KEY); return parseUSBottomKey(v) ?? parseUSResearchKey(v) })
  const sticky = useStickyTab(code, chosenTab, bottomTabs, research.pending)
  const bottomTab = sticky.tab ?? 'readbar'
  const setBottomTab = (t: USBottomKey | USResearchKey) => { setChosenTab(t); sticky.pick(t); writeStorage(BOTTOM_KEY, t) }
  const bottomBar = (
    <div className="us-btabs" role="tablist" aria-label="美股资料">
      {bottomTabs.map((t) => (
        <button key={t.key} type="button" role="tab" aria-selected={t.key === bottomTab} onClick={() => setBottomTab(t.key)}>{t.label}</button>
      ))}
      {bottomTab === 'readbar' && <HelpTip helpKey="us-readbar" label="美股 K 线读盘" />}
      {bottomTab === 'news' && <USNewsNote data={research.news} />}
    </div>
  )
  const bottom = (
    <div role="tabpanel" aria-label={bottomTabs.find((t) => t.key === bottomTab)?.label}>
      {bottomTab === 'overview'
        ? <OverviewPanel data={overview} unit="日" market="us" palette={palette} />
        : bottomTab === 'readbar'
        ? <USReadbar key={code} code={code} tone={tone} digits={digits} />
        : bottomTab === 'financials' && research.financials
        ? <USFinancialsPanel data={research.financials} />
        : bottomTab === 'news' && research.news
        ? <USNewsPanel data={research.news} />
        : <div className="us-pad"><NotesBox target={`us:${code}`} label={`${name || code} ${code}`} /></div>}
    </div>
  )

  return (
    <>
      <TerminalLayout storageKey="us" mainMin={420} left={left} main={main} bottom={bottom} bottomBar={bottomBar}
        right={<USRightRail status={initial} quotes={quotes} overnight={overnight} active={code} tone={tone} palette={palette} onOpenRules={() => setRulesOpen(true)} />}
        leftLabel="美股列表" rightLabel="指数与时段" bottomLabel="美股资料" />
      {rulesOpen && <USRulesDrawer status={initial} onClose={() => setRulesOpen(false)} />}
    </>
  )
}
