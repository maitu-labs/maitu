// V10 看盘页（方案第 8 节，原型 quote.html）；v5 W3 迁到三栏骨架 TerminalLayout + MarketList（方案 5.5、6.2）：
//   左栏 MarketList（自选 / 持仓 / 最近 / 指数 / ETF / 基金，有情况的行带 ●）｜中间 多标的标签页 + 报价头 + 周期栏与图表
//   ｜下方 8 个资料标签（216↔440 可拖）｜右栏 五档、逐笔、快捷模拟下单（指数：成分涨跌榜；场外基金：净值卡）。
// 实时：行情快照进 quoteStore（delta=1 增量合并，按代码订阅只重绘对应行与图）；焦点证券另订分时 / 当前这根 K / 逐笔；
// 推流断开时焦点证券 3 秒 REST 兜底，价格旁写“推送中断 · 轮询中”。快捷键：F5 分时 / K 线，↑↓ 切换列表，直接敲代码搜索。
import './watch.css'
import { lazy, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useTerminalHost } from '../../ui/useTerminalHost'
import { Plus, Search, X } from 'lucide-react'
import { api, type MyDay, type NewsItem, type SecurityHit, type SecuritySeries } from '../../api'
import { dailyRequests, refreshDaily } from '../../kline/dailyReload'
import type { PriceAlert, StockSituations } from '../../api/types'
import { prefetchStore } from '../../api/prefetch'
import { PriceAlertDialog } from '../../PriceAlerts'
import { stalledNote } from '../../alertTargetModel'
import { positionCost } from './decisionModel'
import { quoteKey, quoteStore, useQuoteFeed, useQuotePoll, useQuoteSnap, type FeedItem } from '../../hooks/quoteStore'
import { STREAM_PRIORITY, useStreamDropped, useStreamStatus } from '../../hooks/streamHub'
import { engineTopicKey } from '../../hooks/streamHubCore'
import { stepPeriod, TERMINAL_KEY_BLOCKERS, terminalKey } from '../../ui/terminalKeys'
import { useQuery } from '../../hooks/useQuery'
import { useUIModules } from '../../hooks/useUIModules'
import { useUSMarket } from '../../hooks/useUSMarket'
import { resolveHash } from '../../navigationModel'
import { rememberPaletteVisit } from '../../paletteRoutes'
import { isQuoteTarget, quoteHash, readRecentSecurities, rememberSecurity, simAccountFromHash, simQuoteHash, type RecentSec } from '../../quoteTargets'
import { useValuationLink } from './quoteValuationLink'
import { readStorage, writeStorage } from '../../safeStorage'
import { useToast } from '../../ui/Feedback'
import { cleanSecName, secLabel, splitSecPrefix } from '../../ui/secNameModel'
import { TerminalLayout } from '../../ui/TerminalLayout'
import { useBottomPanel } from './BottomTabs'
import { ChartPanel, type AdjustMode } from './ChartPanel'
import { accountOrders } from './accountOrders'
import { hashHref } from '../../ui/stateViewsModel'
import { OrderBook, TickList } from './DepthPanels'
import { useTickFeed } from './feeds'
import { acceptsSearchKey, dailyBasis, dailySnapshot, engineCode, hasDepth, hasRealtime, prevCloseColumn } from './liveModel'
import { useOtcFunds } from './otcFunds'
import { QuickOrder, useSimAccount } from './QuickOrder'
import { QuoteHeader, type HeaderExtra } from './QuoteHeader'
import { IndexMembersCard, OtcFundCard, useIndexMembers } from './RightCards'
import { middleClickClose } from './tabMiddleClick'
import { useValuationModel, type ValTab, type ValWin } from './tabs/ValuationTab'
import { usCodeFromHash } from './usTarget'
import { watchTabHref, watchTarget, type WatchTarget as Target } from './watchTarget'
import { AlertFocus } from './AlertFocus'
import { WatchList, type WatchGroup } from './WatchList'
import { closeTab, fillTabNames, hasMinuteChart, initialPeriod, lastValued, LIST_TOPIC_CAP, range52, openTab, parsePeriod, parseTabs, periodsFor, tabKey, togglePeriod, type SecRef, type WatchPeriod, type WatchTab } from './watchModel'
import { duePolls, pickFeed, POLL_BATCH, POLL_MS } from './watchFeed'
import { activeBottom, catFromQuery, firstToOpen, myDayFlags, parseBottomKey, parseWatchCat, rowId, type BottomKey, type WatchCat } from './watchTerminalModel'

// 美股一般已被地址改写到 #/us，这里只在旧地址落到看盘页时才用到。
const USSecurityPage = lazy(() => import('./USSecurityPage').then((m) => ({ default: m.USSecurityPage })))

const CORE_ETFS: SecRef[] = [
  ['510300', '沪深300ETF'], ['510500', '中证500ETF'], ['588000', '科创50ETF'], ['159915', '创业板ETF'], ['515080', '中证红利ETF'],
  ['513180', '恒生科技ETF'], ['513100', '纳指ETF'], ['518880', '黄金ETF'], ['511010', '国债ETF'],
].map(([code, name]) => ({ kind: 'fund', code, name }))
const MAJOR_INDICES: SecRef[] = [
  ['000001', '上证指数'], ['399001', '深证成指'], ['399006', '创业板指'], ['000300', '沪深300'], ['000905', '中证500'], ['000688', '科创50'], ['899050', '北证50'],
].map(([code, name]) => ({ kind: 'index', code, name }))

const TABS_KEY = 'mt-watch-tabs'
const PERIOD_KEY = 'mt-watch-period'
const KLINE_KEY = 'mt-watch-kline-period'
const CAT_KEY = 'mt-watch-cat' // v5：左栏分类（旧的 mt-watch-group 里“fund”指场内 ETF，含义变了，不沿用）
const BOTTOM_KEY = 'mt-watch-bottom' // v5：下方面板上次停留的标签（高度由 TerminalLayout 自己记）
const MYDAY_KEY = 'watch:my-day'
const MYDAY_POLL_MS = 120_000
const ALERTS_KEY = 'watch:price-alerts' // v7-W7：K 线与分时上的告警线（启用中的价格告警）
// 首次打开个股时宿主在后台补取近 30 天异动原因（约 10 段请求，T3 实测 7–20 秒）：还在补取就每 5 秒再取一次，最多 7 次（约 35 秒）。
const SITUATIONS_RETRY_MS = 5000
const SITUATIONS_RETRY_MAX = 7

const fromHash = () => watchTarget(location.hash)
const isBareHash = () => { const r = resolveHash(location.hash); return r.page === 'quote' && r.rest.length === 0 && r.query === '' }
const focusNewsId = () => new URLSearchParams(resolveHash(location.hash).query).get('news') ?? ''

function readTabs(): WatchTab[] {
  try { return parseTabs(JSON.parse(readStorage(TABS_KEY) ?? '[]')) } catch { return [] }
}

/** 日线加载（先本地、再按需向行情源补齐）与向左翻更早历史。 */
function useDailySeries(target: Target | null, quoteDay: string) {
  const [series, setSeries] = useState<SecuritySeries | null>(null)
  const [error, setError] = useState('')
  const [loadingMore, setLoadingMore] = useState(false)
  const daily = useRef<ReturnType<typeof dailyRequests> | null>(null)
  const more = useRef({ hasMore: false, busy: false, earliest: '', retryAt: 0 })
  const toast = useToast()
  const kind = target?.kind, code = target?.code, from = target?.tradeFocus?.from
  useEffect(() => {
    setSeries(null)
    setLoadingMore(false)
    setError('')
    more.current = { hasMore: false, busy: false, earliest: '', retryAt: 0 }
    if (!kind || !code) return
    const requests = dailyRequests(`${kind}:${code}`)
    const { signal } = requests
    daily.current = requests
    const apply = (r: SecuritySeries) => {
      if (signal.aborted) return
      setSeries(r)
      more.current.hasMore = !!r.hasMore
      more.current.earliest = r.dates[0] ?? ''
      if (r.dates.length) {
        const entry = { kind: r.kind, code: r.code, name: cleanSecName(r.code, r.name) }
        rememberSecurity(entry)
        rememberPaletteVisit({ href: quoteHash(entry), title: secLabel(entry.code, entry.name), detail: '看盘' })
      }
    }
    api.securitySeries(kind, code, { from, local: true, signal }).then((r) => {
      if (signal.aborted) return
      if (!r.needsRefresh || r.dates.length) apply(r)
      if (r.needsRefresh) api.securitySeries(kind, code, { from, signal }).then(apply, (e: Error) => { if (!signal.aborted && !r.dates.length) setError(e.message) })
    }, (e: Error) => { if (!signal.aborted) setError(e.message) })
    return () => { requests.cancel(); daily.current = null }
  }, [kind, code, from])
  // 报价换到新的一天：按第一次打开的方式重取（先本地，不全再向行情源取；北交所和部分指数本地不一定有前一天）。
  // 页面开着过夜时，日 K 才不会缺前一天那根。同尾日仅更新衔接标记，图上已有的历史只多不少。
  const latest = useRef<SecuritySeries | null>(null)
  useEffect(() => { latest.current = series })
  useEffect(() => {
    if (!kind || !code) return
    const signal = daily.current?.rollover(quoteDay)
    if (!signal) return
    const askedFirst = more.current.earliest
    const swap = (r: SecuritySeries) => {
      if (signal.aborted) return
      const next = refreshDaily(latest.current, r, askedFirst)
      if (!next || next === latest.current) return
      if (next !== r) {
        setSeries(current => refreshDaily(current, r, askedFirst))
        return
      }
      setSeries(r)
      more.current.earliest = r.dates[0]
      if (r.dates[0] < askedFirst) more.current.hasMore = !!r.hasMore
    }
    api.securitySeries(kind, code, { from: askedFirst || from, local: true, signal }).then((r) => {
      if (!signal.aborted && r.needsRefresh) {
        if (r.nextSession && r.dates.at(-1) === latest.current?.dates.at(-1)) swap(r)
        return api.securitySeries(kind, code, { from: askedFirst || from, signal }).then(swap)
      }
      swap(r)
    }).catch(() => {}) // 取不到就维持原样
  }, [kind, code, from, quoteDay])
  const loadOlder = useCallback(() => {
    const m = more.current
    const signal = daily.current?.signal
    if (!signal || !kind || !code || !m.hasMore || m.busy || !m.earliest || Date.now() < m.retryAt) return
    m.busy = true
    setLoadingMore(true)
    const before = m.earliest
    api.securitySeries(kind, code, { before, signal }).then((r) => {
      if (signal.aborted) return
      const first = r.dates[0] ?? ''
      if (!first || first >= before) { m.hasMore = false; return }
      m.earliest = first
      m.hasMore = !!r.hasMore
      setSeries(r)
    }, (e: Error) => {
      if (signal.aborted) return
      m.retryAt = Date.now() + 3000
      toast.error(`加载更早 K 线失败：${e.message}（继续向左拖动可重试）`)
    }).finally(() => { m.busy = false; if (!signal.aborted) setLoadingMore(false) })
  }, [kind, code, toast])
  const data = series && series.kind === kind && series.code === code ? series : null
  return { data, error, loadOlder, loadingMore }
}

/**
 * 看盘页入口：美股（us 类别，方案 M1）在进入 A 股看盘逻辑之前分流到独立页面；其余路由原样交给 A 股看盘（CNWatchPage）。
 * A 股的 fromHash / isQuoteTarget 不变，美股代码不会进入 A 股的自选、行情订阅与日线请求。
 */
export default function WatchPage() {
  const [usCode, setUSCode] = useState(() => usCodeFromHash(location.hash))
  useEffect(() => {
    const on = () => setUSCode(usCodeFromHash(location.hash))
    window.addEventListener('hashchange', on)
    return () => window.removeEventListener('hashchange', on)
  }, [])
  return usCode === null ? <CNWatchPage /> : <USSecurityPage code={usCode} />
}

/** 证券标签上的名称：XD 等前缀拆成小标签（方案 4.4），名称不截断。 */
function TabName({ tab }: { tab: WatchTab }) {
  const snap = useQuoteSnap(!tab.name && hasRealtime(tab.kind, tab.code) ? quoteKey(tab.kind, engineCode(tab.kind, tab.code)) : null)
  const name = tab.name || cleanSecName(tab.code, snap?.name)
  if (!name) return <span>名称同步中</span>
  const { prefix, name: shown } = splitSecPrefix(name)
  return <span>{prefix && <span className="sec-prefix" data-ux-block="sec-prefix">{prefix}</span>}{shown}</span>
}

function CNWatchPage() {
  const toast = useToast()
  const [target, setTarget] = useState<Target | null>(fromHash)
  const [focusNews, setFocusNews] = useState(focusNewsId)
  const [watched, setWatched] = useState<RecentSec[] | null>(null)
  const [recent, setRecent] = useState(readRecentSecurities)
  const [tabs, setTabs] = useState<WatchTab[]>(readTabs)
  const compareSources = useMemo(() => [...MAJOR_INDICES, ...tabs, ...(watched ?? [])], [tabs, watched])
  // 左栏分类：深链 #/watch?cat=fund&sub=otc 优先，其次上次停留的分类；都没有时按自选有无决定（见下方 cat）。
  const [catState, setCatState] = useState<WatchCat | null>(() => catFromQuery(resolveHash(location.hash).query)?.cat ?? parseWatchCat(readStorage(CAT_KEY)))
  // 切分类或深链分类后，待列表读到再打开第一只（评审 2.3“左右对不上”）。
  const [pendingFirst, setPendingFirst] = useState(() => !!catFromQuery(resolveHash(location.hash).query))
  const [watchBusy, setWatchBusy] = useState(false)
  const [bottom, setBottomState] = useState<BottomKey>(() => (focusNewsId() ? 'newsev' : parseBottomKey(readStorage(BOTTOM_KEY)) ?? 'overview'))
  const setBottom = useCallback((t: BottomKey) => { setBottomState(t); writeStorage(BOTTOM_KEY, t) }, [])
  const [mode, setMode] = useState<AdjustMode>('qfq')
  const [valTab, setValTab] = useState<ValTab>('pe')
  const [valWin, setValWin] = useState<ValWin>('5y')
  const [follow, setFollowState] = useState(() => readStorage('mt-val-follow') !== 'off')
  const { modules } = useUIModules()
  const [pinned, setPinned] = useState(() => simAccountFromHash(location.hash))
  const sim = useSimAccount(modules ? modules.sim !== false : null, pinned)
  const funds = useOtcFunds()
  const quickRef = useRef<HTMLElement>(null)
  const [quickOpen, setQuickOpen] = useState(() => readStorage('mt-watch-quick-open') === '1')
  const toggleQuick = (next = !quickOpen) => { setQuickOpen(next); writeStorage('mt-watch-quick-open', next ? '1' : '0') }
  const hostRef = useTerminalHost()

  useEffect(() => {
    const on = () => {
      setTarget(fromHash())
      setPinned(simAccountFromHash(location.hash))
      const news = focusNewsId()
      setFocusNews(news)
      if (news) setBottomState('newsev')
      const linked = catFromQuery(resolveHash(location.hash).query)
      if (linked) { setCatState(linked.cat); writeStorage(CAT_KEY, linked.cat); setPendingFirst(true) }
    }
    window.addEventListener('hashchange', on)
    return () => window.removeEventListener('hashchange', on)
  }, [])

  useEffect(() => {
    let alive = true
    api.stockWatch().then((items) => { if (alive) setWatched(items.filter((it) => isQuoteTarget(it.kind, it.code))) }, () => { if (alive) setWatched([]) })
    return () => { alive = false }
  }, [])

  // 左栏 ●：/api/home/my-day 的同一份原因（只读，不另算），两分钟刷新一次（页面隐藏时暂停）。
  const myDay = useQuery<MyDay>(MYDAY_KEY, () => api.homeMyDay(), { staleMs: 60_000, intervalMs: MYDAY_POLL_MS })
  const flags = useMemo(() => myDayFlags(myDay.data), [myDay.data])

  // 没有指定标的：打开上次看的、最近看过或自选第一只
  const openRemembered = useCallback(() => {
    const remembered = tabs[tabs.length - 1] ?? recent[0]
    if (!remembered && watched === null) return false
    const pick = remembered ?? watched?.find((it) => it.kind === 'stock' || it.kind === 'fund') ?? watched?.[0] ?? CORE_ETFS[0]
    const next = { kind: pick.kind, code: pick.code }
    history.replaceState(history.state, '', quoteHash(next))
    setTarget(next)
    return true
  }, [tabs, recent, watched])
  useEffect(() => {
    if (target || !isBareHash()) return
    openRemembered()
  }, [target, openRemembered])

  // 打开页面时 boot 脚本已经先取了这只的报价：不等推流连上就能显示。推流先到时 quoteStore 会丢掉较旧的这一笔。
  useEffect(() => {
    if (!target) return
    let alive = true
    void prefetchStore.take(`/api/securities/${target.kind}/${target.code}/quote`)?.then((hit) => { if (alive && hit) quoteStore.apply(hit.data, Date.now()) })
    return () => { alive = false }
  }, [target])

  const targetSnap = useQuoteSnap(target && hasRealtime(target.kind, target.code) ? quoteKey(target.kind, engineCode(target.kind, target.code)) : null)
  const { data, error: dataError, loadOlder, loadingMore } = useDailySeries(target, targetSnap?.date ?? '')
  useEffect(() => { setRecent(readRecentSecurities()) }, [data])

  const sec = useMemo(() => {
    if (!target) return null
    const otc = funds.watched?.map((f) => ({ kind: 'ofund', code: f.code, name: f.name })) ?? []
    const known = [...tabs, ...(watched ?? []), ...recent, ...CORE_ETFS, ...MAJOR_INDICES, ...otc].find((it) => it.kind === target.kind && it.code === target.code)
    const name = cleanSecName(target.code, data?.name || known?.name || '')
    return { kind: target.kind, code: target.code, ecode: engineCode(target.kind, target.code), name }
  }, [target, data?.name, tabs, watched, recent, funds.watched])
  const realtime = !!sec && hasRealtime(sec.kind, sec.code)
  const snap = useQuoteSnap(sec && realtime ? quoteKey(sec.kind, sec.ecode) : null)
  const name = sec ? cleanSecName(sec.code, snap?.name || sec.name) : ''

  // 标签页：当前标的总在里面；名称拿到后回写
  // 关掉激活标签时 sec 会先随 tabs 重算、hash 稍后才切到相邻标签，这一拍不能把刚关掉的标的又加回去
  const closingKey = useRef('')
  useEffect(() => {
    if (!sec) return
    if (closingKey.current) {
      if (closingKey.current === tabKey(sec)) return
      closingKey.current = ''
    }
    setTabs((prev) => {
      const next = openTab(prev, { kind: sec.kind, code: sec.code, name })
      if (next !== prev) writeStorage(TABS_KEY, JSON.stringify(next))
      return next
    })
  }, [sec, name])
  // P2-4：非当前标签的名称不会自己回写（例如刚打开就切走），先用已知清单补，再按代码查一次本地证券清单；
  // 指数和清单里也没有的，由 TabName 读行情快照里的名称。
  const askedNames = useRef(new Set<string>())
  useEffect(() => {
    const nameless = tabs.filter((t) => !t.name && (!sec || tabKey(t) !== tabKey(sec)))
    if (!nameless.length) return
    const save = (nameOf: (t: WatchTab) => string) => setTabs((prev) => {
      const next = fillTabNames(prev, nameOf)
      if (next !== prev) writeStorage(TABS_KEY, JSON.stringify(next))
      return next
    })
    const known = [...(watched ?? []), ...recent, ...CORE_ETFS, ...MAJOR_INDICES]
    const local = (t: WatchTab) => cleanSecName(t.code, known.find((it) => it.kind === t.kind && it.code === t.code)?.name)
    save(local)
    for (const t of nameless) {
      if (t.kind === 'index' || local(t) || askedNames.current.has(tabKey(t))) continue
      askedNames.current.add(tabKey(t))
      api.searchSecurities(t.code).then((r) => {
        const hit = r.items.find((it) => it.kind === t.kind && it.code === t.code)
        if (hit?.name) save((x) => (tabKey(x) === tabKey(t) ? cleanSecName(t.code, hit.name) : ''))
      }, () => { askedNames.current.delete(tabKey(t)) })
    }
  }, [tabs, sec, watched, recent])
  const close = (key: string) => {
    const r = closeTab(tabs, key, sec ? tabKey(sec) : '')
    setTabs(r.tabs)
    writeStorage(TABS_KEY, JSON.stringify(r.tabs))
    if (r.next && (!sec || tabKey(r.next) !== tabKey(sec))) {
      if (sec && tabKey(sec) === key) closingKey.current = key
      location.hash = simQuoteHash(r.next, pinned)
    }
  }

  // 周期
  const allowed = useMemo(() => (sec ? periodsFor(sec.kind, realtime && hasMinuteChart(sec.kind, sec.code)) : (['1d'] as WatchPeriod[])), [sec, realtime])
  const [period, setPeriodState] = useState<WatchPeriod>(() => (fromHash()?.tradeFocus ? '1d' : parsePeriod(readStorage(PERIOD_KEY) ?? 'ts')))
  const lastKline = useRef<WatchPeriod>(parsePeriod(readStorage(KLINE_KEY) ?? '1d'))
  useEffect(() => {
    if (!sec) return
    setPeriodState(initialPeriod(sec.kind, realtime && hasMinuteChart(sec.kind, sec.code), parsePeriod(readStorage(PERIOD_KEY) ?? 'ts'), !!target?.tradeFocus))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sec?.kind, sec?.code, realtime, target?.tradeFocus])
  const setPeriod = useCallback((p: WatchPeriod) => {
    setPeriodState(p)
    writeStorage(PERIOD_KEY, p)
    if (p !== 'ts' && p !== '5d') { lastKline.current = p; writeStorage(KLINE_KEY, p) }
  }, [])
  const view = allowed.includes(period) ? period : allowed[0]

  // 键盘：F5 分时 / K 线切换；直接敲代码或拼音打开搜索（↑↓ 切换列表在 WatchList 里）
  const searchRef = useRef<HTMLInputElement>(null)
  const latest = useRef({ view, allowed, setPeriod })
  latest.current = { view, allowed, setPeriod }
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement | null
      const typing = !!t?.closest('input, textarea, select, [contenteditable="true"], [role="dialog"], dialog')
      if (e.key === 'F5' && !e.ctrlKey && !e.shiftKey) {
        e.preventDefault()
        const { view: v, allowed: a, setPeriod: set } = latest.current
        set(togglePeriod(v, lastKline.current, a))
        return
      }
      if (typing || e.ctrlKey || e.metaKey || e.altKey || e.key.length !== 1 || !/[0-9a-zA-Z]/.test(e.key)) return
      e.preventDefault()
      searchRef.current?.focus()
      setQ(e.key)
    }
    // 捕获阶段：先于外壳的“键盘精灵”（敲字打开 ⌘K），看盘页直接敲代码进标签栏搜索框，不同时弹出命令面板。
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [])

  // v7-W7：[ ] 在工具栏的周期之间往短 / 往长切一档（到头停住），按键与守卫复用 ui/terminalKeys（与美股、加密一致）。
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement | null
      const blocked = !!t && (t.isContentEditable || !!t.closest(TERMINAL_KEY_BLOCKERS))
      const action = terminalKey(e, blocked, { period: true })
      if (action?.type !== 'period') return
      const { view: v, allowed: a, setPeriod: set } = latest.current
      const next = stepPeriod(a, v, action.delta)
      e.preventDefault()
      if (next) set(next)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  // 搜索（标签栏右侧）
  const [q, setQ] = useState('')
  // 装了美股插件时，搜索结果在 A 股之后附上美股（kind=us，打开美股页）；没装时只搜 A 股。
  const { installed: usInstalled } = useUSMarket()
  const [answered, setAnswered] = useState('')
  const [results, setHits] = useState<(SecurityHit | (Omit<SecurityHit, 'kind'> & { kind: 'us' }))[]>([])
  const hits = useMemo(() => answered === q ? results : [], [answered, q, results])
  const [hitIdx, setHitIdx] = useState(0)
  const [hitPos, setHitPos] = useState<{ left: number; top: number } | null>(null)
  // v7-W7（方案 5.3）：标签搜索只搜证券；搜完没有结果时下拉里给一行“在全站搜索 Ctrl+K”（策略、页面、资讯在 ⌘K 里）。
  const [noHit, setNoHit] = useState('')
  useEffect(() => {
    setNoHit('')
    if (!q.trim()) { setHits([]); return }
    const ctrl = new AbortController()
    const t = window.setTimeout(() => {
      const cn = api.searchSecurities(q, ctrl.signal).then((r) => r.items, () => [] as SecurityHit[])
      const us = usInstalled ? api.usSearch(q, ctrl.signal).then((r) => (r.items ?? []).map((h) => ({ kind: 'us' as const, code: h.code, name: h.name, type: h.type, hasData: true })), () => []) : Promise.resolve([])
      void Promise.all([cn, us]).then(([a, b]) => {
        if (ctrl.signal.aborted) return
        const usShown = b.slice(0, Math.max(4, 12 - a.length))
        const next = [...a.slice(0, 12 - usShown.length), ...usShown]
        setAnswered(q)
        setHits(next)
        setHitIdx(0)
        if (!next.length) setNoHit(q.trim())
      })
    }, 150)
    return () => { window.clearTimeout(t); ctrl.abort() }
  }, [q, usInstalled])
  useLayoutEffect(() => {
    const el = searchRef.current
    if (!el || (!hits.length && !noHit)) { setHitPos(null); return }
    const r = el.getBoundingClientRect()
    setHitPos({ left: Math.max(8, r.right - 280), top: r.bottom + 4 })
  }, [hits, noHit])
  const openPalette = () => {
    setQ('')
    setHits([])
    setNoHit('')
    searchRef.current?.blur()
    // 与外壳的 Ctrl+K 同一条路径（App.tsx 在 window 上监听），不另开入口。
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true }))
  }
  const openHit = (h: { kind: string; code: string }) => {
    setQ('')
    setHits([])
    searchRef.current?.blur()
    location.hash = simQuoteHash(h, pinned)
  }

  // 列表分组
  const holdings = useMemo<SecRef[]>(() => {
    const v = sim.view
    if (!v) return []
    return (v.state.positions ?? []).filter((p) => p.qty > 0).map((p) => ({ kind: p.kind || 'stock', code: p.code, name: v.names?.[p.code] ?? v.names?.[`${p.kind}:${p.code}`] ?? '' }))
  }, [sim.view])
  const holdQty = useMemo<Record<string, number>>(() => {
    const out: Record<string, number> = {}
    for (const p of sim.view?.state.positions ?? []) if (p.qty > 0) out[`${p.kind || 'stock'}:${p.code}`] = (out[`${p.kind || 'stock'}:${p.code}`] ?? 0) + p.qty
    return out
  }, [sim.view])
  const otcItems = useMemo<SecRef[]>(() => (funds.watched ?? []).map((f) => ({ kind: 'ofund', code: f.code, name: f.name })), [funds.watched])
  const groups = useMemo<WatchGroup[]>(() => [
    { key: 'watch', items: watched ?? [] },
    { key: 'hold', items: holdings, qty: holdQty },
    { key: 'recent', items: recent },
    { key: 'index', items: MAJOR_INDICES },
    { key: 'etf', items: CORE_ETFS },
    { key: 'fund', items: otcItems },
  ], [watched, holdings, holdQty, recent, otcItems])
  const cat: WatchCat = catState ?? (watched === null || watched.length ? 'watch' : 'etf')
  const group = groups.find((g) => g.key === cat) ?? groups[0]
  const pickCat = (key: WatchCat) => { setCatState(key); writeStorage(CAT_KEY, key); setPendingFirst(true) }
  // 分类的列表还在读：等读到再决定打开谁。
  const groupLoading = (cat === 'watch' && watched === null) || (cat === 'hold' && sim.status === 'loading') || (cat === 'fund' && funds.watched === null)

  const openItem = useCallback((it: { kind: string; code: string }) => { location.hash = simQuoteHash(it, pinned) }, [pinned])
  useEffect(() => {
    if (!pendingFirst || groupLoading) return
    const first = firstToOpen(group.items, sec)
    if (first) openItem(first)
    // 深链的分类是空的：退回上次看的；自选还没读到时先等着（读到后 openRemembered 变化会再跑一次）。
    else if (!sec && !openRemembered()) return
    setPendingFirst(false)
  }, [pendingFirst, groupLoading, group, sec, openItem, openRemembered])

  // 行情订阅：可见分组 + 标签页（3 秒一批）；焦点证券 1.5 秒并 3 秒 REST 兜底
  // P2-16：列表比名额长时，名额先给看得见的行，其余的行约 30 秒批量取一次价。
  const [visible, setVisible] = useState<ReadonlySet<string>>(() => new Set())
  const onVisible = useCallback((ids: string[]) => setVisible(new Set(ids)), [])
  const lastFed = useRef<ReadonlySet<string>>(new Set())
  const wanted = useMemo<FeedItem[]>(() => {
    const seen = new Set<string>()
    const out: FeedItem[] = []
    for (const it of [...tabs, ...group.items]) {
      if (!hasRealtime(it.kind, it.code)) continue
      const item = { kind: it.kind, code: engineCode(it.kind, it.code) }
      const k = quoteKey(item.kind, item.code)
      if (seen.has(k)) continue
      seen.add(k)
      out.push(item)
    }
    return out
  }, [tabs, group])
  const listFeed = useMemo<FeedItem[]>(() => {
    const keyOf = (it: { kind: string; code: string }) => quoteKey(it.kind, engineCode(it.kind, it.code))
    return pickFeed(wanted, keyOf, {
      visible: new Set(group.items.filter((it) => visible.has(rowId(it))).map(keyOf)), pinned: new Set(tabs.map(keyOf)), prev: lastFed.current, cap: LIST_TOPIC_CAP,
    })
  }, [wanted, visible, group, tabs])
  useEffect(() => { lastFed.current = new Set(listFeed.map((it) => quoteKey(it.kind, it.code))) }, [listFeed])
  // v7-W7：列表与焦点证券的订阅优先于 ⌘K、告警弹窗等全局组件（单连接 80 只证券的名额不够时先丢后者）。
  useQuoteFeed(listFeed, { fallbackMs: 12_000, fallbackLimit: 0, priority: STREAM_PRIORITY.list })
  const focusFeed = useMemo<FeedItem[]>(() => (sec && realtime ? [{ kind: sec.kind, code: sec.ecode }] : []), [sec, realtime])
  useQuoteFeed(focusFeed, { fallbackMs: 3000, fallbackLimit: 1, priority: STREAM_PRIORITY.focus })
  // 左栏哪些行在实时推送里：订上的列表与焦点证券，减去推流层因名额截掉的。
  const dropped = useStreamDropped()
  const liveKeys = useMemo(() => {
    const cut = new Set(dropped.map((t) => engineTopicKey(t)?.key).filter(Boolean))
    const keys = new Set<string>()
    for (const it of [...listFeed, ...focusFeed]) { const k = quoteKey(it.kind, it.code); if (!cut.has(k)) keys.add(k) }
    return keys
  }, [dropped, listFeed, focusFeed])
  const unfed = useMemo(() => wanted.filter((it) => !liveKeys.has(quoteKey(it.kind, it.code))), [wanted, liveKeys])
  useQuotePoll(unfed, { intervalMs: POLL_MS, batch: POLL_BATCH, due: duePolls })
  const ticks = useTickFeed(sec?.kind ?? '', sec?.ecode ?? '', !!sec && hasDepth(sec.kind))

  // 模拟盘成交、关联资讯
  const { fills, pending } = useMemo(() => accountOrders(sim.view, sec), [sim.view, sec])
  const [news, setNews] = useState<NewsItem[]>([])
  // T2：近 30 天的涨跌停与异动原因（专题数据插件；不可用时 available=false，什么都不显示）。
  const [situations, setSituations] = useState<StockSituations | null>(null)
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    setNews([])
    setSituations(null)
    if (!sec || (sec.kind !== 'stock' && sec.kind !== 'fund')) return
    let retry: ReturnType<typeof setTimeout> | undefined
    if (sec.kind === 'stock') {
      const code = sec.code
      const load = (left: number) => api.stockSituations(code, signal).then((r) => {
        if (signal.aborted) return
        setSituations(r)
        // 后台正在补取近 30 天的异动原因（第一次打开这只股票时）：过几秒再取，次数有限。
        if (r.pending && left > 0) retry = setTimeout(() => { void load(left - 1) }, SITUATIONS_RETRY_MS)
      }, () => {})
      void load(SITUATIONS_RETRY_MAX)
    }
    api.securityNews(sec.kind, sec.code, 100, signal).then((r) => { if (!signal.aborted) setNews(r) }, () => {})
    return () => { controller.abort(); if (retry) clearTimeout(retry) }
  }, [sec?.kind, sec?.code]) // eslint-disable-line react-hooks/exhaustive-deps

  // 估值通道与“跟随日 K”
  const valuation = useValuationModel(data, valTab, valWin)
  const setFollow = (on: boolean) => { setFollowState(on); writeStorage('mt-val-follow', on ? 'on' : 'off') }
  const valLink = useValuationLink({ enabled: follow && (view === '1d') && !!valuation && activeBottom(sec?.kind ?? 'stock', bottom) === 'finval', dates: valuation?.dates ?? [], option: valuation?.option })
  // 下方面板（标签栏与正文分别放进 TerminalLayout 的 bottomBar 与 bottom）
  const panel = useBottomPanel({
    sec: sec ? { kind: sec.kind, code: sec.code, name } : null, data, fills, news, focusNews, multiAccount: sim.accounts.length > 1 && sim.status === 'ready',
    valuation, valTab, setValTab, valWin, setValWin, follow, setFollow,
    onValuationChart: valLink.onChartReady,
    tab: bottom, setTab: setBottom,
  })

  // 报价头的补充指标（来自本地日线）
  const extra = useMemo<HeaderExtra>(() => {
    if (!data || !data.dates.length) return {}
    const n = data.dates.length
    // 估值扩展数据常比日线晚同步：整段回看最后一个有效值（与下方估值页同一个值），报价头悬停注明截至哪天
    const pe = lastValued(data.dates, data.peTtm)
    const last = (xs?: (number | null)[]) => { if (!xs) return null; for (let i = xs.length - 1; i >= Math.max(0, xs.length - 10); i--) if (xs[i] != null) return xs[i]; return null }
    const today = snap?.date ?? ''
    const vols = data.volume ? (data.dates[n - 1] === today ? data.volume.slice(0, -1) : data.volume) : []
    // v7-W7：52 周区间按前复权收盘（与概况同一口径，除权除息前的高点按今天的价位折算）。
    const basis = dailyBasis(data, 'qfq', snap ? dailySnapshot(snap) : null)
    const r52 = basis.defer ? null : range52(data.kind === 'ofund' ? data.close : basis.prices)
    const prev = data.kind === 'ofund' ? data.close[n - 2] : prevCloseColumn(data.close, data.adjusted)[n - 1]
    return {
      lastClose: { date: data.dates[n - 1], close: data.close[n - 1], prev: prev ?? 0 },
      hi52: r52?.hi ?? null, lo52: r52?.lo ?? null,
      pastVols: vols.slice(-5), peTtm: pe.value, peDate: pe.date, lastDate: data.dates[n - 1], totalMv: last(data.totalMv), floatMv: last(data.floatMv),
    }
  }, [data, snap])

  // 自选开关
  const isWatched = sec && watched ? watched.some((it) => it.kind === sec.kind && it.code === sec.code) : null
  const toggleWatch = () => {
    if (!sec || isWatched === null || watchBusy || (sec.kind !== 'stock' && sec.kind !== 'fund' && sec.kind !== 'ofund')) return
    const item = { kind: sec.kind as 'stock' | 'fund' | 'ofund', code: sec.code, name }
    setWatchBusy(true)
    const op = isWatched ? api.unwatchStock(item.kind, item.code) : api.watchStock(item.kind, item.code)
    op.then(() => {
      if (item.kind === 'ofund') funds.reload() // 场外基金的“基金”分类读 /api/funds，星标改的是同一份清单
      setWatched((prev) => isWatched ? (prev ?? []).filter((it) => it.kind !== item.kind || it.code !== item.code) : [item, ...(prev ?? [])])
      toast.success(isWatched ? `已将 ${secLabel(item.code, name)} 移出自选` : `已将 ${secLabel(item.code, name)} 加入自选`)
    }, (e: Error) => toast.error(e.message)).finally(() => setWatchBusy(false))
  }

  // v7-W7（方案 5.2）：成本线取当前账户视图，告警线取启用中的价格告警；两分钟刷新一次，在本页设了告警后立即重取。
  const alertsQ = useQuery<PriceAlert[]>(ALERTS_KEY, () => api.priceAlerts(), { staleMs: 60_000, intervalMs: 120_000 })
  const cost = useMemo(() => (sec ? positionCost(sim.view, sec.kind, sec.code) : null), [sim.view, sec])
  const [alertAt, setAlertAt] = useState<{ price: number; op: 'gte' | 'lte' } | null>(null)
  useEffect(() => { setAlertAt(null) }, [sec?.kind, sec?.code])
  const stream = useStreamStatus()
  const closeAlert = () => {
    const params = new URLSearchParams(resolveHash(location.hash).query)
    params.delete('alertLog')
    history.replaceState(history.state, '', `${location.hash.split('?')[0]}?${params}`)
    setTarget(fromHash())
  }

  const price = snap?.price ?? extra.lastClose?.close ?? 0
  const tradable = !!sec && (sec.kind === 'stock' || sec.kind === 'fund')
  const members = useIndexMembers(sec?.kind === 'index' ? sec.code : null)

  const main = (
    <div className="watch-main">
      <div className="wtabs" role="tablist" aria-label="已打开的证券">
        {tabs.map((t) => {
          const on = !!sec && tabKey(t) === tabKey(sec)
          return (
            <a key={tabKey(t)} className="wtab" href={hashHref(watchTabHref(t, location.hash))} aria-current={on ? 'page' : undefined} title={`${t.name || t.code} ${t.code}（中键关闭）`}
              {...middleClickClose(() => close(tabKey(t)))}>
              <TabName tab={t} /><span className="mono text-[11px] text-[var(--ink-3)]">{t.code}</span>
              <button type="button" className="x" aria-label={`关闭 ${t.name || t.code}`} onClick={(e) => { e.preventDefault(); e.stopPropagation(); close(tabKey(t)) }}><X className="h-3 w-3" /></button>
            </a>
          )
        })}
        <div className="wtabs-search">
          <Search className="ico" aria-hidden />
          <input ref={searchRef} value={q} placeholder={usInstalled ? '代码 / 名称 / 拼音，含美股' : '代码 / 名称 / 拼音'} aria-label="搜索并打开证券"
            role="combobox" aria-autocomplete="list" aria-expanded={!!hitPos && !!(hits.length || noHit)}
            aria-controls={hitPos ? 'watch-options' : undefined}
            aria-activedescendant={hitPos && hits[hitIdx] ? `watch-hit-${hitIdx}` : undefined}
            onChange={(e) => { setHits([]); setNoHit(''); setQ(e.target.value) }}
            onKeyDown={(e) => {
              if (!acceptsSearchKey(e.nativeEvent, q, answered)) return
              if (e.key === 'Escape') { setQ(''); setHits([]); setNoHit(''); e.currentTarget.blur() }
              else if (e.key === 'Enter' && !hits.length && noHit) { e.preventDefault(); openPalette() }
              else if (e.key === 'ArrowDown' && hits.length) { e.preventDefault(); setHitIdx((i) => (i + 1) % hits.length) }
              else if (e.key === 'ArrowUp' && hits.length) { e.preventDefault(); setHitIdx((i) => (i - 1 + hits.length) % hits.length) }
              else if (e.key === 'Enter' && hits[hitIdx]) { e.preventDefault(); openHit(hits[hitIdx]) }
            }} />
          <Plus className="ml-1 h-3.5 w-3.5 text-[var(--ink-3)]" aria-hidden />
        </div>
      </div>
      {!hits.length && noHit && noHit === q.trim() && hitPos && (
        <ul id="watch-options" className="wtabs-hits" role="listbox" aria-label="搜索结果" style={{ left: hitPos.left, top: hitPos.top }} data-watch-part="search-empty">
          <li className="wtabs-nohit"><span className="muted">没有找到“{noHit}”的证券</span></li>
          <li>
            <a href="#" aria-selected onClick={(e) => { e.preventDefault(); openPalette() }} title="⌘K 能搜策略、页面、资讯和操作">
              <span className="min-w-0 truncate">在全站搜索</span><kbd className="tag tag-muted">Ctrl+K</kbd>
            </a>
          </li>
        </ul>
      )}
      {hits.length > 0 && hitPos && (
        <ul id="watch-options" className="wtabs-hits" role="listbox" aria-label="搜索结果" style={{ left: hitPos.left, top: hitPos.top }}>
          {hits.map((h, i) => (
            <li key={`${h.kind}:${h.code}`}>
              <a id={`watch-hit-${i}`} role="option" href={hashHref(simQuoteHash(h, pinned))} aria-selected={i === hitIdx} onClick={(e) => { e.preventDefault(); openHit(h) }}>
                <span className="min-w-0 truncate">{h.name || '名称同步中'} <span className="mono text-[var(--ink-3)]">{h.code}</span></span>
                <span className={`tag ${h.kind === 'us' ? 'tag-us' : 'tag-muted'}`}>{h.kind === 'us' ? '美股' : h.kind === 'stock' ? '股票' : h.kind === 'fund' ? '场内基金' : '场外基金'}</span>
              </a>
            </li>
          ))}
        </ul>
      )}

      {sec ? (
        <>
          <QuoteHeader sec={{ kind: sec.kind, code: sec.code, name }} snap={snap} realtime={realtime} extra={extra} extraPending={!data && !dataError} watched={isWatched}
            onToggleWatch={toggleWatch} fills={fills.length} accountName={sim.accounts.length > 1 ? sim.view?.account.name : undefined} situations={situations} onAlertSaved={() => { void alertsQ.refetch() }}
            onQuickOrder={() => { toggleQuick(true); window.setTimeout(() => quickRef.current?.scrollIntoView({ behavior: 'smooth', block: 'nearest' }), 50) }} />
          <ChartPanel sec={sec} compareSources={compareSources} realtime={realtime} period={view} periods={allowed} onPeriod={setPeriod} data={data} mode={mode} onMode={setMode}
            overlay={target?.alertLog && <AlertFocus key={`${sec.kind}:${sec.code}:${target.alertLog}`} kind={sec.kind} code={sec.code} id={target.alertLog}
              rules={alertsQ.error ? undefined : alertsQ.data} reload={alertsQ.refetch} snap={snap} connected={stream === 'connected'} close={closeAlert} />}
            fills={fills} news={news} situations={situations} tradeFocus={target?.tradeFocus} onReachLeft={loadOlder} loadingMore={loadingMore}
            onVisibleRange={valLink.onVisibleRange} onCrosshairDate={valLink.onCrosshairDate} dataError={dataError} cost={cost} alerts={alertsQ.data ?? null} />
        </>
      ) : (
        <div className="wchart"><div className="wchart-box"><div className="wchart-msg">
          <strong className="text-sm text-[var(--ink)]">{isBareHash() ? '正在打开上次看的证券…' : '选择一只证券开始看盘'}</strong>
        </div></div></div>
      )}
    </div>
  )

  // 右栏（方案 5.5）：个股 / ETF 是五档 + 逐笔 + 快捷模拟下单；指数是成分涨跌榜（对不上云图范围时整列收起）；场外基金是净值卡。
  const right = !sec ? undefined
    : hasDepth(sec.kind) ? (
      <div className="wright">
        <OrderBook kind={sec.kind} ecode={sec.ecode} ticks={ticks.ticks}
          onPickPrice={tradable ? (p) => setAlertAt({ price: p, op: p >= (snap?.price || price) ? 'gte' : 'lte' }) : undefined} />
        <TickList kind={sec.kind} feed={ticks} preClose={snap?.preClose ?? 0} halted={snap?.halted} />
        {tradable && <QuickOrder pending={pending} sec={{ kind: sec.kind, code: sec.code, name }} price={price} live={!!snap?.price} stalled={snap?.price ? stalledNote(stream, snap.time) : ''}
          snap={snap} daily={data} sim={sim} anchorRef={quickRef} open={quickOpen} onToggle={() => toggleQuick()} />}
        {tradable && alertAt && (
          <PriceAlertDialog target={{ kind: sec.kind as 'stock' | 'fund', code: sec.code, name: name || sec.code }} threshold={alertAt.price} op={alertAt.op}
            onClose={() => setAlertAt(null)} onSaved={() => { void alertsQ.refetch() }} />
        )}
      </div>
    )
      : sec.kind === 'index' ? (members.data ? <div className="wright"><IndexMembersCard data={members.data} /></div>
        : members.loading ? <div className="wright"><p className="mlist-note" role="status">正在加载成分涨跌…</p></div> : undefined)
        : sec.kind === 'ofund' ? <div className="wright"><OtcFundCard code={sec.code} funds={funds} /></div>
          : undefined

  return (
    <div ref={hostRef} className="wterm-host" data-ux-block="watch">
      {/* 主区至少 520px：报价头、今天发生了什么、周期栏约占 330px，展开下方面板时 K 线仍留约 190px 以上（截图巡检 33：曾被压到约 90px）。 */}
      <TerminalLayout storageKey="watch" mainMin={520} leftLabel="自选列表" rightLabel={sec?.kind === 'index' ? '成分涨跌' : '买卖明细'} bottomLabel="个股资料"
        left={<WatchList groups={groups} cat={cat} onCat={pickCat} current={sec} onOpen={openItem} flags={flags} funds={funds} liveKeys={liveKeys} watchVisible={wanted.length > LIST_TOPIC_CAP} onVisible={onVisible}
          watchedReady={watched !== null} holdOff={sim.status === 'off'}
          onWatchAdded={(added) => setWatched((prev) => [...added.map(({ kind, code, name: n }) => ({ kind, code, name: n })), ...(prev ?? [])])} />}
        main={main}
        right={right}
        bottom={panel.body ?? undefined}
        bottomBar={panel.bar} />
    </div>
  )
}
