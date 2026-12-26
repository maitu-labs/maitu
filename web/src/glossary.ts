// 全站术语的白话解释（方案第 4 节“专业术语第一次出现时给一句白话解释”、v4 第 9 节“术语表扩到全站”）。
// 用法：<Term k="sharpe">夏普</Term>，悬停或键盘聚焦看解释；HelpTip 的“相关术语”也从这里取。纯数据，可在 Node 里测试。
// 其他包需要新术语时在 PR 里追加条目，不改已有条目（v4 方案 12.2）。
// v5：批次 1 的页面包在 GLOSSARY、TERM_LABELS、LABEL_TERMS 末尾各自追加，用 // v5-W<n> 注释块隔开（方案 8.2）。
// 新条目尽量短（L1 悬停提示不超过 28 个字为宜），页面上的括号注释挪进这里，用 <Term k="…"> 悬停显示。

export const GLOSSARY = {
  // ---- 回测与战绩 ----
  totalRet: '整段时间一共赚了（或亏了）多少。',
  cagr: '把总收益摊到每一年，相当于每年稳定赚多少。不同长度的回测比较时看它。',
  maxDD: '从最高点跌到之后最低点的最大跌幅：拿着它最难受的时候会亏多少。',
  sharpe: '夏普比率：每承担一份波动换来多少超额收益。越高越好，1 以上算不错。',
  sortino: '下跌风险比（Sortino 比率）：和夏普类似，但只把下跌当风险（上涨的波动不算坏事）。越高越好。',
  calmar: '收益回撤比（Calmar 比率）：年化收益 ÷ 最大回撤。赚的钱够不够补偿最难受时的亏损，越高越好。',
  infoRatio: '超额稳定度（信息比率）：相对基准多赚的部分稳不稳定。超额收益 ÷ 超额收益的波动，越高越好。',
  turnover: '累计换手：一共买卖了多少倍本金。越高，手续费和冲击成本越多。',
  exposure: '平均仓位：平均有多少比例的钱在股票里，其余是现金。',
  switches: '调仓次数：仓位变动了多少次。',
  excess: '超额：比对照（基准或基线）多赚的部分，负数就是少赚。',
  hitRate: '命中率：看多之后涨了、看空之后跌了，算命中。50% 相当于抛硬币。',
  winRate: '胜率：赚钱的交易占全部交易的比例。',
  profitFactor: '盈亏比：赚钱交易的总盈利 ÷ 亏钱交易的总亏损。大于 1 才是整体赚钱。',
  vol: '年化波动：净值每年大概上下晃动多少，越大越颠簸。',
  outSample: '样本外：参数定下来之后才发生的那段行情。只有样本外也好，才说明不是“事后诸葛亮”。',
  baseline: '基线：一个简单到不用动脑的办法（例如只看估值、买入持有）。复杂规则跑不赢它，就不值得用。',
  benchmark: '基准：拿来比较的对照指数，例如沪深300。跑赢基准才说明选得好，而不只是赶上了大盘。',
  sampleSize: '样本量：这个信号一共出现过多少次。次数太少时命中率和收益都不可靠，界面会写“样本不足”。',
  liveTrack: '上线以来：信号在本机上线之后真实发生的表现，和回测分开统计。给结论要满 30 次，我的策略看可比次数，其他信号看到期次数。回测好看、上线后变差，要以上线为准。',
  signal: '信号：系统按固定规则给出的提示（例如“偏贵，降仓”）。每条信号都会记下来，之后统计它准不准。',
  // ---- 今日与大盘 ----
  temperature: '市场温度：把估值、情绪、资金等几项指标合成 0–100 的一个数。越高越“热”（偏贵），越低越“冷”（偏便宜）。',
  erp: '股债利差：股票的盈利收益率（1 ÷ 市盈率）减去十年期国债收益率。越高说明股票相对债券越便宜。',
  valuationPct: '估值分位：现在的估值在过去若干年里排第几。20% 表示比过去 80% 的时候都便宜。',
  breadth: '市场广度：上涨和下跌的股票各有多少。指数涨但多数股票跌，说明只是少数大票在撑。',
  turnoverValue: '成交额：当天全部成交的金额。放量（比平时多）说明参与的人多，缩量说明观望的人多。',
  limitUp: '涨停 / 跌停：A 股单日涨跌幅有上限（主板 10%，创业板与科创板 20%，北交所 30%；ETF 一般 10%，只跟踪创业板、科创板的 20%），到顶就叫涨停或跌停。',
  positionAdvice: '仓位建议：按温度等规则算出“股票占总资金多少比例合适”。它只是规则的结论，旁边的徽章写它的回测和上线表现。',
  unusualMove: '盘中异动：短时间内急涨、急跌、放量或大单的股票。只是提醒你去看，不代表该买该卖。',
  industryHeat: '行业热力：按行业汇总的涨跌幅，红色越深涨得越多、绿色越深跌得越多。',
  // ---- 看盘 ----
  volumeRatio: '量比：今天平均每分钟的成交量 ÷ 过去 5 日平均每分钟的成交量。大于 1 是放量，小于 1 是缩量。',
  turnoverRate: '换手率：今天成交的股数占流通股的比例。越高说明买卖越活跃，也越容易大起大落。',
  amplitude: '振幅：今天最高价和最低价之差占昨收的比例，看当天上下波动有多大。',
  outerInner: '外盘 / 内盘：外盘是主动买入（按卖价成交）的量，内盘是主动卖出（按买价成交）的量。外盘大说明买的人更急。',
  orderRatio: '委比：五档买单和卖单的差 ÷ 两者之和。正数说明买单多，负数说明卖单多；挂单可以随时撤，仅供参考。',
  orderBook: '五档盘口：当前排在最前面的 5 档买价、卖价和挂单量，看一眼就知道买卖双方在哪里僵持。',
  ticks: '逐笔成交：每一笔真实成交的时间、价格和数量，比 K 线更细，能看出大单是在买还是在卖。',
  avgPrice: '均价线：分时图上的黄线，是今天所有成交的平均价格。价格在均价线上方说明今天买入的人多数赚钱。',
  movingAverage: '均线（MA）：最近 N 天收盘价的平均值连成的线，例如 MA5、MA20。价格站上均线通常表示趋势转强。',
  candlestick: 'K 线：一根柱子表示一段时间的开盘、收盘、最高、最低价。红色收盘高于开盘，绿色收盘低于开盘。',
  prevClose: '昨收：上一个交易日的收盘价。今天的涨跌幅都是和它比。',
  dataDelay: '行情延迟：界面上的价格比交易所实际成交晚了多少秒。免费行情一般有几秒延迟，界面会如实标出。',
  // ---- 选股与估值 ----
  peTTM: '市盈率 PE(TTM)：股价 ÷ 最近四个季度的每股盈利。表示按现在的利润多少年能回本，越低越便宜（亏损公司没有意义）。',
  pb: '市净率 PB：股价 ÷ 每股净资产。银行、地产这类重资产公司常用，低于 1 表示股价低于账面价值。',
  pct5y: '5 年分位：从最新估值日往前 5 年，正值样本中不高于当前估值的比例。至少要有 60 个交易日。',
  roe: '净资产收益率 ROE：公司用股东的钱一年能赚多少。长期 15% 以上通常算好生意。',
  dividendYield: '股息率：过去一年每股分红 ÷ 股价。相当于“持有一年能收到多少现金利息”。',
  totalMv: '总市值：股价 × 总股本，即整家公司在股市上值多少钱。',
  floatMv: '流通市值：股价 × 可以在市场上买卖的股数。限售股不算在内，所以通常比总市值小。',
  dividendYieldTtm: '股息率 TTM：报告期末往前一年的每股现金分红（送转按当时股本折算）÷ 期末收盘价，与选股表同一算法；同一笔分红的下一年同期也在窗口里时只算新的那笔。',
  mainNetToday: '今日主力净额：通达信按“主力 / 散户”两分统计的主力流入 − 流出。当天没有超大、大、中、小单分档数据，所以它不等于超大单 + 大单。',
  mainNetFiveDay: '五日主力净额：近 5 个交易日超大单净额 + 大单净额（按单笔成交金额分档，与下面四档同一套分类），和今日主力净额的两分法口径不同。',
  industry: '行业分类：按通达信行业划分。行业内比较估值（行内分位）比全市场比较更公平。',
  factor: '因子：用来给股票打分的一项特征，例如便宜（低 PE）、赚钱能力（高 ROE）、动量（近期涨得多）。',
  screenerPreset: '选股方案：一组保存好的筛选条件。每个方案都会回测并跟踪上线后的表现，方便你判断信不信它。',
  rebalanceDay: '调仓日：按方案重新挑选股票、调整持仓的日子。两次调仓之间持仓不动。',
  // ---- 组合与模拟盘 ----
  simAccount: '模拟盘：用虚拟资金下单，委托在下一个交易日按收盘价成交，手续费、印花税和 T+1 按真实规则算，不动真钱。',
  riskQuota: '风控额度：模拟盘对单只股票、单个行业、单日亏损等设的上限。下单前会先检查，超了就拒单。',
  tPlusOne: 'T+1：A 股今天买入的股票，最早明天才能卖出。',
  boardLot: '一手：A 股买入的最小单位是 100 股（科创板 200 股起），卖出时零股可以一次卖完。',
  slippage: '滑点：下单时看到的价格和真正成交的价格之间的差，行情跳得快或成交量小时更明显。',
  brinson: 'Brinson 归因：把组合的超额收益拆成“选对了行业”（配置）和“行业里选对了股票”（选股）两部分。',
  // ---- 资讯 ----
  newsImportance: '重要度：系统按来源、关键词和是否与你的自选持仓相关给资讯打的等级：一般、重要、紧急。',
  mineRelated: '与我相关：资讯里提到了你的自选股或持仓。这类资讯默认排在前面，弹窗阈值也更低。',
  // ---- 加密与预测 ----
  fundingRate: '资金费率：永续合约多空双方定期互付的费用。为正时做多的人付钱给做空的人，说明看多的人更多。',
  openInterest: '持仓量：还没有平仓的合约总量。价格涨同时持仓量增加，说明有新资金在追。',
  // v5-W1：美股规则、加密衍生品与看盘标记（供页面包把括号注释挪进 L1）
  luld: 'LULD 涨跌幅限制：美股个股几分钟内涨跌过快，会暂停交易 5 分钟。',
  pdt: 'PDT 日内交易规则：美股保证金账户 5 个交易日内日内交易满 4 次且资产不足 2.5 万美元，会被限制交易。',
  circuitBreaker: '熔断：标普 500 当天跌 7%、13%、20% 时，美股全市场暂停交易。',
  extendedHours: '盘前盘后：美股常规时段以外的交易时间，成交少，价格容易大起大落。',
  resonance: '多周期共振：15 分钟、1 小时、4 小时、日线的方向是否一致，越一致越可信。',
  basis: '基差：永续合约价格减现货价格。为正说明合约比现货贵，看多的人多。',
  longShortRatio: '多空比：持多仓的账户数 ÷ 持空仓的账户数，偏高说明看多的人多。',
  dataStale: '数据过期：这个数字停在之前的某一天，还没跟上最新交易日。',
  secPrefix: 'XD / XR / DR：名称前的除息、除权、除权除息标记，当天股价按分红送转调整。',
  // v5-W9：因子研究明细表的列名（原表上方的一段说明挪到这里）
  rankIc: 'Rank IC：因子排名和下个月涨幅排名的相关程度，越大越管用，0.03 以上才算有点用。',
  factorIr: 'IR：Rank IC 的稳定程度，越高说明效果越稳。',
  factorQuintile: '五分位：按因子从差到好分成 5 组（Q5 最好），看各组持有 20 个交易日的平均收益。',
  factorDecay: '衰减：选出后第 1–12 个月的 Rank IC，看效果能持续多久。',
  // v6-W7：策略库、体检、模拟盘跟踪的术语（方案 5.3）
  strategyCheck: '体检：5 项防过拟合检查（交易次数、样本外、参数扰动、成本加倍、常识）。有一项未通过就不能开自动模拟。',
  allocPct: '资金上限：一条策略在这个模拟账户里最多能用总资产的几成。目标市值 = 总资产 × 资金上限 × 目标仓位。',
  rebalanceScope: '调仓范围：一次按策略调仓能动哪些证券。范围外的持仓不会被卖，范围内也只卖归这条策略名下的数量。',
  homeActive: '首页在用：首页仓位建议、按首页建议调仓和收盘推送用的那条大盘择时策略（那套温度计参数）。',
} as const

export type GlossaryKey = keyof typeof GLOSSARY

export function glossary(k: GlossaryKey): string {
  return GLOSSARY[k]
}

/** 术语的显示名（HelpTip“相关术语”与帮助面板列表用）；没有列出的术语用键名兜底。 */
export const TERM_LABELS: Partial<Record<GlossaryKey, string>> = {
  totalRet: '累计收益', cagr: '年化收益', maxDD: '最大回撤', sharpe: '夏普比率', sortino: '下跌风险比（Sortino）', calmar: '收益回撤比（Calmar）',
  infoRatio: '超额稳定度（信息比率）', turnover: '累计换手', exposure: '平均仓位', switches: '调仓次数', excess: '超额', hitRate: '命中率',
  winRate: '胜率', profitFactor: '盈亏比', vol: '年化波动', outSample: '样本外', baseline: '基线', benchmark: '基准',
  sampleSize: '样本量', liveTrack: '上线以来', signal: '信号',
  temperature: '市场温度', erp: '股债利差', valuationPct: '估值分位', breadth: '市场广度', turnoverValue: '成交额', limitUp: '涨停 / 跌停',
  positionAdvice: '仓位建议', unusualMove: '盘中异动', industryHeat: '行业热力',
  volumeRatio: '量比', turnoverRate: '换手率', amplitude: '振幅', outerInner: '外盘 / 内盘', orderRatio: '委比', orderBook: '五档盘口',
  ticks: '逐笔成交', avgPrice: '均价线', movingAverage: '均线', candlestick: 'K 线', prevClose: '昨收', dataDelay: '行情延迟',
  peTTM: 'PE(TTM)', pb: 'PB', pct5y: '5 年分位', roe: 'ROE', dividendYield: '股息率', totalMv: '总市值', floatMv: '流通市值',
  dividendYieldTtm: '股息率 TTM', mainNetToday: '今日主力净额', mainNetFiveDay: '五日主力净额',
  industry: '行业分类', factor: '因子', screenerPreset: '选股方案', rebalanceDay: '调仓日',
  simAccount: '模拟盘', riskQuota: '风控额度', tPlusOne: 'T+1', boardLot: '一手', slippage: '滑点', brinson: 'Brinson 归因',
  newsImportance: '重要度', mineRelated: '与我相关', fundingRate: '资金费率', openInterest: '持仓量',
  // v5-W1
  luld: 'LULD', pdt: 'PDT', circuitBreaker: '熔断', extendedHours: '盘前盘后', resonance: '多周期共振', basis: '基差',
  longShortRatio: '多空比', dataStale: '数据过期', secPrefix: 'XD / XR / DR',
  // v5-W9
  rankIc: 'Rank IC', factorIr: 'IR', factorQuintile: '五分位', factorDecay: '衰减',
  // v6-W7
  strategyCheck: '体检', allocPct: '资金上限', rebalanceScope: '调仓范围', homeActive: '首页在用',
}

export function termLabel(k: GlossaryKey): string {
  return TERM_LABELS[k] ?? k
}

/**
 * 术语名 + 解释，供“相关术语”列表显示“<b>名称</b>：解释”。多数解释开头已经写了名称（“股债利差：……”“市盈率 PE(TTM)：……”），
 * 这时直接拆出来用，避免显示成“股债利差：股债利差：……”；开头不是名称的（“从最高点跌到……”）用显示名。
 */
export function termDefinition(k: GlossaryKey): { name: string; text: string } {
  const full: string = GLOSSARY[k]
  const label = termLabel(k)
  const at = full.indexOf('：')
  if (at > 0 && at <= 24) {
    const head = full.slice(0, at)
    if (head.includes(label) || label.includes(head) || head.startsWith(label.slice(0, 2))) return { name: head, text: full.slice(at + 1) }
  }
  return { name: label, text: full }
}

/** 页面上常见的指标标签 → 术语键，用于给已有的 KPI 标签与表头补解释（<TermLabel label="量比" />）。 */
export const LABEL_TERMS: Record<string, GlossaryKey> = {
  累计收益: 'totalRet', 总收益: 'totalRet', 年化收益: 'cagr', 最大回撤: 'maxDD', 夏普: 'sharpe', 夏普比率: 'sharpe',
  信息比率: 'infoRatio', 超额稳定度: 'infoRatio', 下跌风险比: 'sortino', 收益回撤比: 'calmar', 年化超额: 'excess', 年化波动: 'vol', 交易胜率: 'winRate', 年化单边换手: 'turnover',
  命中率: 'hitRate', 超额: 'excess', 样本外: 'outSample', 基线: 'baseline', 基准: 'benchmark',
  温度: 'temperature', 市场温度: 'temperature', 股债利差: 'erp', 估值分位: 'valuationPct', 成交额: 'turnoverValue',
  量比: 'volumeRatio', 换手: 'turnoverRate', 换手率: 'turnoverRate', 振幅: 'amplitude', 外盘: 'outerInner', 内盘: 'outerInner', 委比: 'orderRatio', 昨收: 'prevClose',
  'PE(TTM)': 'peTTM', 市盈率: 'peTTM', PB: 'pb', 市净率: 'pb', '5年分位': 'pct5y', '5 年分位': 'pct5y', ROE: 'roe', 股息率: 'dividendYield',
  总市值: 'totalMv', 流通市值: 'floatMv', 资金费率: 'fundingRate', 持仓量: 'openInterest',
  // v5-W1
  LULD: 'luld', PDT: 'pdt', 熔断: 'circuitBreaker', 盘前: 'extendedHours', 盘后: 'extendedHours', 盘前盘后: 'extendedHours',
  多周期共振: 'resonance', 共振: 'resonance', 基差: 'basis', 多空比: 'longShortRatio',
  // v5-W9
  'Rank IC': 'rankIc',
  // v6-W7
  体检: 'strategyCheck', 资金上限: 'allocPct', 调仓范围: 'rebalanceScope', 首页在用: 'homeActive',
}
