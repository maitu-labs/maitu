// 估值档持仓按档位满仓、空仓或维持，底仓和步长只在分层持仓时生效。切换规则保留原值。
export function showBacktestField(path: string, rule: unknown): boolean {
  return rule !== 'valuation' || !['position.baseCheap', 'position.baseFair', 'position.baseExpensive', 'position.step'].includes(path)
}

// 温度计回测里“算不出”的策略行（方案 11.4 / V5）：后端判定数据不足、且该策略整段都没持过仓
// （平均仓位 0、调仓 0 次、收益 0）时，它的 0% 不是真实结果，而是缺数据（例如缺 PE 时估值档未知）。
export type StrategyFigures = { totalRet: number; exposure: number; switches: number }

export function strategyLacksData(strategy: StrategyFigures | null | undefined, insufficient: boolean): boolean {
  if (!insufficient || !strategy) return false
  return strategy.exposure === 0 && strategy.switches === 0 && Math.abs(strategy.totalRet) < 1e-9
}

/**
 * 数据充足、但整段一次都没持过仓的策略（例如温度计在所选区间没有发出正式买入信号）：它的 0% 是真的没交易，
 * 不是收益为 0，要说清原因，不能和别的策略并排显示一行 0（V14，S9 评审的“整行为 0”）。返回原因；不是这种情况返回空串。
 */
export function neverTradedReason(strategy: StrategyFigures & { name: string }, degradedDays: number): string {
  if (strategy.name === 'hold' || strategy.exposure !== 0 || strategy.switches !== 0 || Math.abs(strategy.totalRet) >= 1e-9) return ''
  if (strategy.name === 'thermometer' && degradedDays > 0) {
    return `没有触发过信号：区间内有 ${degradedDays.toLocaleString('zh-CN')} 个交易日缺数据（例如市场广度未回填），缺数据的日子温度计不发信号`
  }
  return '没有触发过信号：所选区间里这条规则一次都没有买入，收益、回撤都无从谈起'
}
