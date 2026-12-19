// v5 W1 共享组件自带的区块（DataBanner 等）的帮助条目。键与 data-ux-block 一致，见 ./registry.ts。
// 页面包只调用这些组件，不改这里；组件新增 data-ux-block 时在这里补一条。
import type { HelpEntry } from './registry'

export const UI_HELP: Record<string, HelpEntry> = {
  'data-banner': {
    title: '数据待修复',
    what: '有数据过期、缺失或不完整时，页面顶部出现的一条琥珀色横幅：写明几项数据有问题、是哪几项；没问题时不出现。',
    aim: 'risk',
    helps: '数据不对时先修数据再看结论，免得按过期的数字做决定。“修复全部”会一项一项地启动修复，“详情”去数据健康页看每一项的原因。',
    source: '与顶栏状态胶囊同一份数据健康检查（后端缓存 60 秒）；修复按顺序逐个调用现有的单项修复，遵守数据源限速。',
    track: '只是数据状态提示，不涉及信号，没有战绩。',
    trackPage: 'data',
  },
}
