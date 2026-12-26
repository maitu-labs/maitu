import type { Workbench } from './backtest/backtestRoute'

/**
 * v5 W8（方案 5.1、6.6）：策略回测的 6 个工作台。回测页的分段控件和信号战绩页的回测入口共用这一份；
 * 地址是 #/strategy/backtest?workbench=<key>（大盘温度不写参数）。说明只在悬停里（L1）。
 */
export const BACKTEST_WORKBENCHES: { key: Workbench; label: string; desc: string }[] = [
  { key: 'thermo', label: '大盘温度', desc: '首页仓位建议用的规则，对比只看估值、均线、买入持有' },
  { key: 'custom', label: '自定义', desc: '自己组合买卖条件，回测指数、个股、ETF 或加密' },
  { key: 'rotation', label: '轮动', desc: '按动量在几只 ETF 或指数之间轮换' },
  { key: 'multifactor', label: '多因子', desc: '全市场多因子打分选股、定期调仓，对照沪深300 全收益（含分红）' },
  { key: 'lab', label: '参数网格', desc: '批量试多组温度计参数，按样本外成绩排序（原温度计实验室）' },
  { key: 'combo', label: '母组合', desc: '把几个策略按权重拼成一个组合一起回测（原多策略母组合）' },
]
