export const STRATEGY_UPDATING = '规则更新，正在重算'

/** 规则变化时旧成绩不能用于判断。同一规则等行情更新时仍可展示带日期的摘要。 */
export function isStrategyUpdating(item: {
  pending?: boolean; pendingNote?: string; kind?: string
  backtest?: { available: boolean; benchMaxDD?: number | null } | null
}): boolean {
  if (item.kind === 'thermo' && item.backtest?.available && item.backtest.benchMaxDD == null) return true
  return !!item.pending && item.pendingNote === STRATEGY_UPDATING
}
