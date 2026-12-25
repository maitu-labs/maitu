// v4 P7：操作记录白话化（方案 7.10“审计日志改为白话”）。动作 → 中文句子，只说记录里推得出的事；
// 原始动作码与 JSON 只放在“详情”里。纯函数，可被 node --test 直接导入。
import { CATEGORY_LABEL, THRESHOLD_OPTIONS, type NewsCategoryFilter } from '../notifyRules.ts'
import { MODULE_DEFS } from '../moduleCatalog.ts'
import { disabledNewsSources, effectiveNewsSources } from './newsSources.ts'

export type AuditLike = { at: string; actor?: string; action: string; target?: string; detail?: Record<string, unknown> | null }

type Detail = Record<string, unknown>

const str = (v: unknown): string => (typeof v === 'string' ? v : typeof v === 'number' && Number.isFinite(v) ? String(v) : '')
const num = (v: unknown): number | null => (typeof v === 'number' && Number.isFinite(v) ? v : null)
const onOff = (v: unknown, name: string) => `${v === true ? '开启' : v === false ? '关闭' : '修改'}了「${name}」`
const quote = (text: string) => (text ? `「${text}」` : '')

/** 记录时间（北京时间）：12-11 20:44。 */
export function auditTime(at: string): string {
  const d = new Date(at)
  if (Number.isNaN(d.getTime())) return at
  const parts = new Intl.DateTimeFormat('zh-CN', { timeZone: 'Asia/Shanghai', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false }).formatToParts(d)
  const get = (type: string) => parts.find((p) => p.type === type)?.value ?? ''
  return `${get('month')}-${get('day')} ${get('hour')}:${get('minute')}`
}

/** 谁做的：网页操作是“你”，其余是系统、风控、策略或外部客户端。 */
export function auditActor(actor: string | undefined): string {
  switch (actor) {
    case 'web': case '': case undefined: return '你'
    case 'mcp': return '外部 AI 客户端'
    case 'risk': return '模拟盘风控'
    case 'strategy': return '策略自动跟单'
    default: return '系统'
  }
}

/** 筛选项：按动作前缀（后端 action = 前缀 或 前缀.*）。 */
export const AUDIT_FILTERS: readonly { value: string; label: string }[] = [
  { value: '', label: '全部' },
  { value: 'config', label: '设置修改' },
  { value: 'notify', label: '通知与机器人' },
  { value: 'ui', label: '功能模块' },
  { value: 'ai', label: 'AI' },
  { value: 'data', label: '数据修复与维护' },
  { value: 'storage', label: '存储与备份' },
  { value: 'auth', label: '登录与口令' },
  { value: 'plugin', label: '插件' },
  { value: 'mcp', label: 'MCP 令牌与调用' },
  { value: 'sim', label: '模拟盘' },
]

// ---- 即时生效的设置（config.patch 的 patch 原样记录了新值）----

const thresholdText = (v: unknown) => THRESHOLD_OPTIONS.find((o) => o.value === v)?.label ?? str(v)

const CRYPTO_VENUE: Record<string, string> = { okx: 'OKX', binance: '币安', auto: '自动' }

/** 一条 PATCH 的叶子路径与新值 → 一句话（不带主语）。 */
export function patchLeafText(path: string, value: unknown): string {
  const leaf = path.split('.')
  if (path.startsWith('news.notify.thresholds.')) {
    const cat = CATEGORY_LABEL[leaf[3] as NewsCategoryFilter] ?? leaf[3]
    return `把「${cat}」资讯的弹出阈值改为“${thresholdText(value)}”`
  }
  switch (path) {
    case 'news.sources': {
      const list = Array.isArray(value) ? value.map(str) : []
      const off = disabledNewsSources(list)
      return `调整了资讯源：现在打开 ${effectiveNewsSources(list).length} 个${off.length ? `，关闭的有 ${off.join('、')}` : '，全部打开'}`
    }
    case 'news.enabled': return onOff(value, '资讯采集')
    case 'news.llmTags': return onOff(value, '资讯自动打标')
    case 'news.push.enabled': return onOff(value, '资讯推送到机器人')
    case 'news.notify.mineBoost': return onOff(value, '与我相关的资讯降一级')
    case 'news.notify.perMinute': return Number(value) > 0 ? `把每分钟最多弹出改为 ${str(value)} 条` : '把每分钟最多弹出改为不限制'
    case 'news.notify.quietStart': return str(value) ? `把免打扰开始时间改为 ${str(value)}` : '取消了免打扰开始时间'
    case 'news.notify.quietEnd': return str(value) ? `把免打扰结束时间改为 ${str(value)}` : '取消了免打扰结束时间'
    case 'backfillStart': return `把历史数据回填起点改为 ${str(value) || '默认'}`
    case 'crypto.collect': return value === 'on' ? '改为加密模块关着时也在后台采集' : '改为加密后台采集跟随模块开关'
    case 'polymarket.collect': return value === 'on' ? '改为 Polymarket 模块关着时也在后台采集' : '改为 Polymarket 后台采集跟随模块开关'
    case 'crypto.primary': return `把加密默认交易所改为 ${CRYPTO_VENUE[str(value)] ?? str(value)}`
    case 'crypto.perp.enabled': return onOff(value, '加密永续合约行情')
    case 'crypto.perp.venues': return `把永续数据交易所改为 ${Array.isArray(value) && value.length ? value.map((v) => CRYPTO_VENUE[str(v)] ?? str(v)).join('、') : '（无）'}`
    case 'crypto.perp.symbols': return `把永续监控品种改为 ${Array.isArray(value) && value.length ? value.map(str).join('、') : '（无）'}`
    case 'polymarket.source': return str(value) ? '启用了 Polymarket 预测市场数据' : '停用了 Polymarket 预测市场数据'
  }
  if (path.startsWith('news.retention.')) return '调整了资讯保留天数'
  if (path.startsWith('crypto.')) return '调整了加密行情设置'
  if (path.startsWith('polymarket.')) return '调整了预测市场设置'
  return '修改了 1 项设置'
}

/** 把 Merge Patch 展开成叶子路径与值（对象递归，数组与标量是叶子）。 */
export function patchLeaves(patch: unknown, prefix = ''): [string, unknown][] {
  if (patch === null || typeof patch !== 'object' || Array.isArray(patch)) return prefix ? [[prefix, patch]] : []
  return Object.entries(patch as Detail).flatMap(([key, value]) => patchLeaves(value, prefix ? `${prefix}.${key}` : key))
}

function configPatchText(d: Detail): string {
  const leaves = patchLeaves(d.patch)
  // 免打扰起止一起改时合成一句。
  const start = leaves.find(([p]) => p === 'news.notify.quietStart')
  const end = leaves.find(([p]) => p === 'news.notify.quietEnd')
  const parts: string[] = []
  if (start && end) parts.push(str(start[1]) && str(end[1]) ? `把免打扰时段改为 ${str(start[1])}–${str(end[1])}` : '取消了免打扰时段')
  for (const [path, value] of leaves) {
    if (start && end && (path === 'news.notify.quietStart' || path === 'news.notify.quietEnd')) continue
    parts.push(patchLeafText(path, value))
  }
  if (parts.length === 0) return '修改了设置'
  const text = parts.join('；')
  return d.restartRequired === true ? `${text}（需要重启后生效）` : text
}

// ---- 推送与自动消息（POST /api/notify/settings 的 changes）----

const NOTIFY_NAME: Record<string, string> = {
  signals: '盘后择时信号提醒', daily: '每日收盘简报', dailyBrief: '每日投研简报', dailyBriefModel: '用 AI 模型整理投研简报',
  weekly: '每周温度周报', opsAlerts: '异常与中断告警', links: '消息里带链接',
}

function notifySettingsText(d: Detail): string {
  const parts: string[] = []
  for (const [key, value] of Object.entries(d)) {
    if (NOTIFY_NAME[key]) parts.push(onOff(value, NOTIFY_NAME[key]))
  }
  if (str(d.scheduleStart) || str(d.scheduleDeadline)) parts.push(`把每日自动同步时间改为 ${str(d.scheduleStart) || '原时间'} 开始、最晚 ${str(d.scheduleDeadline) || '原时间'}`)
  return parts.join('；') || '修改了推送设置'
}

// ---- 数据维护（POST /api/data/freshness/settings 的 changes，键是设置名）----

const MAINT_NAME: Record<string, string> = {
  'schedule.prewarm_indices': '收盘预热指数与估值雷达',
  'schedule.weekly_fundamentals': '周末检查财报与分红',
  'schedule.first_backfill': '盘后自动首次回填',
}

function freshnessText(d: Detail): string {
  const parts: string[] = []
  for (const [key, value] of Object.entries(d)) {
    if (MAINT_NAME[key]) parts.push(onOff(value, MAINT_NAME[key]))
    else if (key === 'schedule.full_stocks_mode') parts.push(`把全市场个股同步改为“${value === 'manual' ? '仅手动' : '盘后自动'}”`)
  }
  return parts.join('；') || '修改了数据维护设置'
}

// ---- 数据健康“修复”按钮（动作码 → 按钮上的字）----

const FIX_LABEL: Record<string, string> = {
  'sync.cn-indices': '补齐指数', 'sync.global-indices': '补齐指数', 'sync.core': '重新拉取', 'sync.breadth': '重算市场广度',
  'sync.fundamentals': '同步财报', 'sync.valuation': '补齐估值与财报', 'sync.boards': '重新同步板块', 'news.fetch': '立即拉取资讯',
  'sync.crypto': '同步加密行情', 'sync.stocks': '补齐全市场日线', crosscheck: '重新核对', gapfill: '补齐缺失交易日', 'sync.names': '重新拉取名称',
  'sync.ohlc': '补齐开高低', 'repair.multipliers': '核对并修复除权乘数', 'repair.index-offdays': '清理非交易日行', 'sync.us-earnings': '重新取美股财报日',
}

// ---- v5 W10：插件记录里的 target 是插件 id（market_source/us-market），换成中文名 ----

const PLUGIN_NAME: Record<string, string> = { 'us-market': '美股行情', 'ths-finance': '同花顺金融数据' }

/** 插件 id → 显示名：认得的写中文名，其余写 “/” 后面那段（不带类别前缀）。 */
export function pluginLabel(target: string): string {
  const name = target.slice(target.lastIndexOf('/') + 1)
  return PLUGIN_NAME[name] ?? name
}

const version = (v: unknown) => (str(v) ? ` v${str(v).replace(/^v/, '')}` : '')

function pluginText(action: string, target: string, d: Detail): string {
  const name = quote(pluginLabel(target))
  const failed = str(d.error) !== ''
  switch (action) {
    case 'plugin.install': return failed ? `安装插件${name}没有成功` : `安装了插件${name}${version(d.requestedVersion)}`
    case 'plugin.upgrade': return failed ? `升级插件${name}没有成功，仍是${version(d.previous) || '原版本'}` : `升级了插件${name}${str(d.previous) ? `（原来是${version(d.previous)}）` : ''}`
    case 'plugin.rollback': return `把插件${name}从${version(d.from) || '新版本'}切回了${version(d.to) || '上一个版本'}`
    case 'plugin.rollback.failed': return `回滚插件${name}没有成功`
    case 'plugin.uninstall': return `卸载了插件${name}`
    case 'plugin.config': return `${d.enabled === false ? '停用' : d.enabled === true ? '启用' : '修改'}了插件${name}`
  }
  return `操作了插件${name}`
}

// 登录失败汇总（后端攒一段时间写一条）：“记录到 37 次登录口令错误，来自 6 个地址，另拦下 12 次；期间已放慢登录”。
function loginFailedText(d: Detail): string {
  const count = (v: unknown) => num(v) ?? 0
  const parts = [
    count(d.failures) ? `${count(d.failures)} 次登录口令错误` : '',
    count(d.reauthFailures) ? `${count(d.reauthFailures)} 次操作确认口令错误` : '',
  ].filter(Boolean)
  const stopped = count(d.blocked) + count(d.busy)
  const head = parts.length ? `记录到 ${parts.join('、')}` : `拦下了 ${stopped} 次登录尝试`
  const from = count(d.sources) ? `，来自 ${count(d.sources)} 个地址` : ''
  return `${head}${from}${parts.length && stopped ? `，另拦下 ${stopped} 次` : ''}${d.slowed === true ? '；失败异常多，已放慢登录' : ''}`
}

function modulesText(d: Detail): string {
  const modules = d.modules && typeof d.modules === 'object' ? (d.modules as Detail) : {}
  const name = (key: string) => MODULE_DEFS.find((m) => m.key === key)?.label ?? '一个模块'
  const on = Object.entries(modules).filter(([, v]) => v === true).map(([k]) => name(k))
  const off = Object.entries(modules).filter(([, v]) => v === false).map(([k]) => name(k))
  if (on.length + off.length === 1) return on.length ? `打开了功能模块「${on[0]}」` : `关闭了功能模块「${off[0]}」`
  const parts = [on.length ? `打开 ${on.join('、')}` : '', off.length ? `关闭 ${off.join('、')}` : ''].filter(Boolean)
  return parts.length ? `调整了功能模块：${parts.join('，')}` : '调整了功能模块'
}

const bytesText = (n: number | null) => (n == null ? '' : n >= 1024 ** 3 ? `${(n / 1024 ** 3).toFixed(2)} GB` : n >= 1024 ** 2 ? `${(n / 1024 ** 2).toFixed(1)} MB` : `${Math.round(n / 1024)} KB`)

/** 一条记录 → 不带主语的句子（“把「行业」资讯的弹出阈值改为“≥重要””）。认不出的动作也给中文，原始动作码只进详情。 */
export function auditPhrase(entry: AuditLike): string {
  const d: Detail = entry.detail && typeof entry.detail === 'object' ? entry.detail : {}
  const target = str(entry.target)
  switch (entry.action) {
    case 'config.patch': return configPatchText(d)
    case 'config.save': return `保存了网络与基础设置${d.restartRequired === true ? '（需要重启后生效）' : ''}`
    case 'config.reset': return '把系统配置恢复成了默认值'
    case 'notify.settings': return notifySettingsText(d)
    case 'notify.channel': return `保存了推送机器人${quote(str(d.name))}${d.enabled === false ? '（已停用）' : ''}`
    case 'notify.channel.delete': return '删除了一个推送机器人'
    case 'ui.modules': return modulesText(d)
    case 'data.health.fix': return `在数据健康点了「${FIX_LABEL[str(d.action)] ?? '修复'}」`
    case 'data.freshness.settings': return freshnessText(d)
    case 'ai.config': return `保存了 AI 模型设置${d.enabled === false ? '（AI 已关闭）' : str(d.model) ? `（模型 ${str(d.model)}）` : ''}${d.apiKeyChanged === true ? '，更换了密钥' : ''}`
    case 'ai.test': return `测试了 AI 连接：${d.ok === true ? `成功${num(d.latencyMs) != null ? `，用时 ${num(d.latencyMs)} 毫秒` : ''}` : '没有连通'}`
    case 'ai.insight.regenerate': return '让 AI 重新生成了一条解读'
    case 'ai.insight.limits': return '调整了 AI 各位置的每日次数上限'
    case 'riskmap.settings': return '调整了风险地图参数（账户规模、每笔风险、止损与目标倍数）'
    case 'auth.setup': return '首次设置了登录口令'
    case 'auth.password': return '修改了登录口令'
    case 'auth.logout_all': return '让所有设备退出了登录'
    case 'auth.login_failed': return loginFailedText(d)
    case 'storage.compact': return typeof d.error === 'string' ? `整理数据库空间没有完成：${d.error}` : `整理了数据库空间${num(d.savedBytes) ? `，释放 ${bytesText(num(d.savedBytes))}` : ''}`
    case 'storage.prune_tick': return num(d.keepDays) === 0 ? '清空了盘口历史库' : `清理了 ${num(d.keepDays) ?? ''} 天前的盘口历史${num(d.deleted) != null ? `（${num(d.deleted)} 条）` : ''}`
    case 'storage.backup_meta': return `下载了个人配置备份（${d.includeSecrets === true ? '含密钥' : '不含密钥'}）`
    case 'storage.cleanup_backups': return `清理了旧迁移备份${num(d.bytes) ? `，释放 ${bytesText(num(d.bytes))}` : ''}`
    case 'storage.export_parquet': return `导出了行情数据快照${quote(target)}`
    case 'storage.import_parquet': return `从快照${quote(target)}导入了行情数据`
    case 'storage.delete_snapshot': return `删除了快照${quote(target)}`
    case 'workspace.import': return '合并导入了投研工作区'
    case 'plugin.install': case 'plugin.upgrade': case 'plugin.rollback': case 'plugin.rollback.failed': case 'plugin.uninstall': case 'plugin.config':
      return pluginText(entry.action, target, d)
    case 'plugin.source.add': return `添加了插件源${quote(str(d.name) || target)}`
    case 'plugin.source.remove': return '移除了一个插件源'
    case 'metric.route': return '切换了一项指标的数据来源'
    case 'events.sync': return `同步了事件日历${num(d.inserted) != null ? `，新增 ${num(d.inserted)} 条` : ''}`
    case 'params.save': return `保存了温度计参数${quote(str(d.name))}`
    case 'params.delete': return '删除了一套温度计参数'
    case 'params.migrate': return '升级了温度计参数格式'
    case 'sim.order': return `在模拟盘提交了 ${num(d.count) ?? ''} 笔委托`
    case 'sim.risk.update': return '调整了模拟盘风控额度'
    case 'sim.risk.reject': return '拒绝了一笔超出额度的模拟委托'
    case 'sim.halt.on': return '暂停了模拟盘交易'
    case 'sim.halt.off': return '恢复了模拟盘交易'
    case 'sim.follow.config': return '调整了模拟盘跟单方式'
    case 'sim.follow.approve': return '批准了一批跟单委托'
    case 'sim.follow.dismiss': return '忽略了一批跟单建议'
    case 'sim.follow.submit': return '提交了一批跟单委托'
    case 'sim.follow.reject': return '拒绝了一批跟单委托'
    case 'pm.order': case 'pm.auto_order': return '在 Polymarket 模拟盘下了一笔单'
    case 'pm.execution_paused': return `暂停了 Polymarket 模拟账户 ${target} 的策略执行，${str(d.reason)}`
    case 'pm.halt': return d.on === false ? '恢复了 Polymarket 模拟交易' : '暂停了 Polymarket 模拟交易'
    case 'pm.exec': return '调整了 Polymarket 自动执行设置'
    case 'pm.account.params': return '调整了 Polymarket 模拟账户参数'
    case 'pm.account.delete': return '删除了一个 Polymarket 模拟账户'
    case 'pm.proposal.approve': return '批准了一条 Polymarket 套利提案'
    case 'pm.proposal.reject': return '拒绝了一条 Polymarket 套利提案'
    case 'mcp.token.issue': return `签发了远程只读令牌${quote(target)}`
    case 'mcp.token.revoke': return `吊销了远程只读令牌${quote(target)}`
    case 'mcp.call': return '调用了一次只读投研工具'
    case 'job.cancel': return '取消了一个后台任务'
    case 'init.start': return '开始了首次初始化'
    case 'init.pause': return '暂停了首次初始化'
    case 'init.resume': return '继续了首次初始化'
    case 'custom_strategy.save': return `保存了自定义策略${quote(str(d.name))}`
    case 'custom_strategy.delete': return '删除了一个自定义策略'
    case 'custom_strategy.watch': return `${d.enabled === false ? '停止' : '开始'}跟踪一个自定义策略的信号`
    case 'multifactor.save': return `保存了多因子方案${quote(str(d.name))}`
    case 'multifactor.delete': return '删除了一个多因子方案'
    case 'composite_alert.create': return '新建了一条组合告警'
    case 'composite_alert.update': return '修改了一条组合告警'
    case 'composite_alert.delete': return '删除了一条组合告警'
  }
  const prefix = entry.action.split('.')[0]
  if (prefix === 'pm') return '在 Polymarket 模拟盘做了一次操作'
  if (prefix === 'plugin') return pluginText(entry.action, target, d)
  if (prefix === 'init') return '调整了首次初始化'
  const area = AUDIT_FILTERS.find((f) => f.value === prefix)?.label
  return area ? `做了一次“${area}”相关的操作` : '做了一次系统操作'
}

/** 完整一句：“你在数据健康点了「补齐指数」”。 */
export function auditSentence(entry: AuditLike): string {
  return `${auditActor(entry.actor)}${auditPhrase(entry)}`
}

// ---- v5 W10（方案 6.8）：同类连续操作合并成一条 ----

export type AuditGroupRow<T extends AuditLike> = {
  /** 最新的一条（列表按时间倒序，取第一条）。 */
  entry: T
  /** 合并进来的全部记录（含 entry），按原顺序。 */
  items: T[]
  count: number
  /** 最早一条的时间（合并多条时显示“HH:mm 起”）。 */
  firstAt: string
}

/**
 * 把相邻、同一人、同一句话的记录合并（例如 20 分钟里装了 6 次同一个插件）。只合并相邻的，
 * 中间夹了别的操作就另起一条；相邻两条相隔超过 windowMs（默认 30 分钟）也另起一条。
 */
export function groupAudits<T extends AuditLike>(items: readonly T[], windowMs = 30 * 60 * 1000): AuditGroupRow<T>[] {
  const out: AuditGroupRow<T>[] = []
  let lastKey = ''
  let lastAt = NaN
  for (const item of items) {
    const key = `${auditActor(item.actor)}|${auditPhrase(item)}`
    const at = new Date(item.at).getTime()
    const prev = out[out.length - 1]
    if (prev && key === lastKey && Number.isFinite(at) && Number.isFinite(lastAt) && Math.abs(lastAt - at) <= windowMs) {
      prev.items.push(item)
      prev.count++
      prev.firstAt = item.at
    } else {
      out.push({ entry: item, items: [item], count: 1, firstAt: item.at })
    }
    lastKey = key
    lastAt = at
  }
  return out
}
