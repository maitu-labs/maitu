// v4 P14：发版后的“新功能”提示（方案第 9 节④）。每个版本写 1–3 条：一句话 + 跳转。
// 用户最后看过的版本存服务端（PUT /api/onboarding 的 whatsNewSeen）；有没看过的版本时顶栏 ? 上出现小点。
//
// 维护规则：新版本加在数组最前面；id 一旦发布不要改（只允许字母、数字、点、横线、下划线，最长 32 位，服务端会校验）。
// 链接只写站内地址（#/…）。
import { pageHref } from '../navigationModel.ts'

export type WhatsNewItem = { title: string; detail: string; href: string; linkLabel: string }
export type WhatsNewRelease = { id: string; date: string; title: string; items: readonly WhatsNewItem[] }

export const WHATS_NEW: readonly WhatsNewRelease[] = [
  {
    // v9 L13-C：后台采集跟随模块开关、行业分类提前就绪。
    id: '2026.12-v9',
    date: '2026-12-22',
    title: 'v9：没打开的模块不再后台采集，新装几分钟就有云图',
    items: [
      {
        title: '加密和 Polymarket 模块关着时，后台不再采集',
        detail: '以前这两个模块关着，后台也一直在请求和占磁盘。现在采集跟随模块开关：关着就停，打开后自动开始。升级前模块关着的，升级后会停止采集，已有数据保留；你改过采集设置（例如交易对、盘口间隔）的照旧采集，可以在“数据与同步”里改。模块本来就开着的没有变化。',
        href: pageHref('settings', { tab: 'modules' }), linkLabel: '看功能模块开关',
      },
      {
        title: '新装后云图更早能用，还要多久写得清楚',
        detail: '行业分类单独先取，几分钟就能画出云图和首页行业热力，不用等概念板块取完；首页初始化清单和云图页都写着进度和大约还要多久。全市场日线补齐之前，成交额不再和不完整的数据比放量、缩量。',
        href: pageHref('cloud'), linkLabel: '去云图',
      },
    ],
  },
  {
    // v6-W7（方案 0.1 的五件事、5.3）：策略库、回测与上线分开、一句话生成策略、策略只动自己的仓位、持仓页分段。
    id: '2026.12-v6',
    date: '2026-12-19',
    title: 'v6：策略讲得清、AI 能生成、持仓不堆砌',
    items: [
      {
        title: '一个策略库：内置的、你建的、AI 生成的放在一起',
        detail: '顶栏“策略”现在先进策略库。内置策略只读，不想看就隐藏，想改就“复制并修改”。每张卡的数字都标明是“回测”还是“上线以来”：刚装好时只有回测可看，上线一栏写“积累中”和首批到期日，不再把回测当成战绩。原来的“策略回测”页拆进了每条策略的编辑页，旧书签照常打开。',
        href: pageHref('library'), linkLabel: '去策略库',
      },
      {
        title: '一句话生成策略，自带 5 项体检',
        detail: '在策略库顶部写一句话（例如“沪深300 站上 120 日均线买入，跌破卖出，止损 8%”），马上看到规则、回测和体检：交易次数、样本外、参数扰动、成本加倍、常识。没配模型也能用本地规则解析；每改一句留一个版本，并排比较。',
        href: pageHref('strategy-new'), linkLabel: '试一句话建策略',
      },
      {
        title: '持仓页分成 4 段；策略调仓不会再动别的持仓',
        detail: '持仓页分成“持仓 ｜ 策略跟踪 ｜ 复盘 ｜ 目标组合”，打开就能看到赚了没有、持有什么、今天要做什么。策略上模拟盘时设资金上限，调仓只买卖它自己范围内、归它名下的持仓，预览里列出“不会动的持仓”。',
        href: pageHref('sim'), linkLabel: '去持仓',
      },
    ],
  },
  {
    id: '2026.12-v5',
    date: '2026-12-19',
    title: 'v5：A股 / 美股 / 加密 同构看盘',
    items: [
      {
        title: 'A股 / 美股 / 加密 同构看盘',
        detail: '顶栏的市场组里 A股、美股、加密三个看盘页用同一套三栏：左栏选标的，中间看图，右栏看实况，下方面板可以拉高。场外基金并进 A股 左栏的“基金”分类，永续与资金费率并进加密页右栏；事件日历、温度计实验室、母组合、估值历史和 AI 工作台也都换了位置，旧书签照常打开。',
        href: pageHref('quote'), linkLabel: '去 A股 看盘',
      },
    ],
  },
  {
    id: '2026.12-v4-perf',
    date: '2026-12-12',
    title: '打开更快，组合页先说风险',
    items: [
      {
        title: '打开首页先看到上次的市场带，切页更快',
        detail: '再次打开首页时，市场带先显示上次的数据并写清是几分钟前的，新数据一到就换上；鼠标停在顶栏某一页上时提前加载那一页，点进去更快。',
        href: pageHref('overview'), linkLabel: '去今日',
      },
      {
        title: '组合页首屏“复盘医生”与更简洁的调仓',
        detail: '持仓与模拟盘页最上面一句话说清持仓风险：有没有触发排雷规则、是不是过于集中、哪只浮亏最大，没配 AI 时是规则摘要。调仓区收成“调仓方式”下拉加“测算调仓清单”，确认后才下单。',
        href: pageHref('sim'), linkLabel: '去持仓',
      },
    ],
  },
  {
    id: '2026.12-v4-today',
    date: '2026-12-12',
    title: '今日页：一进来就知道先看什么',
    items: [
      {
        title: '今日一句话与“我的今天”每行一句原因',
        detail: '市场带下面一行说清今天：盘前回顾昨天并列出今天要先看的事，盘中说市场在做什么，盘后说今天发生了什么、仓位建议有没有变，数字都能悬停看出处。“我的今天”里有情况的股票每只一句原因，例如同行业也在跌、有没有公告；中间换成行业云图小图。',
        href: pageHref('overview'), linkLabel: '去今日',
      },
    ],
  },
  {
    id: '2026.12-v4',
    date: '2026-12-11',
    title: 'v4：好用、会用、信得过',
    items: [
      {
        title: '上手清单与“每天看哪里”',
        detail: '系统菜单 ⚙ 里的“上手”列出上手要做的几件事，做了自动打勾；里面写清开盘前、盘中、收盘后各看哪一页，每一块怎么帮你决定买卖。忘了怎么用时按 ? 看“这页怎么用”，Ctrl K 能搜到功能、动作和设置项。',
        href: pageHref('overview'), linkLabel: '去今日',
      },
      {
        title: 'AI 贯穿各页，没配模型也有规则摘要',
        detail: '资讯摘要与影响判断、一句话选股、战绩解释、看盘“今天发生了什么”。AI 说的数字都能核对出处，利好利空判断进战绩跟踪。',
        href: pageHref('news'), linkLabel: '去资讯',
      },
      {
        title: '大盘云图',
        detail: '新的一级入口“云图”：行业、子行业到个股三层，面积是市值、颜色是涨跌，悬停看走势与成分排行，点一下进看盘。',
        href: pageHref('cloud'), linkLabel: '打开云图',
      },
    ],
  },
]

/** 最新版本号；没有任何条目时为空串。 */
export function latestWhatsNewId(releases: readonly WhatsNewRelease[] = WHATS_NEW): string {
  return releases[0]?.id ?? ''
}

/**
 * 还没看过的版本（新到旧）。seen 为空（从没看过）时全部算没看过；
 * seen 不在列表里（例如被删掉的旧版本号）时也全部算没看过，宁可多提示一次，不漏掉。
 */
export function unreadWhatsNew(seen: string | undefined, releases: readonly WhatsNewRelease[] = WHATS_NEW): WhatsNewRelease[] {
  const at = seen ? releases.findIndex((release) => release.id === seen) : -1
  return at < 0 ? [...releases] : releases.slice(0, at)
}

export function hasUnreadWhatsNew(seen: string | undefined, releases: readonly WhatsNewRelease[] = WHATS_NEW): boolean {
  return unreadWhatsNew(seen, releases).length > 0
}
