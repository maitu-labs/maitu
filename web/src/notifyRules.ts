// V11 资讯分类与分级悬浮通知的纯逻辑（方案第 9 节）。可被 node --test 直接导入（只用可擦除的类型语法）。
// notifyAllows 与后端 internal/config/news_notify.go 的 Allows 必须同一口径：两边的单测用例一一对应。
import { newsCodeKind } from './newsLogic.ts'

export type NewsCategory = 'macro' | 'announcement' | 'industry' | 'overseas' | 'crypto' | 'market'
export type NotifyRowKey = 'mine' | NewsCategory
/** 资讯页左栏的筛选项：全部、与我相关与 6 个分类。 */
export type NewsCategoryFilter = 'all' | NotifyRowKey

export const NEWS_CATEGORIES: readonly NewsCategory[] = ['macro', 'announcement', 'industry', 'overseas', 'crypto', 'market']
export const NOTIFY_ROWS: readonly NotifyRowKey[] = ['mine', ...NEWS_CATEGORIES]
export const CATEGORY_FILTERS: readonly NewsCategoryFilter[] = ['mine', ...NEWS_CATEGORIES, 'all']

export const CATEGORY_LABEL: Record<NewsCategoryFilter, string> = {
  all: '全部', mine: '与我相关', macro: '宏观', announcement: '公司公告', industry: '行业', overseas: '海外', crypto: '加密', market: '市场',
}
export const CATEGORY_HINT: Record<NotifyRowKey, string> = {
  mine: '自选和持仓的公告、资讯',
  macro: '央行、财政、统计数据、国常会',
  announcement: '全市场公告；与我相关的另算',
  industry: '行业政策、板块与产业链',
  overseas: '美股、港股、海外央行',
  crypto: '币圈快讯与交易所公告',
  market: '其余盘面与市场快讯',
}

export function categoryLabel(category: string | undefined): string {
  return CATEGORY_LABEL[(category ?? '') as NewsCategoryFilter] ?? '市场'
}

/** 级别：3 紧急、2 重要、1 一般、0 普通。 */
export function importanceLabel(importance: number): string {
  return importance >= 3 ? '紧急' : importance === 2 ? '重要' : importance === 1 ? '一般' : '普通'
}

/** 阈值：0 不弹、1 ≥一般、2 ≥重要、3 仅紧急。 */
export const THRESHOLD_OPTIONS: readonly { value: number; label: string }[] = [
  { value: 0, label: '不弹' }, { value: 1, label: '≥一般' }, { value: 2, label: '≥重要' }, { value: 3, label: '仅紧急' },
]

export type NewsNotifyConfig = {
  thresholds: Record<NotifyRowKey, number>
  mineBoost: boolean
  /** 每分钟最多弹出几条；0 = 不限制（v7 N1 起的默认值，只保留同一事件只弹一次）。 */
  perMinute: number
  quietStart: string
  quietEnd: string
}

export const defaultNewsNotify: NewsNotifyConfig = {
  thresholds: { mine: 1, macro: 2, announcement: 2, industry: 3, overseas: 3, crypto: 0, market: 3 },
  mineBoost: true,
  perMinute: 0,
  quietStart: '',
  quietEnd: '',
}

const clampInt = (value: unknown, lo: number, hi: number, fallback: number) => {
  const n = typeof value === 'number' && Number.isFinite(value) ? Math.round(value) : fallback
  return Math.min(hi, Math.max(lo, n))
}

/** 从 /api/config 的整份配置里读出通知偏好（服务端已按旧 news.push 推导过；这里再兜一次底）。 */
export function readNewsNotify(cfg: unknown): NewsNotifyConfig {
  const raw = (cfg as { news?: { notify?: Partial<NewsNotifyConfig> & { mineBoost?: boolean | null } } } | null | undefined)?.news?.notify
  const thresholds = { ...defaultNewsNotify.thresholds }
  for (const key of NOTIFY_ROWS) thresholds[key] = clampInt(raw?.thresholds?.[key], 0, 3, defaultNewsNotify.thresholds[key])
  return {
    thresholds,
    mineBoost: typeof raw?.mineBoost === 'boolean' ? raw.mineBoost : true,
    perMinute: clampInt(raw?.perMinute, 0, 10, defaultNewsNotify.perMinute),
    quietStart: typeof raw?.quietStart === 'string' ? raw.quietStart : '',
    quietEnd: typeof raw?.quietEnd === 'string' ? raw.quietEnd : '',
  }
}

/** 只替换 news.notify，保留配置其余部分。 */
export function withNewsNotify<T extends { news?: object }>(cfg: T, notify: NewsNotifyConfig): T {
  return { ...cfg, news: { ...cfg.news, notify: { ...notify, thresholds: { ...notify.thresholds } } } }
}

export type NotifyItem = { id: string; clusterId?: string; source?: string; category?: string; importance: number; mine?: boolean }

/**
 * 是否达到弹出阈值（与后端 NewsNotify.Allows 同口径）：
 * 普通（0）永不弹；分类阈值在“与我相关且开启降一级”时按重要度 + 1 比较；“与我相关”行再按原始重要度判一次；
 * 盘中异动快讯（tdx_unusual）不弹（首页异动区块已展示，避免自选一动就弹）。
 */
export function notifyAllows(cfg: NewsNotifyConfig, item: NotifyItem): boolean {
  if (item.source === 'tdx_unusual' || !(item.importance > 0)) return false
  const key = (NEWS_CATEGORIES as readonly string[]).includes(item.category ?? '') ? (item.category as NewsCategory) : 'market'
  const threshold = cfg.thresholds[key] ?? 0
  const effective = item.importance + (item.mine && cfg.mineBoost ? 1 : 0)
  if (threshold > 0 && effective >= threshold) return true
  const mine = cfg.thresholds.mine ?? 0
  return Boolean(item.mine) && mine > 0 && item.importance >= mine
}

/** 北京时间 HH:MM。 */
export function beijingHM(epochMs: number): string {
  return new Date(epochMs + 8 * 3600_000).toISOString().slice(11, 16)
}

/** 免打扰时段（HH:MM，北京时间，支持跨午夜；两项都填且不相等才生效）。 */
export function inQuietHours(cfg: Pick<NewsNotifyConfig, 'quietStart' | 'quietEnd'>, epochMs: number): boolean {
  const { quietStart: start, quietEnd: end } = cfg
  if (!start || !end || start === end) return false
  const clock = beijingHM(epochMs)
  return start < end ? clock >= start && clock < end : clock >= start || clock < end
}

/** 同一事件的键（与后端 news_read 同口径）。 */
export function clusterKey(item: { id: string; clusterId?: string }): string {
  return item.clusterId || item.id
}

/** 只有紧急的常驻：展开 URGENT_FOLD_MS 后收进“还有 N 条通知”；其余的到时自动收起。 */
export function toastSticky(importance: number): boolean {
  return importance >= 3
}

/**
 * 一波快讯时排队的上限（v7 N1，Fable 评审建议 3）：一次只展开一条、每条 3 秒，排在后面的展开时已经是十几秒前的事。
 * 已有 QUEUE_GENERAL_LIMIT 条在排队时，新到的“一般”级单条不再排队，直接收进消息中心（铃铛与“资讯”标签里有）；
 * 重要、紧急照常排队。主实例 12-18 全天（七类阈值“≥一般”、不限频）模拟：315 条里有 7 条一般级因此进消息中心。
 */
export const QUEUE_GENERAL_LIMIT = 2
export function skipQueue(waiting: number, importance: number): boolean {
  return importance <= 1 && waiting >= QUEUE_GENERAL_LIMIT
}

// ---- 去重与限频合并 ----

/** 同一分类 60 秒内最多弹 1 条（只在设了每分钟上限时生效）。 */
export const CATEGORY_GAP_MS = 60_000

/** “每分钟最多弹出”的选项：0 = 不限制。 */
export const PER_MINUTE_OPTIONS: readonly number[] = [0, 1, 2, 3, 4, 5, 6, 8, 10]
export function perMinuteLabel(perMinute: number): string {
  return perMinute > 0 ? `${perMinute} 条` : '不限制'
}

export type NotifyLimiter = {
  /** 已弹出过的事件（同簇只弹一次）。 */
  popped: Set<string>
  /** 最近一分钟内弹出的记录。 */
  recent: { at: number; category: string }[]
}

export function createLimiter(): NotifyLimiter {
  return { popped: new Set(), recent: [] }
}

export type NotifyDecision =
  /** 同簇已弹过：只更新那条通知上的“N 个来源”。 */
  | { action: 'update'; key: string }
  /** 单独弹出。 */
  | { action: 'pop'; key: string }
  /** 超过限频：并入“另有 N 条”。 */
  | { action: 'merge'; key: string }

/**
 * 一条已达阈值的资讯怎么处理。会修改 limiter（记录弹出与已处理的簇）。
 * 规则：同簇只处理一次；设了上限（perMinute > 0）时同分类 60 秒最多 1 条、全局每分钟最多 perMinute 条，超出的合并；
 * 不限制（perMinute <= 0）时只保留同簇去重（同一事件多个来源只更新“N 个来源”），其余全部单独弹出。
 */
export function planNotify(limiter: NotifyLimiter, item: NotifyItem, now: number, perMinute: number): NotifyDecision {
  const key = clusterKey(item)
  if (limiter.popped.has(key)) return { action: 'update', key }
  limiter.popped.add(key)
  if (limiter.popped.size > 2000) {
    const first = limiter.popped.values().next().value
    if (first !== undefined) limiter.popped.delete(first)
  }
  limiter.recent = limiter.recent.filter(entry => now - entry.at < 60_000)
  const category = item.mine ? 'mine' : (item.category || 'market')
  if (perMinute > 0) {
    const sameCategory = limiter.recent.some(entry => entry.category === category && now - entry.at < CATEGORY_GAP_MS)
    if (sameCategory || limiter.recent.length >= perMinute) return { action: 'merge', key }
  }
  limiter.recent.push({ at: now, category })
  return { action: 'pop', key }
}

/** 页面加载时恢复的时间窗：最近 2 小时内、还未读、达到阈值、且在本浏览器没弹过的资讯。 */
export const RESTORE_WINDOW_MS = 2 * 3600_000

/**
 * 打开页面时恢复哪些资讯（v7 N1 复查）：最近 2 小时内、达到阈值、本浏览器没弹过的未读资讯，与我相关优先，其次级别高、时间新。
 * 只单独弹最该看的 1 条（pop），其余记进消息中心（rest）。
 * seen 为 null 表示这个浏览器还没有任何“弹过”的记录（全新环境、清过站点数据）：不弹旧资讯，全部只记进消息中心——
 * 新环境不知道你在别处看过什么，一打开就弹两小时前的消息只是噪声（巡检在全新浏览器里每次刷新都看到 09:33 的紧急资讯重弹）。
 */
export function planRestore<T extends NotifyItem & { ts: number; firstSeen?: number }>(
  items: readonly T[], seen: ReadonlySet<string> | null, now: number, allows: (item: T) => boolean,
): { pop: T | null; rest: T[] } {
  const since = now - RESTORE_WINDOW_MS
  const pending = items
    .filter(item => (item.firstSeen || item.ts) >= since && !seen?.has(clusterKey(item)) && allows(item))
    .sort((a, b) => Number(Boolean(b.mine)) - Number(Boolean(a.mine)) || b.importance - a.importance || b.ts - a.ts)
  if (seen === null) return { pop: null, rest: pending }
  const [pop = null, ...rest] = pending
  return { pop, rest }
}

/** 本浏览器已弹过或已点掉的事件（localStorage，最多保留 300 个）。 */
export function rememberSeen(list: string[], key: string, cap = 300): string[] {
  const next = list.filter(value => value !== key)
  next.push(key)
  return next.length > cap ? next.slice(next.length - cap) : next
}

/** 通知点击去哪里：有关联证券时去看盘页该股票（带上资讯 id 便于定位），否则打开资讯页的那一条。 */
export function notifyTarget(item: { id: string; codes?: string[] }): string {
  const code = (item.codes ?? []).find(value => /^\d{6}$/.test(value))
  if (code) return securityNewsHref(code, item.id)
  return `#/news/${encodeURIComponent(item.id)}`
}

/** 场内基金代码段：直接用 newsLogic.newsCodeKind（前端唯一的一份前缀表）。 */
export function codeKind(code: string): 'fund' | 'stock' {
  return newsCodeKind(code)
}

export function securityNewsHref(code: string, newsID?: string, simAccount?: number): string {
  const base = `#/watch/${codeKind(code)}/${code}`
  const href = newsID ? `${base}?news=${encodeURIComponent(newsID)}` : base
  return simAccount === undefined ? href : `${href}${newsID ? '&' : '?'}simAccount=${simAccount}`
}

/**
 * 合并条、离开期间汇总、打开时的汇总里只有 1 条时，直接按这一条显示（标题、级别、点击去处），不写“另有 1 条资讯”（v7 N1 复查）。
 * 返回那一条；不是单条时返回 undefined。
 */
export function loneItem<T>(items: readonly T[] | undefined): T | undefined {
  return items && items.length === 1 ? items[0] : undefined
}

/** “N 个来源”：同簇各来源去重计数。 */
export function sourceCount(sources: readonly string[] | undefined, fallback?: string): number {
  const set = new Set((sources ?? []).filter(Boolean))
  if (set.size === 0 && fallback) set.add(fallback)
  return Math.max(1, set.size)
}

// ---- 收起与展开（盘中复测后补充）----

type FoldToast = { key: string; sticky: boolean }

/** 点开一条通知后：这条移除；其余常驻的收进小条（hidden），非常驻的直接收掉（本来 8 秒就会收起，仍在铃铛里）。 */
export function foldAfterOpen<T extends FoldToast>(toasts: T[], openedKey: string): { toasts: T[]; hidden: Set<string> } {
  const rest = toasts.filter(toast => toast.key !== openedKey && toast.sticky)
  return { toasts: rest, hidden: new Set(rest.map(toast => toast.key)) }
}

/**
 * 新通知到达：用户没在输入时只展开新的这一条（已收起的留在小条里）；正在输入时紧急的进小条、其余不弹。
 * 返回 null 表示这条不显示。
 */
export function revealOnPush(hidden: ReadonlySet<string>, toast: FoldToast, editing: boolean): Set<string> | null {
  const next = new Set(hidden)
  if (editing) {
    if (!toast.sticky) return null
    next.add(toast.key)
  } else {
    next.delete(toast.key)
  }
  return next
}

/**
 * 同时展开的通知卡片上限（复评 P2：右下角叠 2–4 张卡片会盖住面板和表格）。默认只展开一张：优先最新一条带相关股票的
 * 单条资讯（一次点击能到看盘页），其次最新的单条资讯，最后才是汇总；其余计入“还有 N 条通知”小条，点小条再全部展开。
 */
export function pickExpanded<T extends FoldToast & { kind?: string }>(shown: T[], max = 1, linked: (toast: T) => boolean = () => false): { expanded: T[]; overflow: T[] } {
  if (shown.length <= max) return { expanded: shown, overflow: [] }
  const rank = (toast: T) => (toast.kind === 'item' ? (linked(toast) ? 0 : 1) : 2)
  const preferred = [...shown].reverse().sort((x, y) => rank(x) - rank(y)) // 稳定排序：同档里新的在前
  const keep = new Set(preferred.slice(0, max).map(toast => toast.key))
  return { expanded: shown.filter(toast => keep.has(toast.key)), overflow: shown.filter(toast => !keep.has(toast.key)) }
}

// ---- v4 P18（复评 P2-1）：紧急通知不再一直盖着内容 ----

/** 紧急通知展开 30 秒后自动收进“还有 N 条通知”小条（悬停、聚焦或标签页在后台时暂停计时）；收起后顶栏铃铛有红点提示。 */
export const URGENT_FOLD_MS = 30_000

/** 窄屏：通知只占一行。 */
export const NOTIFY_NARROW_PX = 640
/** 宽屏才有“首屏三块”的排版（窄屏单列滚动，不适用）。 */
export const NOTIFY_WIDE_PX = 1024

/** 悬浮通知不能盖住的东西：设置页开关、云图图例、资讯详情的关联证券，以及任何标了 data-notify-avoid 的区域。 */
export const NOTIFY_AVOID_SELECTORS = ['[data-notify-avoid]', '[data-ux-block="cloud-legend"]', 'main [role="switch"]']
/** 宽屏时另外不能盖住首页首屏三块（v5 W6 起“数据状态”卡取消，异常改成有问题才出现的横幅）。 */
export const NOTIFY_AVOID_WIDE_SELECTORS = ['[data-ux-block="market-strip"]', '[data-ux-block="my-day"]', '[data-ux-block="position"]']

export type Box = { left: number; top: number; right: number; bottom: number }

/** 两个矩形是否相交（各自外扩 margin 像素，贴边也算挡住）。 */
export function boxesOverlap(a: Box, b: Box, margin = 4): boolean {
  return a.left - margin < b.right && b.left - margin < a.right && a.top - margin < b.bottom && b.top - margin < a.bottom
}

/** 悬浮通知在右下角占的区域（宽 min(360, 视口宽 − 32)，离右、下边各 16px；窄屏两边各 8px）。 */
export function notifyStackBox(viewport: { width: number; height: number }, height: number): Box {
  const narrow = viewport.width < NOTIFY_NARROW_PX
  const gap = narrow ? 8 : 16
  const width = narrow ? viewport.width - 2 * gap : Math.min(360, viewport.width - 32)
  return { left: viewport.width - gap - width, top: viewport.height - gap - height, right: viewport.width - gap, bottom: viewport.height - gap }
}

/**
 * 悬浮通知要不要改为收进顶栏（不在右下角浮出来）：通知所在的区域盖住任何一个“不能挡”的区域（只算露在视口里的）。
 * 收进顶栏时铃铛有红点和条数，点开通知中心能看到全部内容，不会漏掉。
 */
export function shouldDockNotices(stack: Box, avoid: Box[], viewport: { width: number; height: number }): boolean {
  return avoid.some(b => b.bottom > 0 && b.top < viewport.height && b.right > 0 && b.left < viewport.width && b.right > b.left && b.bottom > b.top && boxesOverlap(stack, b))
}

/**
 * v4 P18 补充：悬浮通知放在哪。首页宽屏一律在右上角顶栏下方以一行紧凑提示出现（top：标题加级别，点一下直达；
 * 30 秒后和其他页面一样收进铃铛）；其他页面不挡内容时照常在右下角浮出（float），会挡内容时收进铃铛（bell）。
 * 首页宽屏不再看“挡没挡住首屏三块”：视口高（例如 2560 宽、缩放 1.5 的屏幕）时首屏三块在右下角卡片上方，
 * 卡片盖住的是第三行的“重要资讯”等面板，以前因此仍弹出大卡片（主人截图，main-85b1fd1）。
 */
export type NoticePlacement = 'float' | 'top' | 'bell'
/** 首页往下滚超过这么多像素，右上角一行（钉在页面顶部）就藏到吸顶顶栏下面了。 */
export const NOTIFY_TOP_SCROLL_PX = 30
/** scrollY：页面滚动位置。一行提示钉在页面顶部，滚下去就看不到了，这时改为收进铃铛（红点立即出现），滚回顶部再出现。 */
export function noticePlacement(docked: boolean, page: string, viewportWidth: number, scrollY = 0): NoticePlacement {
  if (page === 'overview' && viewportWidth >= NOTIFY_WIDE_PX) return scrollY > NOTIFY_TOP_SCROLL_PX ? 'bell' : 'top'
  return docked ? 'bell' : 'float'
}
