// v4 P7：设置项注册表（方案 7.10“顶部一个搜索框，搜索设置项名称和说明”、6.3 ⌘K“设置项”组）。
// 页面上每一行的标题与说明都从这里取（settingText），搜索、⌘K 跳转与体验评审都按同一个键（data-setting-key）定位，避免文案漂移。
// 纯数据 + 纯函数：需能被 node --test 直接导入（只用可擦除的类型语法，不 import 任何 TSX）。
import { MODULE_DEFS } from '../moduleCatalog.ts'
import { SETTINGS_TAB_HINT, SETTINGS_TAB_LABEL, SETTINGS_TABS, settingsTabHash, type SettingsTab } from '../settingsTab.ts'

export type SettingItem = {
  /** 设置项键 = 页面上那一行的 data-setting-key（即时生效的项与 PATCH /api/config 的路径一致）。 */
  key: string
  group: SettingsTab
  title: string
  desc: string
  /** 额外的搜索词（同义词、英文、拼音首字母），不显示。 */
  keywords?: string
  /** 只有满足条件才出现（页面上这一行、设置搜索、⌘K 都不出现）：usMarket = 装了美股插件（方案 U2）。 */
  requires?: 'usMarket'
}

const BASE_ITEMS: SettingItem[] = [
  // ---- 通用 ----
  { key: 'ui.density', group: 'general', title: '界面密度', desc: '紧凑档把表格行高从 42px 收到 32px，适合大屏多看几行。', keywords: '紧凑 舒适 行高 density' },
  { key: 'ui.usStockPalette', group: 'general', title: '美股也用红涨绿跌', desc: '关掉时美股按国际习惯绿涨红跌；A 股始终红涨绿跌，加密货币另有开关。', keywords: '美股 颜色 配色 红绿 涨跌色', requires: 'usMarket' },
  { key: 'ui.theme', group: 'general', title: '主题', desc: '深色、浅色或跟随系统；顶栏的月亮按钮也能切换。', keywords: '深色 浅色 暗色 亮色 跟随系统 dark light theme 夜间' },
  { key: 'ui.cryptoPalette', group: 'general', title: '加密货币也用红涨绿跌', desc: '关掉时加密货币按国际习惯绿涨红跌；A 股始终红涨绿跌。', keywords: '颜色 配色 红绿 涨跌色' },
  { key: 'riskMap.account', group: 'general', title: '账户规模', desc: '风险地图按它算仓位；快捷下单改用模拟盘账户的净值。', keywords: '风险地图 仓位 资金 本金 账户' },
  { key: 'riskMap.accountUsd', group: 'general', title: '美股账户规模', desc: '美股风险地图按它算仓位（美元，1 股起买）；和人民币账户分开，不换汇。', keywords: '美股 风险地图 仓位 资金 本金 账户 美元 USD', requires: 'usMarket' },
  { key: 'riskMap.riskPct', group: 'general', title: '每笔风险', desc: '一笔交易触发止损时最多亏账户的百分之几，默认 1%。', keywords: '风险地图 止损 亏损 仓位 风控 risk' },
  { key: 'riskMap.atrMult', group: 'general', title: '止损距离', desc: '止损价 = 参考入场价减几倍 ATR，默认 1.5 倍。', keywords: '风险地图 止损 ATR 波动' },
  { key: 'riskMap.targets', group: 'general', title: '两个目标', desc: '第一、第二目标 = 入场价加每股风险（R）的几倍，默认 1.5R 与 3R。', keywords: '风险地图 目标 止盈 盈亏比 R' },

  // ---- 通知 ----
  { key: 'notify.signals', group: 'notify', title: '盘后择时信号提醒', desc: '每个交易日收盘同步完成后，出现底部观察区、顶部警戒区、正式买卖信号或估值档切换时推送到机器人。', keywords: '信号 推送 提醒 买卖点' },
  { key: 'notify.daily', group: 'notify', title: '每日收盘简报', desc: '盘后汇总大盘涨跌、市场温度、估值水位、参考仓位和自选表现，推送到机器人。', keywords: '日报 收盘 简报 推送' },
  { key: 'notify.dailyBrief', group: 'notify', title: '每日投研简报', desc: '收盘巡检后保存大盘温度、估值、自选异动和策略信号，并推送到机器人。', keywords: '投研 简报 归档' },
  { key: 'notify.dailyBriefModel', group: 'notify', title: '用 AI 模型整理投研简报', desc: '配置了 AI 模型时，用模型把投研简报整理成更好读的文字；没配置时发规则版。', keywords: 'ai 模型 简报 整理' },
  { key: 'notify.weekly', group: 'notify', title: '每周温度周报', desc: '每周五收盘后汇总一周指数涨跌、温度区间变化与估值水平。', keywords: '周报 每周 周五' },
  { key: 'notify.opsAlerts', group: 'notify', title: '异常与中断告警', desc: '数据同步连续失败或实时采集断流时推送提醒，30 分钟内同类告警只发一次。', keywords: '告警 异常 运维 断流 失败' },
  { key: 'news.notify.thresholds', group: 'notify', title: '资讯弹出阈值', desc: '每类资讯达到什么级别才在右下角弹出；推送到机器人也用同一套阈值。', keywords: '通知阈值 资讯通知 弹窗 弹出 行业 宏观 公告 海外 级别 重要 紧急' },
  { key: 'news.notify.mineBoost', group: 'notify', title: '与我相关的资讯降一级', desc: '提到自选或持仓的资讯，阈值自动降一级（行业“仅紧急”时，与我相关的“重要”资讯也会弹）。', keywords: '自选 持仓 相关' },
  { key: 'news.notify.perMinute', group: 'notify', title: '每分钟最多弹出', desc: '超出的合并成一条“另有 N 条”，避免刷屏。', keywords: '频率 上限 刷屏' },
  { key: 'news.notify.quiet', group: 'notify', title: '免打扰时段', desc: '这段时间内资讯不弹出、也不推送到机器人（北京时间，跨零点也可以）。', keywords: '勿扰 夜间 静音 quiet' },
  { key: 'news.push.enabled', group: 'notify', title: '资讯推送到机器人', desc: '达到弹出阈值的资讯同时推送到机器人，只推标题、来源、时间与链接。', keywords: '推送 机器人 钉钉 飞书 资讯推送' },
  { key: 'notify.channels', group: 'notify', title: '接收推送的机器人', desc: '钉钉、飞书、企业微信、Telegram 等；在这里直接添加、测试和停用。', keywords: '机器人 渠道 webhook 钉钉 飞书 企业微信 telegram 添加机器人' },

  // ---- 数据与同步 ----
  { key: 'sync.schedule', group: 'data', title: '每日自动同步时间', desc: '交易日收盘后几点开始拉取最新行情并计算温度；部分晚间指标没出来时每 30 分钟补拉一次，到截止时间为止。', keywords: '同步 时间 调度 定时 收盘' },
  { key: 'news.sources', group: 'data', title: '资讯源', desc: '打开的来源参与快讯与公告采集，关掉后不再从它拉取。', keywords: '新闻源 资讯源 采集 来源 东方财富 财联社 新浪 华尔街见闻 同花顺 巨潮 金十 okx coindesk' },
  { key: 'backfillStart', group: 'data', title: '历史数据回填起点', desc: '全量回填时从这一天开始拉取历史数据。', keywords: '回填 历史 起点 开始日期' },
  { key: 'maint.prewarmIndices', group: 'data', title: '收盘预热指数与估值雷达', desc: '收盘同步后提前算好指数与估值页的数据，打开页面更快。', keywords: '预热 缓存' },
  { key: 'maint.weeklyFundamentals', group: 'data', title: '周末检查财报与分红', desc: '每周末检查有没有新披露的财报与分红并补齐。', keywords: '财报 分红 周末' },
  { key: 'maint.firstBackfill', group: 'data', title: '盘后自动首次回填', desc: '缺失的财报与海外指数在盘后自动补一次。', keywords: '回填 财报 海外指数' },
  { key: 'maint.fullStocksMode', group: 'data', title: '全市场个股同步', desc: '收盘后延迟 90 秒自动同步全市场日线，或只在手动点击时同步。', keywords: '全市场 个股 日线 手动' },
  { key: 'crypto.primary', group: 'data', title: '加密默认交易所', desc: '“自动”模式与旧版实时主题优先从哪个交易所取价。', keywords: '加密 交易所 okx 币安 binance 主交易所' },
  { key: 'crypto.perp.enabled', group: 'data', title: '加密永续合约行情', desc: '资金费率、持仓量、基差与强平推流，只做行情分析，不下单。', keywords: '永续 合约 资金费率 持仓量 perp' },
  { key: 'crypto.perp.venues', group: 'data', title: '永续数据交易所', desc: '按顺序回退；币安合约接口需要海外出站代理。', keywords: '永续 交易所 okx 币安' },
  { key: 'crypto.perp.symbols', group: 'data', title: '永续监控品种', desc: '逗号分隔，写法如 BTCUSDT。', keywords: '永续 品种 btc eth sol' },

  // ---- 网络 ----
  { key: 'httpProxy', group: 'network', title: '海外出站代理', desc: 'A 股数据始终直连；代理只用于 Telegram 推送、海外资讯与海外插件。', keywords: '代理 proxy 翻墙 测速 海外 http' },
  { key: 'listen', group: 'network', title: '访问地址与端口', desc: '默认 127.0.0.1:8080 只有本机能打开；改了要重启才生效。', keywords: '监听 端口 地址 listen ip' },
  { key: 'allowedHosts', group: 'network', title: '允许的主机名', desc: '经反向代理访问时填写域名或 IP，多个用逗号分隔；改了要重启才生效。', keywords: '域名 主机名 反向代理 host' },

  // ---- AI ----
  { key: 'ai.enabled', group: 'ai', title: '启用 AI 投研', desc: '盘后简报模型版、自然语言建策略、资讯打标与 AI 副驾共用这个模型；关掉后各处显示规则摘要。', keywords: 'ai 模型 开关 副驾 llm' },
  { key: 'ai.provider', group: 'ai', title: 'AI 模型（接口地址与模型 id）', desc: '任意 OpenAI 兼容接口：填接口地址（通常以 /v1 结尾）和模型 id。', keywords: 'openai 兼容 模型 模型名 模型 id base url 接口地址 服务商 llm' },
  { key: 'ai.apiKey', group: 'ai', title: 'AI 密钥（API Key）', desc: '只保存在本机数据库，任何接口都不会回传明文；保存前可以先测试连接。', keywords: 'key 密钥 api key 测试连接' },
  { key: 'ai.advanced', group: 'ai', title: 'AI 高级参数', desc: '超时、温度、最大工具步数、每日对话上限、是否经代理访问。', keywords: '超时 温度 工具步数 上限 代理' },
  { key: 'ai.usage', group: 'ai', title: 'AI 用量与费用', desc: '今天各位置调用了几次、上限多少，本月估算费用。', keywords: '用量 费用 次数 额度 花了多少钱 成本' },
  { key: 'news.llmTags', group: 'ai', title: '资讯 AI 摘要与打标', desc: '用 AI 给新进来的资讯写一句话摘要、判断利好利空并补充板块与情绪标签；没配置模型时显示规则摘要。', keywords: '打标 标签 情绪 资讯 新闻 摘要 自动打标 新闻自动打标 利好 利空 ai' },
  { key: 'ai.mcp', group: 'ai', title: 'MCP 外部客户端接入', desc: '让 Claude Code、Cursor 等客户端调用本机的只读投研工具，也可签发远程只读令牌。', keywords: 'mcp claude cursor antigravity 令牌 token 远程' },

  // ---- 功能模块 ----
  { key: 'modules.preset', group: 'modules', title: '场景预设', desc: '按“只看大盘”“个股研究”“全功能”等场景一次打开或关闭一组模块，可以撤销。', keywords: '预设 场景 一键 模块' },

  // ---- 存储与备份 ----
  { key: 'storage.overview', group: 'storage', title: '本地数据库', desc: '行情库、盘口库、个人配置库各存什么、占多大。', keywords: '存储 空间 数据库 大小 duckdb sqlite' },
  { key: 'storage.backupMeta', group: 'storage', title: '备份个人配置与笔记', desc: '下载个人配置库（自选、策略、组合、笔记与设置），默认不含密钥。', keywords: '备份 导出 下载 配置库' },
  { key: 'storage.compact', group: 'storage', title: '整理空间', desc: '回收三个数据库里删除后留下的空间，不改动任何数据。', keywords: '瘦身 压缩 整理 vacuum 空间' },
  { key: 'storage.snapshot', group: 'storage', title: '行情数据快照', desc: '把日线与估值等历史数据打包成快照，换电脑或重装时几秒恢复。', keywords: 'parquet 快照 迁移 导出 导入 恢复' },
  { key: 'storage.pruneTick', group: 'storage', title: '清理盘口历史', desc: '删除较早的 Polymarket 盘口快照，行情与持仓不受影响。', keywords: '清理 清空 盘口 高频 tick' },
  { key: 'storage.migrationBackups', group: 'storage', title: '清理旧迁移备份', desc: '升级时留下的旧数据库备份，确认新版本正常后可以删掉。', keywords: '迁移 备份 清理' },

  // ---- 账户与安全 ----
  { key: 'security.password', group: 'security', title: '修改登录密码', desc: '至少 8 位；密码加密存储在本机数据库。', keywords: '密码 口令 登录 password' },
  { key: 'workspace.export', group: 'security', title: '导出投研工作区', desc: '把策略、参数集、组合、自选、选股预设、告警和笔记导出成一个 JSON 文件。', keywords: '导出 备份 工作区 json' },
  { key: 'workspace.import', group: 'security', title: '导入投研工作区', desc: '从之前导出的 JSON 文件合并恢复，已有的同一资产会跳过。', keywords: '导入 恢复 合并 工作区 json' },

  // ---- 操作记录 ----
  { key: 'audit.log', group: 'audit', title: '操作记录', desc: '设置修改、数据修复、插件与令牌等关键操作的白话记录，原始内容在“详情”里。', keywords: '审计 日志 记录 audit 历史 谁改了' },
]

/** 每个功能模块一行（键 module.<key>），⌘K 搜“模拟交易”也能直接跳到它的开关。 */
const MODULE_ITEMS: SettingItem[] = MODULE_DEFS.map((def) => ({
  key: `module.${def.key}`,
  group: 'modules',
  title: def.label,
  desc: def.desc,
  keywords: `模块 开关 ${def.badge} ${def.guideLabel}`,
}))

export const SETTING_ITEMS: readonly SettingItem[] = [...BASE_ITEMS, ...MODULE_ITEMS]

const BY_KEY = new Map(SETTING_ITEMS.map((item) => [item.key, item]))

/** 当前可见的设置项：带 requires 的只有条件满足时才出现（例如没装美股插件时不出现美股配色）。 */
export function visibleSettingItems(ctx: { usMarket: boolean }): SettingItem[] {
  return SETTING_ITEMS.filter((item) => item.requires !== 'usMarket' || ctx.usMarket)
}

export function settingItem(key: string): SettingItem | undefined {
  return BY_KEY.get(key)
}

/** 页面行用的标题与说明（键不存在时抛错，单测保证页面用到的键都在表里）。 */
export function settingText(key: string): { title: string; desc: string } {
  const item = BY_KEY.get(key)
  if (!item) throw new Error(`未登记的设置项：${key}`)
  return { title: item.title, desc: item.desc }
}

export function settingsOfGroup(group: SettingsTab): SettingItem[] {
  return SETTING_ITEMS.filter((item) => item.group === group)
}

/** 跳到某个设置项的链接：#/system/settings?tab=<分组>&item=<键>（⌘K 的设置项组也用它）。 */
export function settingHref(key: string): string {
  const item = BY_KEY.get(key)
  if (!item) return settingsTabHash('', 'notify')
  return settingsTabHash('', item.group, key)
}

const norm = (text: string) => text.toLowerCase().replace(/\s+/g, ' ').trim()

/**
 * 搜设置项：按空格拆词，每个词都要命中（标题、说明、分组名、搜索词任一处）。
 * 排序：标题以查询开头 > 标题包含 > 搜索词或分组名包含 > 只有说明包含；同分按注册表顺序。
 */
export function searchSettings(query: string, limit = 12, items: readonly SettingItem[] = SETTING_ITEMS): SettingItem[] {
  const q = norm(query)
  if (!q) return []
  const words = q.split(' ')
  const scored: { item: SettingItem; score: number; order: number }[] = []
  items.forEach((item, order) => {
    const title = norm(item.title)
    const extra = norm(`${item.keywords ?? ''} ${SETTINGS_TAB_LABEL[item.group]} ${item.key}`)
    const desc = norm(item.desc)
    if (!words.every((w) => title.includes(w) || extra.includes(w) || desc.includes(w))) return
    const score = title.startsWith(q) ? 0 : title.includes(q) ? 1 : words.every((w) => title.includes(w)) ? 2 : extra.includes(q) || words.every((w) => title.includes(w) || extra.includes(w)) ? 3 : 4
    scored.push({ item, score, order })
  })
  return scored.sort((a, b) => a.score - b.score || a.order - b.order).slice(0, limit).map((s) => s.item)
}

/** 分组的搜索摘要：分组名 + 一句话说明（左侧导航与 ⌘K 的“设置分组”项）。 */
export function settingsGroups(): { key: SettingsTab; label: string; hint: string }[] {
  return SETTINGS_TABS.map((key) => ({ key, label: SETTINGS_TAB_LABEL[key], hint: SETTINGS_TAB_HINT[key] }))
}
