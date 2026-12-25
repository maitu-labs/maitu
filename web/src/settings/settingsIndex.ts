// v4 P7：设置项注册表（方案 7.10“顶部一个搜索框，搜索设置项名称和说明”、6.3 ⌘K“设置项”组）。
// 页面上每一行的标题与说明都从这里取（settingText），搜索、⌘K 跳转与体验评审都按同一个键（data-setting-key）定位，避免文案漂移。
// 纯数据 + 纯函数：需能被 node --test 直接导入（只用可擦除的类型语法，不 import 任何 TSX）。
import { MODULE_DEFS } from '../moduleCatalog.ts'
import { SETTINGS_TAB_LABEL, settingsTabHash, type SettingsTab } from '../settingsTab.ts'

export type SettingItem = {
  /** 设置项键 = 页面上那一行的 data-setting-key（即时生效的项与 PATCH /api/config 的路径一致）。 */
  key: string
  group: SettingsTab
  title: string
  /** 一句说明：一行、不超过 20 个字（v5 D2c，settings.test.mjs 检查）。 */
  desc: string
  /** 超出一句的部分：放进说明后面的 ⓘ（L2），也参与搜索。 */
  more?: string
  /** 额外的搜索词（同义词、英文、拼音首字母），不显示。 */
  keywords?: string
  /** 只有满足条件才出现（页面上这一行、设置搜索、⌘K 都不出现）：usMarket = 装了美股插件（方案 U2）。 */
  requires?: 'usMarket'
}

const BASE_ITEMS: SettingItem[] = [
  // ---- 通用 ----
  { key: 'ui.density', group: 'general', title: '界面密度', desc: '紧凑档行高 42px 收到 32px', more: '适合大屏多看几行；只保存在这个浏览器。', keywords: '紧凑 舒适 行高 density' },
  { key: 'ui.usStockPalette', group: 'general', title: '美股也用红涨绿跌', desc: '关掉时美股绿涨红跌', more: 'A 股始终红涨绿跌，加密货币另有开关；只保存在这个浏览器。', keywords: '美股 颜色 配色 红绿 涨跌色', requires: 'usMarket' },
  { key: 'ui.theme', group: 'general', title: '主题', desc: '深色、浅色或跟随系统', more: '顶栏的主题按钮也能切换；只保存在这个浏览器。', keywords: '深色 浅色 暗色 亮色 跟随系统 dark light theme 夜间' },
  { key: 'ui.cryptoPalette', group: 'general', title: '加密货币也用红涨绿跌', desc: '关掉时加密货币绿涨红跌', more: 'A 股始终红涨绿跌；只保存在这个浏览器。', keywords: '颜色 配色 红绿 涨跌色' },
  { key: 'riskMap.account', group: 'general', title: '账户规模', desc: '风险地图按它算仓位', more: '快捷下单改用模拟盘账户的净值。', keywords: '风险地图 仓位 资金 本金 账户' },
  { key: 'riskMap.accountUsd', group: 'general', title: '美股账户规模', desc: '美股风险地图的仓位基数', more: '美元，1 股起买；和人民币账户分开，不换汇。', keywords: '美股 风险地图 仓位 资金 本金 账户 美元 USD', requires: 'usMarket' },
  { key: 'riskMap.riskPct', group: 'general', title: '每笔风险', desc: '一笔止损最多亏账户的百分比', more: '默认 1%。', keywords: '风险地图 止损 亏损 仓位 风控 risk' },
  { key: 'riskMap.atrMult', group: 'general', title: '止损距离', desc: '止损价 = 入场价减几倍 ATR', more: '默认 1.5 倍。', keywords: '风险地图 止损 ATR 波动' },
  { key: 'riskMap.targets', group: 'general', title: '两个目标', desc: '目标价 = 入场价加几倍 R', more: '第一、第二目标，默认 1.5R 与 3R；R 是每股风险。', keywords: '风险地图 目标 止盈 盈亏比 R' },

  // ---- 通知 ----
  { key: 'notify.signals', group: 'notify', title: '盘后择时信号提醒', desc: '出现择时信号时推送到机器人', more: '每个交易日收盘同步完成后，出现底部观察区、顶部警戒区、正式买卖信号或估值档切换时推送。', keywords: '信号 推送 提醒 买卖点' },
  { key: 'notify.daily', group: 'notify', title: '每日收盘简报', desc: '盘后大盘、温度与自选汇总', more: '汇总大盘涨跌、市场温度、估值水位、参考仓位和自选表现，推送到机器人。', keywords: '日报 收盘 简报 推送' },
  { key: 'notify.dailyBrief', group: 'notify', title: '每日投研简报', desc: '保存并推送每日投研简报', more: '收盘巡检后保存大盘温度、估值、自选异动和策略信号，并推送到机器人。', keywords: '投研 简报 归档' },
  { key: 'notify.dailyBriefModel', group: 'notify', title: '用 AI 模型整理投研简报', desc: '配了模型时用 AI 整理文字', more: '没配置模型时发规则版。', keywords: 'ai 模型 简报 整理' },
  { key: 'notify.weekly', group: 'notify', title: '每周温度周报', desc: '每周五收盘后发一周汇总', more: '一周指数涨跌、温度区间变化与估值水平。', keywords: '周报 每周 周五' },
  { key: 'notify.opsAlerts', group: 'notify', title: '异常与中断告警', desc: '同步失败或断流时提醒', more: '数据同步连续失败或实时采集断流时推送；30 分钟内同类告警只发一次。', keywords: '告警 异常 运维 断流 失败' },
  { key: 'news.notify.thresholds', group: 'notify', title: '资讯弹出阈值', desc: '每类资讯到什么级别才弹出', more: '推送到机器人也用同一套阈值。', keywords: '通知阈值 资讯通知 弹窗 弹出 行业 宏观 公告 海外 级别 重要 紧急' },
  { key: 'news.notify.mineBoost', group: 'notify', title: '与我相关的资讯降一级', desc: '提到自选持仓的阈值降一级', more: '例如行业设为“仅紧急”时，与我相关的“重要”资讯也会弹。', keywords: '自选 持仓 相关' },
  { key: 'news.notify.perMinute', group: 'notify', title: '每分钟最多弹出', desc: '默认不限制，同一事件只弹一次', more: '同一事件有多个来源时只弹一次，只更新“N 个来源”。选了上限时，同一分类 60 秒内最多 1 条，超出的合并成“另有 N 条”。', keywords: '频率 上限 刷屏 不限制 限频' },
  { key: 'news.toastMax', group: 'notify', title: '同时显示条数', desc: '网页里同时弹出几条资讯', more: '1–5 条，默认 3 条（放右上时最多 3 条）。每条各自 3 秒后收起，鼠标停在哪条上哪条暂停；超出时最旧的先收进消息中心。只保存在这个浏览器。', keywords: '同时 多条 堆叠 弹窗 条数 一条一条' },
  { key: 'news.toastPosition', group: 'notify', title: '弹出位置', desc: '资讯弹出放在屏幕哪个角', more: '默认底部居中（不挡顶栏、看盘标签栏、五档、逐笔和快捷下单）。选了哪个角就一直在那个角：先让开现价、五档、逐笔和快捷下单，让不开时在同一角往上（右上往下）挪；实在没有空处才会盖住一部分，每条 3 秒收起、悬停暂停、可关。右上从顶栏下方开始，最多 3 条。只保存在这个浏览器。', keywords: '位置 右上 右下 左下 底部 居中 角落 弹窗' },
  { key: 'news.autoRefresh', group: 'notify', title: '自动刷新新资讯', desc: '新资讯直接并入资讯页列表', more: '新并入的几条会短暂高亮；往下翻看时不插入，只在列表上方浮出条数，回到顶部再并入。关掉后改为“有 N 条新资讯 · 点击刷新”。只保存在这个浏览器。', keywords: '自动刷新 新资讯 列表 点击刷新 实时 自动并入' },
  { key: 'news.systemNotify', group: 'notify', title: '系统通知', desc: '用浏览器的系统通知弹出资讯', more: '和网页内弹出用同一套阈值与免打扰，标题是级别与来源，点一下打开这条资讯。默认只在本站页面都在后台或最小化时弹；开了多个标签页也只弹一次。只保存在这个浏览器。', keywords: '系统通知 桌面通知 浏览器通知 notification 后台 最小化 弹窗' },
  { key: 'news.systemForeground', group: 'notify', title: '前台时也弹系统通知', desc: '页面在前台时也弹系统通知', more: '默认关：页面在前台时只用网页内的一行通知。只保存在这个浏览器。', keywords: '前台 系统通知 桌面通知' },
  { key: 'news.notify.quiet', group: 'notify', title: '免打扰时段', desc: '这段时间不弹也不推送', more: '北京时间，跨零点也可以。', keywords: '勿扰 夜间 静音 quiet' },
  { key: 'news.push.enabled', group: 'notify', title: '资讯推送到机器人', desc: '达到阈值的资讯也推到机器人', more: '只推标题、来源、时间与链接；同一事件只推一次，每个机器人 10 分钟最多 5 条，超出合并成一条摘要。', keywords: '推送 机器人 钉钉 飞书 资讯推送' },
  { key: 'notify.links', group: 'notify', title: '消息里带链接', desc: '点开直接看对应的证券或策略', more: '链接里有本站的访问地址（域名），会写进发到飞书、钉钉、企业微信、Telegram 的消息，平台和群里的人都能看到。没配域名时不带链接。', keywords: '链接 域名 访问地址 隐私' },
  { key: 'notify.log', group: 'notify', title: '最近发送记录', desc: '推送发出没有、为什么没发出', more: '连不上、超时、限流会自动重试，间隔越来越长；告警最多试 10 分钟，资讯和运维告警 30 分钟，简报和策略信号试到每日同步的截止时间（默认 22:00），过了就不再发。地址或签名填错不会重试。', keywords: '推送记录 发送失败 重试 没收到' },
  { key: 'notify.channels', group: 'notify', title: '接收推送的机器人', desc: '钉钉、飞书、企业微信等', more: '也支持 Telegram（走“网络”里的海外出站代理）；在这里添加、测试和停用。', keywords: '机器人 渠道 webhook 钉钉 飞书 企业微信 telegram 添加机器人' },

  // ---- 数据与同步 ----
  { key: 'sync.schedule', group: 'data', title: '每日自动同步时间', desc: '收盘后几点开始拉行情', more: '拉取最新行情并计算温度；部分晚间指标没出来时每 30 分钟补拉一次，到截止时间为止。', keywords: '同步 时间 调度 定时 收盘' },
  { key: 'news.sources', group: 'data', title: '资讯源', desc: '打开的来源参与资讯采集', more: '关掉后不再从它拉取快讯与公告。', keywords: '新闻源 资讯源 采集 来源 东方财富 财联社 新浪 华尔街见闻 同花顺 巨潮 金十 okx coindesk' },
  { key: 'backfillStart', group: 'data', title: '历史数据回填起点', desc: '全量回填从这一天开始', keywords: '回填 历史 起点 开始日期' },
  { key: 'maint.prewarmIndices', group: 'data', title: '收盘预热指数与估值雷达', desc: '收盘后提前算好估值页数据', more: '打开指数与估值页更快。', keywords: '预热 缓存' },
  { key: 'maint.weeklyFundamentals', group: 'data', title: '周末检查财报与分红', desc: '每周末补齐新财报与分红', keywords: '财报 分红 周末' },
  { key: 'maint.firstBackfill', group: 'data', title: '盘后自动首次回填', desc: '盘后自动补一次缺的数据', more: '缺失的财报与海外指数。', keywords: '回填 财报 海外指数' },
  { key: 'maint.fullStocksMode', group: 'data', title: '全市场个股同步', desc: '收盘后自动同步或只手动', more: '自动时收盘后延迟 90 秒同步全市场日线。', keywords: '全市场 个股 日线 手动' },
  { key: 'crypto.primary', group: 'data', title: '加密默认交易所', desc: '“自动”模式优先用哪家', more: '“自动”模式与旧版实时主题优先从哪个交易所取价。', keywords: '加密 交易所 okx 币安 binance 主交易所' },
  { key: 'crypto.collect', group: 'data', title: '关闭加密模块时仍采集', desc: '默认跟随功能模块开关', more: '默认：加密行情模块关着时，后台不请求、不占磁盘，打开模块后自动开始；打开了 Polymarket 模块或设了加密告警时照常采集。打开这一项后，模块关着也一直采集。', keywords: '后台采集 加密 模块 磁盘 流量' },
  { key: 'polymarket.collect', group: 'data', title: '关闭预测模块时仍采集', desc: '默认跟随功能模块开关', more: '默认：Polymarket 模块关着时，后台不采集事件与盘口、不占磁盘，打开模块后自动开始。打开这一项后，模块关着也一直采集。', keywords: '后台采集 polymarket 预测 盘口 模块 磁盘 流量' },
  { key: 'crypto.perp.enabled', group: 'data', title: '加密永续合约行情', desc: '资金费率、持仓量与基差', more: '含强平推流；只做行情分析，不下单。', keywords: '永续 合约 资金费率 持仓量 perp' },
  { key: 'crypto.perp.venues', group: 'data', title: '永续数据交易所', desc: '按顺序回退', more: '币安合约接口在境内通常需要海外出站代理。', keywords: '永续 交易所 okx 币安' },
  { key: 'crypto.perp.symbols', group: 'data', title: '永续监控品种', desc: '逗号分隔，如 BTCUSDT', keywords: '永续 品种 btc eth sol' },

  // ---- 网络 ----
  { key: 'httpProxy', group: 'network', title: '海外出站代理', desc: '用于海外服务和美股部分数据源', more: '用于 Telegram、主程序版本查询、插件下载及已开启代理的资讯、加密行情、预测市场和 AI。美股插件的 Yahoo 和 Nasdaq 请求走代理，同花顺、腾讯和东方财富直连。请更新官方插件后使用。', keywords: '代理 proxy 翻墙 测速 海外 http' },
  { key: 'disableUpdateCheck', group: 'network', title: '主程序新版本提示', desc: '向 GitHub 查询最新正式版', more: '仅在打开系统菜单或点插件页的“检查更新”时查询，结果缓存一天。关闭后不再查询主程序版本，不影响插件更新。', keywords: '版本 检查更新 升级 GitHub' },
  { key: 'listen', group: 'network', title: '访问地址与端口', desc: '默认只有本机能打开', more: '默认 127.0.0.1:8080；改了要重启才生效。', keywords: '监听 端口 地址 listen ip' },
  { key: 'allowedHosts', group: 'network', title: '允许的主机名', desc: '经反向代理访问时填域名', more: '填域名或 IP，多个用逗号分隔；改了要重启才生效。', keywords: '域名 主机名 反向代理 host' },

  // ---- AI ----
  { key: 'ai.enabled', group: 'ai', title: '启用 AI 投研', desc: '各处 AI 共用这个模型', more: '盘后简报模型版、自然语言建策略、资讯打标与 AI 副驾共用；关掉后各处显示规则摘要。', keywords: 'ai 模型 开关 副驾 llm' },
  { key: 'ai.provider', group: 'ai', title: 'AI 模型（接口地址与模型 id）', desc: '任意 OpenAI 兼容接口', more: '填接口地址（通常以 /v1 结尾）和模型 id。', keywords: 'openai 兼容 模型 模型名 模型 id base url 接口地址 服务商 llm' },
  { key: 'ai.apiKey', group: 'ai', title: 'AI 密钥（API Key）', desc: '只存本机，接口不回传明文', more: '保存前可以先测试连接。', keywords: 'key 密钥 api key 测试连接' },
  { key: 'ai.advanced', group: 'ai', title: 'AI 高级参数', desc: '超时、温度、步数与上限', more: '超时、温度、最大工具步数、每日对话上限、是否经代理访问。', keywords: '超时 温度 工具步数 上限 代理' },
  { key: 'ai.thinking', group: 'ai', title: '思考档位', desc: '默认关闭，推理位置可开', more: '关闭 / 低 / 中 / 高 / 跟随服务商默认。只有 AI 副驾、调仓提案排雷、个股诊断、复盘医生、回测收益解释跟随这里；其他位置固定关闭。开思考后，AI 副驾同一会话里后续每一问会按服务商规则带上之前回答的思考内容（最多约 16000 字），输入量和费用会相应增加；换了模型或服务商后，旧模型的思考不再发出。', keywords: '思考 推理 thinking reasoning 深度思考 enable_thinking reasoning_effort 附加参数' },
  { key: 'ai.calls', group: 'ai', title: 'AI 最近调用记录', desc: '最近 10 次调用与失败原因', more: '时间、用途、结果、耗时；失败的 ⓘ 里有 HTTP 状态码、上游错误、重试次数。', keywords: '调用记录 失败原因 测试连接 连不上 报错 日志 重试 限流 超时' },
  { key: 'ai.usage', group: 'ai', title: 'AI 用量与费用', desc: '今天调用次数与本月费用', more: '今天各位置调用了几次、上限多少，本月估算费用。', keywords: '用量 费用 次数 额度 花了多少钱 成本' },
  { key: 'news.llmTags', group: 'ai', title: '资讯 AI 摘要与打标', desc: 'AI 给资讯写摘要并打标', more: '判断利好利空并补充板块与情绪标签；没配置模型时显示规则摘要。', keywords: '打标 标签 情绪 资讯 新闻 摘要 自动打标 新闻自动打标 利好 利空 ai' },
  { key: 'ai.mcp', group: 'ai', title: 'MCP 外部客户端接入', desc: '让外部 AI 客户端只读调用', more: '让 Claude Code、Cursor 等客户端调用本机的只读投研工具，也可签发远程只读令牌。', keywords: 'mcp claude cursor antigravity 令牌 token 远程' },

  // ---- 功能模块 ----
  // v5 W10（方案 6.8）：美股不是功能模块开关，由美股行情插件提供；这一行只说明去哪里开关，带插件页链接。
  { key: 'modules.us', group: 'modules', title: '美股（由插件提供）', desc: '装美股插件后出现', more: '美股看盘由美股行情插件提供，不在这里开关；到插件页安装、启用或停用。', keywords: '美股 us 插件 美股看盘 关掉美股' },
  { key: 'modules.preset', group: 'modules', title: '场景预设', desc: '按场景一次开关一组模块', more: '例如“只看大盘”“个股研究”“全功能”，可以撤销。', keywords: '预设 场景 一键 模块' },

  // ---- 存储与备份 ----
  { key: 'storage.overview', group: 'storage', title: '本地数据库', desc: '三个数据库各存什么、多大', more: '行情库、盘口库、个人配置库各存什么、占多大。', keywords: '存储 空间 数据库 大小 duckdb sqlite' },
  { key: 'storage.backupMeta', group: 'storage', title: '备份个人配置与笔记', desc: '下载个人配置库，默认不含密钥', more: '含自选、策略、组合、笔记与设置，以及 AI 副驾会话（含模型的思考内容）。', keywords: '备份 导出 下载 配置库' },
  { key: 'storage.compact', group: 'storage', title: '整理空间', desc: '回收删除后留下的空间', more: '整理三个数据库，不改动任何数据。普通版的旧库第一次整理会换成更省空间的存法，全市场数据要十几分钟到半小时（看机器忙不忙），期间能看、不能写入新行情；要空出的磁盘大约是现在行情库的两倍，不够时不会开始。', keywords: '瘦身 压缩 整理 vacuum 空间' },
  { key: 'storage.snapshot', group: 'storage', title: '行情数据快照', desc: '打包历史行情，重装时快速恢复', more: '日线与估值等历史数据打包成快照，换电脑或重装时几秒恢复。', keywords: 'parquet 快照 迁移 导出 导入 恢复' },
  { key: 'storage.pruneTick', group: 'storage', title: '清理盘口历史', desc: '删除较早的盘口快照', more: 'Polymarket 盘口历史；行情与持仓不受影响。', keywords: '清理 清空 盘口 高频 tick' },
  { key: 'storage.migrationBackups', group: 'storage', title: '清理旧迁移备份', desc: '升级留下的旧库备份', more: '确认新版本正常后可以删掉。', keywords: '迁移 备份 清理' },

  // ---- 账户与安全 ----
  { key: 'security.password', group: 'security', title: '修改登录口令', desc: '至少 10 位，加密存在本机', more: '只对新设的口令要求，现在用的口令不受影响。改完后其他设备都要重新登录。', keywords: '密码 口令 登录 password' },
  { key: 'security.logoutAll', group: 'security', title: '退出所有设备', desc: '让全部浏览器重新登录', more: '登录成功过的设备会被记住，有人大量试口令时不用排队；退出所有设备或改口令后全部重新计算。', keywords: '退出 登出 设备 会话 注销 logout' },
  { key: 'workspace.export', group: 'security', title: '导出投研工作区', desc: '导出成一个 JSON 文件', more: '含策略、参数集、组合、自选、选股预设、告警和笔记。', keywords: '导出 备份 工作区 json' },
  { key: 'workspace.import', group: 'security', title: '导入投研工作区', desc: '从导出的文件合并恢复', more: '已有的同一资产会跳过。', keywords: '导入 恢复 合并 工作区 json' },

  // ---- 操作记录 ----
  { key: 'audit.log', group: 'audit', title: '操作记录', desc: '关键操作的白话记录', more: '设置修改、数据修复、插件与令牌等；原始内容在“详情”里，同类连续操作合并成一条。', keywords: '审计 日志 记录 audit 历史 谁改了' },
]

/** v5 W10（D2c）：模块行的一句说明（≤20 字）；完整说明（moduleCatalog 的 desc 与插件提示）进 ⓘ。 */
export const MODULE_SHORT_DESC: Record<string, string> = {
  backtest: '在历史牛熊里验证参数',
  portfolio: '目标组合、再平衡与定投',
  sim: '虚拟本金演练调仓',
  notes: 'Markdown 复盘笔记',
  crypto: 'BTC / ETH 实时与多周期 K 线',
  predict: '预测事件、盘口与套利监控',
  tdxUnusual: '首页显示盘中异动',
  tdxTopBoard: '首页显示涨跌排行前 8',
}

/** 每个功能模块一行（键 module.<key>），⌘K 搜“模拟交易”也能直接跳到它的开关。 */
const MODULE_ITEMS: SettingItem[] = MODULE_DEFS.map((def) => ({
  key: `module.${def.key}`,
  group: 'modules',
  title: def.label,
  desc: MODULE_SHORT_DESC[def.key] ?? def.label,
  more: def.pluginHint ? `${def.desc}${def.pluginHint}。` : def.desc,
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
export function settingText(key: string): { title: string; desc: string; more?: string } {
  const item = BY_KEY.get(key)
  if (!item) throw new Error(`未登记的设置项：${key}`)
  return { title: item.title, desc: item.desc, more: item.more }
}

/** 说明的字数口径（和体验评审脚本 U10 一致）：去掉空白后的字符数。 */
export function descLength(text: string): number {
  return text.replace(/\s+/g, '').length
}

/** v5 D2c：每项说明一行、不超过 20 个字。 */
export const SETTING_DESC_MAX = 20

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
    const desc = norm(`${item.desc} ${item.more ?? ''}`)
    if (!words.every((w) => title.includes(w) || extra.includes(w) || desc.includes(w))) return
    const score = title.startsWith(q) ? 0 : title.includes(q) ? 1 : words.every((w) => title.includes(w)) ? 2 : extra.includes(q) || words.every((w) => title.includes(w) || extra.includes(w)) ? 3 : 4
    scored.push({ item, score, order })
  })
  return scored.sort((a, b) => a.score - b.score || a.order - b.order).slice(0, limit).map((s) => s.item)
}
