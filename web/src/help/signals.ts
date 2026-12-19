// v6-W3：“策略 · 信号表现”页（方案 6.4）与批次 0 策略路由壳占位页的帮助条目。键与页面上的 data-ux-block / helpKey 一致，见 ./registry.ts。
// 信号表现页的“这页怎么用”以这里为准（registry.ts 末尾覆盖 strategy.ts 里 v5 的 signals 条目）；strategy.ts 里讲分档的旧条目由 W7 清理。
import type { HelpEntry, PageHelpEntry } from './registry'

const SOURCE = '信号日志与日线行情，每个交易日收盘后更新；回测用过去的数据即时计算，和上线记录分开统计。'

export const SIGNALS_HELP: Record<string, HelpEntry> = {
  'signal-overview': {
    title: '信号表现表',
    what: '每类信号一行，左边一组是历史回测（用过去的数据算），右边一组是本机上线以来的真实表现，两组各写各的结论，没有一格混着两种来源。',
    aim: 'risk',
    helps: '回测跑输基准的信号，照着做大概率不如简单办法；上线一组攒够 30 个到期样本前写“积累中”，这时只有回测可看，别把回测当成上线战绩。',
    source: SOURCE,
    track: '就在这页；每个数字悬停能看到对比谁、样本怎么数。',
    terms: ['sampleSize', 'hitRate', 'excess', 'baseline', 'liveTrack'],
  },
  'signal-live-since': {
    title: '上线以来怎么算',
    what: '本机从第一次收盘记录起，每发出一个信号就记一笔；满所选的交易日数（5 / 20 / 60 日）后算一次它之后的表现，叫一个到期样本。',
    aim: 'risk',
    helps: '满 30 个到期样本才给命中率、平均超额和“跑赢 / 跑输”。择时信号只算正式底部、顶部信号，进入观察区等事件另计、不算进去。',
    source: SOURCE,
    track: '首批到期日写在页顶（收盘后发出的信号从下一交易日起算）；仓位、择时按当前参数版本统计，换了参数从新版本起算，旧版本的记录保留。',
    terms: ['liveTrack', 'sampleSize'],
  },
  'signal-push': {
    title: '信号推送开关',
    what: '择时信号一行的推送开关：收盘后出现正式底部、顶部信号或进入观察 / 警戒区时推送到你配的渠道，正式信号末尾附一行回测与上线表现。',
    aim: 'time',
    helps: '回测跑输的信号也照常推送并写明表现，由你决定还要不要收；关掉后正式信号和观察 / 警戒都不推，估值档切换的推送不受影响。',
    source: '系统设置 → 推送里的渠道与信号推送总开关；总开关关着时这里开着也不推。',
    track: '推送里的表现行和这张表同一口径（看 20 个交易日）。',
  },
  'strategy-shell': {
    title: '策略页新入口（建设中）',
    what: '策略库、策略编辑、一句话建策略和高级工具的新地址已经开通，内容在后续版本里陆续替换；现在先放原来的回测入口和策略草稿。',
    aim: 'time',
    helps: '书签可以先存新地址；要回测仍然点进原来的工作台。',
    source: '本地日线与估值库。',
    track: '回测结果在策略回测页；上线后表现在信号表现。',
    trackPage: 'signals',
  },
}

export const SIGNALS_PAGES: Record<string, PageHelpEntry> = {
  signals: {
    title: '信号表现',
    summary: '系统给出的每一种提示（仓位、择时、选股、资讯），回测和上线以来分别表现怎样。',
    steps: [
      '先看页顶一句：本机从哪天开始记录、所选期限的第一批样本约哪天到期；在那之前只有回测可看。',
      '表格左边一组是历史回测（样本、命中率、平均超额、跑赢还是跑输基准），右边一组是上线以来（记录 / 到期、满 30 个到期样本后的平均超额与结论）。',
      '每个数字悬停看口径；右上角切换 5 / 20 / 60 日，看信号多久见效。',
      '择时信号一行可以开关推送；表下“这张表说明了什么”是规则摘要（配了模型时是 AI 解读），择时信号明细默认折叠。',
    ],
    blocks: ['signal-overview', 'signal-live-since', 'signal-push', 'timing-signals'],
  },
  library: {
    title: '策略库（建设中）',
    summary: '以后内置的、你建的、AI 生成的策略都在这一张列表里；现在先放原来的回测入口。',
    steps: ['点一个工作台进入原来的回测页。', '想看各类信号的回测与上线表现，去“信号表现”。'],
    blocks: ['strategy-shell', 'backtest-entry'],
  },
  'strategy-edit': {
    title: '策略编辑（建设中）',
    summary: '以后打开一条策略就到这里编辑参数、回测和体检；现在先跳到对应的回测工作台。',
    steps: ['点页面上的链接进入对应的回测工作台。', '回测细节和保存仍在原来的工作台里完成。'],
    blocks: ['strategy-shell'],
  },
  'strategy-new': {
    title: '一句话建策略（建设中）',
    summary: '用一句话描述策略，生成规则草稿；现在先用原来的策略草稿。',
    steps: ['在输入框里用一句话描述买卖条件，生成规则草稿。', '草稿要到自定义回测里跑一遍再决定用不用。'],
    blocks: ['strategy-shell'],
  },
  'strategy-tools': {
    title: '高级工具（建设中）',
    summary: '参数网格和母组合以后收在这里；现在先链接到原来的工作台。',
    steps: ['参数网格：批量试多组温度计参数，按样本外成绩排序。', '母组合：把几个策略按权重拼成一个组合一起回测。'],
    blocks: ['strategy-shell'],
  },
}
