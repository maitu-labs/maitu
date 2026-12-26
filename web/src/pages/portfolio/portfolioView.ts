// 组合分析与母组合的展示文案（纯函数，node --test 见 portfolioView.test.mjs）。

export const portfolioBenchmark = '沪深300 全收益（含分红）'

export function benchmarkGapNote(date?: string): string {
  return date ? `${portfolioBenchmark}缺少 ${date} 的中证数据，暂不显示对照和超额。` : ''
}

const pct = (x: number) => `${(x * 100).toFixed(2)}%`

// 持仓贡献口径说明：买入持有为初始权重 × 区间收益；再平衡为逐日持仓 × 当日涨跌累计，并扣除交易成本后与总收益守恒。
export function contributionNote(r: { rebalances?: number; totalCost?: number } | null | undefined): string {
  if (!r || !r.rebalances) return '买入持有：贡献 = 初始权重 × 区间收益，合计等于组合总收益；期末权重因涨跌漂移'
  const cost = r.totalCost ? `，再减去累计交易成本 ${pct(r.totalCost)}` : ''
  return `再平衡：贡献 = 逐日（上一日持仓 × 当日涨跌）累计，各持仓贡献合计${cost}等于组合总收益`
}

// 校验贡献守恒：各项贡献之和 − 成本 与总收益的差（用于界面提示与测试）。
export function attributionGap(contributions: number[] | undefined, totalCost: number | undefined, totalRet: number): number {
  const sum = (contributions ?? []).reduce((acc, x) => acc + (Number.isFinite(x) ? x : 0), 0)
  return sum - (totalCost ?? 0) - totalRet
}

// ---- v5 W10（方案 5.1、6.8）：持仓页的页内分段“模拟盘 ｜ 目标组合”与账户行的参数说明 ----

export type PortfolioSegmentKey = 'sim' | 'portfolio'

/**
 * 持仓页的分段：目标组合在建了组合之后才出现（D4：目标组合降为持仓页的一个分段）；正在看目标组合页时也保留，免得点进来后分段消失。
 * 对应的功能模块关掉时那一段不出现；只剩一段时不渲染分段（只有一页的工作区不画二级导航）。
 */
export function portfolioSegments(input: { current: PortfolioSegmentKey; portfolios: number; simOn: boolean; portfolioOn: boolean }): { key: PortfolioSegmentKey; label: string }[] {
  const out: { key: PortfolioSegmentKey; label: string }[] = []
  if (input.simOn || input.current === 'sim') out.push({ key: 'sim', label: '模拟盘' })
  if (input.portfolioOn && (input.portfolios > 0 || input.current === 'portfolio')) out.push({ key: 'portfolio', label: '目标组合' })
  return out.length > 1 ? out : []
}

type SimParamsLike = { commissionRate: number; minCommission: number; stampDuty: number; slippageBps: number; maxOrderAmount: number; checkPriceLimit?: boolean }

const wan = (x: number) => `${+(x * 1e4).toFixed(1)}`

/** 账户名旁 ⓘ 里的费率参数（原来常驻在账户行后面的一长串小字，方案 6.8 收进 L2）。 */
export function simParamsText(p: SimParamsLike, cutoff?: string): string {
  const parts = [`佣金万 ${wan(p.commissionRate)}、最低 ${p.minCommission} 元`, `印花税万 ${wan(p.stampDuty)}`, `滑点 ${p.slippageBps} bp`]
  if (p.maxOrderAmount > 0) parts.push(`单笔上限 ${p.maxOrderAmount.toLocaleString('zh-CN')} 元`)
  if (p.checkPriceLimit) parts.push('启用涨跌停约束')
  return `${parts.join('、')}${cutoff ? `；按 ${cutoff} 前的日线撮合` : ''}`
}

/** 年化 / 夏普要满一定交易日才算：没满时写成样本进度“已运行 3/20 个交易日”，不写一段说明。 */
export function sampleProgress(days: number, need: number): string {
  return `已运行 ${Math.max(0, Math.min(days, need))}/${need} 个交易日`
}
