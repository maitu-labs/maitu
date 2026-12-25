// 导航单一事实来源（P9-B2 起；V7 改为顶部横排一级导航与新路由，方案第 6.1 节）。
// 顶部一级导航、二级子页、面包屑、高亮、模块开关过滤、hash 解析与旧路由别名全部由 WORKSPACES + PAGE_META 推导，
// App / TopNav / WorkspaceSubnav / CommandPalette / 各页面的 hash 解析不再各自维护映射表。
// 注意：本文件需能被 node --test 直接导入（只用可擦除的类型语法，不 import 任何 TSX）。

export type WorkspaceKey = 'today' | 'cloud' | 'watch' | 'us' | 'news' | 'screener' | 'strategy' | 'portfolio' | 'markets' | 'research' | 'system'

/**
 * v5 W2：只在导航里生效的开关（不是功能模块，不进 moduleCatalog）。usMarket：美股插件已安装并可用（GET /api/us/status 的 installed），
 * 由 navModules 合进导航用的模块表；深链不看它（#/us 照常打开，由页面说明缺什么）。
 */
export const NAV_US_KEY = 'usMarket'

export type PageMeta = {
  /** 页面键：组件、AI 上下文、模块开关都按它识别；与 hash 无关，改路由不改它。 */
  path: string
  /** 规范 hash 路由（不含 #/），例如 strategy/backtest。 */
  route: string
  label: string
  workspace: WorkspaceKey
  moduleKey?: string // 对应「系统设置 → 账户 → 功能模块」开关；未设置表示常驻
  crumb?: string // 面包屑末级的简称（缺省用 label）
  /** 只匹配路由本身，不吃后续路径段（v5 W11 起没有页面再用，保留给以后的落地页）。 */
  exact?: boolean
  /** 规范地址缺省带上的查询参数（地址里没写这些键时补上）。v5 W11 删去永续页后没有页面再用，机制保留。 */
  defaultQuery?: Record<string, string>
  /** v5 W2：只影响导航可见性的开关键（例如美股插件 usMarket）；与 moduleKey 不同，深链不显示“未启用”。 */
  navGate?: string
  /**
   * v6-W3（方案 5.1）：不进工作区分段、只从链接进入的页面（策略编辑页、一句话建策略等）。不列在 WorkspaceMeta.pages 里，
   * 不参与顶栏入口和点击次数；面包屑与高亮仍归所属工作区。
   */
  standalone?: boolean
}

/**
 * primary：顶栏直接平铺；menu：顶栏下拉（研究，只剩两页时自动变成平铺，见 topNavItems）；icon：顶栏右侧图标菜单（系统）。
 * optional：可选能力的一级入口（美股、加密），子页全部关闭或不可用时整个入口不显示；其余一级入口始终显示。
 * group：v5 W2（方案 5.1，决策 D7）market 表示顶栏“市场组”胶囊（A股 │ 美股 │ 加密），相邻的同组入口画在一个胶囊里；
 * 只剩 A股 一个市场时胶囊照样渲染，不塌缩成普通项。
 */
export type WorkspaceMeta = {
  key: WorkspaceKey
  label: string
  pages: string[]
  display: 'primary' | 'menu' | 'icon'
  optional?: boolean
  group?: 'market'
  /**
   * v5 W11：页面自己画分段（持仓页的“模拟盘 ｜ 目标组合”，W10 的 PortfolioSegment），外壳不再渲染二级导航条，免得两条并存。
   * 子页仍照常参与顶栏入口（第一个启用的子页）和点击次数的计算。
   */
  ownSegments?: boolean
}

// 一级导航（顺序即顶栏顺序），pages 为二级子页顺序，第一个是该工作区的默认页。
// v5 W2（方案 5.1）：今日 ｜ [A股 美股 加密] ｜ 云图 选股 资讯 策略 持仓 研究。
// v5 W11（方案 5.3，D4）：被合并的页面（场外基金、事件日历、研究首页、估值与历史、温度计实验室、母组合、AI 工作台、永续）
// 不再是路由页，旧地址经 MERGED_ROUTES 跳到新位置；研究剩 3 项（研究笔记默认关，关着时只有 2 项）。
export const WORKSPACES: WorkspaceMeta[] = [
  { key: 'today', label: '今日', pages: ['overview'], display: 'primary' },
  { key: 'watch', label: 'A股', pages: ['quote'], display: 'primary', group: 'market' },
  // v5 D1：美股做一级入口，美股插件可用时才显示（NAV_US_KEY）。
  { key: 'us', label: '美股', pages: ['us'], display: 'primary', optional: true, group: 'market' },
  // v4 P5（决策 D2）→ v5 D5：一级入口改叫“加密”，放进市场组；模块都关闭时不显示。
  // v5 W11b：“加密行情 ｜ Polymarket”分段画在页内（加密页左栏顶部、Polymarket 页头），三栏和 A股、美股从同一个 y 开始。
  { key: 'markets', label: '加密', pages: ['crypto', 'predict'], display: 'primary', optional: true, group: 'market', ownSegments: true },
  // v4 P6（决策 D1）：大盘云图保留一级入口（v5 D6），放在市场组后面。
  { key: 'cloud', label: '云图', pages: ['cloud'], display: 'primary' },
  { key: 'screener', label: '选股', pages: ['screener'], display: 'primary' },
  { key: 'news', label: '资讯', pages: ['news'], display: 'primary' },
  // v6-W6（方案 5.1，批次 1）：“策略”默认落在策略库。v6-W7（方案 5.2）：旧的“策略回测”页删掉，旧地址经 strategyCompat 跳到新位置。
  { key: 'strategy', label: '策略', pages: ['library', 'signals'], display: 'primary' },
  { key: 'portfolio', label: '持仓', pages: ['sim', 'portfolio'], display: 'primary', ownSegments: true },
  { key: 'research', label: '研究', pages: ['valuation', 'factors', 'notes'], display: 'menu' },
  { key: 'system', label: '系统', pages: ['data', 'plugins', 'settings'], display: 'icon' },
]

// 全部 21 个路由页（v6-W7 删去旧的“策略回测”页；v6-W3 新增策略页的 4 个占位路由，不进分段；v4 P6 新增云图；V4 把“数据同步”与“健康诊断”合并为“数据健康”；v5 W2 新增美股 #/us；
// v5 W11 删去已合并的 8 页：场外基金、事件日历、研究首页、估值与历史、温度计实验室、多策略母组合、AI 工作台、永续与资金费率）。
export const PAGE_META: PageMeta[] = [
  { path: 'overview', route: 'today', label: '今日', workspace: 'today' },
  // v4 P6：大盘云图（行业 → 子行业 → 个股，方案 7.1）。
  { path: 'cloud', route: 'cloud', label: '云图', workspace: 'cloud' },
  { path: 'quote', route: 'watch', label: '自选与看盘', workspace: 'watch', crumb: '看盘' },
  // v5 W2：美股看盘（#/us?code=QQQ）。旧地址 #/watch?kind=us&code=… 与 #/watch/us/… 在 resolveHash 里改写到这里。
  { path: 'us', route: 'us', label: '美股看盘', workspace: 'us', crumb: '美股', navGate: NAV_US_KEY },
  { path: 'news', route: 'news', label: '资讯', workspace: 'news' },
  { path: 'screener', route: 'screener', label: '选股', workspace: 'screener' },
  // V14：信号战绩总览是“策略与战绩”的第一屏，择时信号并入这一页（页面键沿用 signals，旧链接不变）。
  // v6-W3：页面改名“信号表现”（方案 6.4），地址与页面键不变。
  { path: 'signals', route: 'strategy/signals', label: '信号表现', workspace: 'strategy' },
  // v6-W3（方案 5.1、8.2）：策略页的新路由。策略库进分段并是“策略”的默认落点（W6）；编辑页、一句话建策略、高级工具不进分段，
  // 只从策略库和链接进入（standalone）。旧的“策略回测”地址由 strategyCompat 跳到这几页（W7，方案 5.2）。
  { path: 'library', route: 'strategy/library', label: '策略库', workspace: 'strategy', moduleKey: 'backtest' },
  { path: 'strategy-edit', route: 'strategy/edit', label: '策略编辑', workspace: 'strategy', moduleKey: 'backtest', standalone: true },
  { path: 'strategy-new', route: 'strategy/new', label: '一句话建策略', workspace: 'strategy', moduleKey: 'backtest', standalone: true },
  { path: 'strategy-tools', route: 'strategy/tools', label: '高级工具', workspace: 'strategy', moduleKey: 'backtest', standalone: true },
  // V15：组合与模拟盘合并，#/portfolio 落在持仓与模拟盘（持仓、风控额度、持仓事件、按建议调仓）；目标组合与定投移到 #/portfolio/plans。
  { path: 'sim', route: 'portfolio', label: '持仓与模拟盘', workspace: 'portfolio', moduleKey: 'sim' },
  { path: 'portfolio', route: 'portfolio/plans', label: '目标组合与定投', workspace: 'portfolio', moduleKey: 'portfolio' },
  // V8：旧首页的估值雷达、市场广度、温度计四维、ETF 温度榜、算法推导与盘后简报移到这里，首页只留结论。
  { path: 'valuation', route: 'research/valuation', label: '估值与温度计', workspace: 'research' },
  { path: 'factors', route: 'research/factors', label: '因子研究', workspace: 'research' },
  { path: 'notes', route: 'research/notes', label: '研究笔记', workspace: 'research', moduleKey: 'notes' },
  // v4 P5：加密与预测（#/markets/*）。v5 W5 起永续并入加密行情页的右栏与下方面板（#/markets/perp 在 W11 改为跳转）。
  { path: 'crypto', route: 'markets/crypto', label: '加密行情', workspace: 'markets', moduleKey: 'crypto' },
  { path: 'predict', route: 'markets/predict', label: 'Polymarket', workspace: 'markets', moduleKey: 'predict' },
  { path: 'data', route: 'system/data', label: '数据健康', workspace: 'system' },
  { path: 'plugins', route: 'system/plugins', label: '插件', workspace: 'system' },
  { path: 'settings', route: 'system/settings', label: '系统设置', workspace: 'system' },
]

/**
 * 旧路由首段 → 新路由前缀。首段之后的路径与查询串原样保留（#/quote/stock/600519 → #/watch/stock/600519，
 * #/predict/<slug> → #/markets/predict/<slug>，#/quote?code=… → #/watch?code=…）。
 * watch / strategy / portfolio / screener / system 新旧同名，按新路由解析。旧 #/strategy 指回测：带回测参数（workbench、strategy、target）
 * 的 #/strategy?… 按 strategyCompat 跳到策略编辑页或高级工具，只写 #/strategy 的去策略库。
 */
export const LEGACY_ROUTES: Record<string, string> = {
  overview: 'today',
  market: 'today',
  quote: 'watch',
  funds: 'watch/funds',
  backtest: 'strategy/backtest',
  signals: 'strategy/signals',
  library: 'strategy/library', // v6-W6：策略库进了分段，页面键也能当短地址（与其他分段页一致）
  sim: 'portfolio',
  calendar: 'portfolio/calendar',
  valuation: 'research/valuation',
  history: 'research/history',
  'temperature-lab': 'research/temperature-lab',
  ai: 'research/ai',
  notes: 'research/notes',
  crypto: 'markets/crypto',
  perp: 'markets/perp',
  predict: 'markets/predict',
  global: 'markets/crypto',
  factors: 'research/factors',
  combo: 'research/combo',
  data: 'system/data',
  quality: 'system/data', // V4：健康诊断并入数据健康页（#/system/quality 也回落到 #/system/data）
  plugins: 'system/plugins',
  settings: 'system/settings',
}

/**
 * 新路由内部的子路径别名（整段替换，之后的路径与查询串保留）。只替换一次、不链式解析，每条都直接写最终路由。
 * v4 P5：研究区的加密与 Polymarket 地址（V7 到 v3 的规范地址）反转到 #/markets/*，旧书签照常可用。
 */
export const SUB_ROUTE_ALIASES: Record<string, string> = {
  'research/global': 'markets/crypto',
  'research/crypto': 'markets/crypto',
  'research/predict': 'markets/predict',
}

/** v5 W11：跳转之后要在新位置做的事（目前只有 AI 工作台 → 打开“问 AI”抽屉的全屏；session 为 0 表示不指定会话）。 */
export type RouteEffect = { type: 'ai-fullscreen'; session: number }

export type MergedRoute = {
  /** 新页面键；effect 存在时不换页（停在当前页，冷启动时落今日）。 */
  page: string
  /** 新地址必带的查询参数（排在最前，覆盖旧地址里的同名参数）。 */
  set?: Record<string, string>
  effect?: 'ai-fullscreen'
}

/**
 * v5 W11（方案 5.3，D4）：已合并页面的旧路由 → 新位置。旧书签照常可用：其余查询参数原样保留，旧路由之后的路径段丢掉。
 * 键是规范路由（先经 LEGACY_ROUTES / SUB_ROUTE_ALIASES 展开，所以 #/funds、#/calendar、#/ai?session=5 这些更早的短地址也认）。
 * 研究首页 #/research 不在表里：一级工作区地址本来就回落到工作区的第一页（估值与温度计）。
 */
export const MERGED_ROUTES: Readonly<Record<string, MergedRoute>> = {
  'watch/funds': { page: 'quote', set: { cat: 'fund', sub: 'otc' } },
  'portfolio/calendar': { page: 'news', set: { tab: 'calendar' } },
  'research/history': { page: 'valuation', set: { tab: 'history' } },
  'research/ai': { page: 'overview', effect: 'ai-fullscreen' },
  'markets/perp': { page: 'crypto' },
}

const PAGE_BY_PATH = new Map(PAGE_META.map((page) => [page.path, page]))
const WORKSPACE_BY_KEY = new Map(WORKSPACES.map((workspace) => [workspace.key, workspace]))
// 路由按段数从多到少排列，最长前缀优先（watch/funds 先于 watch）。
const ROUTES = PAGE_META.map((page) => ({ page: page.path, segments: page.route.split('/'), exact: page.exact === true }))
  .sort((a, b) => b.segments.length - a.segments.length)

export function pageMeta(path: string): PageMeta | undefined {
  return PAGE_BY_PATH.get(path)
}

export function workspaceOf(path: string): WorkspaceMeta | undefined {
  const page = PAGE_BY_PATH.get(path)
  return page ? WORKSPACE_BY_KEY.get(page.workspace) : undefined
}

/** 面包屑一级分组：页面所属工作区名称。 */
export function breadcrumbGroup(path: string): string {
  return workspaceOf(path)?.label ?? ''
}

/** 面包屑末级：页面简称。 */
export function breadcrumbLabel(path: string): string {
  const page = PAGE_BY_PATH.get(path)
  return page?.crumb ?? page?.label ?? path
}

/**
 * v4 P5：导航用的模块开关。Polymarket 模块开着、但数据源未配置（GET /api/pm 返回 configured: false）时，
 * 只在导航（顶栏、子页胶囊、命令面板）里当作关闭；深链照常打开页面，由页面说明缺什么（真正修复在 P15）。
 * predictReady 为 undefined 表示还没查到，先按不可用处理，避免入口先出现又消失。
 */
export function navModules(modules: Record<string, boolean>, predictReady: boolean | undefined, usReady?: boolean): Record<string, boolean> {
  // v5 W2：美股插件可用时，导航里出现“美股”（与看盘页标签栏判断 usInstalled 同一口径）。
  const withUS = usReady === true ? { ...modules, [NAV_US_KEY]: true } : modules
  if (withUS.predict !== true || predictReady === true) return withUS
  return { ...withUS, predict: false }
}

export function isPageEnabled(path: string, modules: Record<string, boolean>): boolean {
  const page = PAGE_BY_PATH.get(path)
  if (!page) return false
  if (page.navGate && modules[page.navGate] !== true) return false
  return !page.moduleKey || modules[page.moduleKey] === true
}

/** 目标页所属模块已关闭时返回该模块键（深链就地显示“未启用 → 启用”，不静默跳转）；否则返回 null。 */
export function disabledModuleOf(path: string, modules: Record<string, boolean>): string | null {
  const page = PAGE_BY_PATH.get(path)
  if (!page?.moduleKey) return null
  return modules[page.moduleKey] === true ? null : page.moduleKey
}

/** 工作区内按模块开关过滤后的二级子页（保持声明顺序）。 */
export function visibleSubpages(workspace: WorkspaceKey, modules: Record<string, boolean>): PageMeta[] {
  const meta = WORKSPACE_BY_KEY.get(workspace)
  if (!meta) return []
  return meta.pages.filter((path) => isPageEnabled(path, modules)).map((path) => PAGE_BY_PATH.get(path)!)
}

/**
 * v5 W2（方案 5.1、7.2 第 8 项）：页头二级导航（分段控件）要列的子页。只有一页的工作区返回空数组，不渲染二级导航条。
 */
export function subnavPages(path: string, modules: Record<string, boolean>): PageMeta[] {
  const workspace = activeWorkspaceKey(path)
  // v5 W11：页面自己画分段的工作区（持仓、加密）不再叠一条二级导航。
  if (workspace && WORKSPACE_BY_KEY.get(workspace)?.ownSegments) return []
  return segmentPages(path, modules)
}

/**
 * v5 W11b：页内分段要列的子页（不管工作区是不是 ownSegments）：同一工作区里已启用的子页，只有一页时返回空数组（不画分段）。
 * 加密页、Polymarket 页用它画“加密行情 ｜ Polymarket”。
 */
export function segmentPages(path: string, modules: Record<string, boolean>): PageMeta[] {
  const workspace = activeWorkspaceKey(path)
  const pages = workspace ? visibleSubpages(workspace, modules) : []
  return pages.length > 1 ? pages : []
}

export type TopNavItem = WorkspaceMeta & {
  /** 点击一级入口去的页面：第一个启用的子页；全部关闭时指向默认页（显示“未启用 → 启用”）。 */
  entry: string
  href: string
  /** 下拉 / 图标菜单里列出的子页（已按模块过滤）。 */
  items: PageMeta[]
}

/** 下拉菜单至少要有这么多项才值得展开；不够时顶栏直接点进第一页，其余在页头分段里切换（v11 P5）。 */
const NAV_MENU_MIN = 3

/**
 * 顶栏一级导航。今日、A股、云图、选股、资讯、策略、持仓、研究、系统 9 项始终显示：
 * 模块全部关闭的一级页（例如持仓）点进去显示启用提示，而不是从导航里消失、让用户找不到。
 * 例外是可选能力“美股”“加密”（optional）：子页全部关闭或不可用时整个入口不显示，装好美股插件、在系统设置里打开模块后出现。
 */
export function topNavItems(modules: Record<string, boolean>): TopNavItem[] {
  return WORKSPACES.flatMap((workspace) => {
    const items = visibleSubpages(workspace.key, modules)
    if (workspace.optional && !items.length) return []
    const entry = items[0]?.path ?? workspace.pages[0]
    const display = workspace.display === 'menu' && items.length < NAV_MENU_MIN ? 'primary' : workspace.display
    return [{ ...workspace, display, entry, href: pageHref(entry), items }]
  })
}

/** 顶栏上的一段：单个入口，或市场组胶囊（相邻的 group=market 入口）。 */
export type TopNavSection = { kind: 'item'; item: TopNavItem } | { kind: 'market'; items: TopNavItem[] }

/**
 * v5 W2（方案 5.1）：把一级入口排成顶栏的段。相邻的市场入口（A股、美股、加密）合成一个市场组胶囊；
 * 只剩 A股 时胶囊照样保留。v5 的文字项比 v4 少约 11 个字，1280 宽度下不再折叠“更多 ▾”。
 */
export function topNavSections(items: TopNavItem[]): TopNavSection[] {
  const out: TopNavSection[] = []
  for (const item of items) {
    const last = out[out.length - 1]
    if (item.group === 'market') {
      if (last?.kind === 'market') last.items.push(item)
      else out.push({ kind: 'market', items: [item] })
    } else {
      out.push({ kind: 'item', item })
    }
  }
  return out
}

/** 当前路由高亮的一级导航 key。 */
export function activeWorkspaceKey(path: string): WorkspaceKey | undefined {
  return PAGE_BY_PATH.get(path)?.workspace
}

/**
 * 从顶栏到目标页的点击次数：平铺的一级入口（含市场组里的 A股、美股、加密）正好是目标页为 1；
 * 研究 / 系统菜单里的页面、或一级页里的其他子页（页头二级导航）为 2；模块关闭的页面不可达。
 */
export function clicksToReach(path: string, modules: Record<string, boolean>): number {
  const page = PAGE_BY_PATH.get(path)
  if (!page || !isPageEnabled(path, modules)) return Infinity
  const nav = topNavItems(modules).find((item) => item.key === page.workspace)
  if (!nav) return Infinity
  if (nav.display === 'primary' && nav.entry === path) return 1
  return 2
}

// ---------- hash 路由 ----------

export type ResolvedRoute = {
  /** 页面键（PageMeta.path）。 */
  page: string
  /** 页面路由之后的路径段（例如看盘的 stock/600519、Polymarket 的事件 slug），已 decodeURIComponent。 */
  rest: string[]
  /** 查询串（不含 ?）。 */
  query: string
  /** 规范 hash（#/新路由[/rest][?query]）。与当前 hash 不同时应 replaceState 成它。 */
  canonical: string
  /** 只写了一级工作区（#/strategy、#/research），按工作区默认页解析；App 会在默认页关闭时改去第一个启用的子页。 */
  bare: boolean
  /**
   * v5 W11：旧地址要求在新位置做的事。AI 工作台 #/research/ai?session=N 的 page/canonical 是今日（纯函数不知道“当前页”），
   * App 会改为留在上一页并打开“问 AI”抽屉的全屏（aiChat.openAIFullscreen）。
   */
  effect?: RouteEffect
}

function splitHash(hash: string): { segments: string[]; query: string } {
  const body = String(hash ?? '').replace(/^#/, '').replace(/^\/+/, '')
  const mark = body.indexOf('?')
  const path = mark < 0 ? body : body.slice(0, mark)
  const query = mark < 0 ? '' : body.slice(mark + 1)
  return { segments: path.split('/').filter(Boolean), query }
}

function decodeSegment(segment: string): string {
  try {
    return decodeURIComponent(segment)
  } catch {
    return segment
  }
}

function buildHash(route: string, rest: string[], query: string): string {
  const tail = rest.length ? `/${rest.map((segment) => encodeURIComponent(segment)).join('/')}` : ''
  return `#/${route}${tail}${query ? `?${query}` : ''}`
}

/**
 * V15 之前组合工作区的地址：#/portfolio/sim（V7 的模拟盘规范地址）→ 持仓与模拟盘；
 * #/portfolio?id=N（组合详情；选股“存为组合”、研究笔记仍这样链接）→ 目标组合与定投。
 */
function portfolioCompat(segments: string[], query: string): string[] {
  if (segments[0] !== 'portfolio') return segments
  if (segments[1] === 'sim') return ['portfolio', ...segments.slice(2)]
  if (segments.length === 1 && new URLSearchParams(query).has('id')) return ['portfolio', 'plans']
  return segments
}

/**
 * v6-W7（方案 5.2）：旧“策略回测”页（#/strategy/backtest、#/backtest、带回测参数的 #/strategy?…）和 v5 并进回测页的
 * #/research/temperature-lab、#/research/combo 的地址。跳转之后的规范地址只认新路由；旧地址里的回测参数（workbench、strategy、
 * target、universe、mf、screen）换成新页面的参数，其余参数原样保留。
 */
export const STRATEGY_COMPAT_ROUTES: readonly string[] = ['strategy/backtest', 'research/temperature-lab', 'research/combo']

/** 编辑页地址里的“首页在用的那条温度计策略”：纯函数不知道它的 key，编辑页打开时再换成真实 key。 */
export const HOME_STRATEGY_KEY = 'home'

const LEGACY_BACKTEST_KEYS = new Set(['workbench', 'strategy', 'target', 'universe', 'mf', 'screen'])

function strategyCompat(segments: string[], query: string): { segments: string[]; query: string } | null {
  const head = `${segments[0] ?? ''}/${segments[1] ?? ''}`
  const params = new URLSearchParams(query)
  const bareLegacy = segments[0] === 'strategy' && segments.length === 1 && ['workbench', 'strategy', 'target'].some((key) => params.has(key))
  if (!STRATEGY_COMPAT_ROUTES.includes(head) && !bareLegacy) return null
  const rest = new URLSearchParams()
  for (const [key, value] of params) if (!LEGACY_BACKTEST_KEYS.has(key)) rest.append(key, value)
  const to = (route: string, set: Record<string, string>) => {
    const next = new URLSearchParams(set)
    for (const [key, value] of rest) if (!next.has(key)) next.append(key, value)
    return { segments: route.split('/'), query: next.toString() }
  }
  if (head === 'research/temperature-lab') return to('strategy/tools', { tool: 'lab' })
  if (head === 'research/combo') return to('strategy/tools', { tool: 'combo' })
  const target = params.get('target') ?? ''
  const validTarget = /^(stock|fund):\d{6}$/.test(target.trim())
  // 和旧回测页同一口径：没写 workbench 但带了合法 target 的进自定义。
  const workbench = params.get('workbench') ?? (validTarget ? 'custom' : '')
  const id = Number(params.get('strategy'))
  const saved = Number.isSafeInteger(id) && id > 0 ? `cs:${id}` : ''
  switch (workbench) {
    case 'lab':
    case 'combo':
      return to('strategy/tools', { tool: workbench })
    case 'thermo':
      return to('strategy/edit', { key: HOME_STRATEGY_KEY })
    case 'custom':
      if (saved) return to('strategy/edit', { key: saved })
      return validTarget ? to('strategy/edit', { kind: 'rule', target: target.trim() }) : to('strategy/new', { kind: 'rule' })
    case 'rotation': {
      if (saved) return to('strategy/edit', { key: saved })
      const universe = params.get('universe') ?? ''
      return universe ? to('strategy/edit', { kind: 'rotation', universe }) : to('strategy/new', { kind: 'rotation' })
    }
    case 'multifactor': {
      // 一句话建策略页不生成多因子（方案 4.1）；和策略库“新建 → 多因子”一样去编辑页新建。
      const mf = params.get('mf') ?? ''
      return to('strategy/edit', mf ? { kind: 'multifactor', mf } : { kind: 'multifactor' })
    }
  }
  return to('strategy/library', {})
}

/**
 * v5 W2：美股从看盘页分出来成为 #/us。旧书签 #/watch?kind=us&code=QQQ、#/watch/us/QQQ（以及更早的 #/quote…）改写成
 * #/us?code=QQQ；其余查询参数原样保留，kind=us 去掉。不是美股地址时返回 null。
 */
function usCompat(segments: string[], query: string): { segments: string[]; query: string } | null {
  if (segments[0] !== 'watch') return null
  const params = new URLSearchParams(query)
  let code: string | null
  if (segments.length === 1 && params.get('kind') === 'us') code = params.get('code')
  else if (segments[1] === 'us' && segments.length <= 3) code = segments[2] ? decodeSegment(segments[2]) : params.get('code')
  else return null
  // code 放最前，和 pageHref('us', { code }) 的写法一致。
  const next = new URLSearchParams()
  if (code) next.set('code', code)
  for (const [key, value] of params) if (key !== 'kind' && key !== 'code') next.append(key, value)
  return { segments: ['us'], query: next.toString() }
}

/**
 * 解析任意 hash（新路由、旧路由、空 hash、未知路由）为页面键与规范 hash。
 * 未知路由回落“今日”；已知工作区下的未知子路由回落该工作区默认页。
 */
export function resolveHash(hash: string): ResolvedRoute {
  const { segments: raw, query: rawQuery } = splitHash(hash)
  let segments = raw
  let query = rawQuery
  const legacy = raw.length ? LEGACY_ROUTES[raw[0]] : undefined
  if (legacy) segments = [...legacy.split('/'), ...raw.slice(1)]
  const sub = segments.length >= 2 ? SUB_ROUTE_ALIASES[`${segments[0]}/${segments[1]}`] : undefined
  if (sub) segments = [...sub.split('/'), ...segments.slice(2)]
  segments = portfolioCompat(segments, query)
  const us = usCompat(segments, query)
  if (us) ({ segments, query } = us)
  const strategy = strategyCompat(segments, query)
  if (strategy) ({ segments, query } = strategy)
  const merged = segments.length >= 2 ? MERGED_ROUTES[`${segments[0]}/${segments[1]}`] : undefined
  if (merged) return resolveMerged(merged, query)
  for (const route of ROUTES) {
    if (route.segments.length > segments.length) continue
    if (route.exact && route.segments.length !== segments.length) continue
    if (route.segments.every((segment, index) => segments[index] === segment)) {
      const rest = segments.slice(route.segments.length).map(decodeSegment)
      const page = PAGE_BY_PATH.get(route.page)!
      return { page: page.path, rest, query, canonical: buildHash(page.route, rest, withDefaultQuery(page, query)), bare: false }
    }
  }
  const workspace = segments.length ? WORKSPACE_BY_KEY.get(segments[0] as WorkspaceKey) : undefined
  const page = PAGE_BY_PATH.get(workspace ? workspace.pages[0] : 'overview')!
  return { page: page.path, rest: [], query, canonical: buildHash(page.route, [], query), bare: true }
}

/** 场外基金旧页没有读过 code；带了 code 的旧链接按场外基金打开那一只（不当成同代码的 A 股）。 */
function mergedQuery(merged: MergedRoute, query: string): string {
  const old = new URLSearchParams(query)
  const next = new URLSearchParams(merged.set ?? {})
  if (merged.page === 'quote' && merged.set?.cat === 'fund' && old.get('code') && !old.has('kind')) next.set('kind', 'ofund')
  for (const [key, value] of old) if (!next.has(key)) next.append(key, value)
  return next.toString()
}

function resolveMerged(merged: MergedRoute, query: string): ResolvedRoute {
  if (merged.effect === 'ai-fullscreen') {
    const session = Number(new URLSearchParams(query).get('session'))
    const page = PAGE_BY_PATH.get(merged.page)!
    return { page: page.path, rest: [], query: '', canonical: buildHash(page.route, [], ''), bare: false, effect: { type: 'ai-fullscreen', session: Number.isInteger(session) && session > 0 ? session : 0 } }
  }
  const page = PAGE_BY_PATH.get(merged.page)!
  const next = mergedQuery(merged, query)
  return { page: page.path, rest: [], query: next, canonical: buildHash(page.route, [], withDefaultQuery(page, next)), bare: false }
}

/** 补上页面的缺省查询参数：地址里已有的键不覆盖，原有参数原样保留。 */
function withDefaultQuery(page: PageMeta | undefined, query: string): string {
  if (!page?.defaultQuery) return query
  const params = new URLSearchParams(query)
  const missing = Object.entries(page.defaultQuery).filter(([key]) => !params.has(key))
  if (!missing.length) return query
  for (const [key, value] of missing) params.set(key, value)
  return params.toString()
}

/** 页面的规范链接：pageHref('strategy-edit', { key: 'cs:7' }) → #/strategy/edit?key=cs%3A7。 */
export function pageHref(path: string, query?: string | URLSearchParams | Record<string, string>): string {
  const page = PAGE_BY_PATH.get(path)
  const raw = query == null ? '' : typeof query === 'string' ? query.replace(/^\?/, '') : new URLSearchParams(query).toString()
  const search = withDefaultQuery(page, raw)
  return `#/${page?.route ?? 'today'}${search ? `?${search}` : ''}`
}

/** hash 是否指向某个页面（新旧路由都认）。 */
export function isPageHash(hash: string, path: string): boolean {
  return resolveHash(hash).page === path
}
