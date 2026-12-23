// 就地帮助注册表（v4 方案第 9 节②）：键与页面上的 data-ux-block 一致，一份内容同时给
// 面板标题的 ⓘ（ui/HelpTip）、页面标题旁的“这页怎么用”（ui/PageHelp）、? 打开的帮助中心（onboarding/HelpCenter）、
// ⌘K 搜索（P13）和 AI 的“页面说明”用。条目按页面拆在 help/<页面>.ts，各页面包只改自己页面的文件。
// 帮助注册表覆盖率由 help/registry.test.mjs 兜底：代码里每个 data-ux-block 都必须有条目。
// 注意：本文件需能被 node --test 直接导入（只用可擦除的类型语法，运行时导入写 .ts 扩展名）。
import type { GlossaryKey } from '../glossary'
import { SHELL_HELP } from './shell.ts'
import { TODAY_HELP, TODAY_PAGES } from './today.ts'
import { WATCH_HELP, WATCH_PAGES } from './watch.ts'
import { NEWS_HELP, NEWS_PAGES } from './news.ts'
import { SCREENER_HELP, SCREENER_PAGES } from './screener.ts'
import { STRATEGY_HELP, STRATEGY_PAGES } from './strategy.ts'
import { PORTFOLIO_HELP, PORTFOLIO_PAGES } from './portfolio.ts'
import { RESEARCH_HELP, RESEARCH_PAGES } from './research.ts'
import { SYSTEM_HELP, SYSTEM_PAGES } from './system.ts'
import { CLOUD_HELP, CLOUD_PAGES } from './cloud.ts' // v4 P6
import { MARKETS_HELP, MARKETS_PAGES } from './markets.ts' // v4 P15
import { UI_HELP } from './ui.ts' // v5 W1：共享组件自带的区块（DataBanner）
import { US_HELP, US_PAGES } from './us.ts' // v5 W1 预先注册，W4 填写美股页的条目

import type { HelpAim } from './aims'
export type { HelpAim } from './aims'
export { AIM_LABEL } from './aims.ts'

export type HelpEntry = {
  /** 面板名（与页面上的标题一致）。 */
  title: string
  /** 这块是什么：一两句白话。 */
  what: string
  /** 四问之一。 */
  aim: HelpAim
  /** 怎么帮你买卖：具体到“看到什么 → 该怎么想”。 */
  helps: string
  /** 数据从哪来、多久更新一次。 */
  source: string
  /** 表现在哪看：没有信号或建议的区块写“不涉及”的理由；有页面时给 trackPage（页面键，经 pageHref 生成链接）。 */
  track: string
  trackPage?: string
  /** 相关术语（glossary 键）。 */
  terms?: GlossaryKey[]
}

export type Shortcut = { keys: string[]; desc: string }

export type PageHelpEntry = {
  title: string
  /** 这一页用来做什么（一句话）。 */
  summary: string
  /** 怎么用：3–5 步，按一次典型使用的顺序。 */
  steps: string[]
  /** 本页主要区块（HELP 键），帮助面板按这个顺序列出“每块是什么”。 */
  blocks: string[]
  /** 本页专属快捷键（? 面板显示在“这一页”下）。 */
  shortcuts?: Shortcut[]
}

/** 每个页面文件导出的分组，便于覆盖率测试检查键是否重复。 */
export const HELP_GROUPS: Record<string, Record<string, HelpEntry>> = {
  shell: SHELL_HELP,
  today: TODAY_HELP,
  watch: WATCH_HELP,
  news: NEWS_HELP,
  screener: SCREENER_HELP,
  strategy: STRATEGY_HELP,
  portfolio: PORTFOLIO_HELP,
  research: RESEARCH_HELP,
  system: SYSTEM_HELP,
  cloud: CLOUD_HELP,
  markets: MARKETS_HELP,
  ui: UI_HELP,
  us: US_HELP,
}

export const HELP: Record<string, HelpEntry> = Object.assign({}, ...Object.values(HELP_GROUPS))

/** 页面键（navigationModel 的 PAGE_META.path）→ “这页怎么用”。 */
export const PAGE_HELP: Record<string, PageHelpEntry> = {
  ...TODAY_PAGES, ...WATCH_PAGES, ...NEWS_PAGES, ...SCREENER_PAGES, ...STRATEGY_PAGES, ...PORTFOLIO_PAGES, ...RESEARCH_PAGES, ...SYSTEM_PAGES, ...CLOUD_PAGES, ...MARKETS_PAGES,
  ...US_PAGES,
}

/** 任何页面都能用的快捷键（? 面板第一组）。 */
export const GLOBAL_SHORTCUTS: Shortcut[] = [
  { keys: ['Ctrl', 'K'], desc: '打开命令面板：跳到任意页面（Mac 用 ⌘K）' },
  { keys: ['直接输入'], desc: '在页面空白处直接敲代码、拼音或名称，打开搜索并带上已输入的字' },
  { keys: ['?'], desc: '打开这张快捷键与帮助面板' },
  { keys: ['Esc'], desc: '关闭弹窗、浮层与面板' },
  { keys: ['Tab'], desc: '在按钮、开关和输入框之间移动；Enter 或空格触发' },
]

export function helpFor(key: string | null | undefined): HelpEntry | undefined {
  return key ? HELP[key] : undefined
}

export function pageHelpFor(path: string | null | undefined): PageHelpEntry | undefined {
  return path ? PAGE_HELP[path] : undefined
}

/** 按关键字搜帮助条目（标题、说明、怎么帮你），给 ⌘K 与帮助面板搜索用；空关键字返回空。 */
export function searchHelp(query: string, limit = 20): { key: string; entry: HelpEntry }[] {
  const q = query.trim().toLowerCase()
  if (!q) return []
  const hits: { key: string; entry: HelpEntry; score: number }[] = []
  for (const [key, entry] of Object.entries(HELP)) {
    const score = entry.title.toLowerCase().includes(q) ? 0 : (entry.what + entry.helps).toLowerCase().includes(q) ? 1 : -1
    if (score >= 0) hits.push({ key, entry, score })
  }
  return hits.sort((a, b) => a.score - b.score).slice(0, limit).map(({ key, entry }) => ({ key, entry }))
}

// ---- v6-W3：信号表现与策略路由壳占位页（help/signals.ts）。键不与其他分组重复；signals 页的“这页怎么用”以这里为准 ----
import { SIGNALS_HELP, SIGNALS_PAGES } from './signals.ts'
HELP_GROUPS.signals = SIGNALS_HELP
Object.assign(HELP, SIGNALS_HELP)
Object.assign(PAGE_HELP, SIGNALS_PAGES)

// ---- v6-W1b：持仓页“策略跟踪”分段（SimFollow.tsx）与“上模拟盘跟踪”对话框（ui/BindStrategyDialog.tsx）----
const SIM_TRACKING_SOURCE = '模拟盘委托与持仓、各策略最近一个收盘的目标；每个交易日收盘同步后评估一次（约 15:30）。'
HELP_GROUPS.simTracking = {
  'strategy-bindings': {
    title: '策略跟踪',
    what: '这个模拟账户跟踪的策略，每条一行：资金上限、方式、最近一次收盘的目标仓位、名下市值、下次评估时间和上线以来的表现；下面是提案历史。',
    aim: 'time',
    helps: '每条策略只动自己范围内、归它名下的持仓，目标市值 = 总资产 × 资金上限 × 目标仓位；“立即试算”周末也能看会怎么调，只预览不下单。',
    source: SIM_TRACKING_SOURCE,
    track: '每条策略的上线记录在信号表现页“我的策略”一组。',
    trackPage: 'signals',
    terms: ['liveTrack', 'riskQuota'],
  },
  'bind-strategy': {
    title: '上模拟盘跟踪',
    what: '把一条策略绑到模拟账户：选资金上限（默认 30%）和方式——只记录、提案审批或自动模拟。',
    aim: 'risk',
    helps: 'AI 生成的策略、体检未通过或还没体检的策略不能选“自动模拟”，原因写在选项旁；没把握时先用“只记录”或“提案审批”攒上线记录。',
    source: SIM_TRACKING_SOURCE,
    track: '绑上以后在信号表现页“我的策略”一组看上线记录。',
    trackPage: 'signals',
    terms: ['liveTrack'],
  },
}
Object.assign(HELP, HELP_GROUPS.simTracking)

// ---- v6-W4b：一句话建策略页（help/draft.ts）。#/strategy/new 的“这页怎么用”以这里为准（signals.ts 里的占位已删） ----
import { DRAFT_HELP, DRAFT_PAGES } from './draft.ts'
HELP_GROUPS.draft = DRAFT_HELP
Object.assign(HELP, DRAFT_HELP)
Object.assign(PAGE_HELP, DRAFT_PAGES)

// ---- v8-G2：美股、加密共用的“概况”标签（help/overview.ts） ----
import { OVERVIEW_HELP } from './overview.ts'
HELP_GROUPS.overview = OVERVIEW_HELP
Object.assign(HELP, OVERVIEW_HELP)

// ---- v8-G3a：美股财报日（报价头标签与风险地图上面那一行提示，见 pages/us/USEarningsBadge.tsx） ----
HELP_GROUPS.usEarnings = {
  'us-earnings-risk': {
    title: '财报日提示',
    what: '这只美股 7 天内有财报时，风险地图上面多一行：财报在几天后、美东哪天盘前还是盘后、日期是不是预估。',
    aim: 'risk',
    helps: '财报公布后常常跳空，可能直接越过止损价，止损不保证按止损价成交。持有的话，财报前想好要不要先减一部分。这行只是提示，不改止损和股数的算法。',
    source: '美股插件从 Yahoo 取的财报日，每天北京时间 17:00–20:00 同步一次自选美股；日期是美东日期，取不到时报价头写原因和上次取到的日期。',
    track: '只是日历信息，不是买卖信号，不进信号表现。',
  },
}
Object.assign(HELP, HELP_GROUPS.usEarnings)

// ---- v8-G3b：美股“财务”“资讯”页签与插件页的升级提示（help/usResearch.ts） ----
import { US_RESEARCH_HELP } from './usResearch.ts'
HELP_GROUPS.usResearch = US_RESEARCH_HELP
Object.assign(HELP, US_RESEARCH_HELP)
