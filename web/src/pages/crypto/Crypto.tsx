import { beijingStamp, signedPct } from '../../fmt'
import { Suspense, lazy, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useNow } from '../../hooks/quoteStore'
import { useTerminalHost } from '../../ui/useTerminalHost'
import { useVisibilityPoll } from '../../hooks/useVisibilityPoll'
import { MoreHorizontal, Power, RefreshCw, SlidersHorizontal } from 'lucide-react'
import {
  api, ApiError, type CryptoBackfillStatus, type CryptoKlineMeta, type CryptoState, type CryptoSymbolItem, type CryptoTick, type CryptoTickerSnapshot,
  type CryptoUnavailable, type Kline,
} from '../../api'
import { useChartTheme } from '../../hooks/useChartTheme'
import { mergeTail, recoverClosedTail } from '../../kline/recoverTail'
import { RENDERERS, knownVolume, useKlineRenderer, type KlineData } from '../../kline/kline'
import { useToast } from '../../ui/Feedback'
import { useLiveStream } from '../../hooks/useLiveStream'
import { STREAM_STATUS_TEXT, useStreamStatus } from '../../hooks/streamHub'
import { SetAlertButton } from '../../PriceAlerts'
import { TechnicalControls, useTechnicalSettings, withTechnicalIndicators } from '../../kline/TechnicalControls'
import { CryptoPerpView, useCryptoSyncQueue } from './CryptoPerpView'
import { CryptoDrawer } from './CryptoDrawer'
import { CryptoMarketList, EXCHANGE_LIST_DOWN } from './CryptoMarketList'
import { CryptoRail } from './CryptoRail'
import { useConfigPatch } from '../../hooks/useConfigPatch'
import { HelpTip } from '../../ui/HelpTip'
import { PageHelp } from '../../ui/PageHelp'
import { WorkspaceSegment } from '../../ui/WorkspaceSegment'
import { TerminalLayout } from '../../ui/TerminalLayout'
import { cryptoHash, rememberPaletteVisit } from '../../paletteRoutes'
import { marketPalette, useCryptoPalette } from '../../marketPalette'
import { safeLocalStorage } from '../../safeStorage'
import {
  acceptChartTick, applyVenueMarket, backfillDays, backfillVenue, chartQuote, cryptoTopic, effectiveVenue, fallbackNotice, hashVenueMarketChange, matchesChartSource,
  perpSupported, readStoredVenueMarket, resolveVenueMarket, venueLabel, venueOptions, venueRecovered, writeStoredVenueMarket,
  type StoredVenueMarket,
} from './cryptoVenue'
import { chartState, fmtPairPrice, followAdd, followMove, followRemove, pairLabel, priceDigits, splitPair, takeCryptoBackfill, undoFollow } from '../../cryptoListModel'
import { isPageHash, pageHref } from '../../navigationModel'
import { cryptoChartIntervals, cryptoHeadStamp, onDemandInterval } from './cryptoKeys'
import { NotesBox } from '../../NotesBox'
import { OverviewPanel, useCryptoOverview } from '../../ui/OverviewPanel'
import { overviewAvailable } from '../../ui/overviewModel'
import { cryptoBottomTabs, pickBottomTab, type CryptoBottomKey } from '../../ui/bottomTabsModel'
import { publishAIContext, technicalIndicatorTags } from '../../aiChat'
import { stepPeriod, TERMINAL_KEY_BLOCKERS, terminalKey } from '../../ui/terminalKeys'
import './crypto.css'

const IV_TEXT: Record<string, string> = { '1m': '1 分', '5m': '5 分', '15m': '15 分', '1h': '1 小时', '4h': '4 小时', '1d': '日线' }
const IV_MS: Record<string, number> = {
  '1m': 60_000,
  '5m': 300_000,
  '15m': 900_000,
  '1h': 3_600_000,
  '4h': 14_400_000,
  '1d': 86_400_000,
}
type CryptoBar = { symbol: string; source: string; bar: Kline; closed: boolean; venue?: string; market?: string }
type BottomTab = CryptoBottomKey // v8-G2：概况 / 合约指标 / 笔记 / 归档状态（ui/bottomTabsModel）

// v4 P18（复评 P2-7）：图表与“最新”一律北京时间（原来是 UTC 且不标时区，和顶栏时钟差 8 小时）。
function label(ms: number, daily: boolean) {
  return beijingStamp(ms, daily)
}
const baseOf = (sym: string) => splitPair(sym)?.base ?? sym.replace(/(USDT|USDC|FDUSD|USD)$/, '')
// 日 K 双击弹出的当天（UTC 日）1 分钟走势卡片：按需加载（与 K 线渲染器同样不进加密页首屏包）。
const DayMinuteCard = lazy(() => import('../../charts/DayMinuteCard').then((m) => ({ default: m.DayMinuteCard })))
const hashSymbol = () => new URLSearchParams(location.hash.split('?')[1]).get('symbol') ?? ''
// X3：URL 同时携带 venue/market，切换品种时保留选择。
// v5 W5：永续并入加密行情页（方案 5.3、6.4），下方面板默认打开“合约指标”；v5 W11 起旧地址 #/markets/perp 跳到本页（参数保留）。
const cryptoHashWith = (sym: string, v: string, m: string) => pageHref('crypto', { symbol: sym, venue: v, market: m })

/** 加密行情一键开启（数据源或品种为空时）：内置币安、OKX，默认 BTC、ETH。 */
const CRYPTO_ENABLE = { sources: ['binance', 'okx'], symbols: ['BTCUSDT', 'ETHUSDT'] }

/** 图表高度跟着容器走（下方面板拖高时图表变矮）。 */
function useBoxHeight(min = 200) {
  const ref = useRef<HTMLDivElement>(null)
  const [height, setHeight] = useState(360)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el || typeof ResizeObserver === 'undefined') return
    // clientHeight 含上下内边距，减掉后才是图表能用的高度（否则时间轴被裁掉）。
    const observer = new ResizeObserver(() => {
      const style = getComputedStyle(el)
      const pad = (parseFloat(style.paddingTop) || 0) + (parseFloat(style.paddingBottom) || 0)
      setHeight(Math.max(min, Math.floor(el.clientHeight - pad)))
    })
    observer.observe(el)
    return () => observer.disconnect()
  }, [min])
  return [ref, height] as const
}

export default function Crypto() {
  const [drawer, setDrawer] = useState(false)
  const applyConfig = useConfigPatch()
  const [enabling, setEnabling] = useState(false)
  const [state, setState] = useState<CryptoState | null>(null)
  const [symbol, setSymbol] = useState('')
  const [interval, setInterval_] = useState('1h')
  const [bars, setBars] = useState<Kline[]>([])
  const [barsLoading, setBarsLoading] = useState(false)
  const [loadingMore, setLoadingMore] = useState(false)
  const [ticks, setTicks] = useState<Record<string, CryptoTick>>({})
  const [liveOn, setLiveOn] = useState(true)
  const streamStatus = useStreamStatus()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [renderer, setRenderer] = useKlineRenderer()
  const [technical, setTechnical] = useTechnicalSettings()
  const chartTheme = useChartTheme()
  const palette = useCryptoPalette()
  const colors = marketPalette(palette)
  const toast = useToast()
  const host = useTerminalHost()
  const [chartBox, chartHeight] = useBoxHeight()
  // v7-W2 / v8-G2：页签由永续是否可用、概况有没有数据推出（ui/bottomTabsModel）：永续没开时没有“合约指标”，下方不再重复一份“开启永续”。
  const [bottomTab, setBottomTab] = useState<BottomTab | null>(null)
  // 工具条“…”菜单：点外面收起（菜单里打开的告警、帮助对话框在菜单的 DOM 里，不会被误收）。
  const moreMenuRef = useRef<HTMLDetailsElement>(null)
  useEffect(() => {
    const close = (e: PointerEvent) => { const el = moreMenuRef.current; if (el?.open && !el.contains(e.target as Node)) el.open = false }
    document.addEventListener('pointerdown', close)
    return () => document.removeEventListener('pointerdown', close)
  }, [])

  // X3：交易所 / 市场选择（URL 优先于本地设置）、实际来源元数据与实时不可用提示。
  const [venue, setVenue] = useState('auto')
  const [market, setMarket] = useState('spot')
  const [comparison, setComparison] = useState<{ key: string; venue: string } | null>(null)
  const comparisonKey = `${symbol}:${venue}:${market}`
  useEffect(() => { setComparison(null) }, [comparisonKey])
  const [venueReady, setVenueReady] = useState(false)
  const [venueNotice, setVenueNotice] = useState('')
  const [stored, setStored] = useState<StoredVenueMarket>(() => readStoredVenueMarket(safeLocalStorage))
  const now = useNow(5000)
  const [loadedMeta, setMeta] = useState<(CryptoKlineMeta & { key: string }) | null>(null)
  const meta = loadedMeta?.key === `${symbol}:${interval}:${venue}:${market}` ? loadedMeta : null
  const lastChartTick = useRef<CryptoTick | null>(null)
  const [liveTick, setLiveTick] = useState<{ tick: CryptoTick; pushed: boolean } | null>(null)
  useEffect(() => {
    // 重连后先等本主题的新报价，不能让断线前的快照重新亮绿点。
    if (streamStatus !== 'connected') setLiveTick(prev => prev?.pushed ? null : prev)
  }, [streamStatus])
  const [unavailable, setUnavailable] = useState<CryptoUnavailable | null>(null)
  const [reloadKey, setReloadKey] = useState(0)
  const [backfill, setBackfill] = useState<CryptoBackfillStatus | null>(null)
  const [backfillBusy, setBackfillBusy] = useState(false)
  // v8-G2：下方“概况”（本地 1d K 线，服务端算；交易所和市场跟页面当前选择）
  const overview = useCryptoOverview(state?.configured && venueReady && symbol ? symbol : null, venue, market)

  // v5 W5：左栏与右栏的交易所数据（已关注交易对的 24h 行情）与本地 1h 收盘兜底。
  const [followedItems, setFollowedItems] = useState<Record<string, CryptoSymbolItem>>({})
  const [itemsMeta, setItemsMeta] = useState({ venue: '', at: 0 })
  const [itemsError, setItemsError] = useState('')
  const [snapshots, setSnapshots] = useState<Record<string, CryptoTickerSnapshot>>({})
  // 刚加入的交易对：等它出现在 state.symbols 里再选中（PATCH 之后热重载，loadState 才看得到）。
  const [pendingSelect, setPendingSelect] = useState('')
  const refreshedFor = useRef('')

  const moreRef = useRef(false)
  const loadingMoreRef = useRef(false)
  const earliestRef = useRef(0)
  const activeKeyRef = useRef('')
  const formedRef = useRef({ key: '', bucket: 0, exactMinute: 0 })
  const [backfillPolling, setBackfillPolling] = useState(false)
  // RP2：selectionRef 保存最新 venue/market；同一事件循环连续点选基于它拼 URL，避免闭包旧值丢失第一次选择。
  const selectionRef = useRef({ venue: 'auto', market: 'spot' })

  const loadState = useCallback(() => api.crypto().then(setState, (e: Error) => setError(e.message)), [])

  // v7（12-21 主人反馈）：告诉 AI 副驾当前交易对、实际取数的交易所、现货 / 永续、周期与图上开着的指标。
  // 默认进页时地址里没有 symbol，以前副驾就不知道在看哪个币。交易所写实际来源（自动时按返回的 venue），价格由服务端查本地 K 线。
  const aiVenue = meta?.venue === 'okx' || meta?.venue === 'binance' ? meta.venue : venue === 'okx' || venue === 'binance' ? venue : ''
  const aiIndicators = technicalIndicatorTags(technical).join(',')
  useEffect(() => {
    if (!symbol) return
    publishAIContext('crypto', { symbol, market, period: interval, ...(aiVenue ? { venue: aiVenue } : {}), ...(aiIndicators ? { indicators: aiIndicators.split(',') } : {}) })
    return () => publishAIContext('crypto', null)
  }, [symbol, market, interval, aiVenue, aiIndicators])

  // v7-W2（方案 D8）：[ ] 主图周期往短 / 往长切一档，和 A 股、美股一致；守卫见 ui/terminalKeys。
  const keyState = useRef({ interval, intervals: [] as string[] })
  keyState.current = { interval, intervals: state?.configured ? cryptoChartIntervals(state.intervals) : [] }
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement | null
      const blocked = !!t && (t.isContentEditable || !!t.closest(TERMINAL_KEY_BLOCKERS))
      const action = terminalKey(e, blocked, { period: true })
      if (action?.type !== 'period') return
      e.preventDefault()
      const next = stepPeriod(keyState.current.intervals, keyState.current.interval, action.delta)
      if (next) setInterval_(next)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])
  useEffect(() => {
    loadState()
  }, [loadState])
  useEffect(() => {
    if (state?.configured) {
      if (!state.symbols.includes(symbol)) {
        const requested = hashSymbol()
        setSymbol(state.symbols.includes(requested) ? requested : state.symbols[0])
      }
      // v7-W2：工具条比同步的周期多一个“4 小时”（cryptoKeys.cryptoChartIntervals），选中它不弹回。
      const chartIvs = cryptoChartIntervals(state.intervals)
      if (!chartIvs.includes(interval)) setInterval_(state.intervals[state.intervals.length - 1])
    }
  }, [state, symbol, interval])

  // X3：解析 venue/market（URL > 本地设置 > auto/spot）；URL 永续不支持时退回现货并提示。
  // 依赖全部为原始值或稳定状态，perpSymbols 用 join 键避免每次轮询新数组触发重解析。
  const perpSymbolsKey = (state?.perpSymbols ?? []).join(',')
  useEffect(() => {
    if (!state?.configured || !symbol) return
    const r = resolveVenueMarket({ hash: location.hash, stored, symbol, perpEnabled: !!state.perpEnabled, perpSymbols: state.perpSymbols ?? [] })
    setVenue(r.venue)
    setMarket(r.market)
    selectionRef.current = { venue: r.venue, market: r.market }
    setVenueNotice(r.notice)
    setVenueReady(true)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [symbol, state?.configured, state?.perpEnabled, perpSymbolsKey, stored])

  useEffect(() => {
    if (!state?.configured) return
    const onHash = () => {
      if (!isPageHash(location.hash, 'crypto')) return
      const requested = hashSymbol()
      // v5 W11：⌘K 刚把它加入关注（停在本页时打开的），本页的关注列表还是旧的：刷新一次（每个交易对只刷一次），刷新后再选中。
      if (requested && !state.symbols.includes(requested) && refreshedFor.current !== requested) {
        refreshedFor.current = requested
        void loadState()
        return
      }
      if (state.symbols.includes(requested)) {
        setSymbol(requested)
        // RQ3：同品种 URL 改 venue/market 也生效（复用永续退回规则）；与 selectionRef 不同才更新状态，
        // 不写回本地设置（RP3）。一次跳转只发一组 K 线请求。
        const r = hashVenueMarketChange(selectionRef.current, { hash: location.hash, symbol: requested, perpEnabled: !!state.perpEnabled, perpSymbols: state.perpSymbols ?? [] })
        if (r.changed) {
          selectionRef.current = { venue: r.venue, market: r.market }
          setVenue(r.venue)
          setMarket(r.market)
        }
        if (r.changed || r.notice) setVenueNotice(r.notice)
      }
    }
    onHash()
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [state, loadState])

  useEffect(() => {
    if (symbol) rememberPaletteVisit({ href: cryptoHash(symbol), title: pairLabel(symbol), detail: '加密交易对' })
  }, [symbol])

  const selectSymbol = useCallback((code: string) => {
    const cur = selectionRef.current
    const m = cur.market === 'perp' && !perpSupported(code, !!state?.perpEnabled, state?.perpSymbols ?? []) ? 'spot' : cur.market
    setSymbol(code)
    if (m !== cur.market) {
      selectionRef.current = { venue: cur.venue, market: m }
      setMarket(m)
    }
    location.hash = cryptoHashWith(code, cur.venue, m)
  }, [state])

  useEffect(() => {
    if (pendingSelect && state?.configured && state.symbols.includes(pendingSelect)) {
      selectSymbol(pendingSelect)
      setPendingSelect('')
    }
  }, [pendingSelect, state, selectSymbol])

  const selectVenue = useCallback((v: string) => {
    if (v === selectionRef.current.venue) return
    const next = applyVenueMarket(selectionRef.current, { venue: v })
    selectionRef.current = next
    setVenue(next.venue)
    setMarket(next.market)
    setStored(next)
    writeStoredVenueMarket(safeLocalStorage, next.venue, next.market)
    setVenueNotice('')
    if (symbol) location.hash = cryptoHashWith(symbol, next.venue, next.market)
  }, [symbol])

  const selectMarket = useCallback((m: string) => {
    if (m === selectionRef.current.market) return
    const next = applyVenueMarket(selectionRef.current, { market: m })
    selectionRef.current = next
    setVenue(next.venue)
    setMarket(next.market)
    setStored(next)
    writeStoredVenueMarket(safeLocalStorage, next.venue, next.market)
    setVenueNotice('')
    if (symbol) location.hash = cryptoHashWith(symbol, next.venue, next.market)
  }, [symbol])

  const running = state?.configured && state.status.running
  useVisibilityPoll(loadState, running ? 3000 : null)

  // ---- v5 W5：关注列表（写回 crypto.symbols，再触发现有同步）----
  const symbols = useMemo(() => (state?.configured ? state.symbols : []), [state])
  const symbolsRef = useRef<string[]>([])
  symbolsRef.current = symbols
  const followPatch = useConfigPatch(() => { void loadState() })
  const syncQueue = useCryptoSyncQueue(() => { void loadState() })
  // v5 W11：⌘K“加入关注并打开”的新交易对还没有历史：关注列表里出现它之后同步一轮开始回填（和左栏 ★ 同一个队列）。
  const syncRequest = useRef(syncQueue.request)
  syncRequest.current = syncQueue.request
  useEffect(() => {
    if (state?.configured && takeCryptoBackfill(state.symbols)) void syncRequest.current()
  }, [state])

  const follow = async (code: string) => {
    const prev = symbolsRef.current
    if (prev.includes(code)) { selectSymbol(code); return }
    const next = followAdd(prev, code)
    if (await followPatch({
      path: 'crypto.symbols', value: next, previous: prev, undoValue: () => undoFollow(symbolsRef.current, { kind: 'add', symbol: code }),
      label: '关注的交易对', valueText: `加入 ${pairLabel(code)}`,
    })) {
      setPendingSelect(code)
      await loadState()
      await syncQueue.request() // 新交易对还没有历史：同步一轮开始回填（正在同步时排队）
    }
  }
  const unfollow = async (code: string) => {
    const prev = symbolsRef.current
    const next = followRemove(prev, code)
    if (!next) { toast.error('至少保留一个交易对'); return }
    const index = prev.indexOf(code)
    await followPatch({
      path: 'crypto.symbols', value: next, previous: prev, undoValue: () => undoFollow(symbolsRef.current, { kind: 'remove', symbol: code, index }),
      label: '关注的交易对', valueText: `取消 ${pairLabel(code)}`,
    })
  }
  const reorder = async (id: string, target: string) => {
    const prev = symbolsRef.current
    const next = followMove(prev, id, target)
    if (next.join() === prev.join()) return
    setState((cur) => (cur?.configured ? { ...cur, symbols: next } : cur)) // 先按新顺序显示，失败时 loadState 会改回来
    if (!await followPatch({ path: 'crypto.symbols', value: next, previous: prev, label: '关注顺序', valueText: next.map(pairLabel).join('、') })) void loadState()
  }

  // 已关注交易对的交易所 24h 行情（左栏现价兜底、右栏 24h 关键位）；交易所取不到时左栏只用本地与推流。
  const symbolsKey = symbols.join(',')
  useVisibilityPoll(({ active }) => {
    if (!symbolsKey) return
    return api.cryptoSymbols({ venue, symbols: symbolsKey.split(',') }).then(
      (r) => { if (!active()) return; setFollowedItems(Object.fromEntries(r.items.map((it) => [it.symbol, it]))); setItemsMeta({ venue: r.venue, at: r.tickersAt }); setItemsError('') },
      () => { if (active()) setItemsError(EXCHANGE_LIST_DOWN) },
    )
  }, 120_000, { immediate: true, key: `${symbolsKey}|${venue}` })
  useVisibilityPoll(({ active }) => api.cryptoTickers().then(({ items }) => {
    if (active()) setSnapshots(Object.fromEntries(items.map((item) => [item.symbol, item])))
  }, () => {}), 5 * 60_000, { immediate: true, key: symbolsKey })

  // 同步一轮结束后，当前交易对如果还没有 K 线（刚加入、回填中），重新取一次。
  const wasRunning = useRef(false)
  useEffect(() => {
    if (wasRunning.current && !running && bars.length === 0) setReloadKey((k) => k + 1)
    wasRunning.current = !!running
  }, [running, bars.length])

  // 订阅恢复时从实际交易所补到断线前，最新未收盘的一根仍由推送维护。
  const syncing = useRef<AbortController | null>(null)
  const missingFrom = useRef(0)
  const [historyGap, setHistoryGap] = useState(false)
  const history = useRef(bars)
  useEffect(() => { history.current = bars }, [bars])
  const actual = effectiveVenue(meta)
  const perpVenue = market === 'perp' ? actual : undefined
  const perpAnchor = useRef<HTMLDivElement>(null)
  const openPerp = () => {
    setComparison(null)
    setBottomTab('perp')
    requestAnimationFrame(() => perpAnchor.current?.scrollIntoView({ block: 'start' }))
  }
  const syncTail = useCallback(async () => {
    const key = activeKeyRef.current
    if (!actual || !key || syncing.current) return
    const controller = new AbortController()
    syncing.current = controller
    const before = history.current
    const duration = IV_MS[interval] ?? 60_000
    const anchor = missingFrom.current || before.at(-1)?.t || 0
    missingFrom.current = anchor
    try {
      const result = await recoverClosedTail(anchor, duration, async to => {
        const r = await api.cryptoKlines(symbol, interval, to, to ? 500 : 20, !to, actual, market)
        if (controller.signal.aborted || activeKeyRef.current !== key || effectiveVenue(r) !== actual) throw new Error()
        return { bars: r.klines, more: r.more, next: r.klines[0]?.t ?? 0 }
      }, { signal: controller.signal })
      if (controller.signal.aborted || activeKeyRef.current !== key) return
      const tail = result.bars
      const last = tail.at(-1)?.t
      missingFrom.current = result.nextAnchor
      if (result.historyGap) setHistoryGap(true)
      else if (result.gap) toast.error('交易所 K 线尚未更新到最近收盘')
      if (last) {
        setMeta(prev => prev?.key === key ? { ...prev, lastT: last } : prev)
        if (!earliestRef.current) earliestRef.current = tail[0].t
        setBars(prev => mergeTail(prev, before, tail))
      }
    } catch {
      if (!controller.signal.aborted && activeKeyRef.current === key) toast.error('未能从当前交易所补齐 K 线')
    } finally { if (syncing.current === controller) syncing.current = null }
  }, [actual, symbol, interval, market, toast])

  useEffect(() => {
    if (!symbol || !venueReady) return
    let valid = true
    const reqKey = `${symbol}:${interval}:${venue}:${market}`
    activeKeyRef.current = reqKey
    setHistoryGap(false)
    formedRef.current = { key: reqKey, bucket: 0, exactMinute: 0 }
    moreRef.current = false
    loadingMoreRef.current = false
    earliestRef.current = 0
    setLoadingMore(false)
    setBars([])
    setError('')
    setMeta(null)
    lastChartTick.current = null
    setLiveTick(null)
    setUnavailable(null)
    setBarsLoading(true)
    api.cryptoKlines(symbol, interval, 0, 600, true, venue, market).then(
      (r) => {
        if (!valid || activeKeyRef.current !== reqKey) return
        setBarsLoading(false)
        setBars(r.klines)
        moreRef.current = r.more
        earliestRef.current = r.klines[0]?.t ?? 0
        setMeta({ key: reqKey, venue: r.venue, source: r.source, requestedVenue: r.requestedVenue, fallback: r.fallback, lastT: r.lastT })
      },
      (e: Error) => {
        if (!valid || activeKeyRef.current !== reqKey) return
        setBarsLoading(false)
        setError(e.message)
      },
    )
    return () => {
      valid = false
      activeKeyRef.current = ''
      syncing.current?.abort()
      syncing.current = null
      missingFrom.current = 0
    }
  }, [symbol, interval, venue, market, venueReady, reloadKey])

  // 左栏现价：沿用旧主题（首选交易所现货），只更新列表，不参与图表合并。
  const applyStripTick = (tick: CryptoTick) => {
    const time = Date.parse(tick.time)
    if (!Number.isFinite(time) || !Number.isFinite(tick.price) || tick.price <= 0) return
    setTicks(prev => prev[tick.symbol] && Date.parse(prev[tick.symbol].time) > time ? prev : { ...prev, [tick.symbol]: tick })
  }

  // 回退期间只查本地覆盖范围。所选交易所补齐该周期后，整图重取，避免拼接两所价格。
  useVisibilityPoll(async ({ active }) => {
    const snapshot = await api.crypto()
    if (active() && snapshot.configured && venueRecovered(snapshot.coverage, venue, market, symbol, interval)) {
      setReloadKey(k => k + 1)
    }
  }, liveOn && meta?.fallback ? 60_000 : null, { key: meta?.key })

  // 图表实时价：只接收与当前实际来源（venue/market/symbol）一致的事件。
  const applyChartTick = (tick: CryptoTick, topic: string) => {
    if (!acceptChartTick(tick, lastChartTick.current, meta, market, symbol)) return
    const time = Date.parse(tick.time)
    const key = `${symbol}:${interval}:${venue}:${market}`
    if (activeKeyRef.current !== key) return
    const duration = IV_MS[interval] ?? 60_000
    const bucket = Math.floor(time / duration) * duration
    if (formedRef.current.key !== key) formedRef.current = { key, bucket: 0, exactMinute: 0 }
    const formed = formedRef.current
    if (bucket < formed.bucket) return
    // 同批推流在 React 提交前就可能乱序，三个显示位置共用同步记录的时间。
    lastChartTick.current = tick
    setLiveTick({ tick, pushed: !!topic })
    setUnavailable(null)
    if (formed.bucket && bucket > formed.bucket && (interval !== '1m' || formed.exactMinute !== formed.bucket)) {
      void syncTail()
    }
    formed.bucket = bucket
    if (interval === '1m' && formed.exactMinute >= bucket) return
    setBars((prev) => {
      const last = prev.at(-1)
      if (!last || bucket < last.t) return prev
      if (bucket === last.t) {
        return [...prev.slice(0, -1), { ...last, c: tick.price, h: Math.max(last.h, tick.price), l: Math.min(last.l, tick.price) }]
      }
      const open = bucket - last.t === duration ? last.c : tick.price
      // 实时价拼出来的这根还没收盘，交易所没给量：量记为 NaN（图上不画、图例不显示），收盘后补拉的真实 K 线会替换它。
      return [...prev, { t: bucket, o: open, h: Math.max(open, tick.price), l: Math.min(open, tick.price), c: tick.price, v: Number.NaN, q: Number.NaN }]
    })
  }
  const applyMinute = (event: CryptoBar) => {
    const key = `${symbol}:${interval}:${venue}:${market}`
    if (interval !== '1m' || activeKeyRef.current !== key) return
    if (!matchesChartSource(event, meta, market, symbol)) return
    setUnavailable(null)
    const { bar } = event
    if (formedRef.current.key !== key) formedRef.current = { key, bucket: 0, exactMinute: 0 }
    formedRef.current.exactMinute = Math.max(formedRef.current.exactMinute, bar.t)
    setBars((prev) => {
      const last = prev.at(-1)
      if (!last || bar.t > last.t) return [...prev, bar]
      if (last.t === bar.t) return [...prev.slice(0, -1), bar]
      if (!event.closed || prev.at(-2)?.t !== bar.t) return prev
      return [...prev.slice(0, -2), bar, last]
    })
  }
  // RO6：只在事件 venue 等于当前显示的数据来源时提示「实时不可用」。
  const applyUnavailable = (u: CryptoUnavailable) => {
    if (matchesChartSource(u, meta, market, symbol)) {
      setLiveTick(null)
      setUnavailable(u)
    }
  }

  const stripTopics = state?.configured ? [...new Set(state.symbols)].sort().map(code => `crypto:${code}`).join(',') : ''
  useLiveStream<{ crypto_tick: CryptoTick }>(
    stripTopics && liveOn ? stripTopics : null,
    { crypto_tick: applyStripTick },
    async () => symbol ? { crypto_tick: await api.cryptoPrice(symbol) } : {},
  )
  const chartTopic = state?.configured ? cryptoTopic(meta, market, symbol) : ''
  useLiveStream<{ crypto_tick: CryptoTick; crypto_bar: CryptoBar; crypto_unavailable: CryptoUnavailable }>(
    chartTopic && liveOn ? chartTopic : null,
    { crypto_tick: applyChartTick, crypto_bar: applyMinute, crypto_unavailable: applyUnavailable },
    async () => {
      // REST 兜底只有「自动 + 现货」语义与首选现货价一致；其余组合宁缺毋滥。
      if (!symbol || venue !== 'auto' || market !== 'spot') return {}
      const t = await api.cryptoPrice(symbol)
      return { crypto_tick: { ...t, venue: t.source, market: 'spot' } }
    },
    { onResume: () => void syncTail(), onReconnect: ({ first }) => { if (!first) void syncTail() } },
  )

  // X3：回填更早历史（单一 venue，POST 不传 auto）。运行中每 2 秒轮询进度，可取消。
  const stopBackfillPoll = useCallback(() => setBackfillPolling(false), [])
  const beginBackfillPoll = useCallback(() => setBackfillPolling(true), [])
  // P9-B4：回填进度轮询改为后台标签页自动暂停（切回前台立即补查一次）。
  useVisibilityPoll(({ active }) => api.cryptoBackfillState().then(
    (st) => {
      if (!active()) return
      setBackfill(st)
      if (st.state !== 'running') {
        stopBackfillPoll()
        if (st.state === 'done') {
          toast.success(`回填完成：${st.rows} 根 / ${st.pages} 页`)
          setReloadKey(k => k + 1)
        } else if (st.state === 'failed') {
          toast.error(st.error || '回填失败')
        }
      }
    },
    () => {},
  ), backfillPolling ? 2000 : null)

  const bfVenue = backfillVenue(meta)
  const bfDays = backfillDays(interval)
  const bfRunning = backfill?.state === 'running'

  const startBackfill = async () => {
    if (!bfVenue || !bfDays || !symbol || backfillBusy) return
    setBackfillBusy(true)
    try {
      const st = await api.cryptoBackfillStart({ venue: bfVenue, market, symbol, interval, days: bfDays })
      setBackfill(st)
      beginBackfillPoll()
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        toast.error('已有回填任务在运行')
        beginBackfillPoll()
      } else {
        toast.error(e instanceof Error ? e.message : String(e))
      }
    } finally {
      setBackfillBusy(false)
    }
  }
  const cancelBackfill = async () => {
    try {
      await api.cryptoBackfillCancel()
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    }
  }

  const enableCrypto = async () => {
    setEnabling(true)
    try {
      const cfg = (await api.appConfig()).config.crypto
      const value = {
        sources: cfg?.sources?.length ? cfg.sources : CRYPTO_ENABLE.sources,
        symbols: cfg?.symbols?.length ? cfg.symbols : CRYPTO_ENABLE.symbols,
      }
      if (await applyConfig({ path: 'crypto', value, previous: { sources: cfg?.sources ?? [], symbols: cfg?.symbols ?? [] }, label: '加密行情', valueText: value.symbols.join('、') })) {
        await syncQueue.request() // 刚开启时热重建已自动开始第一轮同步，正在同步时排队，不重复请求
      }
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      setEnabling(false)
      loadState()
    }
  }

  const loadOlder = useCallback(() => {
    const reqKey = `${symbol}:${interval}:${venue}:${market}`
    if (!symbol || !moreRef.current || loadingMoreRef.current || earliestRef.current <= 0) return
    loadingMoreRef.current = true
    setLoadingMore(true)
    const beforeT = earliestRef.current
    api
      .cryptoKlines(symbol, interval, beforeT, 500, false, venue, market)
      .then(
        (r) => {
          if (activeKeyRef.current !== reqKey) return
          if (actual && r.klines.length && effectiveVenue(r) !== actual) {
            setError('更早的 K 线来自其他交易所，未拼入当前图表')
            return
          }
          if (r.klines.length === 0) {
            moreRef.current = false
            return
          }
          setBars((prev) => {
            const seen = new Set(prev.map((x) => x.t))
            const fresh = r.klines.filter((x) => !seen.has(x.t))
            if (fresh.length === 0) {
              moreRef.current = false
              return prev
            }
            const next = [...fresh, ...prev]
            earliestRef.current = next[0].t
            moreRef.current = r.more
            return next
          })
        },
        (e: Error) => {
          if (activeKeyRef.current !== reqKey) return
          setError(e.message)
        },
      )
      .finally(() => {
        if (activeKeyRef.current === reqKey) {
          loadingMoreRef.current = false
          setLoadingMore(false)
        }
      })
  }, [symbol, interval, venue, market, actual])

  // 日 K（现货）双击某一根：弹出这一天（UTC 日）的 1 分钟走势卡片；换品种、周期、交易所或市场时关掉。
  const [dayCard, setDayCard] = useState<{ date: string; at: { x: number; y: number } } | null>(null)
  useEffect(() => { setDayCard(null) }, [symbol, interval, venue, market])
  const dayCardOn = interval === '1d' && market === 'spot'
  const openDay = useCallback((date: string, at: { x: number; y: number }) => setDayCard({ date, at }), [])
  const loadDay = useCallback((date: string, signal: AbortSignal) => api.cryptoMinuteDay(symbol, date, venue, signal), [symbol, venue])

  const kline = useMemo<KlineData | null>(() => {
    void chartTheme // K 线渲染器在主题切换时按新 CSS 变量重建（chartTheme 变化即换肤）
    // 切周期的首帧仍有上一轮 bars，不能把同一天的小时线当成多根同日期的日线。
    if (!meta || bars.length === 0) return null
    const daily = interval === '1d'
    const close = bars.map((b) => b.c)
    return withTechnicalIndicators({
      dates: bars.map((b) => label(b.t, daily)),
      times: daily ? undefined : bars.map((b) => b.t / 1000),
      tz: 28_800, // 北京时间（与看盘页一致）
      close,
      open: bars.map((b) => b.o),
      high: bars.map((b) => b.h),
      low: bars.map((b) => b.l),
      volume: bars.map((b) => knownVolume(b.v)),
      title: `${pairLabel(symbol)} ${IV_TEXT[interval] ?? interval}${market === 'perp' ? ' · 永续' : ''}`,
      digits: priceDigits(close[close.length - 1]), // 与报价头、左栏同一套小数位（cryptoListModel.priceDigits）
      volUnit: baseOf(symbol),
      currency: splitPair(symbol)?.quote, // 悬停信息框注明价格单位（USDT 等计价币）
    }, technical, undefined, palette)
  }, [meta, bars, interval, symbol, market, chartTheme, technical, palette])

  const sync = () => {
    setBusy(true)
    api
      .syncCrypto()
      .then(loadState, (e: Error) => setError(e.message))
      .finally(() => setBusy(false))
  }

  const drawerEl = drawer && <CryptoDrawer onClose={() => setDrawer(false)} onSaved={loadState} />

  if (state && !state.configured) {
    return (
      <div className="page">
        <div className="page-head">
          <h1 className="flex items-center gap-2">加密行情 <PageHelp page="crypto" /></h1>
          <WorkspaceSegment path="crypto" />
        </div>
        <section className="panel flex flex-col items-center justify-center gap-3 py-10 text-center" data-ux-block="crypto-setup" aria-label="开启加密行情" data-empty="">
          <div className="flex items-center gap-1.5 text-sm font-semibold text-[var(--ink)]">加密行情还没开启 <HelpTip helpKey="crypto-setup" label="开启加密行情" /></div>
          <div className="flex flex-wrap items-center justify-center gap-2">
            <button type="button" className="btn btn-primary" disabled={enabling} onClick={() => { void enableCrypto() }}>
              <Power className="h-3.5 w-3.5" />
              {enabling ? '正在开启…' : '一键开启加密行情'}
            </button>
            <button type="button" className="btn" onClick={() => setDrawer(true)}>
              <SlidersHorizontal className="h-3.5 w-3.5" />
              交易所与代理
            </button>
          </div>
        </section>
        {drawerEl}
      </div>
    )
  }

  const last = meta ? bars.at(-1) : undefined
  const cov = state?.configured ? state.coverage.filter((c) => c.symbol === symbol) : []
  const perpOk = perpSupported(symbol, !!state?.perpEnabled, state?.perpSymbols ?? [])
  const bottomTabs = cryptoBottomTabs({ overview: overviewAvailable(overview), perp: perpOk })
  const shownTab = pickBottomTab(bottomTab, bottomTabs) ?? 'archive'
  const quote = splitPair(symbol)?.quote
  const item = followedItems[symbol] ?? null
  const intervalMs = IV_MS[interval] ?? 60_000
  const closed = last && last.t + intervalMs > Date.now() ? bars.at(-2) : last
  // 共用 SSE 连接打开不等于本合约有报价。现货断线时的 REST 兜底也不能点亮推流。
  const connected = streamStatus === 'connected'
  const tick = liveTick?.pushed === connected ? liveTick.tick : null
  const head = chartQuote({ symbol, market, meta, tick, bar: closed, current: last, now })
  const chg = head.change
  const status = !liveOn ? '已暂停' : head.status ?? STREAM_STATUS_TEXT[streamStatus]
  const { price: shownPrice, pct24h: pct24, source: priceSource } = head
  const chartMode = chartState(bars.length, symbol, state?.configured ? state.coverage : [], !!running || syncQueue.queued || pendingSelect === symbol)
  const up = colors.upClass
  const down = colors.downClass
  // v4 P15：旧永续地址在永续没开时由右栏资金费率卡说明，不再重复提示“已退回现货”。
  const notice = venueNotice
  // v7-W2：“最新”取实时价的时间；没有实时价时写最后一根 K 线的收盘时间（cryptoKeys.cryptoHeadStamp）。
  const stamp = cryptoHeadStamp({ tickTime: head.tickTime, lastT: head.lastT, intervalMs, now: Date.now() })

  // 交易所与现货 / 永续放在左栏顶部（低频切换；评审 4.4），图表工具条只留周期与指标，保持一行。
  const booting = !state && !error
  const venueControls = state?.configured ? (
    <div className="crypto-venue" data-ux-block="crypto-venue">
      <div className="seg" role="group" aria-label="交易所">
        {venueOptions(state.venues).map((v) => (
          <button key={v} type="button" className={v === venue ? 'on' : ''} onClick={() => selectVenue(v)}>{venueLabel(v)}</button>
        ))}
      </div>
      <div className="seg" role="group" aria-label="市场">
        <button type="button" className={market === 'spot' ? 'on' : ''} onClick={() => selectMarket('spot')}>现货</button>
        <button type="button" className={market === 'perp' ? 'on' : ''} disabled={!perpOk}
          title={perpOk ? undefined : '永续没开或这个币不在永续品种里：在右栏“资金费率”里开启'} onClick={() => selectMarket('perp')}>永续</button>
      </div>
    </div>
  ) : null

  const main = (
    <div className="crypto-main">
      <div className="crypto-qhead" data-ux-block="crypto-quote">
        <strong className="crypto-pair" data-sec={`crypto:${symbol}`}>{symbol ? pairLabel(symbol) : '—'}</strong>
        {market === 'perp' && <span className="tag tag-muted">永续</span>}
        <span className="crypto-price mono">{fmtPairPrice(shownPrice, quote) || '—'}</span>
        {pct24 != null && <span className={`mono text-xs ${pct24 >= 0 ? up : down}`}>{pct24 >= 0 ? '+' : '−'}{Math.abs(pct24).toFixed(2)}% · 24h</span>}
        {chg !== null && <span className={`mono text-xs ${chg >= 0 ? up : down}`} title={head.tickTime ? '当前这根 K 线的开盘到现在' : '已收盘这根 K 线的开盘到收盘'}>本根 {signedPct(chg, 2)}</span>}
        <button type="button" onClick={() => { setLiveTick(null); setLiveOn(v => !v) }} className="crypto-live"
          title={!liveOn ? '实时刷新已暂停（点击恢复）' : head.status ? '正在等待主图交易所的实时报价（点击暂停）' : `${status}（点击暂停）`}>
          <span className={`crypto-dot ${!liveOn || head.status ? '' : connected ? 'is-ok' : streamStatus === 'offline' ? 'is-bad' : 'is-warn'}`} aria-hidden="true" />
          {status}
        </button>
        {(priceSource || stamp.text) ? <span className="crypto-meta mono" title={[[priceSource, stamp.text].filter(Boolean).join(' · '), stamp.title || '时间均为北京时间'].join('\n')}>{[priceSource, stamp.text].filter(Boolean).join(' · ')}</span> : null}
        {liveOn && head.stale && !unavailable && <span className="tag tag-warn">报价已过期</span>}
        {unavailable && matchesChartSource(unavailable, meta, market, symbol) && <span className="tag tag-bad" title={unavailable.reason}>实时不可用</span>}
        {/* v7-W2：设告警从“…”里提到报价头，和 A 股看盘一样一步打开 */}
        {market === 'perp' && perpOk && <button type="button" className="btn h-7 px-2 text-xs lg:hidden" onClick={openPerp}>查看最近结算 ›</button>}
        {symbol && <span className="crypto-qhead-act" title="监控默认交易所的现货价格"><SetAlertButton label="设现货告警" target={{ kind: 'crypto', code: symbol, name: '' }} className="btn h-7 px-2.5 text-xs max-[1366px]:gap-0 max-[1366px]:px-1.5 max-[1366px]:text-[0px]" /></span>}
      </div>

      {/* 配置还没取到时先占好工具条的高度，取到后图表不往下跳 */}
      {booting && <div className="crypto-toolbar is-loading" aria-hidden="true" />}
      {state?.configured && (
        <div className="crypto-toolbar" role="toolbar" aria-label="图表工具条" data-ux-block="crypto-toolbar">
          <div className="seg" role="group" aria-label="周期">
            {cryptoChartIntervals(state.intervals).map((iv) => (
              <button key={iv} type="button" className={iv === interval ? 'on' : ''} onClick={() => setInterval_(iv)}>{IV_TEXT[iv] ?? iv}</button>
            ))}
          </div>
          <TechnicalControls settings={technical} onChange={setTechnical} />
          <details ref={moreMenuRef} className="crypto-more" data-ux-block="crypto-more" data-help-key="crypto-more">
            <summary aria-label="更多：图表引擎、交易所与代理、帮助" title="交易所与代理、回填更早历史、图表引擎、这页怎么用"><MoreHorizontal className="h-4 w-4" aria-hidden="true" /></summary>
            <div className="crypto-more-menu" role="group" aria-label="更多">
              <button type="button" className="btn h-7 justify-start px-2.5 text-xs" onClick={() => setDrawer(true)} data-ux-block="crypto-drawer-open">
                <SlidersHorizontal className="h-3.5 w-3.5" />交易所与代理
              </button>
              {bfVenue && bfDays && !bfRunning && (
                <button type="button" className="btn h-7 justify-start px-2.5 text-xs" disabled={backfillBusy} onClick={() => { void startBackfill() }}
                  title={`向前回填约 ${bfDays} 天更早历史（只补最早数据之前，中间缺口不补）`}>
                  <RefreshCw className="h-3.5 w-3.5" />{backfillBusy ? '提交中…' : '回填更早历史'}
                </button>
              )}
              <span className="crypto-more-label">图表引擎</span>
              <div className="seg">
                {RENDERERS.map((r) => (
                  <button key={r.id} type="button" className={r.id === renderer.id ? 'on' : ''} onClick={() => setRenderer(r.id)}>{r.label}</button>
                ))}
              </div>
              <PageHelp page="crypto" className="justify-start" />
            </div>
          </details>
        </div>
      )}

      {(error || notice || historyGap || meta?.fallback || bfRunning) && (
        <div className="crypto-notes" role="status">
          {error && <span className="text-[var(--bad)]" role="alert">{error}</span>}
          {notice && <span>{notice}</span>}
          {historyGap && <span className="text-[var(--warn)]" title="实时行情继续更新，计算指标时仅包含已取到的 K 线">部分历史 K 线缺失</span>}
          {meta?.fallback && <span>{fallbackNotice(meta.requestedVenue ?? venue, meta)}</span>}
          {meta?.fallback && bfVenue && bfDays && !bfRunning && (
            <button type="button" className="btn h-6 px-2 text-xs" disabled={backfillBusy} onClick={() => { void startBackfill() }}>{backfillBusy ? '提交中…' : '回填更早历史'}</button>
          )}
          {bfRunning && <>
            <span className="mono">回填中：{backfill?.rows ?? 0} 根 / {backfill?.pages ?? 0} 页</span>
            <button type="button" className="btn h-6 px-2 text-xs" onClick={() => { void cancelBackfill() }}>取消</button>
          </>}
        </div>
      )}

      <div className="crypto-chart" ref={chartBox}>
        {kline ? (
          <Suspense fallback={<div className="empty" style={{ height: chartHeight }}>加载图表…</div>}>
            <renderer.Component
              palette={palette}
              data={kline}
              height={chartHeight}
              fill // TradingView 渲染器撑满图表区（OHLC 信息条换行、底部署名都算在内）；ECharts 渲染器按 height
              seriesKey={`${symbol}:${interval}:${venue}:${market}`}
              onReachLeft={loadOlder}
              loadingMore={loadingMore}
              onBarActivate={dayCardOn ? openDay : undefined}
            />
          </Suspense>
        ) : (
          <div className="empty crypto-chart-empty" style={{ height: chartHeight }} role="status" data-chart-state={chartMode}>
            {!symbol ? '加载中…'
              : chartMode === 'backfilling' ? <><RefreshCw className="h-4 w-4 animate-spin" aria-hidden="true" />正在回填 {pairLabel(symbol)} 的历史 K 线（后台同步中，几分钟内出现）</>
                : barsLoading ? `正在加载 ${pairLabel(symbol)} ${IV_TEXT[interval] ?? interval} K 线…`
                  : <>{error ? `${pairLabel(symbol)} 的 K 线没取到` : `本地还没有 ${pairLabel(symbol)} ${IV_TEXT[interval] ?? interval} K 线`}
                    <button type="button" className="btn h-7 px-2.5 text-xs" onClick={sync} disabled={busy || !!running}>立即同步</button></>}
          </div>
        )}
        {dayCard && dayCardOn && kline && (
          <Suspense fallback={null}>
            <DayMinuteCard key={`${symbol}:${venue}`} title={pairLabel(symbol)} symbol={symbol} date={dayCard.date} at={dayCard.at} dates={kline.dates}
              digits={kline.digits ?? 2} load={loadDay} onDate={(date) => setDayCard((c) => (c ? { ...c, date } : c))} onClose={() => setDayCard(null)} />
          </Suspense>
        )}
      </div>
    </div>
  )

  const bottomBar = (
    <div className="flex items-center gap-1">
      <HelpTip helpKey="terminal-bottom" label="下方资料面板" />
      <div className="flex items-center gap-1" role="tablist" aria-label="资料">
      {/* v7-W2：永续没开时不放“合约指标”页签，“开启永续”只在右栏资金费率卡里出现一次；v8-G2 加“概况”“笔记” */}
      {bottomTabs.map((t) => <button key={t.key} type="button" role="tab" aria-selected={shownTab === t.key} className={`crypto-btab ${shownTab === t.key ? 'on' : ''}`} onClick={() => setBottomTab(t.key)}>{t.label}</button>)}
      </div>
    </div>
  )

  const bottom = !state?.configured || !symbol || !venueReady ? null : shownTab === 'overview'
    ? <OverviewPanel data={overview} unit="天" market="crypto" palette={palette} />
    : shownTab === 'notes'
    ? <NotesBox target={`crypto:${symbol}`} label={pairLabel(symbol)} />
    : shownTab === 'perp'
    ? <div ref={perpAnchor} className="max-lg:scroll-mt-20">
      {market === 'perp' && !meta && !error
        ? <p className="p-3 text-xs text-[var(--ink-2)]" role="status">正在确认主图交易所…</p>
        : <CryptoPerpView symbol={symbol} perpEnabled={!!state.perpEnabled} perpSymbols={state.perpSymbols ?? []} perpVenues={state.perpVenues ?? []}
          pageVenue={venue} perpVenue={perpVenue} comparison={comparison?.key === comparisonKey ? comparison.venue : ''}
          onCompare={v => setComparison({ key: comparisonKey, venue: v })} market={palette} onChanged={loadState} />}
    </div>
    : (
      <section data-ux-block="crypto-archive" aria-label="本地后台归档状态">
        <div className="flex flex-wrap items-center gap-2 px-3 py-2 text-xs">
          <HelpTip helpKey="crypto-archive" label="本地后台归档状态" />
          <span className={`tag ${state.status.running ? 'tag-cold' : 'tag-ok'}`}>{state.status.running ? '归档同步中' : `每 ${state.status.every} 归档`}</span>
          {state.status.lastRun && <span className="mono text-[var(--ink-2)]">上次 {beijingStamp(new Date(state.status.lastRun).getTime())}</span>}
          {state.status.errors > 0 && <span className="tag tag-bad">{state.status.errors} 项失败</span>}
          <button type="button" className="btn ml-auto h-7 px-2.5 text-xs" onClick={sync} disabled={busy || state.status.running}>
            <RefreshCw className={`h-3.5 w-3.5 ${state.status.running ? 'animate-spin' : ''}`} />
            {state.status.running ? '同步中…' : '立即同步'}
          </button>
        </div>
        <table className="table static">
          <thead>
            <tr><th>交易对</th><th>周期</th><th className="num">已存根数</th><th>最早时间</th><th>最新时间</th><th>来源</th></tr>
          </thead>
          <tbody>
            {cov.map((c) => (
              <tr key={`${c.venue ?? ''}:${c.market ?? 'spot'}:${c.interval}`}>
                <td className="font-medium" data-sec={`crypto:${c.symbol}`}>{pairLabel(c.symbol)}</td>
                <td>{IV_TEXT[c.interval] ?? c.interval}{c.market === 'perp' ? ' · 永续' : ''}
                  {onDemandInterval(c.interval, state.intervals) && <span className="tag tag-muted ml-1.5" title="这个周期不在同步周期里：打开它的图时才向交易所补拉，平时不更新，最新时间停在上次打开时">按需拉取</span>}</td>
                <td className="num mono">{c.count.toLocaleString()}</td>
                <td className="mono text-xs text-[var(--ink-2)]">{label(c.first, false)}</td>
                <td className="mono text-xs text-[var(--ink-2)]">{label(c.last, false)}</td>
                <td><span className="tag tag-muted">{c.source}</span></td>
              </tr>
            ))}
            {cov.length === 0 && (
              <tr><td colSpan={6} className="muted">{running ? `正在回填 ${pairLabel(symbol)}…` : `本地还没有 ${pairLabel(symbol)} 的数据，点“立即同步”拉取。`}</td></tr>
            )}
          </tbody>
        </table>
      </section>
    )

  return (
    <div ref={host} className="crypto-host" data-ux-block="crypto">
      <TerminalLayout storageKey="crypto" mainMin={380} leftLabel="加密交易对" rightLabel="共振与资金费率" bottomLabel="资料"
        // v5 W11b：“加密行情 ｜ Polymarket”分段放在左栏最上面（不再占页面顶部一整行），三栏和 A股、美股从同一个 y 开始。
        left={state?.configured
          ? <><WorkspaceSegment path="crypto" className="crypto-ws-seg" /><CryptoMarketList perp={market === 'perp'} symbols={symbols} active={symbol} ticks={ticks} snapshots={snapshots} followedItems={followedItems} venue={venue}
            listError={itemsError} palette={palette} controls={venueControls} onSelect={selectSymbol} onFollow={(s) => { void follow(s) }} onUnfollow={(s) => { void unfollow(s) }}
            onReorder={(id, target) => { void reorder(id, target) }} /></>
          // 配置还没取到时左右栏先占好宽度，取到后中间的图表不横着跳
          : booting ? <><WorkspaceSegment path="crypto" className="crypto-ws-seg" /><p className="mlist-note" role="status">正在加载…</p></> : undefined}
        main={main}
        right={state?.configured && symbol && venueReady
          ? <CryptoRail key={symbol} symbol={symbol} perpVenue={perpVenue} intervals={IV_TEXT} interval={interval} chartIntervals={cryptoChartIntervals(state.intervals)} onPickInterval={setInterval_} syncing={!!running} market={palette} perpEnabled={!!state.perpEnabled} perpSymbols={state.perpSymbols ?? []}
            item={item} itemVenue={itemsMeta.venue} itemAt={itemsMeta.at} itemError={itemsError} onChanged={loadState} onOpenPerp={openPerp} />
          : booting || (state?.configured && state.symbols.length > 0) ? <div /> : undefined}
        bottomBar={bottomBar}
        bottom={bottom ?? <div />} />
      {drawerEl}
    </div>
  )
}
