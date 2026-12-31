// v6-W3：“策略 · 信号表现”页（方案 6.4）的帮助条目。键与页面上的 data-ux-block / helpKey 一致，见 ./registry.ts。
// 信号表现页的“这页怎么用”以这里为准（v6-W7 删掉了 strategy.ts 里 v5 讲分档的旧条目和批次 0 的占位页条目）。
import type { HelpEntry, PageHelpEntry } from './registry'

const SOURCE = '信号日志与日线行情，每个交易日收盘后更新；回测用过去的数据即时计算，和上线记录分开统计。'

export const SIGNALS_HELP: Record<string, HelpEntry> = {
  'signal-overview': {
    title: '信号表现表',
    what: '每个名称下分别看历史回测和本机上线记录。选股方案的回测按月调仓，显示年化收益差。上线后按每日留档名单，统计所选持有期的平均超额。',
    aim: 'risk',
    helps: '同一天可有多条事件，覆盖天数按到期记录的入场日去重。满 30 次是展示门槛，观察期可能重叠。',
    source: SOURCE,
    track: '悬停数字或点开“更多指标”查看基准和样本口径。',
    terms: ['sampleSize', 'hitRate', 'excess', 'baseline', 'liveTrack'],
  },
  'signal-live-since': {
    title: '上线以来怎么算',
    what: '本机从第一次收盘记录起，每发出一个信号就记一笔；满所选的交易日数（5 / 20 / 60 日）后算一次它之后的表现，叫一个到期样本。',
    aim: 'risk',
    helps: '命中率和平均超额分别满 30 次才显示。我的策略只用能和基准比较的记录判断跑赢、持平或跑输。择时信号只算正式底部、顶部信号，进入观察区等事件另计、不算进去。',
    source: SOURCE,
    track: '首批到期日写在页顶（收盘后发出的信号从下一交易日起算）；仓位、择时按当前参数版本统计，换了参数从新版本起算，旧版本的记录保留。',
    terms: ['liveTrack', 'sampleSize'],
  },
  'signal-push': {
    title: '信号推送开关',
    what: '择时信号一行默认关闭。打开后，收盘后出现正式底部、顶部信号或进入观察 / 警戒区时推送到你配的渠道，正式信号末尾附一行回测与上线表现。',
    aim: 'time',
    helps: '回测跑输的信号也照常推送并写明表现，由你决定还要不要收；关掉后正式信号和观察 / 警戒都不推，估值档切换的推送不受影响。',
    source: '系统设置 → 推送里的渠道与信号推送总开关；总开关关着时这里开着也不推。',
    track: '推送里的表现行和这张表同一口径（看 20 个交易日）。',
  },
}

export const SIGNALS_PAGES: Record<string, PageHelpEntry> = {
  signals: {
    title: '信号表现',
    summary: '系统给出的每一种提示（仓位、择时、选股、资讯），回测和上线以来分别表现怎样。',
    steps: [
      '先看最上面两个答案：首页仓位建议上线以来对错各多少，和一直拿着沪深300 比多赚还是少赚；上线不满 30 次时写“样本还少，先看回测”。',
      '页顶一句写本机从哪天开始记录、所选期限的第一批样本约哪天到期；在那之前只有回测可看。',
      '按名称核对历史回测和上线表现。上线满 30 次后给平均超额与结论，我的策略看可比次数。',
      '右上角切换 5 / 20 / 60 日，悬停数字或点开“更多指标”查看统计口径。',
      '择时信号一行可以开关推送；表下“这张表说明了什么”是规则摘要（配了模型时是 AI 解读），择时信号明细默认折叠。',
    ],
    blocks: ['position-verdict', 'signal-overview', 'signal-live-since', 'signal-push', 'timing-signals'],
  },
  // v6-W6：策略库、策略编辑、高级工具三页的“这页怎么用”在 help/strategy.ts；一句话建策略的在 W4b 的帮助文件里。
}
