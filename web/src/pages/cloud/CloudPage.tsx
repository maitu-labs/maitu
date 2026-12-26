import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from 'react'
import { ChevronLeft, CircleHelp, Search } from 'lucide-react'
import { api } from '../../api'
import type { CloudScopeKey, CloudSizeKey, HomeIndexQuote, HomeMarket, MarketCloud } from '../../api/types'
import { queryCache, useQuery } from '../../hooks/useQuery'
import { pageHref, resolveHash } from '../../navigationModel'
import { readStorage, writeStorage } from '../../safeStorage'
import { readScreenerSession, writeScreenerSession } from '../../screenerFilters'
import { useToast } from '../../ui/Feedback'
import { HelpDrawer } from '../../ui/HelpDrawer'
import { HelpTip } from '../../ui/HelpTip'
import { EmptyState, ErrorState, InsufficientState, Spinner } from '../../ui/StateViews'
import { focusOwnsActivation, terminalKeyBlocked } from '../../ui/terminalKeys'
import { CloudMap } from './CloudMap'
import { CloudSidebar } from './CloudSidebar'
import { CloudTooltip, preloadKlineRenderer } from './CloudTooltip'
import {
  BAND_LABELS, SCOPE_ORDER, SIZE_ORDER, cloudCodeParam, cloudCompactKey, cloudKey, cloudPollMs, cloudQueryKey, deepLinkAction, locateTarget, cloudStatus, indexPctOf, decodeCloud, headText, pctText, searchStocks, tooltipPosition,
  cloudReturnTarget, readCloudReturn, rememberCloud,
  type CloudHit, type KeyState, type SortKey,
} from './cloudModel'
import { useCloudReady } from './useCloudReady'
import './cloud.css'

// v4 P6 云图页（方案 7.1，决策 D1 一级导航）：左栏范围与汇总 + Canvas 三层云图 + 分档图例 + 悬停浮窗。
// 交互：悬停 150ms 出浮窗；Space 固定；S / Shift+S 排序；A 面积；[ ] 范围；Enter 进看盘；Esc 关浮窗 / 退出放大；/ 搜索定位。
// 点个股进看盘；点一级标题放大（面包屑返回）；点二级标题去选股并预填该行业。触屏：点一下固定浮窗（浮窗里点名称进看盘）。

const SCOPE_KEY = 'mt-cloud-scope'
const SIZE_KEY = 'mt-cloud-size'
const HOVER_DELAY = 150
const HOME_MARKET_KEY = 'home-market'
const EMPTY_INDICES: HomeIndexQuote[] = []

const readScope = (): CloudScopeKey => {
  const v = readStorage(SCOPE_KEY) as CloudScopeKey | null
  return v && SCOPE_ORDER.includes(v) ? v : 'all'
}
const readSize = (): CloudSizeKey => {
  const v = readStorage(SIZE_KEY) as CloudSizeKey | null
  return v && SIZE_ORDER.includes(v) ? v : 'mv'
}

export function watchHref(code: string): string {
  return `#/watch/stock/${encodeURIComponent(code)}`
}

/** 二级行业 → 选股预填（不改选股页：写入它恢复会话用的 sessionStorage，再跳过去）。 */
function openScreenerWithIndustry(code: string) {
  const session = readScreenerSession()
  writeScreenerSession({ ...session, preset: '', filter: { ...session.filter, kind: 'stock', industry: code } })
  location.hash = pageHref('screener')
}

export default function CloudPage() {
  const toast = useToast()
  const [back, setBack] = useState(() => readCloudReturn(history.state, resolveHash(location.hash).query))
  const [focusRow, setFocusRow] = useState<string | null>(null)
  const [scope, setScope] = useState<CloudScopeKey>(() => back?.scope ?? readScope())
  const [size, setSize] = useState<CloudSizeKey>(() => back?.size ?? readSize())
  const [zoom, setZoom] = useState<string | null>(null)
  const [band, setBand] = useState<number | null>(back?.band ?? null)
  const [tip, setTip] = useState<string | null>(null)
  const [pinned, setPinned] = useState(false)
  const [sort, setSort] = useState<SortKey>(back?.sort ?? 'pct')
  const [searching, setSearching] = useState(false)
  const [query, setQuery] = useState('')
  const [flash, setFlash] = useState<{ code: string; key: number } | null>(null)
  const [fixing, setFixing] = useState(false)
  const [pageHelp, setPageHelp] = useState(false)
  const hoverTimer = useRef(0)
  const tipBox = useRef<HTMLDivElement>(null)
  const pageRef = useRef<HTMLDivElement>(null)
  const mapRef = useRef<HTMLElement>(null)
  const mouse = useRef({ x: 0, y: 0 })
  const searchInput = useRef<HTMLInputElement>(null)

  useEffect(() => { rememberCloud(history, null) }, [])
  const cancelReturn = useCallback(() => {
    setBack(null)
    setFocusRow(null)
  }, [])
  const saveReturn = useCallback((opened: string) => {
    rememberCloud(history, { scope, size, zoom, band, sort, pin: pinned ? tip : null, opened })
  }, [scope, size, zoom, band, sort, pinned, tip])
  const openWatch = useCallback((code: string) => {
    saveReturn(code)
    location.hash = watchHref(code)
  }, [saveReturn])

  // 取数走 P1 的共享缓存（useQuery）：首页小图与云图页同 key 共用一份；交易时段 60 秒一次（与全市场扫描同频），还在扫描时 10 秒。
  const [pollMs, setPollMs] = useState<number | null>(null)
  const queryKey = cloudQueryKey(scope, size)
  const cloudQ = useQuery<MarketCloud>(queryKey, () => api.marketCloud(scope, size), { staleMs: 15_000, intervalMs: pollMs })
  // v4 P18（复评 P2-3）：第一次进云图时全图还没到，先用首页小图的数据（每个二级行业前 12 只）画出来，全图到了再换上。
  const placeholder = !cloudQ.data && scope === 'all' && size === 'mv' ? queryCache.get<MarketCloud>(cloudCompactKey()).data : undefined
  const partial = !cloudQ.data && !!placeholder?.available
  const data = cloudQ.data ?? placeholder ?? null
  const error: unknown = cloudQ.error ?? null
  useEffect(() => { setPollMs(cloudPollMs(data)) }, [data])
  const waited = useCloudReady(cloudQ.data ?? null, cloudQ.refetch)
  const trading = data?.phase === 'trading'
  // 左栏指数涨跌：与首页同一个接口、同一个缓存 key（指数取不到时左栏用成分加权，不报错）。
  const homeQ = useQuery<HomeMarket>(HOME_MARKET_KEY, () => api.homeMarket(), { staleMs: 30_000, intervalMs: trading ? 60_000 : null })
  const indices = data?.stale ? EMPTY_INDICES : homeQ.data?.indices ?? EMPTY_INDICES

  useEffect(() => { writeStorage(SCOPE_KEY, scope) }, [scope])
  useEffect(() => { writeStorage(SIZE_KEY, size) }, [size])

  const decoded = useMemo(() => (data?.available ? decodeCloud(data) : null), [data])
  const status = error && !data ? null : cloudStatus(data)
  const indexPct = useMemo(() => indexPctOf(indices, data?.quoteDay), [indices, data?.quoteDay])
  const availableScopes = useMemo(() => (data?.scopes ?? []).filter((s) => s.available).map((s) => s.key), [data])
  const zoomGroup = zoom && decoded ? decoded.groups.find((g) => g.code === zoom) : undefined
  useEffect(() => { if (zoom && decoded && !partial && !zoomGroup) setZoom(null) }, [zoom, decoded, partial, zoomGroup])
  const tipStock = tip && decoded ? decoded.stocks.get(tip) : undefined
  useEffect(() => { if (tip && decoded && !partial && !tipStock) { setTip(null); setPinned(false) } }, [tip, decoded, partial, tipStock])

  // 过期缓存会在挂载时重取，等这一轮结束再按代码定位，避免跨日把焦点交给旧榜。
  useEffect(() => {
    if (!back || queryCache.get(queryKey).fetching) return
    const target = cloudReturnTarget(back, cloudQ.data, decoded)
    if (!target) return
    window.clearTimeout(hoverTimer.current)
    // 不保存旧屏幕坐标。手机让行业标题露在底部浮窗上方，电脑靠右避开面包屑。
    if (window.innerWidth < 1024) mapRef.current?.scrollIntoView({ block: 'start' })
    if (target.pin) mouse.current = { x: window.innerWidth, y: mapRef.current?.getBoundingClientRect().top ?? 0 }
    setZoom(target.zoom)
    setTip(target.pin)
    setPinned(!!target.pin)
    setFocusRow(target.row)
    if (target.flash) setFlash({ code: target.flash, key: Date.now() })
    setBack(null)
  }, [back, queryKey, cloudQ.data, cloudQ.updatedAt, error, decoded])

  const placeTip = useCallback(() => {
    const el = tipBox.current
    if (!el) return
    if (pinned && window.innerWidth < 640) {
      el.style.left = ''
      el.style.top = ''
      return
    }
    const pos = tooltipPosition(mouse.current, { w: el.offsetWidth || 440, h: el.offsetHeight || 560 }, { w: window.innerWidth, h: window.innerHeight })
    el.style.left = `${pos.left}px`
    el.style.top = `${pos.top}px`
  }, [pinned])
  useEffect(() => { if (tip) placeTip() }, [tip, placeTip, data])

  const showTip = useCallback((code: string | null) => {
    window.clearTimeout(hoverTimer.current)
    if (!code) {
      setTip(null)
      return
    }
    // 浮窗停留 0.15 秒才出现：出现后取日 K（v7 恢复悬停显示日 K），迷你分时仍等固定（Space）后才取；扫过的格子不预取。
    hoverTimer.current = window.setTimeout(() => setTip(code), HOVER_DELAY)
  }, [])
  useEffect(() => () => window.clearTimeout(hoverTimer.current), [])
  // 首屏画完后预取日 K 渲染器分块（浮窗第一次出现时不再等它下载）。
  useEffect(() => {
    const timer = window.setTimeout(preloadKlineRenderer, 1200)
    return () => window.clearTimeout(timer)
  }, [])

  const onHover = useCallback((hit: CloudHit | null, client: { x: number; y: number }) => {
    mouse.current = client
    if (pinned) return
    // 鼠标回到图上：把焦点从刚点过的左栏按钮上移开，空格才是“固定浮窗”而不是再点一次那个按钮。
    const focused = document.activeElement
    if (hit && focused instanceof HTMLElement && focused.closest('.cloud-side, .cloud-legend')) focused.blur()
    showTip(hit?.kind === 'stock' ? hit.code : null)
  }, [pinned, showTip])
  const onMove = useCallback((client: { x: number; y: number }) => {
    mouse.current = client
    if (!pinned && tip) placeTip()
  }, [pinned, tip, placeTip])

  const onPick = useCallback((hit: CloudHit, info: { touch: boolean; client: { x: number; y: number } }) => {
    mouse.current = info.client
    if (hit.kind === 'stock') {
      if (info.touch) {
        window.clearTimeout(hoverTimer.current)
        setTip(hit.code)
        setPinned(true)
        return
      }
      openWatch(hit.code)
    } else if (hit.kind === 'group-head') {
      if (!zoom && hit.code !== 'other') setZoom(hit.code)
    } else if (hit.kind === 'sector-head' && hit.code !== 'other') {
      openScreenerWithIndustry(hit.code)
    }
  }, [zoom, openWatch])

  const changeScope = useCallback((next: CloudScopeKey) => {
    cancelReturn()
    window.clearTimeout(hoverTimer.current)
    setScope(next)
    setZoom(null)
    setPinned(false)
    setTip(null)
  }, [cancelReturn])

  const scopeName = data?.scopes?.find((s) => s.key === scope)?.name ?? 'A股全图'
  const locate = useCallback((code: string) => {
    if (!decoded) return
    const t = locateTarget(decoded, code, zoom, scopeName)
    setSearching(false)
    setQuery('')
    if (!t.found) {
      toast.info(t.reason)
      return
    }
    if (t.leaveZoom) setZoom(null)
    setFlash({ code, key: Date.now() })
  }, [decoded, zoom, scopeName, toast])

  // 深链 #/cloud?code=600519（P13 命令面板“在云图中定位”）：加载时与 hash 变化时读取，数据到了再定位一次。
  const [linked, setLinked] = useState<{ code: string; key: number } | null>(() => {
    const code = cloudCodeParam(resolveHash(location.hash).query)
    return code ? { code, key: Date.now() } : null
  })
  useEffect(() => {
    const onHash = () => {
      const code = cloudCodeParam(resolveHash(location.hash).query)
      if (code) {
        cancelReturn()
        setPinned(false)
        setTip(null)
        setLinked({ code, key: Date.now() })
      }
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [cancelReturn])
  useEffect(() => {
    // 等当前范围的数据到了再定位（换范围后旧数据不算）。首页小图的占位数据只有每个行业前 12 只，等全图到了再定位（v4 P18）。
    if (!linked || data?.scope !== scope || partial) return
    if (!decoded) {
      // 当前范围不可用（例如自选为空、成分取不到）：同样切到 A股全图再定位。
      if (data && !data.available && data.asOf && scope !== 'all') changeScope('all')
      return
    }
    if (deepLinkAction(decoded, linked.code, scope) === 'switch-all') {
      changeScope('all') // 不在当前范围：先切到 A股全图，数据到了再定位
      return
    }
    locate(linked.code)
    setLinked(null)
  }, [linked, decoded, data, scope, partial, locate, changeScope])

  // 快捷键（页面根节点带 data-letter-hotkeys：字母键不再唤起全局搜索精灵）。
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.ctrlKey || e.metaKey || e.altKey || e.isComposing || e.defaultPrevented) return
      const target = e.target instanceof Element ? e.target : null
      // 守卫与看盘、美股、加密同一条（ui/terminalKeys）：焦点在输入框、对话框等处不抢键。
      if (terminalKeyBlocked(target)) return
      if (document.querySelector('dialog[open], [role="dialog"], [aria-modal="true"]')) return
      // 焦点在本页的按钮、链接、展开项上时，空格与回车留给它们自己（键盘用户点左栏范围、表格视图、浮窗按钮）；
      // 顶栏导航链接不算（v7：从别的页点导航进来后焦点停在“云图”链接上，空格照样固定浮窗）。
      if (focusOwnsActivation(e.key, target, pageRef.current)) return
      if (e.key === 'Tab') { cancelReturn(); return } // 已经自己移动焦点，迟到的榜单不能再抢回来。
      if (back && e.key === 'Escape') { cancelReturn(); e.preventDefault(); return }
      const state: KeyState = { pinned, sort, size, scope, zoom, searching }
      const res = cloudKey(state, { key: e.key, shift: e.shiftKey, hasTarget: !!tip, available: availableScopes })
      if (!res) return
      cancelReturn()
      e.preventDefault()
      const next = res.state
      if (next.pinned !== pinned) setPinned(next.pinned)
      if (next.sort !== sort) setSort(next.sort)
      if (next.size !== size) setSize(next.size)
      if (next.scope !== scope) changeScope(next.scope)
      if (next.zoom !== zoom) setZoom(next.zoom)
      if (next.searching !== searching) setSearching(next.searching)
      if (res.effect === 'open-watch' && tip) openWatch(tip)
      if (res.effect === 'close-tooltip') setTip(null)
      if (res.effect === 'focus-search') window.setTimeout(() => searchInput.current?.focus(), 0)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [pinned, sort, size, scope, zoom, searching, tip, availableScopes, changeScope, openWatch, back, cancelReturn])

  const results = useMemo(() => (decoded && query ? searchStocks(decoded, query) : []), [decoded, query])
  const onSearchKey = (e: ReactKeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'Escape') { setSearching(false); setQuery(''); e.currentTarget.blur() }
    if (e.key === 'Enter' && results[0]) locate(results[0].code)
  }

  const fixBoards = async () => {
    setFixing(true)
    try {
      const res = await api.fixDataHealth('boards.industry')
      toast.success(res.message || '已开始同步行业板块')
      void cloudQ.refetch() // 马上换成“正在同步”和进度
    } catch (e) {
      toast.error(e instanceof Error ? e.message : '同步没有启动，请到数据健康页重试')
    } finally {
      setFixing(false)
    }
  }

  const title = zoomGroup ? headText(zoomGroup, true) : data?.scopes?.find((s) => s.key === scope)?.name ?? 'A股全图'
  return (
    <div ref={pageRef} className="page cloud-page" data-ux-block="cloud" data-letter-hotkeys
      onClickCapture={back || focusRow ? cancelReturn : undefined}>
      <CloudSidebar data={data} decoded={decoded} scope={scope} size={size} indexPct={indexPct}
        onScope={changeScope} onSize={setSize} onZoom={(g) => setZoom(g)} />

      <section ref={mapRef} className="cloud-main" data-ux-block="cloud-map" aria-label="云图">
        <header className="cloud-main-head">
          {zoomGroup ? (
            <nav className="cloud-crumb" aria-label="面包屑">
              <button type="button" className="btn btn-ghost h-7 gap-1 px-2 text-xs" onClick={() => setZoom(null)}><ChevronLeft size={14} aria-hidden />{data?.scopes?.find((s) => s.key === scope)?.name ?? 'A股全图'}</button>
              <span aria-hidden>›</span>
              <h1 className="cloud-title">{title}{zoomGroup.est ? '（估算）' : ''}</h1>
            </nav>
          ) : (
            <h1 className="cloud-title">云图 · {title}</h1>
          )}
          <div className="ml-auto flex items-center gap-1.5">
            <div className={`cloud-search ${searching ? 'is-open' : ''}`}>
              <Search size={13} aria-hidden />
              <input ref={searchInput} type="search" placeholder="搜代码或名称（/）" aria-label="在云图里定位股票" value={query}
                onFocus={() => setSearching(true)} onChange={(e) => setQuery(e.target.value)} onKeyDown={onSearchKey}
                onBlur={() => window.setTimeout(() => setSearching(false), 150)} />
              {searching && results.length > 0 && (
                <ul className="cloud-search-list" role="listbox" aria-label="搜索结果">
                  {results.map((s) => (
                    <li key={s.code} role="option" aria-selected={false}>
                      <button type="button" onMouseDown={(e) => e.preventDefault()} onClick={() => locate(s.code)}>
                        {s.name} <span className="mono text-[var(--ink-3)]">{s.code}</span> <span className="ml-auto mono">{pctText(s.pct)}</span>
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </div>
            <HelpTip helpKey="cloud-map" label="云图" />
            {/* v5 D2d：“这页怎么用”收成一个图标，点开右侧帮助抽屉（L3）。面积与颜色的口径在 ⓘ 里。 */}
            <button type="button" className="btn btn-ghost h-7 w-7 justify-center px-0" data-page-help="cloud" aria-haspopup="dialog"
              aria-label="这页怎么用" title="这页怎么用" onClick={() => setPageHelp(true)}>
              <CircleHelp size={14} aria-hidden="true" />
            </button>
            {pageHelp && <HelpDrawer page="cloud" onClose={() => setPageHelp(false)} />}
          </div>
        </header>
        {data?.note && <p className="cloud-banner" role="status">{data.note}</p>}
        {data?.stale && <p className="cloud-banner text-[var(--warn)]" role="status">{data.staleReason}</p>}
        {partial && <p className="cloud-banner" role="status" data-cloud-partial="true">先画出每个行业市值最大的 12 只，其余个股几秒内补上</p>}

        <div className="cloud-stage">
          {error && !data ? (
            <ErrorState error={error} title="云图加载失败" onRetry={() => void cloudQ.refetch()} />
          ) : status?.kind === 'failed' ? (
            <p className="cloud-state" role="status">{status.text}</p>
          ) : status?.kind === 'scanning' ? (
            <div className="cloud-state" role="status"><Spinner label={status.text} /><span>{status.text}{waited && `，${waited}`}</span></div>
          ) : status?.kind === 'fix' ? (
            <InsufficientState title={status.running ? '正在同步行业分类，马上就能画出云图' : '缺行业分类，画不出云图'} missing={status.text} impact="云图、行业热力与按行业选股都要用通达信行业板块成分"
              remedy={status.running ? '不用操作，等它在后台取完' : status.canSync ? '不用等自动重试，可以点“立即同步”' : '这台实例没有启用后台同步，去掉 -schedule=false 后重启'} eta="行业分类取完后本页自动出现"
              action={status.canSync ? { label: fixing ? '正在启动…' : '立即同步', onClick: () => void fixBoards(), disabled: fixing } : undefined}
              secondary={{ label: '去数据健康', href: '#/system/data' }} />
          ) : status?.kind === 'unavailable' ? (
            <EmptyState title={status.text} hint="其余范围照常，可以在左栏换一个范围"
              action={scope !== 'all' ? { label: '回到 A股全图', onClick: () => changeScope('all') } : null} />
          ) : decoded ? (
            <CloudMap data={decoded} zoom={zoom} band={band} active={pinned ? tip : null} flash={flash}
              onHover={onHover} onMove={onMove} onPick={onPick}
              label={`${title}云图：${decoded.stocks.size} 只股票，按行业分块，面积表示${size === 'amount' ? '成交额' : size === 'float' ? '流通市值' : '总市值'}，颜色表示涨跌。可用 Tab 键进入下面的表格视图逐个浏览。`} />
          ) : null}
        </div>

        <footer className="cloud-legend" data-ux-block="cloud-legend" aria-label="涨跌分档图例（点一档只看这一档）">
          <span className="text-[11px] text-[var(--ink-3)]">跌</span>
          {BAND_LABELS.map((label, i) => (
            <button key={label} type="button" className={`cloud-chip b${i}`} aria-pressed={band === i} title={`只看 ${label}（再点一次取消）`}
              onClick={() => setBand((cur) => (cur === i ? null : i))}>{label}</button>
          ))}
          <span className="text-[11px] text-[var(--ink-3)]">涨</span>
          <span className="cloud-chip halt" title="停牌或今天没有成交">停牌</span>
          {decoded && decoded.approx > 0 && <span className="cloud-chip hatch" title="缺所选口径的数值，面积按成交额折算">斜纹</span>}
          {band != null && <button type="button" className="btn btn-ghost h-6 px-2 text-[11px]" onClick={() => setBand(null)}>显示全部</button>}
          {/* v5 W6（方案 6.9）：分档、停牌、斜纹的说明都在图例的 ⓘ 里。 */}
          <HelpTip helpKey="cloud-legend" label="云图图例" />
        </footer>
        {decoded && <CloudTable data={decoded} zoom={zoom} onLeave={saveReturn} />}
      </section>

      {tip && decoded && (
        <div ref={tipBox} className={`cloud-tip-box ${pinned ? 'is-pinned' : ''}`}>
          <CloudTooltip data={decoded} code={tip} asOf={data?.asOf ?? ''} sort={sort} onSort={setSort} pinned={pinned} live={trading}
            onOpen={openWatch} focusRow={focusRow} onFocused={cancelReturn}
            onPin={() => setPinned((p) => !p)}
            onClose={() => { setPinned(false); setTip(null) }} />
        </div>
      )}
    </div>
  )
}

/**
 * 无障碍：给屏幕阅读器与 Tab 键用的表格视图（行业 / 子行业 / 个股 / 涨跌）。平时视觉隐藏，焦点进入时浮出。
 * 个股只在展开某个子行业时才渲染，DOM 里不放 5,000 行。
 */
function CloudTable({ data, zoom, onLeave }: { data: ReturnType<typeof decodeCloud>; zoom: string | null; onLeave: (code: string) => void }) {
  const [open, setOpen] = useState<string | null>(null)
  const groups = zoom ? data.groups.filter((g) => g.code === zoom) : data.groups
  return (
    <div className="cloud-a11y" aria-label="云图表格视图">
      <h2 className="text-sm font-semibold">云图表格视图</h2>
      <p className="text-xs text-[var(--ink-3)]">按 Tab 逐个浏览一级行业，回车展开子行业与个股；按 Esc 离开。</p>
      {groups.map((g) => (
        <details key={g.code}>
          <summary>{headText(g, true)}，{g.count} 只</summary>
          <ul>
            {g.sectors.map((s) => (
              <li key={s.code}>
                <button type="button" aria-expanded={open === s.code} onClick={() => setOpen((cur) => (cur === s.code ? null : s.code))}>
                  {headText(s, true)}，{s.count} 只
                </button>
                {open === s.code && (
                  <table className="table">
                    <thead><tr><th>股票</th><th>涨跌</th><th>现价</th></tr></thead>
                    <tbody>
                      {s.stocks.map((st) => (
                        <tr key={st.code}>
                          <td><a href={`#/watch/stock/${encodeURIComponent(st.code)}`} onClick={(e) => {
                            if (!e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey) onLeave(st.code)
                          }}>{st.name} {st.code}</a></td>
                          <td>{pctText(st.pct)}</td>
                          <td>{st.price ?? '—'}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                )}
              </li>
            ))}
          </ul>
        </details>
      ))}
    </div>
  )
}
