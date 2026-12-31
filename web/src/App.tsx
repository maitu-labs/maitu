import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Bot, Gauge, LogOut, Menu, Monitor, Moon, Search, Sun, X } from 'lucide-react'
import { api, setUnauthorizedHandler } from './api'
import { useTheme } from './theme'
import type { PaletteAction } from './CommandPalette'
import Login from './pages/login/Login'
import { ErrorBoundary } from './ui/ErrorBoundary'
import { SpinnerBlock } from './ui/StateViews'
import { OverviewDataContext } from './overviewContext'
import type { Overview as OverviewData } from './api'
import { AlertCenter } from './PriceAlerts'
import { rememberPaletteVisit } from './paletteRoutes'
import { useConfirm, useToast } from './ui/Feedback'
import { AI_ASK_EVENT, openAIFullscreen } from './aiChat'
import type { AlertTarget } from './api'
import { PAGE_META, breadcrumbGroup, disabledModuleOf, isPageEnabled, pageHref, pageMeta, resolveHash, topNavItems, type RouteEffect } from './navigationModel'
import { defaultModules, withModuleDefaults } from './moduleCatalog'
import { QUERY_KEYS, queryCache, useQuery } from './hooks/useQuery'
import { fetchUIModules, MODULES_STALE_MS } from './hooks/useUIModules'
import { resetBootstrap, startBootstrap } from './api/bootstrap'
import { WorkspaceSubnav } from './ui/WorkspaceSubnav'
import { MobileNavList, SystemMenu, TopNavLinks, useNavModules } from './ui/TopNav'
import { StatusCapsule } from './ui/StatusCapsule'
import { MessageCenter } from './ui/MessageCenter'
import { ModuleDisabled } from './ModuleDisabled'
import { NewsProvider } from './newsStore'
import { NotificationCenter } from './ui/NotificationCenter'
import { useAIConfigState } from './ui/useAIConfig'
import { pageTitle } from './pageTitle'
import { shouldFocusMainAfterNav } from './ui/terminalKeys'
import { nextThemePreference, THEME_PREFERENCE_LABEL } from './themeMode'
import { spriteKey } from './topBarModel'
// v4 P14：上手清单与帮助面板（v5 W2 起入口在系统菜单 ⚙，面板与 ? 热键由 OnboardingTopbar 常驻挂载）、首页上手条。
import { OnboardingTopbar } from './onboarding/OnboardingTopbar'
import { OnboardingStrip } from './onboarding/OnboardingStrip'
import { OPEN_HELP_EVENT, OPEN_ONBOARDING_EVENT, WATCH_SEARCH_EVENT } from './onboarding/useOnboarding'
// v4 P16：首屏快照（乐观登录）与路由预取。
import { clearSnapshots, readShellSnapshot, saveShellSnapshot } from './shellSnapshot'
import { USRoute } from './pages/us/USRoute'
import { usePrefetch } from './hooks/usePrefetch'
import { authAfterUnauthorized, type Auth } from './authState'

const TodayPage = lazy(() => import('./pages/today/TodayPage'))
const CloudPage = lazy(() => import('./pages/cloud/CloudPage')) // v4 P6
const ValuationPage = lazy(() => import('./pages/research/ValuationPage'))
const DataPage = lazy(() => import('./pages/data/DataPage'))
const StrategyHome = lazy(() => import('./pages/strategy/StrategyHome'))
// v6：策略库（W6）、策略编辑页与高级工具（W6）、一句话建策略（W4b）。旧的“策略回测”页在 W7 删掉，旧地址跳到这几页。
const LibraryPage = lazy(() => import('./pages/strategy/library/LibraryPage'))
// v6-W6：策略编辑页与高级工具页（方案 6.2）。
const StrategyEditPage = lazy(() => import('./pages/strategy/edit/EditPage'))
const StrategyToolsPage = lazy(() => import('./pages/strategy/edit/ToolsPage'))
const DraftPage = lazy(() => import('./pages/strategy/draft/DraftPage'))
const Settings = lazy(() => import('./settings/Settings'))
const Plugins = lazy(() => import('./pages/plugins/Plugins'))
const Portfolio = lazy(() => import('./pages/portfolio/Portfolio'))
const Quote = lazy(() => import('./pages/watch/WatchPage'))
const USPage = lazy(() => import('./pages/us/USPage')) // v5 W2：美股一级入口 #/us
const Screener = lazy(() => import('./pages/screener/Screener'))
const Sim = lazy(() => import('./pages/portfolio/Sim'))
const NotesPage = lazy(() => import('./pages/notes/NotesPage'))
const Crypto = lazy(() => import('./pages/crypto/Crypto'))
const Predict = lazy(() => import('./pages/predict/Predict'))
const NewsPage = lazy(() => import('./pages/news/NewsPage'))
const FactorsPage = lazy(() => import('./pages/research/FactorsPage'))
// P10-C1：AI 副驾抽屉只在打开时加载。
const AIDrawer = lazy(() => import('./ui/AIDrawer'))
// P9-B4：命令面板只在打开时加载。
const CommandPalette = lazy(() => import('./CommandPalette'))

type PageDef = {
  path: string
  label: string
  group: string
  keywords?: string
  moduleKey?: string // 可选功能模块开关名（来自 navigationModel）
  el: () => ReactNode
}

// 页面渲染；名称、路由、归属一级导航与模块开关统一来自 navigationModel（单一事实来源）。
const PAGE_VIEWS: Record<string, Omit<PageDef, 'path' | 'label' | 'group' | 'moduleKey'>> = {
  overview: { keywords: 'today dashboard my day 今日 首页 市场 我的今天 行业热力 仓位建议', el: () => <TodayPage /> },
  cloud: { keywords: 'cloud treemap heatmap industry sector 云图 大盘云图 热力图 行业 板块 涨跌 资金 沪深300 中证A500', el: () => <CloudPage /> }, // v4 P6
  quote: { keywords: 'watch kline stock funds 自选 股票 看盘 图表 实时 K线 场外基金 基金 净值', el: () => <Quote /> },
  us: { keywords: 'us usa stock nasdaq 美股 美国 纳斯达克 纳指 标普 中概 美股看盘', el: () => <USRoute Page={USPage} /> },
  news: { keywords: 'news flash calendar event 资讯 快讯 公告 新闻 事件日历 财报 分红 解禁', el: () => <NewsPage /> },
  screener: { keywords: 'screener filter 选股 筛选 估值', el: () => <Screener /> },
  signals: { keywords: 'signals events track record 择时 信号 战绩 信号战绩 信号表现 上线', el: () => <StrategyHome /> },
  library: { keywords: 'strategy library backtest 策略库 策略 我的策略 回测 内置策略 策略回测', el: () => <LibraryPage /> },
  'strategy-edit': { keywords: 'strategy edit 策略编辑', el: () => <StrategyEditPage /> },
  'strategy-new': { keywords: 'strategy new draft ai 一句话建策略 策略草稿 生成策略', el: () => <DraftPage /> },
  'strategy-tools': { keywords: 'strategy tools lab combo 高级工具 参数网格 母组合', el: () => <StrategyToolsPage /> },
  portfolio: { keywords: 'portfolio 组合 定投', el: () => <Portfolio /> },
  sim: { keywords: 'paper trading 模拟盘 模拟交易', el: () => <Sim /> },
  valuation: { keywords: 'research valuation radar temperature breadth history 估值 雷达 温度计 广度 算法推导 盘后简报 研究 估值与历史 股债利差', el: () => <ValuationPage /> },
  factors: { keywords: 'research factor ic 因子 研究 选股', el: () => <FactorsPage /> },
  notes: { keywords: 'research notes 笔记 复盘 研究', el: () => <NotesPage /> },
  crypto: { keywords: 'markets global btc eth binance okx perp perpetual funding rate 比特币 加密与预测 加密 永续 合约 资金费率', el: () => <Crypto /> },
  predict: { keywords: 'markets global polymarket prediction market 预测 盘口 套利 加密与预测', el: () => <Predict /> },
  data: { keywords: 'system sync metrics quality health 数据 同步 健康 诊断 缺口 修复', el: () => <DataPage /> },
  plugins: { keywords: 'system plugins store market 插件 商店 模块', el: () => <Plugins /> },
  settings: { keywords: 'system notify push modules 设置 推送 密码 代理 ai 模型 model llm key 功能定制 功能模块 模块开关 新手向导 账户', el: () => <Settings /> },
}

const ALL_PAGES: PageDef[] = PAGE_META.map((meta) => ({
  ...PAGE_VIEWS[meta.path],
  path: meta.path,
  label: meta.label,
  group: breadcrumbGroup(meta.path),
  moduleKey: meta.moduleKey,
}))

function replaceHash(hash: string) {
  if (hash === location.hash) return
  try { history.replaceState(history.state, '', hash) } catch { /* 个别嵌入环境禁止改写历史，页面照常渲染 */ }
}

// v5 W11：上一次落定的规范地址（旧 AI 工作台地址“留在当前页并打开问 AI 全屏”要回到它），以及等登录后再执行的跳转动作。
let lastRouteHash = ''
let pendingRouteEffect: RouteEffect | null = null

/** 当前 hash 对应的页面；旧路由与只写了一级的路由就地改写成规范路由（replaceState：不新增历史、不触发 hashchange）。 */
function syncRoute(modules: Record<string, boolean>): string {
  const route = resolveHash(location.hash)
  if (route.effect) {
    // 旧 AI 工作台（#/research/ai?session=N）：留在上一页（冷启动时落今日），登录后打开“问 AI”抽屉的全屏。
    pendingRouteEffect = route.effect
    replaceHash(lastRouteHash || route.canonical)
    // 改写历史被禁止时地址还是旧的：直接按今日渲染，不再递归。
    return resolveHash(location.hash).effect ? route.page : syncRoute(modules)
  }
  let canonical = route.canonical
  let page = route.page
  // #/strategy、#/portfolio 这类只写一级的地址：默认页关闭时改去该一级导航第一个启用的子页（与点顶栏一致）。
  if (route.bare && !isPageEnabled(page, modules)) {
    const nav = topNavItems(modules).find((item) => item.pages.includes(page))
    if (nav && nav.entry !== page) {
      page = nav.entry
      canonical = pageHref(page, route.query)
    }
  }
  replaceHash(canonical)
  lastRouteHash = canonical
  return page
}

function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false
  return target.isContentEditable || target.closest('input, textarea, select, [contenteditable="true"], [role="textbox"], [role="combobox"]') !== null
}

export default function App() {
  // v4 P16：这个浏览器上次是登录状态（本地快照，只有标记与时间）就先按已登录渲染，当前页的数据请求与 bootstrap 并行发出；
  // bootstrap 说没登录或任何接口返回 401 时清掉快照、回登录页。页面数据都来自需要登录的接口，过期会话不会露出旧数据。
  const [auth, setAuth] = useState<Auth>(() => (readShellSnapshot() ? 'in' : 'checking'))
  // v4 P1：模块开关读共享缓存（与研究首页、首页、看盘页同一份；首屏由 bootstrap 预置，不单独请求）。
  // 保存后的广播（mt-modules-changed）由 hooks/useUIModules 统一写进缓存。
  const modulesQuery = useQuery(auth === 'in' ? QUERY_KEYS.modules : null, fetchUIModules, { staleMs: MODULES_STALE_MS })
  const modules = useMemo(() => (modulesQuery.data ? withModuleDefaults(modulesQuery.data) : defaultModules()), [modulesQuery.data])
  const modulesLoaded = modulesQuery.data !== undefined || modulesQuery.error !== undefined
  const setModules = useCallback((next: Record<string, boolean>) => queryCache.set(QUERY_KEYS.modules, next), [])
  const modulesRef = useRef(modules)
  const [path, setPath] = useState(() => syncRoute(modulesRef.current))
  const [routeEffectSeq, setRouteEffectSeq] = useState(0)
  const [mobileOpen, setMobileOpen] = useState(false)
  const mobileDrawer = useRef<HTMLDialogElement>(null)
  const topbarRef = useRef<HTMLElement>(null)
  const mainRef = useRef<HTMLElement>(null)
  const [cmdOpen, setCmdOpen] = useState<boolean | 'watch'>(false)
  // 键盘精灵：命令面板懒加载期间继续敲的字符先攒在这里，面板挂载后一次性带进搜索框。
  const paletteSeed = useRef<string | null>(null)
  // v4 P13：⌘K“设价格告警”可预填对象（target 为空时是空白表单）。
  const [newAlert, setNewAlert] = useState<{ target?: AlertTarget } | null>(null)
  const [overviewData, setOverviewData] = useState<OverviewData>()
  const { preference, cyclePreference } = useTheme()
  const nextPreference = nextThemePreference(preference)
  const toast = useToast()
  const confirm = useConfirm()

  useEffect(() => { modulesRef.current = modules }, [modules])

  useEffect(() => {
    let known = false // 服务端已经说清楚登录状态
    setUnauthorizedHandler(() => { clearSnapshots(); setAuth((current) => authAfterUnauthorized(current, known)) })
    const settle = (next: Auth) => {
      known = true
      if (next === 'in') saveShellSnapshot()
      else clearSnapshots()
      setAuth(next)
    }
    api.authStatus().then(
      (r) => settle(!r.initialized ? 'setup' : r.authenticated ? 'in' : 'out'),
      () =>
        api.me().then(
          () => settle('in'),
          () => settle('out'),
        ),
    )
    const onHash = () => {
      const next = syncRoute(modulesRef.current)
      if (pendingRouteEffect) setRouteEffectSeq((seq) => seq + 1)
      setPath((previous) => {
        if (previous !== next) window.scrollTo({ top: 0, behavior: 'instant' as ScrollBehavior })
        return next
      })
      setMobileOpen(false)
    }
    // v4 P14：设置页“新手向导”按钮（mt-open-guide）改由顶栏的上手清单接管（onboarding/OnboardingTopbar）。
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  // 模块开关读到后重新解析一次：#/strategy 等一级地址在默认页关闭时改去第一个启用的子页。
  useEffect(() => {
    if (modulesLoaded) setPath(syncRoute(modules))
  }, [modules, modulesLoaded])

  // v5 W11：旧地址要求的动作在登录后执行（AIButton 在顶栏里，子组件的事件监听先于这里挂好）。
  useEffect(() => {
    if (auth !== 'in' || !pendingRouteEffect) return
    const effect = pendingRouteEffect
    pendingRouteEffect = null
    if (effect.type === 'ai-fullscreen') openAIFullscreen(effect.session)
  }, [auth, routeEffectSeq])

  // WP-8 U14：标签页标题跟随当前页面。
  useEffect(() => { document.title = pageTitle(path, auth === 'in') }, [auth, path])

  // v7（12-21 反馈）：点顶栏导航切页后焦点会停在导航链接上，空格、回车被链接吃掉（云图按空格固定不了浮窗）。
  // 切页时焦点还在顶栏的链接、按钮上就移到主内容区（不滚动；输入框里或页面已经自己聚焦了的不动）。
  // 主内容区带页面名，读屏软件读到的是“云图 主要区域”，和点了链接后的预期一致。
  useEffect(() => {
    if (shouldFocusMainAfterNav(document.activeElement, topbarRef.current)) mainRef.current?.focus({ preventScroll: true })
  }, [path])

  useEffect(() => {
    if (auth !== 'in') return
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        paletteSeed.current = null
        setCmdOpen((v) => !v)
        return
      }
      // 面板还在加载：继续攒字符，避免快速敲 600519 时丢位。
      if (paletteSeed.current !== null) {
        if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) {
          e.preventDefault()
          paletteSeed.current += e.key
        }
        return
      }
      const key = spriteKey({
        key: e.key, ctrlKey: e.ctrlKey, metaKey: e.metaKey, altKey: e.altKey, isComposing: e.isComposing, defaultPrevented: e.defaultPrevented,
        editable: isEditableTarget(e.target) || isEditableTarget(document.activeElement),
        dialogOpen: document.querySelector('dialog[open], [role="dialog"], [role="alertdialog"], [aria-modal="true"]') !== null,
        pageOwnsLetters: document.querySelector('[data-letter-hotkeys]') !== null,
      })
      if (!key) return
      e.preventDefault()
      paletteSeed.current = key
      setCmdOpen(true)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [auth])

  // v4 P5：命令面板页面项与顶栏同口径（Polymarket 数据源未配置时算没启用）；v11 P5：没启用的页面也交过去，搜得到、写明“未启用”。
  // 登录前 App 也会渲染到这里：没登录就不问美股插件，否则回 401。
  const navModules = useNavModules(modules, auth === 'in')
  // v4 P16：顶栏悬停预取下一页的分块与首个接口，空闲时低优先级预取各入口页分块。
  const prefetchPages = useMemo(() => topNavItems(navModules).map((item) => item.entry), [navModules])
  usePrefetch({ enabled: auth === 'in', path, pages: prefetchPages })
  const cmdItems = useMemo(
    // v6：编辑页、一句话建策略、高级工具（standalone）不单列成页面项：⌘K 里有“一句话建策略”动作、“参数网格”“母组合”快捷项和策略名搜索（W7）。
    () => ALL_PAGES.filter((p) => !pageMeta(p.path)?.standalone).map((p) => ({ ...p, off: !isPageEnabled(p.path, navModules) })),
    [navModules],
  )

  useEffect(() => {
    if (auth !== 'in' || location.hash.includes('?')) return
    const visit = ALL_PAGES.find(item => item.path === path)
    if (visit) rememberPaletteVisit({ href: pageHref(visit.path), title: visit.label, detail: visit.group })
  }, [auth, path])

  useEffect(() => {
    const dialog = mobileDrawer.current
    if (!mobileOpen || auth !== 'in' || !dialog) return
    const desktop = window.matchMedia('(min-width: 1024px)')
    const closeOnDesktop = () => { if (desktop.matches) setMobileOpen(false) }
    dialog.showModal()
    desktop.addEventListener('change', closeOnDesktop)
    return () => { dialog.close(); desktop.removeEventListener('change', closeOnDesktop) }
  }, [auth, mobileOpen])

  // v4 P1：退出后清空 bootstrap 预置数据与共享缓存，重新登录不会看到上一次的数据。
  const logout = () => { clearSnapshots(); api.logout().finally(() => { resetBootstrap(); queryCache.clear(); setAuth('out') }) }
  // 登录后重新取一次 bootstrap，外壳首屏照样只发一个请求。
  const loggedIn = () => { resetBootstrap(); queryCache.clear(); void startBootstrap(); saveShellSnapshot(); setAuth('in') }
  const closePalette = useCallback(() => { paletteSeed.current = null; setCmdOpen(false) }, [])
  useEffect(() => {
    if (auth !== 'in') return
    const openWatchSearch = () => { paletteSeed.current = null; setCmdOpen('watch') }
    window.addEventListener(WATCH_SEARCH_EVENT, openWatchSearch)
    return () => window.removeEventListener(WATCH_SEARCH_EVENT, openWatchSearch)
  }, [auth])

  const actions: PaletteAction[] = [
    // V8：同步自动进行，手动修复只在数据健康中心（方案第 4 节原则 6）。
    { key: 'sync', title: '数据健康中心（同步与修复）', search: 'sync refresh 数据同步 同步今日数据 修复 健康', run: () => { location.hash = pageHref('data') } },
    // v4 P13：AI 模型配置、新建告警分别并入⌘K 的“设置项”与“设价格告警”动作（paletteActions.ts）。
    // 生成简报会写入一份报告：写操作先二次确认。
    { key: 'brief', title: '生成今日盘后简报', search: 'brief report 研究报告 盘后', run: async () => {
      if (!await confirm({ title: '生成今日盘后简报', message: '按今天收盘后的数据生成一份投研简报并保存，完成后跳到简报页。', confirmText: '生成' })) return
      toast.info('正在生成盘后简报')
      api.researchBrief(false).then(report => {
        location.hash = pageHref('valuation', { tab: 'brief', date: report.date, revision: String(Date.now()) })
      }, (err: Error) => toast.error(err.message))
    } },
    // v4 P14：旧的 3 步新手向导换成上手清单（每天看哪里 + 上手要做的几件事）；功能模块开关在⌘K“设置项”里。
    { key: 'guide', title: '上手清单：每天看哪里', search: 'guide onboarding checklist 新手 向导 上手 清单 入门 怎么用 每天看哪里', run: () => { window.dispatchEvent(new CustomEvent(OPEN_ONBOARDING_EVENT)) } },
    { key: 'help', title: '帮助与新功能（快捷键、这页怎么用）', search: 'help whats new shortcuts 帮助 新功能 更新 快捷键 这页怎么用 说明', run: () => { window.dispatchEvent(new CustomEvent(OPEN_HELP_EVENT)) } },
    { key: 'workspace', title: '导出投研工作区 JSON', search: 'export workspace 备份 下载', run: () => {
      const link = document.createElement('a')
      link.href = '/api/workspace/export'
      link.download = 'market-thermometer-workspace.json'
      link.click()
    } },
    { key: 'theme', title: `主题切换为${THEME_PREFERENCE_LABEL[nextPreference]}`, search: 'theme dark light system 明暗主题 切换暗亮主题 跟随系统 深色 浅色', run: cyclePreference },
  ]

  if (auth === 'checking') {
    return <SpinnerBlock className="min-h-screen bg-[var(--bg)]" label="正在验证登录状态" />
  }
  if (auth === 'out' || auth === 'setup') return <Login needsSetup={auth === 'setup'} onDone={loggedIn} />

  const page = ALL_PAGES.find((x) => x.path === path) ?? ALL_PAGES[0]
  // 模块关闭时就地显示“未启用 → 启用”，不再静默跳回首页；模块设置读完之前先不判断，避免已启用的页面闪一下。
  // 前端默认值可能与后端不一致（以后端为准）：带模块开关的页面等模块设置读到再渲染，避免已关闭的页面先露出来。
  const waitingModules = !modulesLoaded && page.moduleKey !== undefined
  const disabledModule = modulesLoaded ? disabledModuleOf(page.path, modules) : null

  const brand = (full: boolean) => (
    <a href={pageHref('overview')} className="flex shrink-0 items-center gap-2 text-[var(--ink)] no-underline" aria-label="脉图投研 · 今日">
      <span className="flex h-6 w-6 shrink-0 items-center justify-center rounded-md"
        style={{ background: 'linear-gradient(135deg, var(--t-cold-2) 0%, var(--accent) 52%, var(--t-hot-2) 100%)' }} aria-hidden>
        <Gauge className="h-3.5 w-3.5 text-white" />
      </span>
      <span className={`${full ? '' : 'hidden sm:inline'} text-[13px] font-bold tracking-tight whitespace-nowrap`}>脉图投研</span>
    </a>
  )

  return (
    <NewsProvider>
    <OverviewDataContext.Provider value={{ data: overviewData, setData: setOverviewData }}>
    <div className="flex min-h-screen flex-col bg-[var(--bg)] text-[var(--ink)]">
      <header ref={topbarRef} className="topbar">
        <button
          type="button"
          onClick={() => setMobileOpen(true)}
          className="topbar-btn w-8 justify-center px-0 lg:hidden"
          aria-label="打开菜单"
          aria-expanded={mobileOpen}
          aria-controls={mobileOpen ? 'mobile-navigation' : undefined}
        >
          <Menu className="h-4 w-4" />
        </button>
        {brand(false)}
        <TopNavLinks path={page.path} modules={modules} />

        {/* v5 W2（方案 5.1、5.2）：搜索框 + 右侧 5 个控件：状态胶囊、问 AI、消息中心、主题、系统菜单。 */}
        <div className="topbar-right">
          <button
            type="button"
            onClick={() => { paletteSeed.current = null; setCmdOpen(true) }}
            aria-label="搜索证券（代码、名称、拼音首字母、美股、币种）、页面或执行指令"
            title="搜索代码 / 名称 / 美股 / 币种，或打开页面、执行指令（Ctrl K；页面任意位置直接敲代码也可以）"
            className="topbar-search"
            data-ux-block="search"
          >
            <Search className="h-3.5 w-3.5 shrink-0 text-[var(--ink-3)]" aria-hidden />
            <span className="hidden truncate xl:inline">代码 / 名称 / 美股</span>
            <kbd className="mono hidden shrink-0 rounded border border-[var(--line)] bg-[var(--bg-subtle)] px-1 text-[11px] text-[var(--ink-3)] xl:inline">Ctrl K</kbd>
          </button>
          <div className="shell-utils" data-ux-block="topbar-utils">
            <StatusCapsule />
            <AIButton />
            <MessageCenter />
            <button
              type="button"
              onClick={cyclePreference}
              title={`主题：${THEME_PREFERENCE_LABEL[preference]}（点击切换为${THEME_PREFERENCE_LABEL[nextPreference]}）`}
              aria-label={`主题：${THEME_PREFERENCE_LABEL[preference]}，点击切换为${THEME_PREFERENCE_LABEL[nextPreference]}`}
              className="topbar-btn w-8 justify-center px-0"
            >
              {preference === 'system' ? <Monitor className="h-4 w-4" /> : preference === 'dark' ? <Moon className="h-4 w-4" /> : <Sun className="h-4 w-4" />}
            </button>
            <SystemMenu path={page.path} modules={modules} onLogout={logout} />
          </div>
          {/* 不画按钮的常驻部件：告警推流与 ⌘K 新建告警窗口、上手清单与帮助面板（? 热键）。 */}
          <AlertCenter createOpen={newAlert !== null} createTarget={newAlert?.target} onCreateClose={() => setNewAlert(null)} />
          <OnboardingTopbar path={page.path} />
        </div>
      </header>
      {/* v7 N1：资讯通知是视口底部居中的单行悬浮条（固定定位、不占文档流），出现时页面元素不移动。 */}
      <NotificationCenter />

      {/* 窄屏（<1024px）菜单 */}
      {mobileOpen && (
        <dialog ref={mobileDrawer} id="mobile-navigation" aria-label="站点导航" className="mobile-drawer"
          onCancel={event => { event.preventDefault(); setMobileOpen(false) }} onClick={event => {
            if (event.target === mobileDrawer.current && event.clientX > event.currentTarget.getBoundingClientRect().right) setMobileOpen(false)
          }}>
          <div className="flex h-full min-h-0 flex-col">
            <div className="flex h-12 items-center justify-between border-b border-[var(--line)] px-4">
              {brand(true)}
              <button
                type="button"
                autoFocus
                onClick={() => setMobileOpen(false)}
                className="flex h-8 w-8 items-center justify-center rounded-lg text-[var(--ink-2)] hover:bg-[var(--panel-2)]"
                aria-label="关闭菜单"
              >
                <X className="h-4 w-4" />
              </button>
            </div>
            <MobileNavList path={page.path} modules={modules} onPick={() => setMobileOpen(false)} />
            <div className="border-t border-[var(--line)] p-3">
              <button
                type="button"
                onClick={logout}
                className="flex w-full items-center justify-center gap-2 rounded-lg border border-[var(--line-strong)] py-2 text-xs font-medium text-[var(--ink-2)] hover:text-[var(--bad)]"
              >
                <LogOut className="h-3.5 w-3.5" />
                退出登录
              </button>
            </div>
          </div>
        </dialog>
      )}

      {/* V12：所有页面同一内容宽度，切换页面时左右边缘不跳（专业终端一屏铺满） */}
      <main ref={mainRef} tabIndex={-1} aria-label={page.label} className="mx-auto w-full max-w-[1680px] flex-1 px-4 py-4 outline-none lg:px-6 lg:py-5">
        <WorkspaceSubnav path={page.path} modules={modules} className="mb-3" />
        {page.path === 'overview' && !disabledModule && <OnboardingStrip />}
        <ErrorBoundary resetKey={path}>
          <Suspense
            fallback={<SpinnerBlock className="min-h-[260px]" label="正在加载页面" />}
          >
            {waitingModules
              ? <SpinnerBlock className="min-h-[260px]" label="正在读取功能模块设置" />
              : disabledModule
                ? <ModuleDisabled moduleKey={disabledModule} pageLabel={page.label} onEnabled={(next) => setModules(withModuleDefaults(next))} />
                : page.el()}
          </Suspense>
        </ErrorBoundary>
      </main>

      {cmdOpen && <Suspense fallback={null}><CommandPalette watchOnly={cmdOpen === 'watch'} onClose={closePalette} items={cmdItems} actions={actions} seed={paletteSeed} onAlert={(target) => setNewAlert({ target })} /></Suspense>}

    </div>
    </OverviewDataContext.Provider>
    </NewsProvider>
  )
}

// P10-C1：顶栏「问 AI」按钮与抽屉外壳（Escape / 点击外部关闭；抽屉内容懒加载）。
// v4 P13：第一次打开后抽屉保持挂载（关上只是隐藏），切页面、关了再开都接着同一个会话；
// ⌘K“问 AI”、术语举例经 AI_ASK_EVENT 打开抽屉并带上问题。
function AIButton() {
  const [open, setOpen] = useState(false)
  const [mounted, setMounted] = useState(false)
  // v5 W2（方案 5.2）：没配模型时按钮上有个小灰点，悬停提示“去配置”。首屏之后几秒再查（不挤外壳首屏的请求），抽屉打开时也会重新核对。
  const [checkConfig, setCheckConfig] = useState(false)
  useEffect(() => { const timer = window.setTimeout(() => setCheckConfig(true), 8000); return () => window.clearTimeout(timer) }, [])
  const config = useAIConfigState(checkConfig || open)
  const unset = config === 'no'
  const [ask, setAsk] = useState<{ question: string; seq: number } | null>(null)
  const drawerRef = useRef<HTMLElement>(null)
  const buttonRef = useRef<HTMLButtonElement>(null)
  useEffect(() => { if (open) setMounted(true) }, [open])
  useEffect(() => {
    let seq = 0
    const onAsk = (event: Event) => {
      const question = String((event as CustomEvent<{ question?: string }>).detail?.question ?? '').trim()
      setOpen(true)
      if (question) setAsk({ question, seq: ++seq })
    }
    window.addEventListener(AI_ASK_EVENT, onAsk)
    return () => window.removeEventListener(AI_ASK_EVENT, onAsk)
  }, [])
  useEffect(() => {
    if (!open) return
    const onKey = (event: KeyboardEvent) => { if (event.key === 'Escape' && !event.defaultPrevented) setOpen(false) }
    const onPointer = (event: PointerEvent) => {
      const target = event.target as Node | null
      if (!target || drawerRef.current?.contains(target) || buttonRef.current?.contains(target)) return
      // 确认框、命令面板（原生 dialog）等浮层不算外部点击
      if (target instanceof Element && target.closest('[role="dialog"],[role="alertdialog"],dialog')) return
      setOpen(false)
    }
    window.addEventListener('keydown', onKey)
    document.addEventListener('pointerdown', onPointer)
    return () => {
      window.removeEventListener('keydown', onKey)
      document.removeEventListener('pointerdown', onPointer)
    }
  }, [open])
  return <>
    <button ref={buttonRef} type="button" className="topbar-btn" aria-expanded={open} data-ux-block="ai-button"
      aria-label={unset ? '问 AI：还没配置 AI 模型，点开去配置' : '问 AI：打开 AI 副驾'} title={unset ? '问 AI · 还没配置模型，点开去配置' : '问 AI'} onClick={() => setOpen(value => !value)}>
      <Bot className="h-3.5 w-3.5 text-[var(--accent)]" aria-hidden /><span className="hidden xl:inline">问 AI</span>
      {unset && <span className="ai-unset-dot" aria-hidden />}
    </button>
    {(open || mounted) && <aside ref={drawerRef} aria-label="AI 副驾" hidden={!open} data-ux-block="ai-drawer"
      className={`fixed right-3 top-14 z-50 ${open ? 'flex' : 'hidden'} max-h-[calc(100dvh-4.5rem)] w-[min(460px,calc(100vw-1.5rem))] flex-col overflow-y-auto overscroll-contain rounded-xl border border-[var(--line-strong)] bg-[var(--panel)] p-4 shadow-xl`}>
      <Suspense fallback={<SpinnerBlock className="h-24" size="sm" label="正在加载 AI 副驾" />}>
        <AIDrawer open={open} ask={ask} onClose={() => setOpen(false)} />
      </Suspense>
    </aside>}
  </>
}
