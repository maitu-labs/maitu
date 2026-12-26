// 资讯页的帮助条目与“这页怎么用”。键与 data-ux-block 一致，见 ./registry.ts。
import type { HelpEntry, PageHelpEntry } from './registry'

const NEWS_SOURCE = '免费公开来源（东方财富、新浪 7×24、财联社、华尔街见闻、同花顺、交易所公告等），按来源每 1–2 分钟采集一轮；来源开关在系统设置的“数据与同步”。'

export const NEWS_HELP: Record<string, HelpEntry> = {
  'news-kpis': {
    title: '资讯概况',
    what: '页面顶部的几个数：24 小时资讯条数（同一事件多个来源已合并成一条）、与我相关（含未读）、重要与紧急条数、当前列表最新一条的发布时间。',
    aim: 'time',
    helps: '先看“与我相关”有几条没读，有就先处理它们。',
    source: NEWS_SOURCE,
    track: '不涉及信号，没有战绩。',
    terms: ['mineRelated'],
  },
  'news-filters': {
    title: '资讯筛选',
    what: '左侧的搜索与筛选：分类（与我相关、宏观、公告、行业、海外、加密、市场）、来源、级别和只看未读。',
    aim: 'time',
    helps: '只看你关心的那一类，例如盘中只看“与我相关”和“公告”，不被海量快讯淹没。',
    source: NEWS_SOURCE,
    track: '不涉及信号，没有战绩。',
    terms: ['newsImportance', 'mineRelated'],
  },
  'news-list': {
    title: '资讯列表',
    what: '按时间排列的资讯，重复报道合并成一条；新资讯自动并入顶部并短暂高亮（往下翻看时只浮出条数，回到顶部再并入）；J / K 上下切换，M 标记已读。',
    aim: 'time',
    helps: '同一件事只看一次；涉及的股票会带上现价与涨跌，一眼看出市场有没有反应。',
    source: NEWS_SOURCE,
    track: '不涉及信号，没有战绩。',
  },
  'news-item': {
    title: '资讯条目',
    what: '一条资讯的标题、来源、时间、重要度，以及提到的股票。',
    aim: 'time',
    helps: '重要度和“与我相关”标记帮你判断要不要点开细看。',
    source: NEWS_SOURCE,
    track: '不涉及信号，没有战绩。',
    terms: ['newsImportance'],
  },
  'news-detail': {
    title: '资讯详情',
    what: '选中资讯的正文、关联证券的行情（前 3 只实时推送）、同类事件之后的表现。“去看盘页”“标为已读”在标题下面一行，记笔记、设告警在下方。',
    aim: 'buy',
    helps: '读完马上能看相关股票的分时，判断消息是不是已经反映在价格里了。',
    source: NEWS_SOURCE,
    track: '同类资讯之后的表现在下方“同类事件之后发生了什么”。',
  },
  // v4 P10：资讯 AI 摘要与影响判断、“与你有关的要闻”。
  'news-today-top': {
    title: '与你有关的要闻',
    what: '北京时间中午前看近 24 小时，中午起看今天。从和你的自选、持仓有关的资讯里，按“重要度 → 没读过 → 有方向判断 → 时间”挑出最该先看的 3 件；每件一句话（有 AI 摘要用摘要，没有就用标题）。',
    aim: 'risk',
    helps: '开盘前或盘中没空翻列表时，先把这 3 件看完，利空不漏看；点一下打开详情。',
    source: NEWS_SOURCE + ' 排序是固定规则，不调用模型。',
    track: 'AI 给出利好 / 利空的那几件，方向判断记入信号表现，详情里有“这类判断过去 N 次，方向对了多少”。',
    trackPage: 'signals',
    terms: ['mineRelated', 'newsImportance'],
  },
  'news-ai-digest': {
    title: 'AI 摘要与影响判断',
    what: '一句话摘要（不超过 40 字）、影响到的证券或行业、方向（利好 / 利空 / 中性 / 不确定），以及作为依据的原文句子。没有配置 AI 模型或没打开开关时不显示这一块（以前的“规则摘要”只是复读正文），标题下的小标签说明原因并直达设置。',
    aim: 'time',
    helps: '先读一句话判断要不要细看；方向只是参考，旁边写着这类判断过去准不准，样本不足时写“尚无战绩”，别只凭它下单。',
    source: '只对紧急、以及与你自选或持仓有关的重要资讯，在入库后由你配置的模型（OpenAI 兼容接口）生成；原文作为不可信数据送入模型，依据句必须能在原文里原样找到、摘要里的数字必须出自原文，否则整条丢弃。每天最多 200 次。',
    track: '利好 / 利空按影响对象记入信号表现：个股看它相对所属行业的超额，行业看相对沪深300 的超额，1、5、20 个交易日后评估。',
    trackPage: 'signals',
    terms: ['hitRate', 'excess', 'sampleSize', 'liveTrack'],
  },
  'news-actions': {
    title: '资讯操作',
    what: '详情里的按钮：记一条笔记、为关联股票设价格告警。',
    aim: 'time',
    helps: '看到值得跟踪的消息，一步记下来或设好告警，之后在笔记和告警里都能找到。',
    source: '操作写入本地数据库。',
    track: '不涉及信号，没有战绩。',
  },
  'news-note-form': {
    title: '写笔记',
    what: '在资讯旁边直接写一条研究笔记，自动关联这条资讯和涉及的股票。',
    aim: 'buy',
    helps: '把当时的判断写下来，日后复盘时能对照“当时怎么想的、后来怎么走的”。',
    source: '笔记存在本地数据库。',
    track: '不涉及信号，没有战绩。',
    trackPage: 'notes',
  },
  'news-track-record': {
    title: '同类事件之后发生了什么',
    what: '资讯详情里的战绩条：重要及紧急、关联个股的资讯发布后 5 个交易日，相关个股的平均表现；还可以只看这只股票。',
    aim: 'risk',
    helps: '先看同类消息过去之后股价通常怎么走，再决定要不要据此操作。样本不足时只显示已累计次数，别只凭一条资讯下单。',
    source: '资讯信号日志与之后的日线行情，每个交易日收盘后更新；回测与上线后真实跟踪分开统计。',
    track: '就在这里；全部信号的战绩在信号表现页。',
    trackPage: 'signals',
    terms: ['excess', 'sampleSize', 'liveTrack'],
  },
  // v5 W7：资讯页“日历”标签（原事件日历）的 CSV 导入说明（从页面上的常驻小字收进按钮旁的 ⓘ）。
  'calendar-import': {
    title: '导入事件 CSV',
    what: '把自己整理的事件导入日历。每行 5 列 kind,code,type,date,title：kind 写 stock 或 fund，日期 YYYY-MM-DD，如 stock,600519,年报,2027-01-20,年报披露。',
    aim: 'risk',
    helps: '免费数据源没有覆盖的事件（股东大会、自己关心的发布会）也能和公司事件排在同一张日历里。',
    source: '导入的事件存进本地数据库，来源列显示“CSV 导入”；同一标的、类型、日期和标题重复导入只保留一条。',
    track: '不涉及信号，没有战绩。',
  },
  'important-news': {
    title: '重要资讯',
    what: '今天最重要的几条资讯（宏观、政策、你持仓的公告），按重要度排序。',
    aim: 'risk',
    helps: '没空看资讯页时，至少把这几条看完。',
    source: NEWS_SOURCE,
    track: '同类资讯之后的表现在资讯详情的“同类事件之后发生了什么”。',
    trackPage: 'news',
    terms: ['newsImportance', 'mineRelated'],
  },
}

export const NEWS_PAGES: Record<string, PageHelpEntry> = {
  news: {
    title: '资讯',
    summary: '集中看快讯、公告与宏观消息，和你的自选持仓相关的排在前面。',
    steps: [
      '先看顶部“与你有关的要闻”，再在左侧选“与我相关”，把和自选、持仓有关的消息看完；同一事件多个来源已合并成一条。',
      '打开了资讯 AI 摘要时，详情顶部是一句话摘要（带影响对象、方向和原文依据）；没打开时不另做摘要，标题下有个小标签，点它直达设置里那一项。',
      '右侧默认显示列表第一条；用 J / K 在列表里上下切换，M 标记已读，/ 聚焦搜索。',
      '值得跟踪的消息记一条笔记或为关联股票设告警；读过的按 M 标为已读。',
      '详情下方看“同类事件之后发生了什么”，判断这类消息过去是否真的影响股价。',
      '页头切到“日历”看自选和持仓今天以后的财报、解禁、分红等事件，按周折叠，也可以切到全市场；地址 #/news?tab=calendar 可以直接打开。',
    ],
    blocks: ['news-today-top', 'news-kpis', 'news-filters', 'news-list', 'news-detail', 'news-ai-digest', 'news-track-record', 'calendar-events', 'calendar-import'],
    shortcuts: [
      { keys: ['J'], desc: '下一条资讯' },
      { keys: ['K'], desc: '上一条资讯' },
      { keys: ['M'], desc: '把当前资讯标为已读 / 未读' },
      { keys: ['/'], desc: '聚焦资讯搜索框' },
    ],
  },
}
