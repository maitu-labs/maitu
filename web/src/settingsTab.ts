// WP-5 U1：设置页分组与 hash（#/system/settings?tab=…，旧 #/settings?tab=… 仍可用）的双向映射，纯函数供 node --test 直接导入。
// v4 P7（方案 7.10）：九个分组，v11 P5 起常用 4 组在前、其余收进“更多”；V16 的四组旧名与更早的 tab 名都作为别名保留，书签与站内旧链接照常可用。
// ?item=<设置项键> 打开分组后滚动到那一行并高亮（设置搜索与 ⌘K 的设置项都用它，见 settings/settingsIndex.ts）。
import { pageHref, resolveHash } from './navigationModel.ts'

export type SettingsTab = 'general' | 'notify' | 'data' | 'network' | 'ai' | 'modules' | 'storage' | 'security' | 'audit'

// 常用 4 组。通知放第一个：它也是打开设置时的默认分组（最常改）。
export const SETTINGS_COMMON_TABS: readonly SettingsTab[] = ['notify', 'data', 'ai', 'modules']

/** 收进“更多”的分组；从别的页面、⌘K 或设置搜索跳到这里时“更多”自动展开。 */
export const SETTINGS_MORE_TABS: readonly SettingsTab[] = ['general', 'network', 'storage', 'security', 'audit']

export const SETTINGS_TABS: readonly SettingsTab[] = [...SETTINGS_COMMON_TABS, ...SETTINGS_MORE_TABS]

export function isMoreSettingsTab(tab: SettingsTab): boolean {
  return SETTINGS_MORE_TABS.includes(tab)
}

/** 打开设置页、没有 ?tab= 时显示的分组：最常改的“通知”（资讯阈值、推送开关），从顶栏进来少点一次。 */
export const DEFAULT_SETTINGS_TAB: SettingsTab = 'notify'

export const SETTINGS_TAB_LABEL: Record<SettingsTab, string> = {
  general: '通用',
  notify: '通知',
  data: '数据与同步',
  network: '网络',
  ai: 'AI',
  modules: '功能模块',
  storage: '存储与备份',
  security: '账户与安全',
  audit: '操作记录',
}

/** 每组一句话：这一组管什么（左侧导航的悬停说明与分组标题下的灰字）。 */
export const SETTINGS_TAB_HINT: Record<SettingsTab, string> = {
  general: '界面密度、主题和加密货币的涨跌配色（只保存在这个浏览器），以及风险地图的账户规模与每笔风险。',
  notify: '收盘后推给你的消息、哪些资讯弹出来、免打扰，以及接收推送的机器人。',
  data: '每天几点自动同步、从哪些来源采集资讯、历史数据从哪天开始回填，以及加密行情来源。',
  network: '海外出站代理、访问地址与端口、允许的主机名。改错会打不开页面，所以要点“保存”。',
  ai: 'AI 模型、密钥与连接测试，今天用了多少次、本月大概花了多少钱，以及外部客户端接入。',
  modules: '用不上的功能可以关掉，顶部导航和首页卡片随之隐藏，数据不会丢。',
  storage: '三个本地数据库各存什么、占多大，备份、导出快照和清理。',
  security: '修改登录口令，导入或导出投研工作区（自选、策略、组合、笔记）。',
  audit: '谁在什么时候改了什么：设置修改、数据修复、插件与令牌等关键操作。',
}

/**
 * 旧 tab 名 → 新分组。V16 的“账户”最上面是功能模块开关（研究页“管理功能模块”等站内链接指向它），所以 account → modules；
 * 更早的“网络代理、密码与存储”（system）→ 网络；“data”（数据与网络）仍是数据与同步（加密永续设置在这一组）。
 */
export const LEGACY_SETTINGS_TABS: Record<string, SettingsTab> = {
  account: 'modules',
  system: 'network',
  password: 'security',
  workspace: 'security',
  ui: 'general',
  crypto: 'data',
}

export const AI_MODEL_SETTINGS_HREF = '#/system/settings?tab=ai'
/** 功能模块开关。 */
export const MODULE_SETTINGS_HREF = '#/system/settings?tab=modules'

export function isSettingsHash(hash: string): boolean {
  return resolveHash(hash).page === 'settings'
}

function settingsParams(hash: string): URLSearchParams {
  return new URLSearchParams(hash.split('?')[1] ?? '')
}

export function parseSettingsTab(hash: string): SettingsTab {
  const tab = settingsParams(hash).get('tab') ?? ''
  if ((SETTINGS_TABS as readonly string[]).includes(tab)) return tab as SettingsTab
  return LEGACY_SETTINGS_TABS[tab] ?? DEFAULT_SETTINGS_TAB
}

/** ?item= 指定的设置项键（没有时返回空串）。 */
export function parseSettingsItem(hash: string): string {
  return (settingsParams(hash).get('item') ?? '').trim()
}

/**
 * 把分组写回设置页 hash，保留其他查询参数；默认分组不写 ?tab=。
 * item 传字符串时写 ?item=（定位到那一行），传 null 时去掉（手动切换分组后不再停在旧的定位上）；不传保持原样。
 */
export function settingsTabHash(hash: string, tab: SettingsTab, item?: string | null): string {
  const params = new URLSearchParams(isSettingsHash(hash) ? resolveHash(hash).query : '')
  if (tab === DEFAULT_SETTINGS_TAB) params.delete('tab')
  else params.set('tab', tab)
  if (item === null || item === '') params.delete('item')
  else if (item !== undefined) params.set('item', item)
  return pageHref('settings', params.toString())
}
