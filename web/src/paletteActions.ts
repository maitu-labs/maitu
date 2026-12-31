// v4 P13：⌘K 命令面板的注册表与排序（方案 6.3）。五组：证券、动作、页面、设置项、问 AI。
// v5 W2（方案 5.4）：页面名称或别名命中时页面组置顶（“美股”第一条就是美股页）；证券可按市场过滤（Tab 切换）；空输入时给“试搜”芯片；
// v5 W11：被合并页面的去处（日历、参数网格、母组合、估值历史、场外基金、永续）作为页面组的快捷项；
// v6-W7（方案 5.3）：策略库、信号表现的别名，“策略跟踪”“复盘”快捷项，“一句话建策略”动作，策略名搜索（打开策略编辑页）；“策略回测”删掉；
// 没关注的加密交易对（GET /api/crypto/symbols 的搜索结果）→“加入关注并打开”。
// 纯数据 + 纯函数：需能被 node --test 直接导入（只用可擦除的类型语法，不 import 任何 TSX 或 api）。
// 这里只描述“选中后做什么”（PaletteEffect），真正执行（跳转、二次确认、写接口）在 CommandPalette 里。
import type { AIConfigState } from './aiChat.ts'
import { pageHref, pageMeta } from './navigationModel.ts'
import { SETTING_ITEMS, settingHref, type SettingItem } from './settings/settingsIndex.ts'
import { SETTINGS_TAB_LABEL } from './settingsTab.ts'
import { cleanSecName, splitSecPrefix } from './ui/secNameModel.ts'

export type PaletteSection = '最近访问' | '证券' | '动作' | '页面' | '设置项' | '问 AI'

/** 有查询时的默认组顺序（同分时按这个顺序，方案 5.4）；“问 AI”永远最后，除非输入以“问 AI”开头。 */
export const SECTION_ORDER: readonly PaletteSection[] = ['页面', '证券', '动作', '设置项', '问 AI']

/** 动作的作用对象：当前页面上的证券，或搜索命中的第一只证券。 */
export type PaletteTarget = { kind: string; code: string; name: string }

export type PaletteEffect =
  | { type: 'href'; href: string }
  /** 写操作：加自选（执行前必须二次确认）。 */
  | { type: 'watch-add'; target: PaletteTarget }
  /** 打开告警表单（预填对象）；保存仍由用户在表单里点。 */
  | { type: 'alert'; target?: PaletteTarget }
  /** 打开 AI 抽屉（带当前页面上下文）；question 为空时只打开不发送。 */
  | { type: 'ask-ai'; question: string }
  /** App 提供的快捷指令（同步、简报、主题等）。 */
  | { type: 'command'; key: string }
  /**
   * 还没关注的加密交易对（v5 W11 接入 W5 的 GET /api/crypto/symbols），选中后“加入关注并打开”：
   * 写操作（PATCH /api/config 的 crypto.symbols），执行前必须二次确认。
   */
  | { type: 'crypto-add'; symbol: string }

export type PaletteEntry = {
  key: string
  section: PaletteSection
  title: string
  detail: string
  effect: PaletteEffect
  /** 越小越靠前（-1 页面名称或别名完全命中、置顶；0 标题以查询开头，1 标题包含，2 搜索词包含，3 部分词命中）。 */
  score: number
  /** v7-W2：证券行对应的证券（取现价涨跌用）。现价不写进 title / detail：这两个字段会存进“最近访问”，价格会冻在里面。 */
  sec?: { kind: string; code: string }
  /** v7-W2：交易所状态前缀（XD 除息、XR 除权、N 上市首日…），证券行在名称前画成小标签，不写进 title。 */
  tag?: string
}

export const normalizeQuery = (value: string) => value.normalize('NFKC').trim().toLowerCase().replace(/\s+/g, ' ')

// “回测这只”“这个为什么跌”里的指代词：匹配页面、设置时去掉，只看剩下的关键词。
const DEICTIC = /这只|这支|这个|当前|该股|本股|它/g

/**
 * 文本匹配打分：标题以查询开头 0，标题包含 1，搜索词包含 2，按空格拆词全部命中或去掉指代词后命中 3；不命中返回 null。
 */
export function matchScore(query: string, title: string, keywords = ''): number | null {
  const q = normalizeQuery(query)
  if (!q) return 3
  const t = normalizeQuery(title)
  const k = normalizeQuery(keywords)
  if (t.startsWith(q)) return 0
  if (t.includes(q)) return 1
  if (k.includes(q)) return 2
  const words = q.split(' ').filter(Boolean)
  if (words.length > 1 && words.every((w) => t.includes(w) || k.includes(w))) return 3
  const core = q.replace(DEICTIC, '').replace(/\s+/g, ' ').trim()
  if (core && core !== q && core.length >= 2) {
    const coreWords = core.split(' ')
    if (coreWords.every((w) => t.includes(w) || k.includes(w))) return 3
  }
  return null
}

// ---- 问 AI ----

const ASK_PREFIX = /^(?:问\s*ai|ask\s*ai)[\s:：,，]*/i

/** 输入是不是“问 AI …”（这时问 AI 这一组排在最前，问题里去掉这个前缀）。 */
export function askAIQuestion(query: string): { explicit: boolean; question: string } {
  const raw = query.normalize('NFKC').trim()
  const m = raw.match(ASK_PREFIX)
  if (m) return { explicit: true, question: raw.slice(m[0].length).trim() }
  return { explicit: false, question: raw }
}

export const AI_SETTINGS_ITEM_HREF = '#/system/settings?tab=ai&item=ai.provider'

/** “问 AI”这一组：永远有一项；没配置模型时变成“配置 AI”。 */
export function askAIEntry(query: string, config: AIConfigState): PaletteEntry {
  const { question } = askAIQuestion(query)
  if (config === 'no') {
    return { key: 'ai:configure', section: '问 AI', title: '配置 AI 模型后才能问 AI', detail: '还没配置 · 去设置', effect: { type: 'href', href: AI_SETTINGS_ITEM_HREF }, score: 3 }
  }
  const title = question ? `问 AI：${question}` : '问 AI（带上当前页面）'
  return { key: 'ai:ask', section: '问 AI', title, detail: '打开 AI 副驾', effect: { type: 'ask-ai', question }, score: 3 }
}

// ---- 动作 ----

// 深链约定：“回测这只” #/strategy/edit?kind=rule&target=<stock|fund>:<代码>（编辑页新建条件择时，backtestRoute.parseEditPrefill 解析）；
// “在云图定位” #/cloud?code=<代码>（v4 P6 云图页加载与 hash 变化时定位；不在当前范围时先切到 A股全图）。

export type ActionEnv = {
  /** 已启用（导航可达）的页面键。 */
  pages: ReadonlySet<string>
}

type ActionDef = {
  key: string
  /** 有对象时的标题前缀（后面接“：名称 代码”）。 */
  title: string
  /** 没有对象时的标题与去向。 */
  fallback?: { title: string; effect: (env: ActionEnv) => PaletteEffect }
  keywords: string
  /** 适用的证券类别；不写表示不需要对象。 */
  kinds?: readonly string[]
  detail: string
  available: (env: ActionEnv) => boolean
  effect: (target: PaletteTarget | undefined, env: ActionEnv) => PaletteEffect
}

const has = (env: ActionEnv, page: string) => env.pages.has(page) && pageMeta(page) !== undefined

/**
 * 动作注册表。写操作（加自选）执行前二次确认；“按建议调仓”只打开模拟盘的调仓预览，下单仍在模拟盘页面、经核心风控检查。
 */
export const ACTION_DEFS: readonly ActionDef[] = [
  {
    key: 'watch-add', title: '加入自选', keywords: '加自选 加入自选 自选 关注 收藏 watchlist add', kinds: ['stock', 'fund'], detail: '需确认',
    fallback: { title: '加入自选（先打开一只股票，或输入代码）', effect: () => ({ type: 'href', href: pageHref('quote') }) },
    available: (env) => has(env, 'quote'),
    effect: (t) => (t ? { type: 'watch-add', target: t } : { type: 'href', href: pageHref('quote') }),
  },
  {
    key: 'alert', title: '设价格告警', keywords: '设告警 价格告警 告警 提醒 盯盘 报警 alert', kinds: ['stock', 'fund', 'crypto'], detail: '打开告警表单',
    fallback: { title: '新建盯盘告警', effect: () => ({ type: 'alert' }) },
    available: () => true,
    effect: (t) => ({ type: 'alert', target: t }),
  },
  {
    // v7-W2（方案 5.3）：只打开持仓页并预填右栏快捷下单（SimQuickOrder 读 ?code=&name=），提交仍由用户点、经核心风控；不在面板里下单。
    key: 'sim-order', title: '模拟下单', keywords: '模拟下单 模拟买入 模拟卖出 下单 买入 卖出 买 卖 模拟盘 交易 order buy sell', kinds: ['stock', 'fund'], detail: '预填持仓页快捷下单，确认后才提交',
    fallback: { title: '模拟下单（打开持仓与模拟盘）', effect: () => ({ type: 'href', href: pageHref('sim') }) },
    available: (env) => has(env, 'sim'),
    effect: (t) => ({ type: 'href', href: t ? pageHref('sim', { code: t.code, name: splitSecPrefix(cleanSecName(t.code, t.name, t.kind)).name }) : pageHref('sim') }),
  },
  {
    key: 'backtest', title: '回测这只', keywords: '回测这只 回测 backtest 买卖点 条件择时 新建策略', kinds: ['stock', 'fund'], detail: '新建条件择时策略并回测',
    fallback: { title: '回测这只（先打开一只股票）', effect: () => ({ type: 'href', href: pageHref('strategy-new', { kind: 'rule' }) }) },
    available: (env) => has(env, 'library'),
    effect: (t) => ({ type: 'href', href: t ? pageHref('strategy-edit', { kind: 'rule', target: `${t.kind}:${t.code}` }) : pageHref('strategy-new', { kind: 'rule' }) }),
  },
  {
    // v6-W7（方案 5.3）：打开一句话建策略页（输入框自动聚焦）。
    key: 'strategy-new', title: '一句话建策略', keywords: '一句话建策略 生成策略 ai 建策略 新建策略 策略草稿 写策略 strategy new draft', detail: '用一句话描述买卖条件，生成规则并回测',
    available: (env) => has(env, 'library'),
    effect: () => ({ type: 'href', href: pageHref('strategy-new') }),
  },
  {
    key: 'cloud', title: '在云图里定位', keywords: '云图 定位 大盘云图 热力 行业 cloud locate', kinds: ['stock'], detail: '大盘云图',
    fallback: { title: '打开大盘云图', effect: () => ({ type: 'href', href: pageHref('cloud') }) },
    available: (env) => has(env, 'cloud'),
    effect: (t) => ({ type: 'href', href: t ? pageHref('cloud', { code: t.code }) : pageHref('cloud') }),
  },
  {
    key: 'rebalance', title: '按建议调仓（模拟盘预览）', keywords: '按建议调仓 调仓 建议仓位 模拟盘 调模拟盘 rebalance', detail: '先预览，确认后才下单',
    available: (env) => has(env, 'sim'),
    effect: () => ({ type: 'href', href: pageHref('sim', { action: 'rebalance' }) }),
  },
]

/**
 * v7-W2：证券一律写“名称 代码”（贵州茅台 600519），和全站 SecName 一致；没名称时只写代码。
 * 除息日接口给的名称是“XD贵州茅台”：前缀去掉（证券行另画小标签，见 securityTag），名称才在最前面。
 */
export function targetLabel(t: Pick<PaletteTarget, 'code' | 'name'> & { kind?: string }): string {
  const name = splitSecPrefix(cleanSecName(t.code, t.name, t.kind)).name
  return `${name} ${t.code}`.trim()
}

/** 上手清单只列能加入“我的”的场内证券，排除同码指数和退市股票。 */
export function watchSearchEntries(hits: (PaletteTarget & { watched?: boolean; delisted?: boolean })[], query: string): PaletteEntry[] {
  const listed = hits.filter((t) => (t.kind === 'stock' || t.kind === 'fund') && !t.delisted)
  return rankPaletteSecurities(listed, query, 'stock').slice(0, 14).map(t => ({
    key: `watch:${t.kind}:${t.code}`, section: '证券', title: targetLabel(t), tag: securityTag(t), score: 0,
    detail: t.watched ? '已在自选 · 看盘' : '加入自选', sec: { kind: t.kind, code: t.code },
    effect: t.watched
      ? { type: 'href', href: pageHref('quote', { kind: t.kind, code: t.code }) }
      : { type: 'watch-add', target: t },
  }))
}

/** v7-W2：名称上的交易所状态前缀（XD、XR、DR、N、C）；没有为空串。 */
export function securityTag(t: Pick<PaletteTarget, 'code' | 'name'> & { kind?: string }): string {
  return splitSecPrefix(cleanSecName(t.code, t.name, t.kind)).prefix
}

/**
 * 动作项。target 是当前页面上的证券（或搜索命中的证券）；没有对象或类别不适用时用兜底标题。
 * forTarget=true 表示对象来自搜索命中（不要求查询命中动作关键词，只列适用的动作）。
 */
export function actionEntries(query: string, env: ActionEnv, target?: PaletteTarget, forTarget = false): PaletteEntry[] {
  const out: PaletteEntry[] = []
  for (const def of ACTION_DEFS) {
    if (!def.available(env)) continue
    const applies = target !== undefined && def.kinds !== undefined && def.kinds.includes(target.kind)
    if (forTarget && !applies) continue
    const title = applies ? `${def.title}：${targetLabel(target)}` : def.kinds ? def.fallback?.title ?? def.title : def.title
    const score = forTarget ? 2 : matchScore(query, applies ? def.title : title, def.keywords)
    if (score === null) continue
    const effect = applies ? def.effect(target, env) : def.kinds && def.fallback ? def.fallback.effect(env) : def.effect(undefined, env)
    out.push({ key: `action:${def.key}${applies ? `:${target.kind}:${target.code}` : ''}`, section: '动作', title, detail: def.detail, effect, score })
  }
  return out
}

// ---- 设置项 ----

// 设置项直接用 v4 P7 的设置项注册表（settings/settingsIndex.ts）：与设置页每一行的 data-setting-key 同一套键，
// 跳转链接 #/system/settings?tab=<分组>&item=<键> 打开分组并滚到那一行高亮。这里只按命令面板的 matchScore 排序。

/** 设置项的跳转链接（默认分组“通知”不写 ?tab=）。 */
export function settingEntryHref(item: Pick<SettingItem, 'key'>): string {
  return settingHref(item.key)
}

export function settingEntries(query: string, items: readonly SettingItem[] = SETTING_ITEMS, limit = 6): PaletteEntry[] {
  if (!normalizeQuery(query)) return []
  const out: PaletteEntry[] = []
  items.forEach((item) => {
    const score = matchScore(query, item.title, `${item.keywords ?? ''} ${item.desc} ${SETTINGS_TAB_LABEL[item.group]} 设置`)
    if (score === null) return
    out.push({ key: `setting:${item.key}`, section: '设置项', title: item.title, detail: `${SETTINGS_TAB_LABEL[item.group]} · ${item.desc}`, effect: { type: 'href', href: settingEntryHref(item) }, score })
  })
  return out.sort((a, b) => a.score - b.score).slice(0, limit)
}

// ---- v5 W2：页面别名（方案 5.4）----

/**
 * 页面别名：输入正好是页面名称或别名时，这一页置顶（score -1），排在证券前面。只认完全相同（忽略大小写与全半角），
 * 免得“美”“u”这种前缀把页面顶到证券前面。只给已启用的页面打分（调用方只传导航里可达的页面）。
 */
export const PAGE_ALIASES: Readonly<Record<string, readonly string[]>> = {
  overview: ['今日', '首页', 'today'],
  quote: ['A股', 'a股', '看盘', '自选', 'watch'],
  us: ['美股', '美国', '美股看盘', 'us', 'usa', 'meigu'],
  crypto: ['加密', '加密货币', '数字货币', 'crypto', 'coin'],
  predict: ['预测', '预测市场', 'polymarket'],
  cloud: ['云图', 'cloud'],
  screener: ['选股', 'screener'],
  news: ['资讯', '新闻', 'news'],
  // v6-W7（方案 5.3）：“策略”落在策略库；“战绩”“信号战绩”是信号表现页的旧叫法。
  library: ['策略库', '策略', '我的策略', '策略编辑', '回测', 'strategy'],
  signals: ['信号表现', '战绩', '信号战绩', '信号'],
  valuation: ['估值', '温度计', 'valuation'],
  sim: ['持仓', '模拟盘'],
  data: ['数据健康'],
  plugins: ['插件', 'plugins'],
  settings: ['设置', 'settings'],
}

/** 页面项的分数：名称或别名完全命中 -1（置顶），其余同 matchScore；不命中返回 null。 */
export function pageEntryScore(query: string, page: { path: string; label: string; keywords?: string }): number | null {
  const q = normalizeQuery(query)
  if (q && (normalizeQuery(page.label) === q || (PAGE_ALIASES[page.path] ?? []).some((alias) => normalizeQuery(alias) === q))) return -1
  return matchScore(query, page.label, `${page.path} ${(PAGE_ALIASES[page.path] ?? []).join(' ')} ${page.keywords ?? ''}`)
}

/** 交给命令面板的页面。off：没启用（模块关着、插件没装），打开后页面自己说明怎么启用。 */
export type PalettePage = { path: string; label: string; group: string; keywords?: string; off?: boolean }

/** 页面组：没启用的页面也搜得到，排在同分的已启用页面后面并写明“未启用”；空输入时不列它们。 */
export function palettePageEntries(query: string, pages: readonly PalettePage[]): PaletteEntry[] {
  const listed = normalizeQuery(query) ? [...pages.filter((page) => !page.off), ...pages.filter((page) => page.off)] : pages.filter((page) => !page.off)
  return listed.flatMap((page): PaletteEntry[] => {
    const score = pageEntryScore(query, { path: page.path, label: page.label, keywords: `${page.group} ${page.keywords ?? ''}` })
    if (score === null) return []
    return [{ key: `page:${page.path}`, section: '页面', title: page.label, detail: page.off ? `${page.group} · 未启用` : page.group, effect: { type: 'href', href: pageHref(page.path) }, score }]
  })
}

// ---- v5 W11：被合并页面的去处（方案 5.3、5.4）----

export type PageShortcut = {
  key: string
  /** 落地页面键。 */
  page: string
  /** 判断可用的页面键（缺省同 page）：落地页不进导航（例如高级工具）时，用同一模块下进导航的页面判断。页面没启用时这一项不出。 */
  gate?: string
  title: string
  detail: string
  query: Readonly<Record<string, string>>
  aliases: readonly string[]
}

/**
 * 原来单独成页、v5 合并进别的页面的功能：在页面组里照样一步找到，直达新位置的标签或工作台（和 navigationModel.MERGED_ROUTES 一一对应）。
 * AI 工作台不在这里：它变成“问 AI”抽屉的全屏，入口是动作“问 AI 全屏”。
 */
export const PAGE_SHORTCUTS: readonly PageShortcut[] = [
  { key: 'calendar', page: 'news', title: '事件日历', detail: '资讯 · 日历', query: { tab: 'calendar' }, aliases: ['日历', '事件日历', 'calendar', '财报日历', '解禁'] },
  { key: 'lab', page: 'strategy-tools', gate: 'library', title: '参数网格', detail: '策略 · 高级工具（原温度计实验室）', query: { tool: 'lab' }, aliases: ['参数网格', '温度计实验室', '实验室', 'lab'] },
  { key: 'combo', page: 'strategy-tools', gate: 'library', title: '母组合', detail: '策略 · 高级工具', query: { tool: 'combo' }, aliases: ['母组合', '多策略母组合', 'combo'] },
  // v6-W7（方案 5.3）：持仓页的两个分段。
  { key: 'follow', page: 'sim', title: '策略跟踪', detail: '持仓 · 绑定的策略与调仓提案', query: { tab: 'follow' }, aliases: ['策略跟踪', '跟随', '提案', '跟踪', '策略跟随'] },
  { key: 'review', page: 'sim', title: '复盘', detail: '持仓 · 净值、归因与交易记录', query: { tab: 'review' }, aliases: ['复盘', '交易记录', '收益归因'] },
  { key: 'history', page: 'valuation', title: '估值历史', detail: '估值与温度计 · 历史', query: { tab: 'history' }, aliases: ['估值与历史', '估值历史', '历史', 'history'] },
  { key: 'otc', page: 'quote', title: '场外基金', detail: 'A股 · 基金分类', query: { cat: 'fund', sub: 'otc' }, aliases: ['场外基金', '场外', 'funds'] },
  { key: 'perp', page: 'crypto', title: '永续与资金费率', detail: '加密行情 · 资金费率卡', query: {}, aliases: ['永续', '资金费率', '永续合约', 'perp'] },
]

/** 页面组的快捷项：只在有输入时出现；名称或别名完全命中 -1（置顶），其余同 matchScore。 */
export function pageShortcutEntries(query: string, pages: ReadonlySet<string>): PaletteEntry[] {
  const q = normalizeQuery(query)
  if (!q) return []
  return PAGE_SHORTCUTS.flatMap((item): PaletteEntry[] => {
    if (!pages.has(item.gate ?? item.page)) return []
    const exact = normalizeQuery(item.title) === q || item.aliases.some((alias) => normalizeQuery(alias) === q)
    const score = exact ? -1 : matchScore(query, item.title, `${item.aliases.join(' ')} ${item.detail}`)
    if (score === null) return []
    return [{ key: `shortcut:${item.key}`, section: '页面', title: item.title, detail: item.detail, effect: { type: 'href', href: pageHref(item.page, { ...item.query }) }, score }]
  })
}

// ---- v6-W7（方案 5.3）：策略名搜索与“用这句话生成策略” ----

/** 策略库里的一条（GET /api/strategies 的 items 里用到的字段）。 */
export type PaletteStrategy = { key: string; name: string; kindLabel?: string; source?: string; summary?: string; hidden?: boolean }

const STRATEGY_SOURCE_LABEL: Record<string, string> = { builtin: '内置', user: '我的', ai: 'AI' }

/** 策略名命中的条目：打开策略编辑页。已隐藏的不出（和策略库默认列表一致）；最多 limit 条。 */
export function strategyEntries(query: string, items: readonly PaletteStrategy[], limit = 6): PaletteEntry[] {
  if (!normalizeQuery(query)) return []
  const out: PaletteEntry[] = []
  for (const item of items) {
    if (item.hidden || !item.key || !item.name) continue
    const score = matchScore(query, item.name, `${item.kindLabel ?? ''} ${item.summary ?? ''} 策略`)
    if (score === null) continue
    const detail = ['策略', item.kindLabel, STRATEGY_SOURCE_LABEL[item.source ?? '']].filter(Boolean).join(' · ')
    out.push({ key: `strategy:${item.key}`, section: '页面', title: item.name, detail, effect: { type: 'href', href: pageHref('strategy-edit', { key: item.key }) }, score })
  }
  return out.sort((a, b) => a.score - b.score).slice(0, limit)
}

const DRAFT_PREFIX = /^策略[\s\u3000:：]+/

/**
 * 输入以“策略 ”开头的一句话（例如“策略 沪深300 站上 120 日均线买入”）：第一条是“用这句话生成策略”，打开一句话建策略页并自动生成。
 * 只有“策略”两个字、后面没有内容时不出（那是在找策略库页）。score -2：排在页面名称完全命中（-1）之前。
 */
export function strategyDraftEntry(query: string, env: ActionEnv): PaletteEntry | null {
  if (!has(env, 'library')) return null
  // 不做 NFKC：原话里的全角标点（“，”）要原样带进草稿页。
  const raw = query.trim()
  const m = raw.match(DRAFT_PREFIX)
  const text = m ? raw.slice(m[0].length).trim().slice(0, 500) : ''
  if (!text) return null
  return {
    key: 'action:strategy-draft', section: '动作', title: `用这句话生成策略：${text}`, detail: '一句话建策略 · 生成规则并回测',
    effect: { type: 'href', href: pageHref('strategy-new', { text }) }, score: -2,
  }
}

// ---- v5 W2：证券的市场过滤（Tab 切换）与试搜芯片（方案 5.4）----

export type PaletteMarket = 'all' | 'cn' | 'us' | 'crypto'

export const PALETTE_MARKET_LABEL: Record<PaletteMarket, string> = { all: '全部', cn: 'A股', us: '美股', crypto: '加密' }

/** 证券类别属于哪个市场：股票、场内 ETF、场外基金、指数算 A 股（看盘页那一套）。 */
export function securityMarket(kind: string): Exclude<PaletteMarket, 'all'> {
  return kind === 'us' ? 'us' : kind === 'crypto' ? 'crypto' : 'cn'
}

/** 同一代码先看持仓、自选，再看当前品种。不同代码之间保持原来的匹配顺序。 */
export function rankPaletteSecurities<T extends { kind: string; code: string; held?: boolean; watched?: boolean }>(
  items: T[], query: string, preferredKind?: string,
): T[] {
  const groups = new Map<string, T[]>()
  for (const item of items) {
    const code = normalizeQuery(item.code)
    const group = groups.get(code)
    if (group) group.push(item)
    else groups.set(code, [item])
  }
  const priority = (s: T) => s.held ? 0 : s.watched ? 1 : 2
  const market = (s: T) => s.kind === preferredKind ? 0 : s.kind === 'ofund' ? 2 : 1
  return [...groups.entries()]
    .sort(([a], [b]) => Number(b === query) - Number(a === query))
    .flatMap(([, group]) => group.sort((a, b) => priority(a) - priority(b) || market(a) - market(b)))
}

/** 可以切换的市场：美股插件可用时有美股，加密模块打开时有加密；只有 A 股时不显示过滤（返回只有“全部”）。 */
export function paletteMarkets(available: { us: boolean; crypto: boolean }): PaletteMarket[] {
  const markets: PaletteMarket[] = ['cn']
  if (available.us) markets.push('us')
  if (available.crypto) markets.push('crypto')
  return markets.length > 1 ? ['all', ...markets] : ['all']
}

/** Tab 往后、Shift+Tab 往前切换市场过滤（循环）；当前值不在可选列表里时回到“全部”。 */
export function nextPaletteMarket(current: PaletteMarket, markets: readonly PaletteMarket[], reverse = false): PaletteMarket {
  if (markets.length <= 1) return 'all'
  const at = markets.indexOf(current)
  if (at < 0) return 'all'
  return markets[(at + (reverse ? markets.length - 1 : 1)) % markets.length]
}

/** 按市场过滤证券（“全部”不过滤）。 */
export function filterByMarket<T extends { kind: string }>(items: readonly T[], market: PaletteMarket): T[] {
  return market === 'all' ? [...items] : items.filter((item) => securityMarket(item.kind) === market)
}

/**
 * 空输入时的“试搜”芯片（方案 5.4：美股、BABA、600519、BTC）：只是填进搜索框的词，不带任何行情数字；
 * 美股插件不可用时不出美股和 BABA，加密模块关闭时不出 BTC。
 */
export function tryChips(available: { us: boolean; crypto: boolean }): string[] {
  return [
    ...(available.us ? ['美股', 'BABA'] : []),
    '600519',
    ...(available.crypto ? ['BTC'] : []),
  ]
}

/** 没关注的加密交易对的结果项（“加入关注并打开”）。score：交易对或基础币正好是输入时 0，其余 1。 */
export function cryptoAddEntry(symbol: string, name = '', score = 1): PaletteEntry {
  return {
    key: `crypto-add:${symbol}`, section: '证券', title: targetLabel({ code: symbol, name }), detail: '加密 · 加入关注并打开',
    effect: { type: 'crypto-add', symbol }, score,
  }
}

/**
 * v5 W11（方案 5.4）：/api/crypto/symbols 的搜索结果里还没关注的交易对 → “加入关注并打开”。
 * 已关注的（接口标了 followed，或已在本地关注列表里）不出：它们在证券组里直接打开。最多 limit 条，保持接口的顺序（按成交额）。
 */
export function cryptoAddEntries(
  query: string,
  items: readonly { symbol: string; base: string; followed?: boolean }[],
  followed: readonly string[],
  nameOf: (symbol: string) => string = () => '',
  limit = 4,
): PaletteEntry[] {
  const q = normalizeQuery(query)
  if (!q) return []
  const seen = new Set(followed)
  const out: PaletteEntry[] = []
  for (const item of items) {
    if (out.length >= limit) break
    if (!item.symbol || item.followed || seen.has(item.symbol)) continue
    seen.add(item.symbol)
    const exact = normalizeQuery(item.symbol) === q || normalizeQuery(item.base) === q
    out.push(cryptoAddEntry(item.symbol, nameOf(item.symbol), exact ? 0 : 1))
  }
  return out
}

// ---- 分组排序 ----

/**
 * 把各组条目排成最终列表：组内按分数；组之间按“组里最好的分数”，同分按 SECTION_ORDER；
 * “问 AI”永远最后一项，输入以“问 AI”开头时放最前。
 */
export function arrangePalette(groups: Partial<Record<PaletteSection, PaletteEntry[]>>, query: string): PaletteEntry[] {
  const { explicit } = askAIQuestion(query)
  const ask = groups['问 AI'] ?? []
  const ranked = SECTION_ORDER.filter((s) => s !== '问 AI')
    .map((section, order) => {
      const items = [...(groups[section] ?? [])].sort((a, b) => a.score - b.score)
      return { items, best: items.length ? items[0].score : Infinity, order }
    })
    .filter((g) => g.items.length > 0)
    .sort((a, b) => a.best - b.best || a.order - b.order)
    .flatMap((g) => g.items)
  return explicit ? [...ask, ...ranked] : [...ranked, ...ask]
}
