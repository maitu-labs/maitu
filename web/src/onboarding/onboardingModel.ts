// v4 P14：上手清单（方案第 9 节①）。纯数据与纯函数，供 node --test 直接导入（不依赖 React 与 api）。
// 进度存服务端（GET/PUT /api/onboarding，internal/web/onboarding.go）；每项由真实行为自动打勾，不是点“完成”。
import { PAGE_META, pageHref } from '../navigationModel.ts'
import { settingHref } from '../settings/settingsIndex.ts'

export type OnboardingKey = 'watchlist' | 'quote' | 'position' | 'cloud' | 'screener' | 'notify' | 'ai'

/** 只能由前端观察并上报的项（与 internal/web/onboarding.go 的 onboardingClientMarks 一致）。 */
export const CLIENT_MARKS: readonly OnboardingKey[] = ['quote', 'position', 'cloud', 'screener']

export type OnboardingFacts = { watchCount: number; searchReady: boolean; screenerPending: boolean; screenerNote?: string; alertCount: number; notifyTuned: boolean; aiConfigured: boolean }

export type OnboardingState = {
  firstSeenAt?: string
  done: Partial<Record<OnboardingKey, string>> | null
  collapsed?: boolean
  dismissed?: boolean
  whatsNewSeen?: string
  ready: boolean
  first?: boolean
  facts: OnboardingFacts
}

export type OnboardingItem = {
  key: OnboardingKey
  title: string
  /** 这一步怎么帮你做买卖决策（一句话）。 */
  why: string
  /** “去做”跳到哪里。 */
  href: string
  hrefLabel: string
  optional?: boolean
  /** 依赖的页面（例如云图）：页面还没上线时这一项不出现。 */
  page?: string
}

export const AI_SETTINGS_HREF = settingHref('ai.provider')
export const NOTIFY_SETTINGS_HREF = settingHref('news.notify.thresholds')
export const WATCH_TARGET = 1
export const WATCH_SEARCH_LABEL = '搜一只熟悉的股票'

/** 清单 7 项（方案第 9 节①的顺序）。 */
export const ONBOARDING_ITEMS: readonly OnboardingItem[] = [
  {
    key: 'watchlist', title: `加 ${WATCH_TARGET} 只自选`,
    why: '告诉系统你关心哪些股票：首页“我的”、资讯“与我相关”、异动和公告提醒都围绕自选和持仓。',
    href: pageHref('quote'), hrefLabel: WATCH_SEARCH_LABEL,
  },
  {
    key: 'quote', title: '看一只股票的分时和五档',
    why: '下单前看清今天的走势、买卖盘挂单和成交明细，避免追在分时高点、卖在恐慌低点。',
    href: pageHref('quote'), hrefLabel: '去看盘',
  },
  {
    key: 'position', title: '读懂仓位建议（点开 ⓘ）',
    why: '首页仓位建议告诉你现在该几成仓；看懂它怎么算、过去准不准，才知道该不该照做。',
    href: pageHref('overview'), hrefLabel: '去首页',
  },
  {
    key: 'cloud', title: '看懂大盘云图',
    why: '打开云图看一次：面积是市值、颜色是涨跌，一眼看清今天哪些行业、哪些股票在涨在跌，跟上强势方向，回避一起走弱的板块。',
    href: pageHref('cloud'), hrefLabel: '打开云图', page: 'cloud',
  },
  {
    key: 'screener', title: '跑一个选股方案',
    why: '按估值、质量、动量从全市场筛出候选，每个方案都带回测战绩，买之前先把范围缩小到几只。',
    href: pageHref('screener'), hrefLabel: '去选股',
  },
  {
    key: 'notify', title: '设置通知阈值',
    why: '持仓出公告、股价到位、市场出大消息时提醒你，不用一直盯盘；设一条价格告警或调一下资讯通知都算。',
    href: NOTIFY_SETTINGS_HREF, hrefLabel: '去设置通知',
  },
  {
    key: 'ai', title: '配置 AI（可选）', optional: true,
    why: '填一个 OpenAI 兼容接口的地址、模型 id 和 Key，各页的“规则摘要”会升级为带引用、可核对的 AI 解读；不配也能用。',
    href: AI_SETTINGS_HREF, hrefLabel: '去配置',
  },
]

export type RoutineStep = { when: string; title: string; detail: string; href: string; linkLabel: string }

/** “每天看哪里”：第一次用的人 5 分钟内知道每天该看哪里、每块怎么帮买卖决策。 */
export const DAILY_ROUTINE: readonly RoutineStep[] = [
  {
    when: '开盘前', title: '今日：定今天几成仓',
    detail: '看市场温度和仓位建议，决定今天总仓位该加、该减还是不动；再看“我的”里持仓和自选有没有公告、异动。',
    href: pageHref('overview'), linkLabel: '去今日',
  },
  {
    when: '盘中', title: 'A股看盘：找买卖点',
    detail: '盯自选的分时、五档和异动提醒；想看全市场时打开云图，看哪个行业在领涨、哪个在领跌。',
    href: pageHref('quote'), linkLabel: '去看盘',
  },
  {
    when: '收盘后', title: '资讯与战绩：复盘再决定',
    detail: '资讯里看“今天与你有关的 3 件事”；“策略”里看建议和信号过去准不准，准的才照做；选股方案找下一批候选。',
    href: pageHref('signals'), linkLabel: '去看战绩',
  },
]

const KNOWN_PAGES = new Set(PAGE_META.map((meta) => meta.path))

/** 当前可见的清单项：依赖的页面（例如云图）还没上线时不列，避免让人去点一个打不开的入口。 */
export function visibleItems(pages: ReadonlySet<string> = KNOWN_PAGES): OnboardingItem[] {
  return ONBOARDING_ITEMS.filter((item) => !item.page || pages.has(item.page))
}

export function isDone(state: Pick<OnboardingState, 'done'> | undefined, key: OnboardingKey): boolean {
  return Boolean(state?.done?.[key])
}

/** 清单标题的件数与进度分母一致，可选项单独说：“上手 6 件事，另有 1 件可选”。 */
export function checklistTitle(items: readonly OnboardingItem[]): string {
  const optional = items.filter((item) => item.optional).length
  return `上手 ${items.length - optional} 件事${optional ? `，另有 ${optional} 件可选` : ''}`
}

export type OnboardingProgress = { done: number; total: number; next: OnboardingItem | null; complete: boolean }

/** 进度：分母只算必做项（AI 可选，做了也计入分子但不超过分母）。next 是第一个没做的必做项，必做项都做完时是可选项。 */
export function onboardingProgress(state: Pick<OnboardingState, 'done'> | undefined, items: readonly OnboardingItem[] = visibleItems()): OnboardingProgress {
  const required = items.filter((item) => !item.optional)
  const doneRequired = required.filter((item) => isDone(state, item.key)).length
  const next = required.find((item) => !isDone(state, item.key)) ?? items.find((item) => item.optional && !isDone(state, item.key)) ?? null
  return { done: doneRequired, total: required.length, next, complete: doneRequired === required.length }
}

/** 清单显示在哪：hidden（初始化中或已隐藏）、chip（只在顶栏留“上手 n/m”）、strip（首页上手条 + 顶栏）。 */
export function onboardingPlacement(state: OnboardingState | undefined): 'hidden' | 'chip' | 'strip' {
  if (!state || !state.ready || state.dismissed) return 'hidden'
  return state.collapsed ? 'chip' : 'strip'
}

export function stripShowsWatchSearch(state?: OnboardingState) {
  return onboardingPlacement(state) === 'strip' && onboardingProgress(state).next?.key === 'watchlist'
}

/** 第几项的进度说明（例如“已有 2 只”）；没有可说的返回空串。 */
export function itemDetail(key: OnboardingKey, facts: OnboardingFacts | undefined): string {
  if (!facts) return ''
  switch (key) {
    case 'watchlist': return facts.watchCount > 0 ? `已有 ${facts.watchCount} 只` : ''
    case 'notify': return facts.alertCount > 0 ? `已有 ${facts.alertCount} 条告警` : facts.notifyTuned ? '已调过通知阈值' : ''
    case 'ai': return facts.aiConfigured ? '模型已生效' : '没配置时各页显示规则摘要'
    default: return ''
  }
}

/**
 * 页面停留时观察到的完成项：
 * - 在看盘页看到一只具体的证券（地址里有代码；看盘页会把默认打开的证券写回地址）→ quote；
 * - 打开云图 → cloud。
 */
export function marksForRoute(page: string, hash: string): OnboardingKey[] {
  if (page === 'cloud') return ['cloud']
  if (page === 'quote') {
    const query = new URLSearchParams(hash.split('?')[1] ?? '')
    const code = query.get('code') ?? ''
    if (/^\d{6}$/.test(code) || /\/(stock|fund|index)\/\d{6}/.test(hash)) return ['quote']
  }
  return []
}

/** 仓位建议相关的帮助键：点开其中任何一个 ⓘ 都算“读懂仓位建议”。 */
export const POSITION_HELP_KEYS: ReadonlySet<string> = new Set(['position', 'position-rule', 'position-verdict'])

/**
 * 页面点击观察到的完成项（委托在 document 上，不改各页面文件）：
 * - 点开仓位建议的 ⓘ（按钮带 data-help-key）→ position；
 * - 点了选股方案卡片（data-preset）→ screener。
 */
export function markForClick(target: { helpKey?: string | null; preset?: string | null; page: string }): OnboardingKey | null {
  if (target.helpKey && POSITION_HELP_KEYS.has(target.helpKey)) return 'position'
  if (target.page === 'screener' && target.preset) return 'screener'
  return null
}

/** 还需要上报的项（已打勾的不再上报）。 */
export function pendingMarks(state: Pick<OnboardingState, 'done'> | undefined, keys: readonly OnboardingKey[]): OnboardingKey[] {
  return keys.filter((key, index) => CLIENT_MARKS.includes(key) && !isDone(state, key) && keys.indexOf(key) === index)
}

/** 本地先打勾（上报返回前清单就更新），返回新的状态。 */
export function withMarks(state: OnboardingState, keys: readonly OnboardingKey[], at: string): OnboardingState {
  const done = { ...(state.done ?? {}) }
  for (const key of keys) if (!done[key]) done[key] = at
  return { ...state, done }
}

/**
 * v4 P17：回到首页时上手条要不要重新取进度。加自选、调通知阈值、配 AI 这几项由服务端按真实数据判断，
 * 在别的页面做完后本地缓存不会自己变；缓存已有数据且超过 10 秒就重取。第一次加载（没有缓存）仍按空闲后取，不占首屏。
 */
export const RETURN_REFRESH_MS = 10_000
export function shouldRefreshOnReturn(updatedAt: number, now: number): boolean {
  return updatedAt > 0 && now - updatedAt > RETURN_REFRESH_MS
}

/**
 * v4 P17：停留计时到点时地址里还没有证券代码，要不要再等一会儿。看盘页从 #/watch 打开时，取到自选后才用
 * replaceState 把默认证券写进地址（不触发 hashchange），所以只在看盘页每秒重看一次，最多 5 次。
 */
export const QUOTE_MARK_RETRIES = 5
export function shouldRetryRouteMark(page: string, retries: number): boolean {
  return page === 'quote' && retries < QUOTE_MARK_RETRIES
}
